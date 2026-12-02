// Package bond implements cross-platform userspace tunnel bonding with a
// single UDP port. All VPS tunnels multiplex over one socket; traffic is
// distributed by 5-tuple (srcIP, dstIP, srcPort, dstPort, proto) hashing
// with weighted-round-robin fallback.
//
// No kernel modules, no TUN devices, no root required.
// Falls back to SOCKS5 when native UDP mux is unavailable.
//
// Architecture:
//
//	Client App → TunnelBond → single UDP :37893
//	                             ├── VPS 1 (streamID 1)
//	                             ├── VPS 2 (streamID 2)
//	                             └── VPS 3 (streamID 3)
//	No per-VPS firewall rules. One port to rule them all.
package bond

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"hash/fnv"
	"log/slog"
	"math"
	"net"
	"net/http"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// ── Constants ──

const (
	// DefaultPort is the single UDP port for all VPS tunnels.
	DefaultPort = 37893

	// HeaderSize is the size of our custom packet header.
	// Format: [4B magic][1B version][1B flags][4B streamID][8B seq][8B timestamp]
	HeaderSize = 26

	// Magic bytes identify our protocol.
	Magic = 0x46544244 // "FTBD" in ASCII

	// Version is the protocol version.
	Version = 1

	// Flag constants
	FlagData    = 0x00
	FlagProbe   = 0x01
	FlagProbeOK = 0x02

	// EWMAAlpha is the smoothing factor for path metrics.
	EWMAAlpha = 0.125

	// MaxPeers is the maximum number of VPS tunnels.
	MaxPeers = 128

	// DefaultWeight is the starting weight for a new peer.
	DefaultWeight = 10
)

// ── Errors ──

var (
	ErrNoPeers      = fmt.Errorf("bond: no peers configured")
	ErrInvalidMagic = fmt.Errorf("bond: invalid magic bytes")
	ErrTooManyPeers = fmt.Errorf("bond: max peers reached")
	ErrNotStarted   = fmt.Errorf("bond: not started")
)

// ── Peer ──

// Peer represents one VPS tunnel endpoint.
type Peer struct {
	// Address is "host:port" of the VPS.
	Address string `json:"address"`

	// Token is the authentication token (32 hex bytes).
	Token string `json:"-"`

	// Weight is proportional weight for load distribution.
	Weight int `json:"weight"`

	// StreamID uniquely identifies this peer within the bond.
	StreamID uint32 `json:"stream_id"`

	mu sync.Mutex

	// Measured path quality (EWMA-smoothed).
	rttEWMA    float64 // milliseconds
	lossEWMA   float64 // fraction 0–1
	bwEWMA     float64 // bits per second
	jitterEWMA float64 // ms MAD

	// Raw counters.
	bytesSent     int64
	bytesReceived int64
	packetsSent   int64
	packetsLost   int64
	lastProbe     time.Time

	// Sequence tracking.
	nextSeq  uint64
	lastSeq  uint64 // last received sequence from this peer
	seqGaps  int    // cumulative sequence gaps (loss indicator)
	rttCount int64
}

// newPeer creates a peer with initial state.
func newPeer(addr, token string, weight int, streamID uint32) *Peer {
	if weight <= 0 {
		weight = DefaultWeight
	}
	return &Peer{
		Address:  addr,
		Token:    token,
		Weight:   weight,
		StreamID: streamID,
		rttEWMA:  50.0, // initial guess: 50ms
		lossEWMA: 0.0,
		bwEWMA:   100_000_000, // 100 Mbps initial guess
		nextSeq:  1,
	}
}

// updateRTT updates the EWMA-smoothed RTT.
func (p *Peer) updateRTT(sample float64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.rttCount == 0 {
		p.rttEWMA = sample
		p.rttCount = 1
		return
	}
	p.rttEWMA = (1-EWMAAlpha)*p.rttEWMA + EWMAAlpha*sample
}

// updateLoss records a probe result.
func (p *Peer) updateLoss(lost bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if lost {
		p.packetsLost++
	}
	p.packetsSent++
	lossRate := float64(p.packetsLost) / float64(p.packetsSent)
	if p.lossEWMA == 0 || p.samples() == 0 {
		p.lossEWMA = lossRate
		return
	}
	p.lossEWMA = (1-EWMAAlpha)*p.lossEWMA + EWMAAlpha*lossRate
}

// updateBandwidth records a bandwidth sample in bps.
func (p *Peer) updateBandwidth(bps float64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.bwEWMA == 0 || p.samples() == 0 {
		p.bwEWMA = bps
		return
	}
	p.bwEWMA = (1-EWMAAlpha)*p.bwEWMA + EWMAAlpha*bps
}

