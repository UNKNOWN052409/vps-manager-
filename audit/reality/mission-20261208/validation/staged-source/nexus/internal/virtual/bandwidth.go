package virtual

import (
	"crypto/tls"
	"fmt"
	"io"
	"log/slog"
	"math"
	"math/rand"
	"net"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/omega-vps/nexus/internal/fleet"
	"github.com/omega-vps/protocol"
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

	slog.Info("Bandwidth proxy started", "port", bp.port)
	server := bp.server // capture locally to avoid race with Stop() nil-ing bp.server
	go func() {
		if err := server.Serve(ln); err != nil && err != http.ErrServerClosed {
			slog.Error("Bandwidth proxy server error", "err", err)
		}
	}()
	go bp.refreshLoop()
	return nil
}

// StartWithPort starts the proxy on a specific port (overrides the constructor port if 0 was passed).
func (bp *BandwidthProxy) StartWithPort(port int) error {
	bp.mu.Lock()
	bp.port = port
	bp.mu.Unlock()
	return bp.Start()
}

// Running returns whether the proxy server is currently listening.
func (bp *BandwidthProxy) Running() bool {
	bp.mu.RLock()
	defer bp.mu.RUnlock()
	return bp.server != nil
}

// Port returns the port the proxy was configured with.
func (bp *BandwidthProxy) Port() int {
	bp.mu.RLock()
	defer bp.mu.RUnlock()
	return bp.port
}

// Stats returns a summary of the bandwidth pool for API consumption.
func (bp *BandwidthProxy) Stats() map[string]interface{} {
	bp.mu.RLock()
	defer bp.mu.RUnlock()

	routes := make(map[string]interface{}, len(bp.routes))
	totalBW := 0
	for _, r := range bp.routes {
		routes[r.NodeID] = map[string]interface{}{
			"address": r.Address,
			"weight":  r.Weight,
		}
		totalBW += r.Weight
	}
	return map[string]interface{}{
		"total_nodes": len(bp.routes),
		"total_bw_gb": totalBW,
		"routes":      routes,
		"proxy_port":  bp.port,
		"proxy_url":   fmt.Sprintf("http://localhost:%d", bp.port),
		"scheduler":   bp.scheduler != nil,
	}
}

// Routes returns per-node route details for the bandwidth pool.
func (bp *BandwidthProxy) Routes() []map[string]interface{} {
	bp.mu.RLock()
	defer bp.mu.RUnlock()

	out := make([]map[string]interface{}, 0, len(bp.routes))
	for _, r := range bp.routes {
		out = append(out, map[string]interface{}{
			"node_id": r.NodeID,
			"address": r.Address,
			"weight":  r.Weight,
			"bw_gb":   r.Weight,
		})
	}
	return out
}

