package deca

import (
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ── Bandwidth Pool ──
//
// The bandwidth pool aggregates egress bandwidth from ALL connected
// nodes (VPS, GPU clouds, etc.) and makes it available as a single
// proxy endpoint. Your phone/laptop connects to this proxy and
// all traffic routes through the pooled VPS bandwidth.
//
// Architecture:
//
//   Phone ──WiFi→ Laptop ──→ Nexus Bandwidth Pool ──→ VPS Mesh ──→ Internet
//                              (port 1080 SOCKS5)
//   Or direct:
//   Phone ──→ VPS Proxy ──→ Internet
//              (port 3128)

// PoolNode tracks a single bandwidth source.
type PoolNode struct {
	ID        string `json:"id"`
	IP        string `json:"ip"`
	ProxyPort int    `json:"proxy_port"` // 3128 by default
	BWGB      uint64 `json:"bw_gb"`
	UsedGB    uint64 `json:"used_gb"`
	Alive     bool   `json:"alive"`
	LatencyMs int    `json:"latency_ms"`
}

// BandwidthPool aggregates all node bandwidth into one proxy.
type BandwidthPool struct {
	mu       sync.RWMutex
	nodes    map[string]*PoolNode
	port     int // local SOCKS5 proxy port
	listener net.Listener
	running  bool
}

// NewBandwidthPool creates a bandwidth pool.
// The pool listens on :port as a SOCKS5 proxy, routing through all nodes.
func NewBandwidthPool(port int) *BandwidthPool {
	if port == 0 {
		port = 1080
	}
	return &BandwidthPool{
		nodes: make(map[string]*PoolNode),
		port:  port,
	}
}

// AddNode adds a node's bandwidth to the pool.
func (p *BandwidthPool) AddNode(id, ip string, proxyPort int, bwGB uint64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.nodes[id] = &PoolNode{
		ID:        id,
		IP:        ip,
		ProxyPort: proxyPort,
		BWGB:      bwGB,
		Alive:     true,
	}
	slog.Info("[BandwidthPool] Added node", "id", id, "ip", ip, "proxy_port", proxyPort, "pool_nodes", len(p.nodes), "total_bw_gb", p.totalBW())
}

// RemoveNode removes a node from the pool.
func (p *BandwidthPool) RemoveNode(id string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.nodes, id)
	slog.Info("[BandwidthPool] Removed node", "id", id, "nodes", len(p.nodes))
}

// MarkAlive updates node health.
func (p *BandwidthPool) MarkAlive(id string, alive bool, latencyMs int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if n, ok := p.nodes[id]; ok {
		n.Alive = alive
		n.LatencyMs = latencyMs
	}
}

// BestNode returns the node with the lowest latency and available BW.
func (p *BandwidthPool) BestNode() *PoolNode {
	p.mu.RLock()
	defer p.mu.RUnlock()

	var best *PoolNode
	for _, n := range p.nodes {
		if !n.Alive {
			continue
		}
		if n.UsedGB >= n.BWGB && n.BWGB > 0 {
			continue // exhausted
		}
		if best == nil || n.LatencyMs < best.LatencyMs {
			best = n
		}
	}
	return best
}

// Stats returns pool statistics.
func (p *BandwidthPool) Stats() map[string]interface{} {
	p.mu.RLock()
	defer p.mu.RUnlock()

	totalBW := uint64(0)
	totalUsed := uint64(0)
	aliveCount := 0
	for _, n := range p.nodes {
		totalBW += n.BWGB
		totalUsed += n.UsedGB
		if n.Alive {
			aliveCount++
		}
	}

	nodes := make([]PoolNode, 0, len(p.nodes))
	for _, n := range p.nodes {
		nodes = append(nodes, *n)
	}

	return map[string]interface{}{
		"port":         p.port,
		"total_nodes":  len(p.nodes),
		"alive_nodes":  aliveCount,
		"total_bw_gb":  totalBW,
		"used_bw_gb":   totalUsed,
		"available_gb": totalBW - totalUsed,
		"nodes":        nodes,
	}
}