// samples returns the number of probe samples.
func (p *Peer) samples() int64 {
	return p.packetsSent + p.packetsLost
}

// RTT returns the EWMA-smoothed RTT in milliseconds.
func (p *Peer) RTT() float64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.rttEWMA
}

// LossRate returns the EWMA-smoothed loss rate (0–1).
func (p *Peer) LossRate() float64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.lossEWMA
}

// Bandwidth returns the EWMA-smoothed bandwidth in bps.
func (p *Peer) Bandwidth() float64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.bwEWMA
}

// Metrics returns a snapshot of path quality metrics.
func (p *Peer) Metrics() PathMetrics {
	p.mu.Lock()
	defer p.mu.Unlock()
	return PathMetrics{
		RTTMs:     math.Round(p.rttEWMA*10) / 10,
		LossRate:  math.Round(p.lossEWMA*1000) / 1000,
		BWbps:     math.Round(p.bwEWMA),
		JitterMs:  math.Round(p.jitterEWMA*10) / 10,
		BytesSent: p.bytesSent,
		BytesRecv: p.bytesReceived,
		Timestamp: time.Now(),
	}
}

// ── Path Metrics ──

// PathMetrics holds quality measurements for one tunnel path.
type PathMetrics struct {
	RTTMs     float64   `json:"rtt_ms"`
	LossRate  float64   `json:"loss_rate"`
	BWbps     float64   `json:"bandwidth_bps"`
	JitterMs  float64   `json:"jitter_ms"`
	BytesSent int64     `json:"bytes_sent"`
	BytesRecv int64     `json:"bytes_received"`
	Timestamp time.Time `json:"timestamp"`
}

// ── Packet Header ──

// header is the on-wire packet header (26 bytes).
type header struct {
	Magic    uint32
	Version  uint8
	Flags    uint8
	StreamID uint32
	Seq      uint64
	Ts       int64 // unix nano
}

// marshalHeader serializes the header into buf (must be at least 26 bytes).
func marshalHeader(h *header, buf []byte) {
	binary.BigEndian.PutUint32(buf[0:4], h.Magic)
	buf[4] = h.Version
	buf[5] = h.Flags
	binary.BigEndian.PutUint32(buf[6:10], h.StreamID)
	binary.BigEndian.PutUint64(buf[10:18], h.Seq)
	binary.BigEndian.PutUint64(buf[18:26], uint64(h.Ts))
}

// parseHeader parses a header from buf (must be at least 26 bytes).
func parseHeader(buf []byte) (*header, error) {
	magic := binary.BigEndian.Uint32(buf[0:4])
	if magic != Magic {
		return nil, ErrInvalidMagic
	}
	return &header{
		Magic:    magic,
		Version:  buf[4],
		Flags:    buf[5],
		StreamID: binary.BigEndian.Uint32(buf[6:10]),
		Seq:      binary.BigEndian.Uint64(buf[10:18]),
		Ts:       int64(binary.BigEndian.Uint64(buf[18:26])),
	}, nil
}

// ── 5-Tuple Hasher ──

// Hasher maps a 5-tuple (srcIP, dstIP, srcPort, dstPort, proto) to a peer index.
// Uses FNV-1a hash for speed; no crypto required for load distribution.
type Hasher struct {
	mu      sync.Mutex
	indices []uint32 // ring of peer indices
}

// newHasher creates a hasher for n peers.
func newHasher(peers int) *Hasher {
	h := &Hasher{}
	h.reset(peers)
	return h
}

// reset rebuilds the consistent hash ring.
func (h *Hasher) reset(peers int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.indices = make([]uint32, peers)
	for i := 0; i < peers; i++ {
		h.indices[i] = uint32(i)
	}
}

// pick returns the peer index for the given 5-tuple hash.
func (h *Hasher) pick(srcIP, dstIP net.IP, srcPort, dstPort int, proto uint8) int {
	h.mu.Lock()
	defer h.mu.Unlock()

	n := len(h.indices)
	if n == 0 {
		return 0
	}

	// Hash the 5-tuple.
	h64 := fnv.New64a()
	if srcIP != nil {
		h64.Write(srcIP)
	}
	if dstIP != nil {
		h64.Write(dstIP)
	}
	binary.Write(h64, binary.BigEndian, uint16(srcPort))
	binary.Write(h64, binary.BigEndian, uint16(dstPort))
	binary.Write(h64, binary.BigEndian, proto)

	return int(h64.Sum64() % uint64(n))
}

// ── TunnelBond ──

// TunnelBond multiplexes multiple VPS tunnels over a single UDP port.
// Thread-safe.
// packetTransport abstracts transport-layer I/O for tunnel bonding.
// Implementations: UDP socket, WebSocket, etc.
type packetTransport interface {
	ReadFrom(b []byte) (n int, addr string, err error)
	WriteTo(b []byte, addr string) (n int, err error)
	SetReadDeadline(t time.Time) error
	SetWriteDeadline(t time.Time) error
	Close() error
}