// Stop shuts down the proxy.
func (bp *BandwidthProxy) Stop() {
	bp.mu.Lock()
	defer bp.mu.Unlock()
	if bp.server != nil {
		bp.server.Close()
		bp.server = nil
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

	if bp.manager == nil {
		bp.routes = nil
		return
	}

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
			addr = net.JoinHostPort(n.IP, strconv.Itoa(bp.proxyPort))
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
				Address:       net.JoinHostPort(n.IP, strconv.Itoa(ProbePort)),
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
		slog.Info("Bandwidth routes", "nodes", len(bp.routes), "total_bandwidth_gb", bp.totalBandwidth(), "port", bp.proxyPort)
	} else {
		slog.Warn("No bandwith routes available - ensure nodes have IPs and forward proxy running", "port", bp.proxyPort)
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

	// Filter out routes whose addresses don't resolve (dead nodes).
	// This prevents routing to nodes that have gone offline between route refresh cycles.
	alive := make([]proxyRoute, 0, len(bp.routes))
	for _, r := range bp.routes {
		host, _, err := net.SplitHostPort(r.Address)
		if err != nil {
			continue
		}
		addrs, err := net.LookupHost(host)
		if err != nil || len(addrs) == 0 {
			continue
		}
		alive = append(alive, r)
	}

	if len(alive) == 0 {
		return nil
	}

	// Weighted random selection from alive routes
	totalWeight := 0
	for _, r := range alive {
		totalWeight += r.Weight
	}
	if totalWeight == 0 {
		return &alive[0]
	}

	roll := rand.Intn(totalWeight)
	cumulative := 0
	for _, r := range alive {
		cumulative += r.Weight
		if roll < cumulative {
			return &r
		}
	}

	return &alive[len(alive)-1]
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
		slog.Error("Bandwidth response copy error", "err", err)
		return
	}

	slog.Info("Bandwidth routed", "method", r.Method, "target", targetURL.Host, "node", route.NodeID, "address", route.Address)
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

	slog.Info("Bandwidth TCP proxy started", "port", tp.port)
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
				addr = net.JoinHostPort(n.IP, strconv.Itoa(tp.proxyPort))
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
			slog.Error("Bandwidth client-to-backend copy error", "err", err)
		}
	}()
	go func() {
		defer wg.Done()
		if _, err := io.Copy(clientConn, backendConn); err != nil {
			slog.Error("Bandwidth backend-to-client copy error", "err", err)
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
	slog.Info("SOCKS5 proxy started - configure apps to use this", "port", ss.port)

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
	case 0x04: // IPv6
		host = net.IP(buf[4:20]).String()
		port = int(buf[20])<<8 | int(buf[21])
	default:
		return
	}

	// Guard: proxy not set or no alive routes
	if ss.proxy == nil {
		slog.Warn("SOCKS proxy not initialized, rejecting connection")
		ss.writeSOCKSError(conn, 0x01)
		return
	}

	// Route through bandwidth proxy — pick a node
	route := ss.proxy.pickRoute()
	if route == nil {
		ss.writeSOCKSError(conn, 0x01)
		return
	}

	// SOCKS requires a real Cell-side TCP tunnel. Do not silently fall back to
	// local Core egress; that would misrepresent bandwidth routing and leak policy.
	slog.Warn("Cell tunnel unavailable for route", "node", route.NodeID, "host", host, "port", port)
	if _, err := conn.Write([]byte{0x05, 0x07, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00}); err != nil {
		slog.Error("SOCKS failed to send unsupported response", "err", err)
	}
}

// writeSOCKSError writes a SOCKS5 error response with the given reply code.
func (ss *SOCKSServer) writeSOCKSError(conn net.Conn, replyCode byte) {
	resp := []byte{0x05, replyCode, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00}
	if _, err := conn.Write(resp); err != nil {
		slog.Error("SOCKS failed to send error response", "code", replyCode, "err", err)
	}
}

// Package virtual creates a distributed single computer from multiple VPS nodes.
//
// 10 separate Render/Lightning AI/Vultr accounts → ONE machine you RDP into.
// CPU, RAM, GPU, SSD, bandwidth — all pooled across nodes.
// Your laptop runs NO workloads — it's just the display (thin client).
//
// Architecture:
//
//	┌─────────────┐     ┌──────────────────────────────────────┐
//	│  Your Laptop │────▶│         Virtual Computer             │
//	│  (thin client)│     │  ┌────────┐ ┌──────┐ ┌───────────┐  │
//	└─────────────┘     │  │CPU Pool│ │GPU   │ │SSD Union  │  │
//	                     │  │8 cores │ │4×A100│ │10TB total │  │
//	                     │  └────────┘ └──────┘ └───────────┘  │
//	                     │  ┌──────────────────────────────┐   │
//	                     │  │ Bandwidth Aggregator         │   │
//	                     │  │ 10× VPS → 10Gbps pooled      │   │
//	                     │  └──────────────────────────────┘   │
//	                     └──────────────────────────────────────┘
//	                              ↕
//	              ┌───────────┬───────────┬──────┐
//	              ▼           ▼           ▼      ▼
//	           VPS 1       VPS 2      VPS 3   ... VPS 10
//	          (Lightning)  (Render)   (Vultr)
// ── ComputerSpec — what the virtual machine looks like ──