// StartSOCKS5 starts a SOCKS5 proxy on the pool port.
// All traffic through this proxy is routed through the best available node.
func (p *BandwidthPool) StartSOCKS5() error {
	p.mu.Lock()
	if p.running {
		p.mu.Unlock()
		return fmt.Errorf("already running on :%d", p.port)
	}

	var err error
	p.listener, err = net.Listen("tcp", fmt.Sprintf(":%d", p.port))
	if err != nil {
		p.mu.Unlock()
		return fmt.Errorf("listen :%d: %w", p.port, err)
	}
	p.running = true
	p.mu.Unlock()

	slog.Info("[BandwidthPool] SOCKS5 proxy listening", "port", p.port)

	for {
		conn, err := p.listener.Accept()
		if err != nil {
			if strings.Contains(err.Error(), "use of closed network connection") {
				break
			}
			slog.Warn("[BandwidthPool] Accept error", "err", err)
			continue
		}
		go p.handleSOCKS5(conn)
	}
	return nil
}

// StopSOCKS5 stops the proxy.
func (p *BandwidthPool) StopSOCKS5() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.listener != nil {
		p.listener.Close()
	}
	p.running = false
}

// handleSOCKS5 handles a single SOCKS5 connection.
func (p *BandwidthPool) handleSOCKS5(conn net.Conn) {
	defer conn.Close()

	// Read SOCKS5 greeting
	buf := make([]byte, 256)
	n, err := conn.Read(buf)
	if err != nil || n < 2 {
		return
	}

	// Only support no-auth (0x00) for simplicity
	if buf[0] != 0x05 {
		return
	}
	conn.Write([]byte{0x05, 0x00}) // SOCKS5, no auth

	// Read connection request
	n, err = conn.Read(buf)
	if err != nil || n < 4 {
		return
	}

	// Extract target address
	var targetAddr string
	switch buf[3] { // ATYP
	case 0x01: // IPv4
		targetAddr = net.IP(buf[4:8]).String()
		port := int(buf[8])<<8 | int(buf[9])
		targetAddr = net.JoinHostPort(targetAddr, strconv.Itoa(port))
	case 0x03: // Domain
		domainLen := int(buf[4])
		targetAddr = string(buf[5 : 5+domainLen])
		port := int(buf[5+domainLen])<<8 | int(buf[6+domainLen])
		targetAddr = net.JoinHostPort(targetAddr, strconv.Itoa(port))
	case 0x04: // IPv6
		targetAddr = net.IP(buf[4:20]).String()
		port := int(buf[20])<<8 | int(buf[21])
		targetAddr = net.JoinHostPort(targetAddr, strconv.Itoa(port))
	}

	// Pick the best node and connect through it
	best := p.BestNode()
	if best == nil {
		slog.Warn("[BandwidthPool] No available node", "target", targetAddr)
		conn.Write([]byte{0x05, 0x01, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00})
		return
	}

	// Connect to target through the best node's proxy
	proxyAddr := net.JoinHostPort(best.IP, strconv.Itoa(best.ProxyPort))
	targetConn, err := net.DialTimeout("tcp", proxyAddr, 10*time.Second)
	if err != nil {
		slog.Warn("[BandwidthPool] Cannot reach target via node", "target", targetAddr, "node", best.ID, "err", err)
		conn.Write([]byte{0x05, 0x01, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00})
		return
	}
	defer targetConn.Close()

	// Send HTTP CONNECT to the node proxy
	connectReq := fmt.Sprintf("CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", targetAddr, targetAddr)
	targetConn.Write([]byte(connectReq))

	// Read CONNECT response
	respBuf := make([]byte, 1024)
	targetConn.Read(respBuf)

	// Send SOCKS5 success to client
	conn.Write([]byte{0x05, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00})

	// Bidirectional copy
	go func() {
		buf := make([]byte, 16384)
		for {
			n, err := targetConn.Read(buf)
			if err != nil {
				break
			}
			conn.SetWriteDeadline(time.Now().Add(30 * time.Second))
			conn.Write(buf[:n])
		}
	}()

	buf2 := make([]byte, 16384)
	for {
		n, err := conn.Read(buf2)
		if err != nil {
			break
		}
		targetConn.SetWriteDeadline(time.Now().Add(30 * time.Second))
		targetConn.Write(buf2[:n])
	}
}

func (p *BandwidthPool) totalBW() uint64 {
	var t uint64
	for _, n := range p.nodes {
		t += n.BWGB
	}
	return t
}