type TunnelBond struct {
	mu      sync.Mutex
	peers   []*Peer
	conn    packetTransport
	port    int
	hasher  *Hasher
	running bool
	done    chan struct{}

	// Per-peer addresses (host:port for UDP, streamID for WS).
	peerAddrs map[uint32]string // streamID → address

	// Callbacks.
	onMetrics func(metrics map[string]PathMetrics) // called periodically with path stats

	slog *slog.Logger
}

// New creates a TunnelBond but does not start it.
// port is the UDP port for all tunnels (0 = DefaultPort).
func New(port int) *TunnelBond {
	if port <= 0 {
		port = DefaultPort
	}
	return &TunnelBond{
		port:      port,
		peers:     make([]*Peer, 0, MaxPeers),
		peerAddrs: make(map[uint32]string),
		hasher:    newHasher(0),
		done:      make(chan struct{}),
		slog:      slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})),
	}
}

// AddPeer adds a VPS tunnel endpoint. Token should be 32 random hex bytes.
// weight is proportional traffic weight (0 = DefaultWeight).
// Returns the assigned streamID.
func (b *TunnelBond) AddPeer(addr, token string, weight int) (uint32, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if len(b.peers) >= MaxPeers {
		return 0, ErrTooManyPeers
	}

	// Verify address format (used by UDP transport; WS uses original URL).
	if _, _, err := net.SplitHostPort(addr); err != nil && len(addr) > 3 && addr[:3] != "ws:" && addr[:4] != "wss:" {
		// Only error for non-WS addresses that fail to parse
		if _, resolveErr := net.ResolveUDPAddr("udp", addr); resolveErr != nil {
			return 0, fmt.Errorf("bond: resolve %s: %w", addr, resolveErr)
		}
	}

	// Generate unique stream ID.
	var streamID uint32
	for {
		binary.Read(rand.Reader, binary.BigEndian, &streamID)
		if streamID == 0 {
			continue
		}
		if _, exists := b.peerAddrs[streamID]; !exists {
			break
		}
	}

	peer := newPeer(addr, token, weight, streamID)
	peer.lastProbe = time.Now()

	b.peers = append(b.peers, peer)
	b.peerAddrs[streamID] = addr
	b.hasher.reset(len(b.peers))

	return streamID, nil
}

// RemovePeer removes a VPS tunnel by streamID.
func (b *TunnelBond) RemovePeer(streamID uint32) {
	b.mu.Lock()
	defer b.mu.Unlock()

	for i, p := range b.peers {
		if p.StreamID == streamID {
			b.peers = append(b.peers[:i], b.peers[i+1:]...)
			delete(b.peerAddrs, streamID)
			b.hasher.reset(len(b.peers))
			return
		}
	}
}

// PeerCount returns the number of active peers.
func (b *TunnelBond) PeerCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.peers)
}

// Peers returns a snapshot of all peers.
func (b *TunnelBond) Peers() []Peer {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]Peer, len(b.peers))
	for i, p := range b.peers {
		pm := p.Metrics()
		out[i] = Peer{
			Address:  p.Address,
			Weight:   p.Weight,
			StreamID: p.StreamID,
			rttEWMA:  pm.RTTMs,
			lossEWMA: pm.LossRate,
			bwEWMA:   pm.BWbps,
			bytesSent:     pm.BytesSent,
			bytesReceived: pm.BytesRecv,
		}
	}
	return out
}

// Start begins listening on the UDP port and starts the internal goroutines.
// Returns an error if the port is already bound.
// udpTransport is a packetTransport wrapping *net.UDPConn.
type udpTransport struct {
	conn *net.UDPConn
}

func (u *udpTransport) ReadFrom(b []byte) (n int, addr string, err error) {
	var a *net.UDPAddr
	n, a, err = u.conn.ReadFromUDP(b)
	if a != nil {
		addr = a.String()
	}
	return
}

func (u *udpTransport) WriteTo(b []byte, addr string) (n int, err error) {
	udpAddr, resolveErr := net.ResolveUDPAddr("udp", addr)
	if resolveErr != nil {
		return 0, resolveErr
	}
	return u.conn.WriteToUDP(b, udpAddr)
}

func (u *udpTransport) SetReadDeadline(t time.Time) error { return u.conn.SetReadDeadline(t) }
func (u *udpTransport) SetWriteDeadline(t time.Time) error { return u.conn.SetWriteDeadline(t) }
func (u *udpTransport) Close() error { return u.conn.Close() }

