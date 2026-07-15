package virtual

import (
	"crypto/tls"
	"fmt"
	"io"
	"log"
	"math/rand"
	"net"
	"net/http"
	"net/url"
	"os"
	"sync"
	"time"

	"github.com/omega-vps/nexus/internal/fleet"
)

// ── Bandwidth Aggregator ──
// Distributes network traffic across all VPS nodes.
// Each node's outbound bandwidth is pooled; the aggregator round-robins
// across nodes so you get the SUM of all their bandwidth, not just one.
//
// Example: 10× Render/Lightning nodes with 1Gbps each → 10Gbps pooled.
//
// Architecture:
//
//	Client App  →  BandwidthProxy  →  Node 1 (33% traffic)
//	                              →  Node 2 (33% traffic)
//	                              →  Node 3 (34% traffic)
//	All traffic returns through the same proxy — the app sees one connection.

// DefaultProxyPort is the port nodes listen on for forwarded proxy traffic.
// Each VPS node must run a forward proxy (e.g., tinyproxy, squid, or our built-in)
// on this port for bandwidth aggregation to work.
const DefaultProxyPort = 3128

// BandwidthProxy is a multi-node HTTP/TCP proxy that aggregates bandwidth.
type BandwidthProxy struct {
	manager     *fleet.Manager
	port        int
	proxyPort   int // port on VPS nodes that accepts forwarded traffic
	mu          sync.RWMutex
	nodeClients map[string]*http.Client // per-node HTTP clients
	server      *http.Server
	routes      []proxyRoute

	// Adaptive bandwidth scheduler for dynamic path quality scoring.
	// When set, the scheduler's probe loop adjusts route weights in real time
	// based on measured RTT, loss, jitter, and bandwidth.
	scheduler        *AdaptiveBandwidthScheduler
	schedulerWeights map[string]int // nodeID → latest weight from scheduler
}

type proxyRoute struct {
	NodeID  string
	TLS     bool   // node supports HTTPS proxy
	Address string // "node_ip:proxy_port" — populated from fleet node IP
	Weight  int    // proportional weight (higher = more traffic)
}

// NewBandwidthProxy creates a bandwidth aggregator.
// proxyPort is the port each VPS node listens on for forwarded proxy traffic.
func NewBandwidthProxy(mgr *fleet.Manager, port, proxyPort int) *BandwidthProxy {
	if proxyPort == 0 {
		proxyPort = DefaultProxyPort
	}
	return &BandwidthProxy{
		manager:          mgr,
		port:             port,
		proxyPort:        proxyPort,
		nodeClients:      make(map[string]*http.Client),
		schedulerWeights: make(map[string]int),
	}
}

// Start begins the proxy server on the given port.
func (bp *BandwidthProxy) Start() error {
	bp.refreshRoutes()

	mux := http.NewServeMux()
	mux.HandleFunc("/", bp.handleProxy)

	bp.server = &http.Server{
		Addr:    fmt.Sprintf(":%d", bp.port),
		Handler: mux,
	}

	ln, err := net.Listen("tcp", fmt.Sprintf(":%d", bp.port))
	if err != nil {
		return fmt.Errorf("bandwidth proxy listen: %w", err)
	}

	log.Printf("[Bandwidth] Proxy started on port %d", bp.port)
	go func() {
		if err := bp.server.Serve(ln); err != nil && err != http.ErrServerClosed {
			log.Printf("[Bandwidth] proxy server error: %v", err)
		}
	}()
	go bp.refreshLoop()
	return nil
}

// Stop shuts down the proxy.
func (bp *BandwidthProxy) Stop() {
	if bp.server != nil {
		bp.server.Close()
	}
}

// URL returns the proxy URL.
func (bp *BandwidthProxy) URL() string {
	return fmt.Sprintf("http://localhost:%d", bp.port)
}

// refreshLoop periodically updates route weights from fleet manager.
func (bp *BandwidthProxy) refreshLoop() {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for range ticker.C {
		bp.refreshRoutes()
	}
}

// Refresh rebuilds the route table from current node states.
// This is called on node join/leave for live rebalancing.
func (bp *BandwidthProxy) Refresh() {
	bp.refreshRoutes()
}