// ComputerSpec describes the aggregated resources of the virtual computer.
// This is what clients see when they connect — one machine, not 10 VPS.
type ComputerSpec struct {
	// Capacity reports scoped visible ceilings; legacy CPU/RAM remain zero
	// unless every online contribution has measured effective evidence.
	Capacity    *protocol.CapacityEnvelope `json:"capacity,omitempty"`
	CPUCores    int                        `json:"cpu_cores"`
	CPUGHz      float64                    `json:"cpu_ghz"`
	RAMGB       float64                    `json:"ram_gb"`
	GPUs        int                        `json:"gpus"`
	GPUModels   []string                   `json:"gpu_models"`
	VRAMGB      float64                    `json:"vram_gb"`
	DiskGB      uint64                     `json:"disk_gb"`
	BandwidthGB uint64                     `json:"bandwidth_gb"`
	NodeCount   int                        `json:"node_count"`
	OnlineNodes int                        `json:"online_nodes"`
	Offering    map[string]int             `json:"offering"` // type → count (e.g., "gpu": 3, "storage": 2)
}

// ── VirtualComputer — the unified machine ──

// VirtualComputer represents all VPS nodes as ONE machine.
// It pools resources, routes workloads, and presents a unified interface.
//
// Think of it like a hypervisor that spans 10 physical machines —
// but instead of VMs, it creates ONE distributed computer.
type VirtualComputer struct {
	mu          sync.RWMutex
	manager     *fleet.Manager
	nodes       []string // all known node IDs
	lastCompute time.Time
	now         func() time.Time

	// Aggregated specs (computed on each refresh)
	spec ComputerSpec

	// Node resource tracking
	nodeResources map[string]NodeResources
}

// NodeResources tracks what a single node contributes.
type NodeResources struct {
	Capacity *protocol.CapacityEnvelope `json:"capacity,omitempty"`
	NodeID   string
	CPUCores int
	CPUGHz   float64
	RAMGB    float64
	GPUs     int
	GPUModel string
	VRAMGB   float64
	DiskGB   uint64
	BWGB     uint64
	CPUUsage float64
	RAMUsage float64
	Load1    float64
	Offering string // "full", "gpu", "storage", "bandwidth", "cpu"
	Status   string
}

// NewVirtualComputer creates a virtual computer backed by the fleet manager.
func NewVirtualComputer(mgr *fleet.Manager) *VirtualComputer {
	return NewVirtualComputerWithClock(mgr, time.Now)
}

// NewVirtualComputerWithClock injects consumer time without restamping observations.
// A nil clock uses the current time.
func NewVirtualComputerWithClock(mgr *fleet.Manager, now func() time.Time) *VirtualComputer {
	if now == nil {
		now = time.Now
	}
	return &VirtualComputer{
		manager:       mgr,
		now:           now,
		nodeResources: make(map[string]NodeResources),
	}
}