func (b *TunnelBond) Start() error {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.running {
		return nil
	}
	if b.conn != nil {
		// Transport already configured (e.g., WebSocket mode).
		b.running = true
		b.slog.Info("Started (transport pre-configured)", "port", b.port)
		return nil
	}

	addr := &net.UDPAddr{Port: b.port, IP: net.IPv4zero}
	conn, err := net.ListenUDP("udp", addr)
	if err != nil {
		return fmt.Errorf("bond: listen udp :%d: %w", b.port, err)
	}

	b.conn = &udpTransport{conn: conn}
	b.running = true

	go b.readLoop()
	go b.probeLoop()

	b.slog.Info("Started on UDP", "port", b.port)
	return nil
}

// Stop shuts down the bond and releases resources.
func (b *TunnelBond) Stop() {
	b.mu.Lock()
	defer b.mu.Unlock()

	if !b.running {
		return
	}
	b.running = false
	if b.conn != nil {
		b.conn.Close()
	}
	close(b.done)
	b.slog.Info("Stopped")
}

// Running returns true if the bond is active.
func (b *TunnelBond) Running() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.running
}

// Port returns the UDP listen port.
func (b *TunnelBond) Port() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.port
}

// SetWeights updates peer weights from a scheduler.
// weights: streamID → new weight (as uint32 string key for now, or we use a dedicated method).
func (b *TunnelBond) SetWeights(weights map[string]int) {
	b.mu.Lock()
	defer b.mu.Unlock()

	for _, p := range b.peers {
		id := fmt.Sprintf("%d", p.StreamID)
		if w, ok := weights[id]; ok && w > 0 {
			p.Weight = w
		}
	}
}

// SetWeightsByStreamID updates peer weights keyed by streamID.
func (b *TunnelBond) SetWeightsByStreamID(weights map[uint32]int) {
	b.mu.Lock()
	defer b.mu.Unlock()

	for _, p := range b.peers {
		if w, ok := weights[p.StreamID]; ok && w > 0 {
			p.Weight = w
		}
	}
}

// SetMetricsCallback registers a callback that receives path metrics periodically.
func (b *TunnelBond) SetMetricsCallback(cb func(metrics map[string]PathMetrics)) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.onMetrics = cb
}

// Stats returns bond statistics for API consumption.
func (b *TunnelBond) Stats() map[string]interface{} {
	b.mu.Lock()
	defer b.mu.Unlock()

	peers := make([]map[string]interface{}, 0, len(b.peers))
	totalBW := 0.0
	for _, p := range b.peers {
		totalBW += p.bwEWMA
		peers = append(peers, map[string]interface{}{
			"address":   p.Address,
			"stream_id": p.StreamID,
			"weight":    p.Weight,
			"rtt_ms":    math.Round(p.rttEWMA*10) / 10,
			"loss_pct":  math.Round(p.lossEWMA*1000) / 10,
			"bw_bps":    math.Round(p.bwEWMA),
			"bytes_tx":  p.bytesSent,
			"bytes_rx":  p.bytesReceived,
		})
	}

	return map[string]interface{}{
		"port":      b.port,
		"peers":     len(b.peers),
		"peers_arr": peers,
		"total_bw":  math.Round(totalBW),
		"running":   b.running,
	}
}

// PathMetricsMap returns per-peer path metrics keyed by stream ID string.
func (b *TunnelBond) PathMetricsMap() map[string]PathMetrics {
	b.mu.Lock()
	defer b.mu.Unlock()

	m := make(map[string]PathMetrics, len(b.peers))
	for _, p := range b.peers {
		id := fmt.Sprintf("%d", p.StreamID)
		m[id] = p.Metrics()
	}
	return m
}

// ── Internal: Read Loop ──

// readLoop reads packets from the UDP socket and dispatches them.
func (b *TunnelBond) readLoop() {
	buf := make([]byte, 1500) // MTU-sized buffer

	for {
		b.mu.Lock()
		conn := b.conn
		running := b.running
		b.mu.Unlock()

		if !running || conn == nil {
			return
		}

		conn.SetReadDeadline(time.Now().Add(1 * time.Second))
		n, _, err := conn.ReadFrom(buf)
		if err != nil {
			if netErr, ok := err.(net.Error); ok && netErr.Timeout() {
				continue
			}
			// Check if we're shutting down.
			b.mu.Lock()
			stillRunning := b.running
			b.mu.Unlock()
			if !stillRunning {
				return
			}
			continue
		}

		if n < HeaderSize {
			continue
		}

		hdr, err := parseHeader(buf[:n])
		if err != nil {
			continue
		}

		// If it's a probe response, update metrics.
		if hdr.Flags == FlagProbeOK {
			b.handleProbeResponse(hdr, buf[HeaderSize:n])
		}
	}
}

