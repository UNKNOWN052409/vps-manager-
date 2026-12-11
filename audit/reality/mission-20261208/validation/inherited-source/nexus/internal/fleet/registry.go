package fleet

import (
	"encoding/base64"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	"github.com/omega-vps/protocol"
)

// ConnEntry tracks a WebSocket connection belonging to a node.
type ConnEntry struct {
	NodeID         string
	Conn           *websocket.Conn
	SupportsBinary bool
	mu             sync.Mutex
}

// pendingResult tracks a command that's been sent and is awaiting a response.
type pendingResult struct {
	ch       chan protocol.CommandResult
	timer    *time.Timer
	cmdID    string
	nodeID   string
	action   string
	observed bool
}

// ConnRegistry tracks all active node connections for command dispatch.
// Supports stream multiplexing: multiple commands can be in-flight on a single
// WebSocket connection without head-of-line blocking.
type ConnRegistry struct {
	mu      sync.RWMutex
	byID    map[string]*ConnEntry
	byConn  map[*websocket.Conn]*ConnEntry
	limit   int64
	current atomic.Int64

	// Multiplexing: pending results keyed by CmdID
	pendingMu sync.Mutex
	pending   map[string]*pendingResult

	// Transport observer for passive path quality monitoring
	transportObs   TransportObserver
	transportCore  string
}

func NewConnRegistry(limit int) *ConnRegistry {
	return &ConnRegistry{
		byID:    make(map[string]*ConnEntry),
		byConn:  make(map[*websocket.Conn]*ConnEntry),
		limit:   int64(limit),
		pending: make(map[string]*pendingResult),
	}
}
// TransportObserver is implemented by adaptive transport engines for passive path quality monitoring.
type TransportObserver interface {
	ObserveTransfer(from, to string, pathType string, rtt time.Duration, bytes int, ok bool)
}

// SetTransport attaches a transport observer for passive path quality monitoring.
func (r *ConnRegistry) SetTransport(obs TransportObserver, coreID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.transportObs = obs
	r.transportCore = coreID
	slog.Info("Transport observer attached", "core", coreID)
}

// ObserveTransfer records an observed transfer through the attached transport observer.
func (r *ConnRegistry) ObserveTransfer(from, to string, pathType string, rtt time.Duration, bytes int, ok bool) {
	r.mu.RLock()
	obs := r.transportObs
	r.mu.RUnlock()
	if obs != nil {
		obs.ObserveTransfer(from, to, pathType, rtt, bytes, ok)
	}
}


// Register adds a connection. Returns false if at capacity.
// If the node already has a connection, the old one is replaced and closed.
func (r *ConnRegistry) Register(nodeID string, conn *websocket.Conn) bool {
	if r.limit > 0 {
		cur := r.current.Load()
		if cur >= r.limit {
			slog.Warn("Registry at capacity, rejecting", "limit", r.limit, "node", nodeID)
			return false
		}
	}

	entry := &ConnEntry{NodeID: nodeID, Conn: conn, SupportsBinary: conn.Subprotocol() == protocol.BinaryProtocolName}
	r.mu.Lock()
	// Remove any old entry for this node ID
	if old := r.byID[nodeID]; old != nil {
		delete(r.byConn, old.Conn)
		old.Conn.Close()
		r.current.Add(-1)
	}
	r.byID[nodeID] = entry
	r.byConn[conn] = entry
	r.mu.Unlock()
	r.current.Add(1)
	return true
}

// Unregister removes a connection.
func (r *ConnRegistry) Unregister(conn *websocket.Conn) {
	r.mu.Lock()
	entry := r.byConn[conn]
	if entry != nil {
		// Cancel any pending results for this node
		r.pendingMu.Lock()
		for cmdID, pr := range r.pending {
			if pr.nodeID == entry.NodeID {
				if pr.timer != nil {
					pr.timer.Stop()
				}
				delete(r.pending, cmdID)
			}
		}
		r.pendingMu.Unlock()

		delete(r.byID, entry.NodeID)
		delete(r.byConn, conn)
	}
	r.mu.Unlock()
	r.current.Add(-1)
}

// Count returns the current number of connections.
func (r *ConnRegistry) Count() int64 {
	return r.current.Load()
}

// Limit returns the configured maximum.
func (r *ConnRegistry) Limit() int64 {
	return r.limit
}

// SendEnvelope sends any protocol envelope to a specific connected node.
func (r *ConnRegistry) SendEnvelope(nodeID string, env protocol.Envelope) error {
	r.mu.RLock()
	entry := r.byID[nodeID]
	r.mu.RUnlock()

	if entry == nil {
		return ErrNodeOffline{NodeID: nodeID}
	}

	data := protocol.MarshalEnv(env)
	msgType := websocket.TextMessage
	if entry.SupportsBinary {
		data = protocol.MarshalEnvBinary(env)
		msgType = websocket.BinaryMessage
	}
	entry.mu.Lock()
	entry.Conn.SetWriteDeadline(time.Now().Add(30 * time.Second))
	err := entry.Conn.WriteMessage(msgType, data)
	entry.mu.Unlock()
	return err
}