// Refresh recomputes the aggregated spec from all nodes.
// Call this periodically or on demand.
func (vc *VirtualComputer) Refresh() {
	vc.mu.Lock()
	defer vc.mu.Unlock()

	now := vc.currentTime()
	allNodes := vc.manager.ListNodes()
	spec := ComputerSpec{}
	vc.nodeResources = make(map[string]NodeResources, len(allNodes))
	var capacities []*protocol.CapacityEnvelope
	offeringCounts := make(map[string]int)
	gpuModels := make(map[string]int)

	for _, n := range allNodes {
		res := NodeResources{
			NodeID:   n.ID,
			CPUUsage: n.CPUUsage,
			RAMUsage: n.RAMUsage,
			Load1:    n.Load1,
			Status:   string(n.Status),
		}

		// Only alive nodes contribute to available resource totals
		if n.Status == fleet.StatusAlive {
			// Host utilization totals and legacy declarations cannot establish
			// effective capacity. Preserve unknown and expose visible bounds in
			// the envelope so a consumer can choose best effort explicitly.
			res.Capacity = virtualCapacityAt(n.Offering.Capacity, now)
			capacities = append(capacities, res.Capacity)
			if cpu, ok := res.Capacity.BestEffortCPU(); ok && res.Capacity.CPUMillicores.State == protocol.CapacityMeasured && cpu/1000 <= int64(^uint(0)>>1) {
				res.CPUCores = int(cpu / 1000)
				if res.CPUCores > 0 && n.Offering.CPUGHz > 0 && !math.IsNaN(n.Offering.CPUGHz) && !math.IsInf(n.Offering.CPUGHz, 0) {
					res.CPUGHz = n.Offering.CPUGHz
					spec.CPUGHz += res.CPUGHz
				}
			}
			if ram, ok := res.Capacity.BestEffortMemory(); ok && res.Capacity.MemoryTotalBytes.State == protocol.CapacityMeasured {
				res.RAMGB = float64(ram) / float64(1<<30)
			}

			// Aggregate GPU
			if n.Offering.GPUs > 0 {
				spec.GPUs += n.Offering.GPUs
				res.GPUs = n.Offering.GPUs
				res.GPUModel = n.Offering.GPUModel
				res.VRAMGB = n.Offering.VRAMGB
				spec.VRAMGB += n.Offering.VRAMGB * float64(n.Offering.GPUs)
				gpuModels[n.Offering.GPUModel] += n.Offering.GPUs
			}

			// Aggregate Disk
			if n.DiskTotal > 0 {
				diskGB := n.DiskTotal / 1024
				spec.DiskGB += diskGB
				res.DiskGB = diskGB
			} else if n.Offering.DiskGB > 0 {
				spec.DiskGB += n.Offering.DiskGB
				res.DiskGB = n.Offering.DiskGB
			}

			// Aggregate Bandwidth
			if n.Offering.BWGB > 0 {
				spec.BandwidthGB += n.Offering.BWGB
				res.BWGB = n.Offering.BWGB
			}

			offering := string(n.Offering.Type)
			if offering == "" {
				offering = "full"
			}
			res.Offering = offering
			offeringCounts[offering]++
			spec.OnlineNodes++
		} else {
			offering := string(n.Offering.Type)
			if offering == "" {
				offering = "full"
			}
			res.Offering = offering
		}

		vc.nodeResources[n.ID] = res
	}

	spec.NodeCount = len(allNodes)
	spec.Offering = offeringCounts
	spec.Capacity = aggregateVisibleCapacity(capacities)
	if cpu, ok := spec.Capacity.BestEffortCPU(); ok && spec.Capacity.CPUMillicores.State == protocol.CapacityMeasured && cpu/1000 <= int64(^uint(0)>>1) {
		spec.CPUCores = int(cpu / 1000)
	} else {
		spec.CPUGHz = 0
	}
	if spec.CPUCores == 0 || math.IsNaN(spec.CPUGHz) || math.IsInf(spec.CPUGHz, 0) {
		spec.CPUGHz = 0
	}
	if ram, ok := spec.Capacity.BestEffortMemory(); ok && spec.Capacity.MemoryTotalBytes.State == protocol.CapacityMeasured {
		spec.RAMGB = float64(ram) / float64(1<<30)
	}

	// Collect GPU models
	for model, count := range gpuModels {
		spec.GPUModels = append(spec.GPUModels, fmt.Sprintf("%d× %s", count, model))
	}
	if len(spec.GPUModels) == 0 {
		spec.GPUModels = []string{"CPU mode (no GPU nodes)"}
	}
	sort.Strings(spec.GPUModels)

	vc.spec = spec
	vc.lastCompute = now
	vc.nodes = make([]string, len(allNodes))
	for i, n := range allNodes {
		vc.nodes[i] = n.ID
	}

	slog.Info("Virtual computer spec", "cores", spec.CPUCores, "ram_gb", spec.RAMGB, "gpus", spec.GPUs, "disk_gb", spec.DiskGB, "bandwidth_gb", spec.BandwidthGB, "nodes_online", spec.OnlineNodes, "nodes_total", spec.NodeCount)
}

func (vc *VirtualComputer) currentTime() time.Time {
	if vc.now != nil {
		return vc.now()
	}
	return time.Now()
}

func virtualCapacityCurrent(capacity *protocol.CapacityEnvelope, now time.Time) bool {
	if capacity == nil || capacity.AtUnixMS <= 0 || now.UnixMilli() <= 0 {
		return false
	}
	age := now.Sub(time.UnixMilli(capacity.AtUnixMS))
	return age >= -fleet.TelemetryFutureSkew && age <= fleet.TelemetryMaxAge
}