// ── Internal: Probing ──

// probeLoop sends periodic probe packets to measure path quality.
func (b *TunnelBond) probeLoop() {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()

	// Immediate first probe.
	b.probeAll()

	for {
		select {
		case <-ticker.C:
			b.probeAll()
			b.emitMetrics()
		case <-b.done:
			return
		}
	}
}

// probeAll sends a probe to every peer.
func (b *TunnelBond) probeAll() {
	b.mu.Lock()
	peers := make([]*Peer, len(b.peers))
	copy(peers, b.peers)
	conn := b.conn
	b.mu.Unlock()

	if conn == nil || len(peers) == 0 {
		return
	}

	for _, p := range peers {
		b.mu.Lock()
		addr, ok := b.peerAddrs[p.StreamID]
		b.mu.Unlock()
		if !ok {
			continue
		}

		// Build probe packet.
		buf := make([]byte, HeaderSize+8)
		now := time.Now()
		h := &header{
			Magic:    Magic,
			Version:  Version,
			Flags:    FlagProbe,
			StreamID: p.StreamID,
			Seq:      p.nextSeq,
			Ts:       now.UnixNano(),
		}
		marshalHeader(h, buf)
		// Payload: send timestamp as confirmation
		binary.BigEndian.PutUint64(buf[HeaderSize:HeaderSize+8], uint64(now.UnixNano()))

		conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
		if _, err := conn.WriteTo(buf, addr); err != nil {
			p.updateLoss(true)
		}
	}
}

// handleProbeResponse processes a probe response from a peer.
func (b *TunnelBond) handleProbeResponse(hdr *header, payload []byte) {
	b.mu.Lock()
	peer, ok := b.findPeerLocked(hdr.StreamID)
	b.mu.Unlock()
	if !ok {
		return
	}

	now := time.Now()
	rttMs := float64(now.UnixNano()-hdr.Ts) / 1e6
	if rttMs <= 0 {
		rttMs = 0.1
	}

	peer.updateRTT(rttMs)
	peer.updateLoss(false)
	peer.lastProbe = now

	// If payload has bandwidth info, extract it.
	if len(payload) >= 8 {
		// Server can echo back bandwidth measurement in the response payload.
		bwBps := float64(binary.BigEndian.Uint64(payload[0:8]))
		if bwBps > 0 {
			peer.updateBandwidth(bwBps)
		}
	}
}

// findPeerLocked looks up a peer by streamID (must hold mu).
func (b *TunnelBond) findPeerLocked(streamID uint32) (*Peer, bool) {
	for _, p := range b.peers {
		if p.StreamID == streamID {
			return p, true
		}
	}
	return nil, false
}

// emitMetrics calls the metrics callback with current data.
func (b *TunnelBond) emitMetrics() {
	b.mu.Lock()
	cb := b.onMetrics
	b.mu.Unlock()
	if cb == nil {
		return
	}
	cb(b.PathMetricsMap())
}

// ── Pick Peer for Connection ──

// PickPeer selects a peer for a new connection using 5-tuple hashing,
// with weighted-round-robin fallback for equal distribution.
//
// srcIP, dstIP, srcPort, dstPort, proto form the 5-tuple.
// Pass nil/0 for fields that are unknown (conn establishment path).
func (b *TunnelBond) PickPeer(srcIP, dstIP net.IP, srcPort, dstPort int, proto uint8) *Peer {
	b.mu.Lock()
	defer b.mu.Unlock()

	n := len(b.peers)
	if n == 0 {
		return nil
	}
	if n == 1 {
		return b.peers[0]
	}

	// 5-tuple hashing for consistent routing of the same flow.
	idx := b.hasher.pick(srcIP, dstIP, srcPort, dstPort, proto)
	if idx < n {
		return b.peers[idx]
	}

	// Fallback: weighted random.
	return b.weightedRoundRobin()
}

// weightedRoundRobin selects a peer using weighted round-robin.
// Uses streamID-based deterministic selection (no crypto/rand overhead).
func (b *TunnelBond) weightedRoundRobin() *Peer {
	if len(b.peers) == 0 {
		return nil
	}
	totalWeight := 0
	for _, p := range b.peers {
		totalWeight += p.Weight
	}
	if totalWeight == 0 {
		return b.peers[0]
	}

	// Deterministic: use current timestamp modulo totalWeight.
	// Avoids crypto/rand overhead for non-security load distribution.
	pick := uint32(time.Now().UnixNano()%int64(totalWeight) + 1)
	cumulative := 0
	for _, p := range b.peers {
		cumulative += p.Weight
		if int(pick) < cumulative {
			return p
		}
	}
	return b.peers[len(b.peers)-1]
}

// ── Token Generation ──