// SendStreamData sends raw TCP bytes to a binary-capable node without JSON/base64.
// Older nodes fall back to StreamFrame JSON so rolling upgrades keep working.
func (r *ConnRegistry) SendStreamData(nodeID, streamID string, payload []byte) error {
	r.mu.RLock()
	entry := r.byID[nodeID]
	r.mu.RUnlock()

	if entry == nil {
		return ErrNodeOffline{NodeID: nodeID}
	}

	msgType := websocket.BinaryMessage
	data := protocol.MarshalStreamDataBinary(streamID, payload)
	if !entry.SupportsBinary {
		env := protocol.NewEnvelope(protocol.TypeStreamFrame, protocol.StreamFrame{
			StreamID: streamID,
			Op:       "data",
			DataB64:  base64.StdEncoding.EncodeToString(payload),
		})
		data = protocol.MarshalEnv(env)
		msgType = websocket.TextMessage
	}

	entry.mu.Lock()
	entry.Conn.SetWriteDeadline(time.Now().Add(60 * time.Second))
	err := entry.Conn.WriteMessage(msgType, data)
	entry.mu.Unlock()
	return err
}

// SendCommand sends a command to a specific node and returns an error channel
// for the WRITE operation. Use SendCommandMultiplexed to await the execution result.
func (r *ConnRegistry) SendCommand(nodeID string, cmd protocol.Command) <-chan error {
	ch := make(chan error, 1)

	r.mu.RLock()
	entry := r.byID[nodeID]
	r.mu.RUnlock()

	if entry == nil {
		ch <- ErrNodeOffline{NodeID: nodeID}
		return ch
	}

	go func() {
		env := protocol.NewEnvelope(protocol.TypeCommand, cmd)
		data := protocol.MarshalEnv(env)

		entry.mu.Lock()
		entry.Conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
		err := entry.Conn.WriteMessage(websocket.TextMessage, data)
		entry.mu.Unlock()

		if err != nil {
			slog.Error("Registry send failed", "node", nodeID, "err", err)
		}

		select {
		case ch <- err:
		default:
		}
	}()

	return ch
}

// SendCommandMultiplexed sends a command and returns a channel that receives
// the EXECUTION RESULT when the sentry processes it. Multiple commands can be
// in-flight simultaneously — results are matched by CmdID.
//
// The returned channel receives exactly one result (or timeout error).
// If the node is offline, the channel receives ErrNodeOffline immediately.
func (r *ConnRegistry) SendCommandMultiplexed(nodeID string, cmd protocol.Command) <-chan protocol.CommandResult {
	ch := make(chan protocol.CommandResult, 1)

	r.mu.RLock()
	entry := r.byID[nodeID]
	r.mu.RUnlock()

	if entry == nil {
		// Feed offline failure to transport observer (skip turbo_fetch to avoid double-count)
		if cmd.Action != "turbo_fetch" {
			r.ObserveTransfer(r.transportCore, nodeID, "websocket", 0, 0, false)
		}
		ch <- protocol.CommandResult{
			CmdID:   cmd.CmdID,
			Success: false,
			Output:  fmt.Sprintf("node %s is offline", nodeID),
		}
		return ch
	}

	// Register pending result
	pr := &pendingResult{
		ch:     ch,
		cmdID:  cmd.CmdID,
		nodeID: nodeID,
		action: cmd.Action,
	}

	r.pendingMu.Lock()
	// Cancel existing pending with same CmdID (shouldn't happen, but be safe)
	if old := r.pending[cmd.CmdID]; old != nil {
		if old.timer != nil {
			old.timer.Stop()
		}
		old.ch <- protocol.CommandResult{
			CmdID:   cmd.CmdID,
			Success: false,
			Output:  "superseded by new command with same ID",
		}
	}
	r.pending[cmd.CmdID] = pr
	r.pendingMu.Unlock()

	// Timeout: if no result arrives within 60s, send timeout error
	pr.timer = time.AfterFunc(60*time.Second, func() {
		r.pendingMu.Lock()
		delete(r.pending, cmd.CmdID)
		r.pendingMu.Unlock()
		select {
		case ch <- protocol.CommandResult{
			CmdID:   cmd.CmdID,
			Success: false,
			Output:  "command timed out after 60s",
		}:
		default:
		}
	})

	go func() {
		env := protocol.NewEnvelope(protocol.TypeCommand, cmd)
		data := protocol.MarshalEnv(env)

		entry.mu.Lock()
		entry.Conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
		err := entry.Conn.WriteMessage(websocket.TextMessage, data)
		entry.mu.Unlock()

		if err != nil {
			slog.Error("Registry send failed", "node", nodeID, "err", err)
			r.pendingMu.Lock()
			if pr := r.pending[cmd.CmdID]; pr != nil {
				if pr.timer != nil {
					pr.timer.Stop()
				}
				delete(r.pending, cmd.CmdID)
				ch <- protocol.CommandResult{
					CmdID:   cmd.CmdID,
					Success: false,
					Output:  fmt.Sprintf("write failed: %v", err),
				}
			}
			r.pendingMu.Unlock()
		}
	}()

	return ch
}

