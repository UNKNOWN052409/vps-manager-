package fleet

import (
	"context"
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
	ch         chan protocol.CommandResult
	timer      *time.Timer
	cmdID      string
	nodeID     string
	conn       *websocket.Conn
	action     string
	observed   bool
	stopCancel func() bool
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
	transportObs  TransportObserver
	transportCore string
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
	if nodeID == "" || conn == nil {
		return false
	}
	r.mu.Lock()
	old := r.byID[nodeID]
	if owner := r.byConn[conn]; owner != nil {
		same := owner.NodeID == nodeID && old == owner
		r.mu.Unlock()
		return same
	}
	if old == nil && r.limit > 0 && r.current.Load() >= r.limit {
		r.mu.Unlock()
		return false
	}
	entry := &ConnEntry{NodeID: nodeID, Conn: conn, SupportsBinary: conn.Subprotocol() == protocol.BinaryProtocolName}
	if old != nil {
		delete(r.byConn, old.Conn)
		r.cancelPendingConnLocked(old.Conn, "connection replaced")
	} else {
		r.current.Add(1)
	}
	r.byID[nodeID], r.byConn[conn] = entry, entry
	r.mu.Unlock()
	if old != nil {
		_ = old.Conn.Close()
	}
	return true
}

// cancelPendingConnLocked holds mu before pendingMu, matching dispatch/delivery.
func (r *ConnRegistry) cancelPendingConnLocked(conn *websocket.Conn, reason string) {
	r.pendingMu.Lock()
	defer r.pendingMu.Unlock()
	for cmdID, pr := range r.pending {
		if pr.conn != conn {
			continue
		}
		if pr.timer != nil {
			pr.timer.Stop()
		}
		if pr.stopCancel != nil {
			pr.stopCancel()
		}
		delete(r.pending, cmdID)
		select {
		case pr.ch <- protocol.CommandResult{CmdID: cmdID, Success: false, Output: reason}:
		default:
		}
	}
}

// Unregister ignores retired connections; they cannot remove a replacement.
func (r *ConnRegistry) Unregister(conn *websocket.Conn) {
	r.UnregisterCurrent(conn, nil)
}

// UnregisterCurrent removes conn and runs cleanup only if conn still owns its node.
// The registry write lock spans cleanup, so a replacement cannot be published
// between the ownership check and synchronous node-state cleanup. pendingMu is
// released before cleanup. The callback must be bounded and must not re-enter
// the registry, directly or indirectly, or wait for registry-dependent work.
func (r *ConnRegistry) UnregisterCurrent(conn *websocket.Conn, cleanup func(nodeID string)) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	entry := r.byConn[conn]
	if entry == nil || entry.Conn != conn || r.byID[entry.NodeID] != entry {
		return false
	}
	r.cancelPendingConnLocked(conn, "connection disconnected")
	delete(r.byConn, conn)
	delete(r.byID, entry.NodeID)
	r.current.Add(-1)
	if cleanup != nil {
		cleanup(entry.NodeID)
	}
	return true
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
	return r.SendCommandMultiplexedContext(context.Background(), nodeID, cmd)
}

// SendCommandMultiplexedContext also cancels the local pending result and rejects
// a queued write when ctx is done. A caller deadline replaces the 60s safety
// timeout; contexts without a deadline retain that fallback. Callers must pass
// their execution context; the compatibility method has no cancellation signal.
// A write committed by the final gate is in flight and cannot be recalled.
func (r *ConnRegistry) SendCommandMultiplexedContext(ctx context.Context, nodeID string, cmd protocol.Command) <-chan protocol.CommandResult {
	ch := make(chan protocol.CommandResult, 1)
	if err := ctx.Err(); err != nil {
		ch <- protocol.CommandResult{CmdID: cmd.CmdID, Success: false, Output: err.Error()}
		return ch
	}
	if cmd.CmdID == "" {
		ch <- protocol.CommandResult{Success: false, Output: "command ID required"}
		return ch
	}
	r.mu.RLock()
	entry := r.byID[nodeID]
	core := r.transportCore
	if entry == nil {
		r.mu.RUnlock()
		if cmd.Action != "turbo_fetch" {
			r.ObserveTransfer(core, nodeID, "websocket", 0, 0, false)
		}
		ch <- protocol.CommandResult{CmdID: cmd.CmdID, Success: false, Output: fmt.Sprintf("node %s is offline", nodeID)}
		return ch
	}
	pr := &pendingResult{ch: ch, cmdID: cmd.CmdID, nodeID: nodeID, conn: entry.Conn, action: cmd.Action}
	r.pendingMu.Lock()
	// A duplicate ID must not steal the existing waiter or its origin binding.
	if r.pending[cmd.CmdID] != nil {
		r.pendingMu.Unlock()
		r.mu.RUnlock()
		ch <- protocol.CommandResult{CmdID: cmd.CmdID, Success: false, Output: "command ID already pending"}
		return ch
	}
	r.startPendingLocked(ctx, pr)
	r.pendingMu.Unlock()
	r.mu.RUnlock()
	go r.writePendingCommand(ctx, entry, pr, cmd)
	return ch
}