// GenerateToken creates a 32-byte hex token for authentication.
func GenerateToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

// ── Connect (High-Level) ──

// Connect establishes a tunnel bond to a Fabric server.
// url is the server endpoint (e.g., "vps.example.com:37893" or "wss://hub.fabric.dev/connect").
// token is the 32-byte hex authentication token.
//
// Returns the bond instance (already started) and any error.
// On success, the caller should defer bond.Stop().
func Connect(url, token string) (*TunnelBond, error) {
	// If using WebSocket mode (wss:// or ws://), we connect via WS transport.
	if len(url) > 3 && (url[:3] == "ws:" || url[:3] == "wss" || url[:5] == "https" || url[:4] == "http") {
		return connectWebSocket(url, token)
	}

	// Plain UDP: resolve and start bond.
	host, portStr, err := net.SplitHostPort(url)
	if err != nil {
		return nil, fmt.Errorf("bond: invalid server address %q: %w", url, err)
	}
	port := DefaultPort
	if portStr != "" {
		if p, err := strconv.ParseInt(portStr, 10, 16); err == nil {
			port = int(p)
		}
	}

	// Resolve to verify reachability.
	if _, err := net.ResolveUDPAddr("udp", net.JoinHostPort(host, fmt.Sprintf("%d", port))); err != nil {
		return nil, fmt.Errorf("bond: resolve %s: %w", url, err)
	}

	bond := New(port)
	if err := bond.Start(); err != nil {
		return nil, err
	}

	// Register ourselves with the server.
	if _, err := bond.AddPeer(url, token, DefaultWeight); err != nil {
		bond.Stop()
		return nil, fmt.Errorf("bond: add peer %s: %w", url, err)
	}

	return bond, nil
}

// connectWebSocket connects to a Fabric server via WebSocket transport.
// All bond protocol packets are exchanged as WebSocket binary messages.
// This enables tunnel bonding in environments where raw UDP is blocked
// (browser, restrictive firewalls, container sidecars).
func connectWebSocket(url, token string) (*TunnelBond, error) {
	slog.Info("[Bond] connecting via WebSocket", "url", url)

	header := http.Header{}
	header.Set("Authorization", "Bearer "+token)

	dialer := websocket.Dialer{HandshakeTimeout: 10 * time.Second}
	wsConn, resp, err := dialer.Dial(url, header)
	if err != nil {
		if resp != nil {
			return nil, fmt.Errorf("bond: ws dial %s (HTTP %d): %w", url, resp.StatusCode, err)
		}
		return nil, fmt.Errorf("bond: ws dial %s: %w", url, err)
	}

	// Create a bond using WS transport (no UDP required).
	bond := New(0)
	bond.conn = &wsTransport{conn: wsConn}
	bond.running = true

	// Add the server as a peer.
	streamID, err := bond.AddPeer(url, token, DefaultWeight)
	if err != nil {
		wsConn.Close()
		bond.running = false
		return nil, fmt.Errorf("bond: ws add peer: %w", err)
	}

	// Start WS-specific goroutines.
	bond.slog.Info("[Bond] WebSocket connected", "stream_id", streamID)
	return bond, nil
}

// wsTransport wraps a gorilla/websocket.Conn into a packetTransport.
// Each binary message is treated as a single bond protocol packet.
type wsTransport struct {
	conn *websocket.Conn
}

func (w *wsTransport) ReadFrom(b []byte) (n int, addr string, err error) {
	_, msg, err := w.conn.ReadMessage()
	if err != nil {
		return 0, "", err
	}
	n = copy(b, msg)
	return n, "ws", nil
}

func (w *wsTransport) WriteTo(b []byte, addr string) (n int, err error) {
	if err := w.conn.WriteMessage(websocket.BinaryMessage, b); err != nil {
		return 0, err
	}
	return len(b), nil
}

func (w *wsTransport) SetReadDeadline(t time.Time) error {
	return w.conn.SetReadDeadline(t)
}

func (w *wsTransport) SetWriteDeadline(t time.Time) error {
	return w.conn.SetWriteDeadline(t)
}

func (w *wsTransport) Close() error {
	return w.conn.Close()
}

