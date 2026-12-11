package reverse

import (
	"bufio"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/omega-vps/nexus/internal/fleet"
	"github.com/omega-vps/nexus/internal/optimizer"
	"github.com/omega-vps/protocol"
)

const maxFrameBytes = 64 * 1024

var errReceiveOverflow = errors.New("reverse stream receive buffer full")

// Hub multiplexes TCP streams over existing Cell WebSocket connections.
type Hub struct {
	reg    *fleet.ConnRegistry
	mu     sync.Mutex
	byID   map[string]*Conn
	coreID string // core identity set by SetTransport
}

// BandwidthScorer is implemented by the passive observation engine.
// It lets the proxy learn which Cells actually deliver bytes fastest.
type BandwidthScorer interface {
	ScoreBandwidth(nodeID string, fallbackMbps float64) (float64, []string)
	ObserveBandwidth(nodeID string, bytes int64, dur time.Duration, success bool, errText string)
}

func NewHub(reg *fleet.ConnRegistry) *Hub {
	return &Hub{reg: reg, byID: make(map[string]*Conn)}
}

// SetTransport attaches a transport observer for passive path quality monitoring.
func (h *Hub) SetTransport(obs fleet.TransportObserver, coreID string) {
	h.reg.SetTransport(obs, coreID)
	h.coreID = coreID
}

func (h *Hub) Dial(ctx context.Context, nodeID, address string) (net.Conn, error) {
	if nodeID == "" {
		return nil, errors.New("node_id required")
	}
	if address == "" {
		return nil, errors.New("address required")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	binding, err := h.reg.BindStream(nodeID)
	if err != nil {
		if h.reg != nil {
			h.reg.ObserveTransfer(h.coreID, nodeID, "websocket", 0, 0, false)
		}
		return nil, err
	}
	streamID := fmt.Sprintf("rs-%s-%d", nodeID, time.Now().UnixNano())
	c := &Conn{
		hub: h, binding: binding, nodeID: nodeID, streamID: streamID, remote: address,
		readCh: make(chan []byte, 256), errCh: make(chan error, 1), closed: make(chan struct{}),
	}
	h.mu.Lock()
	h.byID[streamID] = c
	h.mu.Unlock()
	frame := protocol.StreamFrame{StreamID: streamID, Op: "open", Network: "tcp", Address: address}
	if err := binding.SendFrame(frame); err != nil {
		h.mu.Lock()
		c.closeLocalLocked(err)
		h.mu.Unlock()
		h.reg.ObserveTransfer(h.coreID, nodeID, "websocket", 0, 0, false)
		return nil, err
	}
	return c, nil
}

// Deliver is retained only for source compatibility. Stream IDs are not bearer
// capabilities; origin-free ingress is always rejected without effects.
func (h *Hub) Deliver(protocol.StreamFrame) bool { return false }

// DeliverData is retained only for source compatibility and rejects all ingress.
func (h *Hub) DeliverData(string, []byte) bool { return false }

// DeliverFrom accepts only the authenticated node/socket captured at open,
// while that exact registry entry is still current. Decoding happens outside
// the bounded registry guard. Peer close/error only retires local state.
func (h *Hub) DeliverFrom(nodeID string, source *websocket.Conn, frame protocol.StreamFrame) bool {
	switch frame.Op {
	case "data":
		payload, err := base64.StdEncoding.DecodeString(frame.DataB64)
		if err != nil {
			return false
		}
		return h.deliverDataFrom(nodeID, source, frame.StreamID, payload)
	case "close":
		return h.finishFrom(nodeID, source, frame.StreamID, io.EOF)
	case "error":
		return h.finishFrom(nodeID, source, frame.StreamID, errors.New(frame.Error))
	default:
		return false
	}
}

// DeliverDataFrom owns the bytes before publishing them. Caller mutations after
// return cannot change queued stream data. The registry guard never blocks on a
// full read queue: a valid owner's overflowing stream is failed locally rather
// than silently corrupting its byte stream or holding up registry replacement.
func (h *Hub) DeliverDataFrom(nodeID string, source *websocket.Conn, streamID string, payload []byte) bool {
	owned := append([]byte(nil), payload...)
	return h.deliverDataFrom(nodeID, source, streamID, owned)
}

func (h *Hub) deliverDataFrom(nodeID string, source *websocket.Conn, streamID string, payload []byte) bool {
	// Lock order is hub.mu -> registry.mu. Guard callbacks acquire no locks and
	// perform only nonblocking channel operations and local map/state changes.
	h.mu.Lock()
	defer h.mu.Unlock()
	c := h.byID[streamID]
	if c == nil {
		return false
	}
	return c.binding.GuardFrom(nodeID, source, func() bool {
		select {
		case <-c.closed:
			return false
		default:
		}
		select {
		case c.readCh <- payload:
			return true
		default:
			c.closeLocalLocked(errReceiveOverflow)
			return false
		}
	})
}

func (h *Hub) finishFrom(nodeID string, source *websocket.Conn, streamID string, cause error) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	c := h.byID[streamID]
	if c == nil {
		return false
	}
	return c.binding.GuardFrom(nodeID, source, func() bool {
		// Do not call Close here: it sends a frame and re-enters transport locks.
		return c.closeLocalLocked(cause)
	})
}