// SetScheduler attaches an adaptive bandwidth scheduler to the proxy.
// The scheduler's probe loop will dynamically adjust route weights.
// If scheduler is nil, clears the scheduler and reverts to static BWGB weights.
func (bp *BandwidthProxy) SetScheduler(sched *AdaptiveBandwidthScheduler) {
	bp.mu.Lock()
	defer bp.mu.Unlock()

	if sched == nil {
		bp.scheduler = nil
		bp.schedulerWeights = make(map[string]int)
		return
	}

	bp.scheduler = sched

	// Register callback to receive weight updates from scheduler
	sched.SetWeightsCallback(func(weights map[string]int) {
		bp.mu.Lock()
		// Merge weights into existing map (only update keys that exist)
		for nodeID, w := range weights {
			bp.schedulerWeights[nodeID] = w
		}
		bp.mu.Unlock()

		// Rebuild routes with updated weights
		bp.refreshRoutes()
	})

	// Add all existing routes to the scheduler as probe targets
	for _, r := range bp.routes {
		if r.Address == "" {
			continue
		}
		host, _, err := net.SplitHostPort(r.Address)
		if err != nil {
			continue
		}
		addr := net.JoinHostPort(host, fmt.Sprintf("%d", ProbePort))
		sched.AddPath(PathEndpoint{
			NodeID:        r.NodeID,
			Address:       addr,
			InitialWeight: r.Weight,
		})
	}
}

// refreshRoutes builds the route table from current node states.
func (bp *BandwidthProxy) refreshRoutes() {
	bp.mu.Lock()
	defer bp.mu.Unlock()

	nodes := bp.manager.ListNodes()
	bp.routes = nil

	for _, n := range nodes {
		if n.Status != fleet.StatusAlive && n.Status != fleet.StatusOverloaded {
			continue
		}
		if n.Offering.BWGB == 0 {
			continue // skip nodes with no bandwidth
		}

		// Build address from node IP. Node must run a forward proxy on proxyPort.
		addr := ""
		if n.IP != "" {
			addr = fmt.Sprintf("%s:%d", n.IP, bp.proxyPort)
		} else {
			// Node has no IP yet (not fully registered) — skip until we know how to reach it
			continue
		}

		// Use scheduler weight if available, fall back to BWGB
		weight := int(n.Offering.BWGB)
		if sw, ok := bp.schedulerWeights[n.ID]; ok && sw > 0 {
			weight = sw
		}

		// When scheduler is active, also add probe endpoint for this node
		if bp.scheduler != nil && n.IP != "" {
			bp.scheduler.AddPath(PathEndpoint{
				NodeID:        n.ID,
				Address:       fmt.Sprintf("%s:%d", n.IP, ProbePort),
				InitialWeight: weight,
			})
		}

		route := proxyRoute{
			NodeID:  n.ID,
			Address: addr,
			Weight:  weight,
		}
		bp.routes = append(bp.routes, route)

		// Create or update HTTP client
		if _, ok := bp.nodeClients[n.ID]; !ok {
			bp.nodeClients[n.ID] = &http.Client{
				Timeout: 30 * time.Second,
			}
		}
	}

	// Weighted round-robin routing
	if len(bp.routes) > 0 {
		log.Printf("[Bandwidth] Routes: %d nodes, total bandwidth %d GB (via :%d)",
			len(bp.routes), bp.totalBandwidth(), bp.proxyPort)
	} else {
		log.Println("[Bandwidth] WARNING: No routes available — ensure nodes have IPs and are running forward proxy on port", bp.proxyPort)
	}
}

// totalBandwidth returns the sum of all node bandwidths.
func (bp *BandwidthProxy) totalBandwidth() uint64 {
	var total uint64
	for _, r := range bp.routes {
		total += uint64(r.Weight)
	}
	return total
}

// pickRoute selects a backend node using weighted round-robin.
func (bp *BandwidthProxy) pickRoute() *proxyRoute {
	bp.mu.RLock()
	defer bp.mu.RUnlock()

	if len(bp.routes) == 0 {
		return nil
	}

	// Weighted random selection
	totalWeight := 0
	for _, r := range bp.routes {
		totalWeight += r.Weight
	}
	if totalWeight == 0 {
		return &bp.routes[0]
	}

	roll := rand.Intn(totalWeight)
	cumulative := 0
	for _, r := range bp.routes {
		cumulative += r.Weight
		if roll < cumulative {
			return &r
		}
	}

	return &bp.routes[len(bp.routes)-1]
}