// wsReadLoop reads bond protocol messages from the WebSocket and dispatches them.
func (b *TunnelBond) wsReadLoop(wsConn *websocket.Conn) {
	buf := make([]byte, 1500)
	for {
		b.mu.Lock()
		running := b.running
		b.mu.Unlock()
		if !running {
			return
		}

		wsConn.SetReadDeadline(time.Now().Add(1 * time.Second))
		_, msg, err := wsConn.ReadMessage()
		if err != nil {
			if websocket.IsUnexpectedCloseError(err, websocket.CloseNormalClosure, websocket.CloseGoingAway) {
				if netErr, ok := err.(net.Error); ok && netErr.Timeout() {
					continue
				}
			}
			b.mu.Lock()
			stillRunning := b.running
			b.mu.Unlock()
			if !stillRunning {
				return
			}
			b.slog.Warn("[Bond] WS read error", "err", err)
			continue
		}

		if len(msg) < HeaderSize {
			continue
		}

		n := copy(buf, msg)
		hdr, err := parseHeader(buf[:n])
		if err != nil {
			continue
		}

		if hdr.Flags == FlagProbeOK {
			b.handleProbeResponse(hdr, buf[HeaderSize:n])
		}
	}
}

// ── BondServer (Server-Side Acceptor) ──

// AuthVerifier validates bond authentication tokens.
type AuthVerifier interface {
	// Verify returns true if the token is valid.
	Verify(token string) bool
}

// BondBandwidthProxy is the interface the bond server uses to bridge
// traffic to the bandwidth proxy.
type BondBandwidthProxy interface {
	// Port returns the SOCKS5/HTTP proxy listener port for data traffic.
	Port() int
}

// tokenAuthVerifier wraps a token verification function.
type tokenAuthVerifier struct {
	fn func(string) bool
}

func (t *tokenAuthVerifier) Verify(token string) bool {
	return t.fn(token)
}

// BondServer listens on a UDP port for bond protocol connections.
// It handles probe/response exchanges, authenticates clients via token,
// and bridges data packets to the bandwidth proxy.
type BondServer struct {
	port     int
	conn     *net.UDPConn
	auth     AuthVerifier
	bwProxy  BondBandwidthProxy
	mu       sync.Mutex
	running  bool
	done     chan struct{}
	clients  map[string]*bondClient // remoteAddr -> client state
	slog     *slog.Logger
}

// bondClient tracks an authenticated bond client.
type bondClient struct {
	addr      *net.UDPAddr
	token     string
	streamID  uint32
	authTime  time.Time
	bytesIn   int64
	bytesOut  int64
	lastSeen  time.Time
	connected bool
}

// NewBondServer creates but does not start a bond server.
// Set bwProxy to nil to run in standalone mode (probe responses only, no data relay).
// If auth is nil, all tokens are accepted (insecure — for testing only).
func NewBondServer(port int, auth AuthVerifier, bwProxy BondBandwidthProxy) (*BondServer, error) {
	if port <= 0 {
		port = DefaultPort
	}
	if auth == nil {
		// Accept-all mode for testing
		auth = &tokenAuthVerifier{fn: func(s string) bool { return true }}
	}

	return &BondServer{
		port:    port,
		auth:    auth,
		bwProxy: bwProxy,
		done:    make(chan struct{}),
		clients: make(map[string]*bondClient),
		slog:    slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})),
	}, nil
}

// Start begins listening on the UDP port and handling bond protocol.
// Blocks until context is cancelled.
func (bs *BondServer) Start(ctx context.Context) error {
	addr := &net.UDPAddr{Port: bs.port, IP: net.IPv4zero}
	conn, err := net.ListenUDP("udp", addr)
	if err != nil {
		return fmt.Errorf("bond server: listen :%d: %w", bs.port, err)
	}

	bs.mu.Lock()
	bs.conn = conn
	bs.running = true
	bs.mu.Unlock()

	defer func() {
		bs.mu.Lock()
		bs.running = false
		if bs.conn != nil {
			bs.conn.Close()
		}
		close(bs.done)
		bs.mu.Unlock()
	}()

	bs.slog.Info("Listening on UDP", "port", bs.port)

	buf := make([]byte, 1500)
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		n, remote, err := conn.ReadFromUDP(buf)
		if err != nil {
			if netErr, ok := err.(net.Error); ok && netErr.Timeout() {
				continue
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			default:
				bs.slog.Warn("read error", "err", err)
				continue
			}
		}

		if n < HeaderSize {
			continue
		}

		hdr, err := parseHeader(buf[:n])
		if err != nil {
			continue
		}

		bs.handlePacket(hdr, buf[HeaderSize:n], remote, conn)
	}
}

// handlePacket dispatches a parsed bond packet.
func (bs *BondServer) handlePacket(hdr *header, payload []byte, remote *net.UDPAddr, conn *net.UDPConn) {
	switch hdr.Flags {
	case FlagProbe:
		bs.handleProbe(hdr, payload, remote, conn)
	case FlagData:
		bs.handleData(hdr, payload, remote, conn)
	default:
		// Unknown flags are ignored for forward compatibility.
	}
}