// Conn is a net.Conn backed by one reverse stream and one registry generation.
type Conn struct {
	hub      *Hub
	binding  *fleet.StreamBinding
	nodeID   string
	streamID string
	remote   string
	readCh   chan []byte
	errCh    chan error
	closed   chan struct{}
	readBuf  []byte
	readMu   sync.Mutex
	writeMu  sync.Mutex
}

func (c *Conn) Read(p []byte) (int, error) {
	c.readMu.Lock()
	defer c.readMu.Unlock()
	if len(c.readBuf) == 0 {
		select {
		case b := <-c.readCh:
			c.readBuf = b
		case err := <-c.errCh:
			if err == nil {
				err = io.EOF
			}
			return 0, err
		case <-c.closed:
			return 0, io.EOF
		}
	}
	n := copy(p, c.readBuf)
	c.readBuf = c.readBuf[n:]
	return n, nil
}

func (c *Conn) Write(p []byte) (int, error) {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	for off := 0; off < len(p); off += maxFrameBytes {
		select {
		case <-c.closed:
			return off, net.ErrClosed
		default:
		}
		end := off + maxFrameBytes
		if end > len(p) {
			end = len(p)
		}
		if err := c.binding.SendData(c.streamID, p[off:end]); err != nil {
			return off, err
		}
	}
	return len(p), nil
}

// closeLocalLocked requires hub.mu. All callers use this same lock, so closure
// is idempotent without another mutex/Once inside the registry guard. It must
// remain bounded: no network calls, callbacks, or registry re-entry.
func (c *Conn) closeLocalLocked(cause error) bool {
	select {
	case <-c.closed:
		return false
	default:
	}
	if cause != nil {
		select {
		case c.errCh <- cause:
		default:
		}
	}
	if c.hub.byID[c.streamID] == c {
		delete(c.hub.byID, c.streamID)
	}
	close(c.closed)
	return true
}

func (c *Conn) Close() error {
	c.hub.mu.Lock()
	closed := c.closeLocalLocked(nil)
	c.hub.mu.Unlock()
	if closed {
		// Local closure precedes best-effort peer notification. A retired binding
		// rejects this send instead of closing a replacement's stream.
		_ = c.binding.SendFrame(protocol.StreamFrame{StreamID: c.streamID, Op: "close"})
	}
	return nil
}