// DeliverResult routes a command result back to the waiting caller.
// Called by the server's WebSocket read loop when a TypeResult arrives.
// Returns true if the result was delivered to a waiting caller.
func (r *ConnRegistry) DeliverResult(result protocol.CommandResult) bool {
	r.pendingMu.Lock()
	pr, ok := r.pending[result.CmdID]
	if !ok {
		r.pendingMu.Unlock()
		return false
	}
	if pr.timer != nil {
		pr.timer.Stop()
	}
	delete(r.pending, result.CmdID)
	if !pr.observed && pr.action != "turbo_fetch" {
		pr.observed = true
		r.pendingMu.Unlock()
		r.ObserveTransfer(r.transportCore, pr.nodeID, "websocket", 0, 0, result.Success)
		select {
		case pr.ch <- result:
			return true
		default:
			return false
		}
	}
	r.pendingMu.Unlock()

	select {
	case pr.ch <- result:
		return true
	default:
		return false
	}
}

// PendingCount returns how many commands are awaiting results (for metrics).
func (r *ConnRegistry) PendingCount() int {
	r.pendingMu.Lock()
	defer r.pendingMu.Unlock()
	return len(r.pending)
}

// BroadcastCommand sends a command to all connected nodes.
func (r *ConnRegistry) BroadcastCommand(cmd protocol.Command) {
	env := protocol.NewEnvelope(protocol.TypeCommand, cmd)
	data := protocol.MarshalEnv(env)

	r.mu.RLock()
	defer r.mu.RUnlock()

	for _, entry := range r.byID {
		go func(e *ConnEntry) {
			e.mu.Lock()
			e.Conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			err := e.Conn.WriteMessage(websocket.TextMessage, data)
			e.mu.Unlock()
			if err != nil {
				slog.Error("Registry broadcast failed", "node", e.NodeID, "err", err)
			}
		}(entry)
	}
}

// GetConnectedIDs returns all currently connected node IDs.
func (r *ConnRegistry) GetConnectedIDs() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	ids := make([]string, 0, len(r.byID))
	for id := range r.byID {
		ids = append(ids, id)
	}
	return ids
}

// ErrNodeOffline is returned when a node isn't connected.
type ErrNodeOffline struct{ NodeID string }

func (e ErrNodeOffline) Error() string {
	return "node " + e.NodeID + " is not connected"
}

// ── Rate Limiter ──

type RateLimiter struct {
	mu      sync.Mutex
	buckets map[string]*tokenBucket
	rate    float64
	burst   int
}

type tokenBucket struct {
	tokens    float64
	lastCheck time.Time
}

func NewRateLimiter(rate float64, burst int) *RateLimiter {
	return &RateLimiter{
		buckets: make(map[string]*tokenBucket),
		rate:    rate,
		burst:   burst,
	}
}

func (rl *RateLimiter) Allow(key string) bool {
	rl.mu.Lock()
	defer rl.mu.Unlock()

	b, ok := rl.buckets[key]
	if !ok {
		b = &tokenBucket{tokens: float64(rl.burst), lastCheck: time.Now()}
		rl.buckets[key] = b
	}

	now := time.Now()
	elapsed := now.Sub(b.lastCheck).Seconds()
	b.tokens += elapsed * rl.rate
	if b.tokens > float64(rl.burst) {
		b.tokens = float64(rl.burst)
	}
	b.lastCheck = now

	if b.tokens >= 1 {
		b.tokens--
		return true
	}
	return false
}

// PeriodicReaper cleans stale buckets to prevent memory leak.
func (rl *RateLimiter) PeriodicReaper(ctx interface{ Done() <-chan struct{} }) {
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			rl.mu.Lock()
			now := time.Now()
			for key, b := range rl.buckets {
				if now.Sub(b.lastCheck) > 10*time.Minute {
					delete(rl.buckets, key)
				}
			}
			rl.mu.Unlock()
		case <-ctx.Done():
			return
		}
	}
}