// startPendingLocked installs the local lifecycle with pendingMu held. The caller
// must reject duplicate IDs first. Keep setup separate from socket I/O.
func (r *ConnRegistry) startPendingLocked(ctx context.Context, pr *pendingResult) {
	r.pending[pr.cmdID] = pr
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		pr.timer = time.AfterFunc(60*time.Second, func() {
			r.finishPending(pr, protocol.CommandResult{CmdID: pr.cmdID, Success: false, Output: "command timed out after 60s"})
		})
	}
	if ctx.Done() != nil {
		pr.stopCancel = context.AfterFunc(ctx, func() {
			r.finishPending(pr, protocol.CommandResult{CmdID: pr.cmdID, Success: false, Output: ctx.Err().Error()})
		})
	}
}

// writePendingCommand serializes with this socket's other writers. The gate
// under mu -> pendingMu is the write commitment point: completion/cancellation
// before the gate rejects the write; cancellation after it races in-flight I/O.
// No registry lock spans socket I/O or a transport-observer callback.
func (r *ConnRegistry) writePendingCommand(ctx context.Context, entry *ConnEntry, pr *pendingResult, cmd protocol.Command) {
	env := protocol.NewEnvelope(protocol.TypeCommand, cmd)
	data := protocol.MarshalEnv(env)
	msgType := websocket.TextMessage
	if entry.SupportsBinary {
		data = protocol.MarshalEnvBinary(env)
		msgType = websocket.BinaryMessage
	}
	entry.mu.Lock()
	r.mu.RLock()
	current := r.byID[pr.nodeID] == entry && r.byConn[entry.Conn] == entry
	r.pendingMu.Lock()
	pending := r.pending[pr.cmdID] == pr
	cancelErr := ctx.Err()
	r.pendingMu.Unlock()
	r.mu.RUnlock()
	if !pending || cancelErr != nil || !current {
		entry.mu.Unlock()
		if cancelErr != nil {
			r.finishPending(pr, protocol.CommandResult{CmdID: pr.cmdID, Success: false, Output: cancelErr.Error()})
		} else if !current {
			r.finishPending(pr, protocol.CommandResult{CmdID: pr.cmdID, Success: false, Output: "connection replaced before dispatch"})
		}
		return
	}
	_ = entry.Conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	err := entry.Conn.WriteMessage(msgType, data)
	entry.mu.Unlock()
	if err != nil {
		r.finishPending(pr, protocol.CommandResult{CmdID: pr.cmdID, Success: false, Output: "command write failed"})
	}
}

// finishPending only removes this dispatch, never a newer command with its ID.
func (r *ConnRegistry) finishPending(pr *pendingResult, result protocol.CommandResult) bool {
	r.pendingMu.Lock()
	defer r.pendingMu.Unlock()
	if r.pending[pr.cmdID] != pr {
		return false
	}
	if pr.timer != nil {
		pr.timer.Stop()
	}
	if pr.stopCancel != nil {
		pr.stopCancel()
	}
	delete(r.pending, pr.cmdID)
	select {
	case pr.ch <- result:
		return true
	default:
		return false
	}
}

// DeliverResultFrom authenticates result origin against the dispatch connection
// and the registry's current connection. CmdID alone conveys no authority.
func (r *ConnRegistry) DeliverResultFrom(nodeID string, conn *websocket.Conn, result protocol.CommandResult) bool {
	if nodeID == "" || conn == nil {
		return false
	}
	r.mu.RLock()
	entry := r.byID[nodeID]
	if entry == nil || entry.Conn != conn || r.byConn[conn] != entry {
		r.mu.RUnlock()
		return false
	}
	core := r.transportCore
	r.pendingMu.Lock()
	pr := r.pending[result.CmdID]
	if pr == nil || pr.nodeID != nodeID || pr.conn != conn {
		r.pendingMu.Unlock()
		r.mu.RUnlock()
		return false
	}
	if pr.timer != nil {
		pr.timer.Stop()
	}
	if pr.stopCancel != nil {
		pr.stopCancel()
	}
	delete(r.pending, result.CmdID)
	delivered := false
	select {
	case pr.ch <- result:
		delivered = true
	default:
	}
	observe := delivered && pr.action != "turbo_fetch"
	r.pendingMu.Unlock()
	r.mu.RUnlock()
	if observe {
		r.ObserveTransfer(core, nodeID, "websocket", 0, 0, result.Success)
	}
	return delivered
}

// DeliverResult is retained for source compatibility only. Origin-free remote
// completion is rejected; callers must supply the authenticated node and socket.
func (r *ConnRegistry) DeliverResult(result protocol.CommandResult) bool { return false }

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