func (c *Conn) LocalAddr() net.Addr {
	return &reverseAddr{network: "fabric-reverse", addr: c.nodeID + "-core"}
}
func (c *Conn) RemoteAddr() net.Addr {
	return &reverseAddr{network: "fabric-reverse", addr: c.remote}
}
func (c *Conn) SetDeadline(t time.Time) error {
	// Reverse stream deadlines are not implemented by this origin repair.
	return nil
}
func (c *Conn) SetReadDeadline(time.Time) error  { return nil }
func (c *Conn) SetWriteDeadline(time.Time) error { return nil }

// reverseAddr is a real net.Addr implementation backed by reverse stream
// identity data (nodeID and remote address), not a dummy/placeholder.
type reverseAddr struct {
	network string
	addr    string
}

func (a *reverseAddr) Network() string { return a.network }
func (a *reverseAddr) String() string  { return a.addr }

func PickEgressNode(mgr *fleet.Manager, preferred string) string {
	return PickEgressNodeWithScorer(mgr, preferred, nil)
}

func PickEgressNodeWithScorer(mgr *fleet.Manager, preferred string, scorer BandwidthScorer) string {
	isMicroCell := func(n *fleet.Node) bool {
		if n == nil {
			return false
		}
		d := strings.ToLower(n.Distro)
		// Do not use a broad " micro" substring: "Windows Microsoft..." contains
		// that sequence and was incorrectly excluded from real egress routing.
		return strings.Contains(d, "micro-cell") || strings.Contains(d, "fabric micro") || strings.Contains(d, "omegavps micro")
	}
	isUsable := func(n *fleet.Node) bool {
		return n != nil && n.Status == fleet.StatusAlive && !isMicroCell(n)
	}
	if preferred != "" {
		if n := mgr.GetNode(preferred); isUsable(n) {
			return preferred
		}
	}
	var best *fleet.Node
	bestScore := int64(-1)
	for _, n := range mgr.ListNodes() {
		if !isUsable(n) {
			continue
		}
		score := int64(1)
		if n.Offering.Type == fleet.OfferingBandwidth {
			score += 1_000_000
		} else if n.Offering.Type == fleet.OfferingFull {
			score += 500_000
		}
		fallbackMbps := float64(n.Offering.BWGB) * 100
		if fallbackMbps <= 0 {
			fallbackMbps = 10
		}
		// Ceiling-level bandwidth cap from the optimizer.
		// proxy_bandwidth_mbps (range 1-1000) limits how aggressively the proxy
		// favors high-bandwidth cells. At low cap (1 Mbps), the proxy distributes
		// evenly. At high cap (1000 Mbps), bandwidth becomes the dominant factor.
		bwCap := optimizer.Get("proxy_bandwidth_mbps")
		if bwCap < 1 {
			bwCap = 50
		} else if bwCap > 1000 {
			bwCap = 1000
		}
		cappedMbps := math.Min(fallbackMbps, bwCap)
		if scorer != nil {
			learned, _ := scorer.ScoreBandwidth(n.ID, cappedMbps)
			score += int64(math.Min(learned, bwCap) * 1000)
		} else {
			score += int64(cappedMbps) * 100
		}
		// Prefer calmer nodes for big downloads.
		score -= int64(n.CPUUsage * 10)
		score -= int64(n.Load1 * 100)
		if strings.Contains(strings.ToLower(n.Distro), "colab") || strings.Contains(strings.ToLower(n.Distro), "kaggle") || strings.Contains(strings.ToLower(n.Distro), "jupyter") {
			score += 50_000
		}
		if best == nil || score > bestScore {
			best = n
			bestScore = score
		}
	}
	if best != nil {
		return best.ID
	}
	return ""
}

// Proxy is an HTTP CONNECT/forward proxy that routes through reverse streams.
type Proxy struct {
	Hub           *Hub
	Manager       *fleet.Manager
	PreferredNode string
	Scorer        BandwidthScorer
}