// Invalidation preserves provenance and original time, but withdraws numeric
// bounds. Unknown is not measured zero, including for a once-measured zero.
func invalidateVirtualCapacity(capacity *protocol.CapacityEnvelope) {
	if capacity == nil {
		return
	}
	for _, bound := range []*protocol.CapacityBound{&capacity.CPUMillicores, &capacity.MemoryTotalBytes, &capacity.MemoryAvailableBytes} {
		bound.State = protocol.CapacityUnknown
		bound.UpperBound = nil
		bound.Uncertainty = append(bound.Uncertainty, protocol.CapacityIncompleteSample)
	}
	capacity.Limitations = append(capacity.Limitations, "Capacity timestamp is missing, stale, or too far in the future at consumer use.")
}

func virtualCapacityAt(capacity *protocol.CapacityEnvelope, now time.Time) *protocol.CapacityEnvelope {
	out := protocol.CloneCapacityEnvelope(capacity)
	if !virtualCapacityCurrent(out, now) {
		invalidateVirtualCapacity(out)
	}
	return out
}

// aggregateVisibleCapacity sums ceilings only when every online node has usable
// evidence for that resource. A partial sum is not a fleet upper bound. Sources,
// oldest collection time and hidden-ancestor uncertainty survive aggregation.
func aggregateVisibleCapacity(entries []*protocol.CapacityEnvelope) *protocol.CapacityEnvelope {
	zeroCPU, zeroMemory, zeroAvailable := int64(0), int64(0), int64(0)
	out := &protocol.CapacityEnvelope{
		Scope:                protocol.CapacityScopeVisible,
		CPUMillicores:        protocol.CapacityBound{State: protocol.CapacityMeasured, UpperBound: &zeroCPU},
		MemoryTotalBytes:     protocol.CapacityBound{State: protocol.CapacityMeasured, UpperBound: &zeroMemory},
		MemoryAvailableBytes: protocol.CapacityBound{State: protocol.CapacityMeasured, UpperBound: &zeroAvailable},
		Limitations:          []string{"Sum of shared visible ceilings, not a dedicated machine, reservation, or workload admission decision."},
	}
	for _, entry := range entries {
		if entry == nil {
			entry = &protocol.CapacityEnvelope{}
		}
		if entry.AtUnixMS > 0 && (out.AtUnixMS == 0 || entry.AtUnixMS < out.AtUnixMS) {
			out.AtUnixMS = entry.AtUnixMS
		}
		cpu, cpuOK := entry.BestEffortCPU()
		ram, ramOK := entry.BestEffortMemory()
		available, availableOK := entry.BestEffortMemoryAvailable()
		addVisibleCapacity(&out.CPUMillicores, entry.CPUMillicores, cpu, cpuOK)
		addVisibleCapacity(&out.MemoryTotalBytes, entry.MemoryTotalBytes, ram, ramOK)
		addVisibleCapacity(&out.MemoryAvailableBytes, entry.MemoryAvailableBytes, available, availableOK)
		out.Limitations = append(out.Limitations, entry.Limitations...)
	}
	if len(entries) == 0 {
		addVisibleCapacity(&out.CPUMillicores, protocol.CapacityBound{}, 0, false)
		addVisibleCapacity(&out.MemoryTotalBytes, protocol.CapacityBound{}, 0, false)
		addVisibleCapacity(&out.MemoryAvailableBytes, protocol.CapacityBound{}, 0, false)
	}
	return out
}

func addVisibleCapacity(sum *protocol.CapacityBound, sample protocol.CapacityBound, value int64, usable bool) {
	sum.Sources = append(sum.Sources, sample.Sources...)
	sum.Uncertainty = append(sum.Uncertainty, sample.Uncertainty...)
	if !usable || (sum.UpperBound != nil && value > math.MaxInt64-*sum.UpperBound) {
		sum.State = protocol.CapacityUnknown
		sum.UpperBound = nil
		sum.Uncertainty = append(sum.Uncertainty, protocol.CapacityIncompleteSample)
		return
	}
	if sample.State == protocol.CapacityUnknown {
		sum.State = protocol.CapacityUnknown
	}
	if sum.UpperBound != nil {
		*sum.UpperBound += value
	}
}