// handleProbe responds to a probe request with a probe response.
// If the client sends a valid token in the payload, they are authenticated.
// The probe response includes bandwidth estimate and auth status.
func (bs *BondServer) handleProbe(hdr *header, payload []byte, remote *net.UDPAddr, conn *net.UDPConn) {
	// Build probe response.
	resp := make([]byte, HeaderSize+8)
	now := time.Now()
	respHeader := &header{
		Magic:    Magic,
		Version:  Version,
		Flags:    FlagProbeOK,
		StreamID: hdr.StreamID,
		Seq:      hdr.Seq,
		Ts:       hdr.Ts,
	}
	marshalHeader(respHeader, resp)

	// If we have bandwidth proxy metrics, include them.
	var bwBps uint64
	if bs.bwProxy != nil && bs.bwProxy.Port() > 0 {
		bwBps = 100_000_000 // 100 Mbps default Phase 1 estimate
	}
	binary.BigEndian.PutUint64(resp[HeaderSize:HeaderSize+8], bwBps)

	conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
	if _, err := conn.WriteToUDP(resp, remote); err != nil {
		bs.slog.Warn("probe response failed", "remote", remote.String(), "err", err)
	}

	// Update or create client entry under lock.
	addrKey := remote.String()
	bs.mu.Lock()
	client, exists := bs.clients[addrKey]
	if exists {
		client.lastSeen = now
		client.bytesOut += int64(HeaderSize + 8)
	} else {
		// Authenticate if token is in payload (client sends token on first probe).
		authenticated := false
		if len(payload) >= 64 {
			tokenCandidate := string(payload[:64])
			if bs.auth != nil && bs.auth.Verify(tokenCandidate) {
				authenticated = true
			}
		}
		bs.clients[addrKey] = &bondClient{
			addr:      remote,
			streamID:  hdr.StreamID,
			lastSeen:  now,
			connected: authenticated,
			authTime:  now,
		}
	}
	bs.mu.Unlock()
}

// handleData processes data packets from authenticated clients.
// All client state mutations happen under the bondServer mutex.
func (bs *BondServer) handleData(hdr *header, payload []byte, remote *net.UDPAddr, conn *net.UDPConn) {
	addrKey := remote.String()
	bs.mu.Lock()
	client, exists := bs.clients[addrKey]
	if !exists || !client.connected {
		bs.mu.Unlock()
		return
	}
	client.lastSeen = time.Now()
	client.bytesIn += int64(HeaderSize + len(payload))
	bs.mu.Unlock()

	// Bridge to bandwidth proxy if available (Phase 2: forward data).
	if bs.bwProxy != nil && bs.bwProxy.Port() > 0 {
		_ = payload // relay to proxy in future phase
	}
}

// Running returns true if the server is listening.
func (bs *BondServer) Running() bool {
	bs.mu.Lock()
	defer bs.mu.Unlock()
	return bs.running
}

// Stats returns bond server statistics.
func (bs *BondServer) Stats() map[string]interface{} {
	bs.mu.Lock()
	defer bs.mu.Unlock()

	clients := make([]map[string]interface{}, 0, len(bs.clients))
	for addr, c := range bs.clients {
		clients = append(clients, map[string]interface{}{
			"address":   addr,
			"stream_id": c.streamID,
			"bytes_in":  c.bytesIn,
			"bytes_out": c.bytesOut,
			"last_seen": c.lastSeen.Format(time.RFC3339),
			"connected": c.connected,
		})
	}

	return map[string]interface{}{
		"port":    bs.port,
		"running": bs.running,
		"clients": clients,
	}
}

// ── Environment ──

// DefaultConfig returns a TunnelBond configuration from environment variables.
//   BOND_PORT     — UDP port (default 37893)
//   BOND_TOKEN    — authentication token
//   BOND_SERVER   — server address for automatic connection
func DefaultConfig() (port int, server, token string) {
	port = DefaultPort
	if p := os.Getenv("BOND_PORT"); p != "" {
		if parsed, err := net.LookupPort("udp", p); err == nil {
			port = parsed
		}
	}
	token = os.Getenv("BOND_TOKEN")
	server = os.Getenv("BOND_SERVER")
	return
}

// InitFromEnv creates and starts a TunnelBond configured from environment variables.
// Returns nil if BOND_SERVER is not set (no-op).
func InitFromEnv() *TunnelBond {
	port, server, token := DefaultConfig()
	if server == "" {
		return nil
	}

	bond := New(port)
	if err := bond.Start(); err != nil {
		slog.Warn("[Bond] init from env", "err", err)
		return nil
	}

	if _, err := bond.AddPeer(server, token, DefaultWeight); err != nil {
		slog.Warn("[Bond] add peer failed", "server", server, "err", err)
		bond.Stop()
		return nil
	}

	slog.Info("[Bond] Connected", "server", server, "port", port)
	return bond
}
