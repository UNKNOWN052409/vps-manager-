// Package ws provides the WebSocket session API for Fabric Runtime.
// Handles WebSocket connections for streaming, terminal, and
// persistent sessions separate from the main agent WebSocket.
package ws

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// Handler manages WebSocket sessions.
type Handler struct {
	mu         sync.RWMutex
	upgrader   websocket.Upgrader
	sessions   map[string]*Session
	onConnect  func(ctx context.Context, sessionID string) error
	onMessage  func(ctx context.Context, sessionID string, data []byte) ([]byte, error)
	onDisconnect func(ctx context.Context, sessionID string)
	// authToken gates the upgrade: empty token = auth REQUIRED from the
	// config file/env, and until one is configured the endpoint refuses
	// every upgrade instead of accepting the world.
	authToken  string
	// allowedOrigins, when non-empty, restricts upgrades to these origins
	// (same-origin and non-browser clients always pass — the Origin header
	// is browser-only).
	allowedOrigins []string
	wg         sync.WaitGroup
}

// Session represents an active WebSocket session.
type Session struct {
	ID        string
	Conn      *websocket.Conn
	CreatedAt time.Time
	LastSeen  time.Time
	Metadata  map[string]string
	ctx       context.Context
	cancel    context.CancelFunc
	mu        sync.Mutex
}

// NewHandler creates a WebSocket session handler. Auth is mandatory:
// without a configured token every upgrade is refused (401). Origins are
// allowlisted via SetAllowedOrigins; absent an allowlist, same-origin
// browser requests are accepted and non-browser clients (no Origin header)
// pass as before.
func NewHandler() *Handler {
	h := &Handler{
		sessions: make(map[string]*Session),
	}
	h.upgrader = websocket.Upgrader{
		ReadBufferSize:  4096,
		WriteBufferSize: 4096,
		CheckOrigin:     h.checkOrigin,
	}
	return h
}

// SetAuthToken sets the bearer token required to upgrade.
func (h *Handler) SetAuthToken(token string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.authToken = token
}

// SetAllowedOrigins restricts browser upgrades to the given origins.
func (h *Handler) SetAllowedOrigins(origins []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.allowedOrigins = append([]string(nil), origins...)
}

// checkOrigin mirrors the mesh server's policy: browsers must send an
// allowed Origin; non-browser clients (no Origin) are accepted.
func (h *Handler) checkOrigin(r *http.Request) bool {
	h.mu.RLock()
	allowed := h.allowedOrigins
	h.mu.RUnlock()

	origin := r.Header.Get("Origin")
	if origin == "" {
		return true // non-browser client
	}
	if len(allowed) == 0 {
		// No allowlist configured: accept only same-origin requests.
		host := r.Host
		u, err := url.Parse(origin)
		return err == nil && u.Host == host
	}
	for _, a := range allowed {
		if a == "*" || a == origin {
			return true
		}
	}
	return false
}

// SetConnectFn sets the connect callback.
func (h *Handler) SetConnectFn(fn func(ctx context.Context, sessionID string) error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.onConnect = fn
}

// SetMessageFn sets the message handler callback.
func (h *Handler) SetMessageFn(fn func(ctx context.Context, sessionID string, data []byte) ([]byte, error)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.onMessage = fn
}

// SetDisconnectFn sets the disconnect callback.
func (h *Handler) SetDisconnectFn(fn func(ctx context.Context, sessionID string)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.onDisconnect = fn
}

// ServeHTTP implements http.Handler for upgrading WebSocket connections.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Auth gate: constant-time bearer check against the configured token.
	// An empty configured token means the deployment never supplied one —
	// fail closed rather than accept unauthenticated upgrades.
	h.mu.RLock()
	want := h.authToken
	h.mu.RUnlock()
	if want == "" {
		http.Error(w, "agent API token not configured", http.StatusServiceUnavailable)
		return
	}
	got := strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	if got == "" {
		// Fallback for WS clients that cannot set headers: ?token= query.
		got = r.URL.Query().Get("token")
	}
	if subtle.ConstantTimeCompare([]byte(got), []byte(want)) != 1 {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	conn, err := h.upgrader.Upgrade(w, r, nil)
	if err != nil {
		http.Error(w, fmt.Sprintf("upgrade: %v", err), http.StatusBadRequest)
		return
	}

	sessionID := "ws-" + wsGenerateID()
	if sessionID == "ws-" {
		sessionID = fmt.Sprintf("ws-%d", time.Now().UnixNano())
	}
	ctx, cancel := context.WithCancel(r.Context())

	session := &Session{
		ID:        sessionID,
		Conn:      conn,
		CreatedAt: time.Now(),
		LastSeen:  time.Now(),
		ctx:       ctx,
		cancel:    cancel,
	}

	h.mu.Lock()
	h.sessions[sessionID] = session
	h.mu.Unlock()

	// Call connect callback
	if h.onConnect != nil {
		_ = h.onConnect(ctx, sessionID)
	}

	// Read loop
	h.wg.Add(1)
	go h.readLoop(session)

	// Wait for context cancellation
	<-ctx.Done()

	// Cleanup
	h.mu.Lock()
	delete(h.sessions, sessionID)
	h.mu.Unlock()

	if h.onDisconnect != nil {
		h.onDisconnect(context.Background(), sessionID)
	}
}

func (h *Handler) readLoop(session *Session) {
	defer h.wg.Done()
	sid := session.ID
	defer func() {
		if r := recover(); r != nil {
			slog.Error("[WS] Panic in readLoop", "session", sid, "panic", r)
		}
	}()
	defer func() {
		session.cancel()
	}()

	for {
		_, data, err := session.Conn.ReadMessage()
		if err != nil {
			return
		}

		session.mu.Lock()
		session.LastSeen = time.Now()
		session.mu.Unlock()

		if h.onMessage != nil {
			response, err := h.onMessage(session.ctx, session.ID, data)
			if err != nil {
				session.mu.Lock()
				errMsg, _ := json.Marshal(map[string]string{"error": err.Error()})
				session.Conn.WriteMessage(websocket.TextMessage, errMsg)
				session.mu.Unlock()
				continue
			}
			if response != nil {
				session.mu.Lock()
				session.Conn.WriteMessage(websocket.TextMessage, response)
				session.mu.Unlock()
			}
		}
	}
}

// Broadcast sends a message to all sessions.
func (h *Handler) Broadcast(data []byte) {
	h.mu.RLock()
	defer h.mu.RUnlock()

	for _, session := range h.sessions {
		session.mu.Lock()
		session.Conn.WriteMessage(websocket.TextMessage, data)
		session.mu.Unlock()
	}
}

// ActiveCount returns the number of active sessions.
func (h *Handler) ActiveCount() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.sessions)
}

// wsGenerateID returns a cryptographically random hex string for WS session IDs.
func wsGenerateID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return ""
	}
	return hex.EncodeToString(b)
}