func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	nodeID := PickEgressNodeWithScorer(p.Manager, p.PreferredNode, p.Scorer)
	if nodeID == "" {
		http.Error(w, "no alive full Fabric Cell available for reverse egress", http.StatusServiceUnavailable)
		return
	}
	if r.Method == http.MethodConnect {
		p.handleConnect(nodeID, w, r)
		return
	}
	p.handleHTTP(nodeID, w, r)
}

func (p *Proxy) dial(ctx context.Context, nodeID, addr string) (net.Conn, error) {
	if !strings.Contains(addr, ":") {
		addr += ":80"
	}
	return p.Hub.Dial(ctx, nodeID, addr)
}

func (p *Proxy) handleConnect(nodeID string, w http.ResponseWriter, r *http.Request) {
	dst, err := p.dial(r.Context(), nodeID, r.Host)
	if err != nil {
		http.Error(w, "dial via Fabric Cell: "+err.Error(), http.StatusBadGateway)
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		dst.Close()
		http.Error(w, "hijacking not supported", http.StatusInternalServerError)
		return
	}
	client, _, err := hj.Hijack()
	if err != nil {
		dst.Close()
		return
	}
	_, _ = client.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))
	go p.copyAndObserve(nodeID, dst, client)
	go p.copyAndObserve(nodeID, client, dst)
	slog.Info("CONNECT via proxy", "host", r.Host, "node", nodeID)
}

func (p *Proxy) handleHTTP(nodeID string, w http.ResponseWriter, r *http.Request) {
	addr := r.URL.Host
	if addr == "" {
		addr = r.Host
	}
	if !strings.Contains(addr, ":") {
		if r.URL.Scheme == "https" {
			addr += ":443"
		} else {
			addr += ":80"
		}
	}
	conn, err := p.dial(r.Context(), nodeID, addr)
	if err != nil {
		http.Error(w, "dial via Fabric Cell: "+err.Error(), http.StatusBadGateway)
		return
	}
	defer conn.Close()
	out := r.Clone(r.Context())
	out.RequestURI = ""
	if out.URL.Scheme == "" {
		out.URL.Scheme = "http"
	}
	if out.URL.Host == "" {
		out.URL.Host = r.Host
	}
	if err := out.Write(conn); err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), out)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	for k, vals := range resp.Header {
		for _, v := range vals {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	start := time.Now()
	n, copyErr := io.Copy(w, resp.Body)
	p.observe(nodeID, n, time.Since(start), copyErr)
	slog.Info("Proxied request", "method", r.Method, "host", out.URL.Host, "node", nodeID)
}

func (p *Proxy) copyAndObserve(nodeID string, dst io.WriteCloser, src io.ReadCloser) {
	defer dst.Close()
	defer src.Close()
	start := time.Now()
	n, err := io.Copy(dst, src)
	p.observe(nodeID, n, time.Since(start), err)
}

func (p *Proxy) observe(nodeID string, n int64, dur time.Duration, err error) {
	if p.Scorer == nil && p.Hub == nil {
		return
	}
	ok := err == nil || errors.Is(err, io.EOF)
	errText := ""
	if !ok {
		errText = err.Error()
	}
	if p.Scorer != nil && n > 0 {
		p.Scorer.ObserveBandwidth(nodeID, n, dur, ok, errText)
	}
	// Also feed the adaptive transport observer
	if p.Hub != nil {
		p.Hub.reg.ObserveTransfer(p.Hub.coreID, nodeID, "websocket", dur, int(n), ok)
	}
}

func StartHTTPProxy(addr string, hub *Hub, mgr *fleet.Manager, preferred string, scorer ...BandwidthScorer) error {
	var s BandwidthScorer
	if len(scorer) > 0 {
		s = scorer[0]
	}
	p := &Proxy{Hub: hub, Manager: mgr, PreferredNode: preferred, Scorer: s}
	slog.Info("Proxy listening", "addr", addr)
	return http.ListenAndServe(addr, p)
}
