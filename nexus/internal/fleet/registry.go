package fleet

import (
	"log"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	"github.com/omega-vps/protocol"
)

// ConnEntry tracks a WebSocket connection belonging to a node.
type ConnEntry struct {
	NodeID string
	Conn   *websocket.Conn
	mu     sync.Mutex
}

// ConnRegistry tracks all active node connections for command dispatch.
type ConnRegistry struct {
	mu      sync.RWMutex
	byID    map[string]*ConnEntry
	byConn  map[*websocket.Conn]*ConnEntry
	limit   int64
	current atomic.Int64
}

func NewConnRegistry(limit int) *ConnRegistry {
	return &ConnRegistry{
		byID:   make(map[string]*ConnEntry),
		byConn: make(map[*websocket.Conn]*ConnEntry),
		limit:  int64(limit),
	}
}

// Register adds a connection. Returns false if at capacity.
func (r *ConnRegistry) Register(nodeID string, conn *websocket.Conn) bool {
	if r.limit > 0 {
		cur := r.current.Load()
		if cur >= r.limit {
			log.Printf("[Registry] At capacity (%d), rejecting %s", r.limit, nodeID)
			return false
		}
	}

	entry := &ConnEntry{NodeID: nodeID, Conn: conn}
	r.mu.Lock()
	// Remove any old entry for this node ID
	if old := r.byID[nodeID]; old != nil {
		delete(r.byConn, old.Conn)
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

// SendCommand sends a command to a specific node and returns an error channel.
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
			log.Printf("[Registry] Send to %s failed: %v", nodeID, err)
		}
		ch <- err
	}()

	return ch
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
				log.Printf("[Registry] Broadcast to %s failed: %v", e.NodeID, err)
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