// handleProxy proxies HTTP requests through a backend node's forward proxy.
// Each request goes through a different node, so total throughput ≈ sum of all
// nodes' bandwidth. Each node runs a tiny forward proxy (in the sentry agent)
// on DefaultProxyPort (3128).
//
// How it works:
//  1. Client sends request to Nexus BandwidthProxy
//  2. BandwidthProxy picks a node (weighted round-robin by BWGB)
//  3. Forwards the FULL request URL to the node's forward proxy
//  4. Node's proxy fetches the actual URL and returns the response
//  5. Client gets the response from the node — their bandwidth is pooled
func (bp *BandwidthProxy) handleProxy(w http.ResponseWriter, r *http.Request) {
	route := bp.pickRoute()
	if route == nil {
		http.Error(w, "no backends available", http.StatusServiceUnavailable)
		return
	}

	// Build the FULL target URL (forward proxy expects full URL in request line)
	targetURL := r.URL
	if !targetURL.IsAbs() {
		targetURL = &url.URL{
			Scheme:   "http",
			Host:     r.Host,
			Path:     r.URL.Path,
			RawQuery: r.URL.RawQuery,
		}
	}

	// Create a transport that routes through this node's forward proxy.
	// Prefers HTTPS for encrypted bandwidth pooling, falls back to HTTP.
	scheme := "http"
	if route.TLS {
		scheme = "https"
	}
	transport := &http.Transport{
		Proxy: http.ProxyURL(&url.URL{
			Scheme: scheme,
			Host:   route.Address,
		}),
		TLSClientConfig: &tls.Config{InsecureSkipVerify: os.Getenv("FABRIC_TLS_INSECURE") == "1"},
	}
	client := &http.Client{Transport: transport, Timeout: 60 * time.Second}

	// Build the proxied request with full URL (as forward proxy protocol requires)
	proxyReq, err := http.NewRequest(r.Method, targetURL.String(), r.Body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}

	// Copy headers
	for key, values := range r.Header {
		for _, v := range values {
			proxyReq.Header.Add(key, v)
		}
	}

	// Forward through the node's proxy
	resp, err := client.Do(proxyReq)
	if err != nil {
		// Try another node on failure (with fallback scheme)
		route2 := bp.pickRoute()
		if route2 == nil || route2.NodeID == route.NodeID {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		scheme2 := "http"
		if route2.TLS {
			scheme2 = "https"
		}
		transport2 := &http.Transport{
			Proxy: http.ProxyURL(&url.URL{
				Scheme: scheme2,
				Host:   route2.Address,
			}),
			TLSClientConfig: &tls.Config{InsecureSkipVerify: os.Getenv("FABRIC_TLS_INSECURE") == "1"},
		}
		client2 := &http.Client{Transport: transport2, Timeout: 60 * time.Second}
		resp, err = client2.Do(proxyReq)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
	}
	defer resp.Body.Close()

	// Copy response headers
	for key, values := range resp.Header {
		for _, v := range values {
			w.Header().Add(key, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	if _, err := io.Copy(w, resp.Body); err != nil {
		log.Printf("[Bandwidth] response copy error: %v", err)
		return
	}

	log.Printf("[Bandwidth] Routed %s %s through %s (via %s)",
		r.Method, targetURL.Host, route.NodeID, route.Address)
}

// ── Direct TCP Proxy (for non-HTTP traffic) ──
// Routes raw TCP connections through the bandwidth aggregator.

// TCPProxy proxies raw TCP connections (for SSH, database, custom protocols).
type TCPProxy struct {
	manager   *fleet.Manager
	port      int
	proxyPort int // port on VPS nodes that accepts forwarded traffic
	routes    []proxyRoute
	mu        sync.RWMutex
}

// NewTCPProxy creates a TCP bandwidth aggregator.
func NewTCPProxy(mgr *fleet.Manager, port, proxyPort int) *TCPProxy {
	if proxyPort == 0 {
		proxyPort = DefaultProxyPort
	}
	return &TCPProxy{
		manager:   mgr,
		port:      port,
		proxyPort: proxyPort,
	}
}

// Start begins the TCP proxy.
func (tp *TCPProxy) Start() error {
	ln, err := net.Listen("tcp", fmt.Sprintf(":%d", tp.port))
	if err != nil {
		return fmt.Errorf("tcp proxy listen: %w", err)
	}

	log.Printf("[Bandwidth] TCP proxy started on port %d", tp.port)
	go tp.refreshLoop()

	for {
		conn, err := ln.Accept()
		if err != nil {
			continue
		}
		go tp.handleConn(conn)
	}
}

// refreshLoop updates routes periodically.
func (tp *TCPProxy) refreshLoop() {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for range ticker.C {
		tp.mu.Lock()
		nodes := tp.manager.ListNodes()
		tp.routes = nil
		for _, n := range nodes {
			if n.Status != fleet.StatusAlive && n.Status != fleet.StatusOverloaded {
				continue
			}
			if n.Offering.BWGB == 0 {
				continue
			}
			addr := ""
			if n.IP != "" {
				addr = fmt.Sprintf("%s:%d", n.IP, tp.proxyPort)
			} else {
				continue
			}
			tp.routes = append(tp.routes, proxyRoute{
				NodeID:  n.ID,
				Address: addr,
				Weight:  int(n.Offering.BWGB),
			})
		}
		tp.mu.Unlock()
	}
}

// handleConn proxies one TCP connection through a backend node.
func (tp *TCPProxy) handleConn(clientConn net.Conn) {
	defer clientConn.Close()

	tp.mu.RLock()
	if len(tp.routes) == 0 {
		tp.mu.RUnlock()
		return
	}
	route := tp.routes[rand.Intn(len(tp.routes))]
	tp.mu.RUnlock()

	// Connect to backend
	backendConn, err := net.DialTimeout("tcp", route.Address, 10*time.Second)
	if err != nil {
		return
	}
	defer backendConn.Close()

	// Bidirectional copy
	var wg sync.WaitGroup
	wg.Add(2)

	go func() {
		defer wg.Done()
		if _, err := io.Copy(backendConn, clientConn); err != nil {
			log.Printf("[Bandwidth] client-to-backend copy error: %v", err)
		}
	}()
	go func() {
		defer wg.Done()
		if _, err := io.Copy(clientConn, backendConn); err != nil {
			log.Printf("[Bandwidth] backend-to-client copy error: %v", err)
		}
	}()

	wg.Wait()
}

// ── SOCKS5 Proxy (for VPN-like bandwidth aggregation) ──
// Routes all traffic through the mesh with bandwidth aggregation.
// Apps configure their SOCKS5 proxy to point here and get pooled bandwidth.

// SOCKSServer implements a SOCKS5 proxy that distributes traffic across nodes.
type SOCKSServer struct {
	proxy *BandwidthProxy
	port  int
}

// NewSOCKSServer creates a SOCKS5 proxy with bandwidth aggregation.
func NewSOCKSServer(bp *BandwidthProxy, port int) *SOCKSServer {
	return &SOCKSServer{
		proxy: bp,
		port:  port,
	}
}

// Start begins the SOCKS5 server.
func (ss *SOCKSServer) Start() error {
	ln, err := net.Listen("tcp", fmt.Sprintf(":%d", ss.port))
	if err != nil {
		return fmt.Errorf("socks listen: %w", err)
	}
	log.Printf("[Bandwidth] SOCKS5 proxy on port %d — configure apps to use this", ss.port)

	for {
		conn, err := ln.Accept()
		if err != nil {
			continue
		}
		go ss.handleSOCKS(conn)
	}
}

// handleSOCKS handles one SOCKS5 connection.
func (ss *SOCKSServer) handleSOCKS(conn net.Conn) {
	defer conn.Close()

	// SOCKS5 handshake
	buf := make([]byte, 256)
	n, err := conn.Read(buf)
	if err != nil {
		return
	}

	if n < 2 || buf[0] != 0x05 {
		return // not SOCKS5
	}

	// No auth
	if _, err := conn.Write([]byte{0x05, 0x00}); err != nil {
		return
	}

	// Read request
	n, err = conn.Read(buf)
	if err != nil {
		return
	}

	if n < 7 || buf[0] != 0x05 {
		return
	}

	// Extract target address
	var host string
	var port int
	addrType := buf[3]

	switch addrType {
	case 0x01: // IPv4
		host = net.IP(buf[4:8]).String()
		port = int(buf[8])<<8 | int(buf[9])
	case 0x03: // Domain name
		hostLen := int(buf[4])
		host = string(buf[5 : 5+hostLen])
		port = int(buf[5+hostLen])<<8 | int(buf[6+hostLen])
	default:
		return
	}

	// Route through bandwidth proxy — pick a node
	route := ss.proxy.pickRoute()
	if route == nil {
		if _, err := conn.Write([]byte{0x05, 0x01, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00}); err != nil {
			log.Printf("[SOCKS] failed to send failure response: %v", err)
		}
		return
	}

	// SOCKS requires a real Cell-side TCP tunnel. Do not silently fall back to
	// local Core egress; that would misrepresent bandwidth routing and leak policy.
	log.Printf("[SOCKS] Cell tunnel unavailable for route %s to %s:%d", route.NodeID, host, port)
	if _, err := conn.Write([]byte{0x05, 0x07, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00}); err != nil {
		log.Printf("[SOCKS] failed to send unsupported response: %v", err)
	}
}