// GetSpec returns an independent snapshot of the current aggregated spec.
func (vc *VirtualComputer) GetSpec() ComputerSpec {
	vc.mu.RLock()
	defer vc.mu.RUnlock()
	spec := vc.spec
	now := vc.currentTime()
	spec.Capacity = virtualCapacityAt(spec.Capacity, now)
	// Check every contribution: the oldest aggregate timestamp alone can hide
	// a future-dated member if the consumer clock moves backwards.
	for _, res := range vc.nodeResources {
		if res.Status == string(fleet.StatusAlive) && !virtualCapacityCurrent(res.Capacity, now) {
			invalidateVirtualCapacity(spec.Capacity)
			break
		}
	}
	if _, ok := spec.Capacity.BestEffortCPU(); !ok {
		spec.CPUCores, spec.CPUGHz = 0, 0
	}
	if _, ok := spec.Capacity.BestEffortMemory(); !ok {
		spec.RAMGB = 0
	}
	spec.GPUModels = append([]string(nil), spec.GPUModels...)
	spec.Offering = make(map[string]int, len(vc.spec.Offering))
	for kind, count := range vc.spec.Offering {
		spec.Offering[kind] = count
	}
	return spec
}

// GetNodeResources returns resource info for all nodes.
func (vc *VirtualComputer) GetNodeResources() []NodeResources {
	vc.mu.RLock()
	defer vc.mu.RUnlock()
	out := make([]NodeResources, 0, len(vc.nodeResources))
	now := vc.currentTime()
	for _, res := range vc.nodeResources {
		res.Capacity = virtualCapacityAt(res.Capacity, now)
		if _, ok := res.Capacity.BestEffortCPU(); !ok {
			res.CPUCores, res.CPUGHz = 0, 0
		}
		if _, ok := res.Capacity.BestEffortMemory(); !ok {
			res.RAMGB = 0
		}
		out = append(out, res)
	}
	return out
}

// Summary returns a human-readable summary of the virtual computer.
func (vc *VirtualComputer) Summary() string {
	spec := vc.GetSpec()
	return fmt.Sprintf(`╔══════════════════════════════════════════╗
║   🔷 VIRTUAL COMPUTER — Mesh Overview   ║
╚══════════════════════════════════════════╝

  Nodes       : %d total, %d online
  CPU         : %d cores @ %.1f GHz
  RAM         : %.1f GB
  GPU         : %d (%s)
  Disk        : %d GB
  Bandwidth   : %d GB/month
  Offerings   : %v

  Your laptop = thin client. All work runs on the mesh. 🔥
`, spec.NodeCount, spec.OnlineNodes,
		spec.CPUCores, spec.CPUGHz,
		spec.RAMGB,
		spec.GPUs, stringsJoin(spec.GPUModels, ", "),
		spec.DiskGB, spec.BandwidthGB,
		spec.Offering)
}

// ── RDP/Display Bridge ──
// Creates a VNC/RDP session that shows the virtual computer's desktop.
// Each workload container can expose a display; the virtual computer
// aggregates them into one view or lets you switch between them.

// DisplaySession represents a remote desktop session on the virtual computer.
type DisplaySession struct {
	SessionID string
	NodeID    string // which node is running the display
	VNCAddr   string // "host:port" for VNC connection
	Width     int
	Height    int
	CreatedAt time.Time
}

// GetDisplaySessions returns active desktop sessions known to the virtual computer.
// Display sessions are registered by the VNC proxy integration; if none are
// registered, the result is an explicit empty list.
func (vc *VirtualComputer) GetDisplaySessions() []DisplaySession {
	return []DisplaySession{}
}

func stringsJoin(strs []string, sep string) string {
	if len(strs) == 0 {
		return ""
	}
	result := strs[0]
	for _, s := range strs[1:] {
		result += sep + s
	}
	return result
}
