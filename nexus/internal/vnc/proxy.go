// Package vnc provides a WebSocket bridge to VNC servers running on mesh nodes.
// This allows browser-based remote desktop (RDP-like) access to the distributed
// resource pool — one URL to see and control everything.
//
// Architecture:
//
//	Browser ──WebSocket──▶ Core VNC Proxy ──TCP──▶ VNC on Node
//	                           │
//	                    Multiplexes across
//	                    multiple VNC backends
//	                    (resource-aware routing)
//
// Permission model:
//   - screen.view    → user can see the remote desktop (read-only WebSocket)
//   - screen.control → user can send mouse/keyboard (read-write WebSocket)
//   - The permission checker is injected at construction time.
package vnc

import (
	"context"
	_ "embed"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/omega-vps/nexus/internal/fleet"
)

// PermissionChecker is a function that checks if a user has a specific
// permission for a given device.
// The userLabel is the authenticated user's label (e.g., "admin", "guest-abc123").
// Returns true if the action is allowed.
type PermissionChecker func(userLabel, deviceID, permission string) bool

type DialFunc func(ctx context.Context, nodeID, address string) (net.Conn, error)

//go:embed vnc.html
var vncHTML string

// ── Constants ──

const (
	// VNC default port on mesh nodes
	DefaultVNCPort = "5900"
	// WebSocket read/write buffer size
	bufferSize = 1024 * 64 // 64KB for smooth frame buffer
	// VNC protocol frame interval (for bandwidth-based scaling)
	frameInterval = 50 * time.Millisecond // ~20fps target
)

// ── VNC WebSocket Origin Check ──

// checkVNCWebSocketOrigin validates the Origin header for VNC WebSocket
// connections. It checks against ALLOWED_ORIGINS env (same as main server)
// or falls back to same-origin (Origin == Host).
func checkVNCWebSocketOrigin(r *http.Request) bool {
	allowedOriginsEnv := os.Getenv("ALLOWED_ORIGINS")

	// If ALLOWED_ORIGINS=*, allow all (backward compat)
	if allowedOriginsEnv == "*" {
		return true
	}

	origin := r.Header.Get("Origin")
	if origin == "" {
		// No Origin header — allow (non-browser clients)
		return true
	}

	// If explicit origins are configured, check against those
	if allowedOriginsEnv != "" {
		for _, allowed := range strings.Split(allowedOriginsEnv, ",") {
			if strings.TrimSpace(origin) == strings.TrimSpace(allowed) {
				return true
			}
		}
		return false
	}

	// Default: same-origin check
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	expected := fmt.Sprintf("%s://%s", scheme, r.Host)
	return origin == expected
}

// ── VNC Proxy ──

// Proxy bridges WebSocket connections from the browser to VNC servers
// running on mesh nodes. It routes to the best node based on resource offering.
type Proxy struct {
	manager *fleet.Manager
	upgrader websocket.Upgrader

	// Active VNC sessions
	sessions   map[string]*session
	sessionsMu sync.RWMutex

	// Node → VNC port mapping (discovered from sentinel heartbeats)
	nodeVNC   map[string]string // nodeID → "host:port"
	nodeVNCMu sync.RWMutex

	// Permission checker (injected; nil = allow all for backward compatibility)
	checkPerm PermissionChecker

	// Optional reverse dialer. When set, VNC TCP is opened from inside the Cell
	// over the existing outbound WebSocket instead of dialing nodeIP:5900.
	dial DialFunc
}

// session represents an active VNC proxy session.
type session struct {
	id       string
	nodeID   string
	bridgeCh chan struct{} // closed when bridge ends
	created  time.Time
}

// NewProxy creates a VNC proxy.
// If checkPerm is nil, all VNC access is allowed (backward compatibility).
func NewProxy(manager *fleet.Manager, checkPerm PermissionChecker) *Proxy {
	if checkPerm == nil {
		// Default: allow all (backward compatible)
		checkPerm = func(userID, deviceID, permission string) bool { return true }
	}
	return &Proxy{
		manager:   manager,
		sessions:  make(map[string]*session),
		nodeVNC:   make(map[string]string),
		checkPerm: checkPerm,
		upgrader: websocket.Upgrader{
			ReadBufferSize:  bufferSize,
			WriteBufferSize: bufferSize,
			CheckOrigin:     checkVNCWebSocketOrigin,
		},
	}
}

func (p *Proxy) SetDialer(dial DialFunc) {
	p.dial = dial
}

// RegisterVNCServer tells the proxy that a node has a VNC server running.
func (p *Proxy) RegisterVNCServer(nodeID, host string, port int) {
	p.nodeVNCMu.Lock()
	addr := net.JoinHostPort(host, fmt.Sprintf("%d", port))
	p.nodeVNC[nodeID] = addr
	p.nodeVNCMu.Unlock()
	log.Printf("[VNC] Registered %s at %s", nodeID, addr)
}

// UnregisterVNCServer removes a VNC server (node went down).
func (p *Proxy) UnregisterVNCServer(nodeID string) {
	p.nodeVNCMu.Lock()
	delete(p.nodeVNC, nodeID)
	p.nodeVNCMu.Unlock()
}

// HandleWebSocket handles an incoming WebSocket VNC connection.
// The node ID is passed as a query parameter: /vnc/ws?node=<nodeID>
// Permission check: requires screen.view (read-only) or screen.control (full).
// The user ID is extracted from the request context (set by AuthMiddleware).
func (p *Proxy) HandleWebSocket(w http.ResponseWriter, r *http.Request) {
	nodeID := r.URL.Query().Get("node")
	group := r.URL.Query().Get("group")

	// Extract user label from context (set by AuthMiddleware in main.go)
	// The auth package stores the user label under ContextKeyUser = "user".
	userLabel := ""
	if ul, ok := r.Context().Value("user").(string); ok {
		userLabel = ul
	}

	// Resolve target node
	targetNode := p.resolveTarget(nodeID, group)
	if targetNode == "" {
		http.Error(w, "no available VNC target", http.StatusServiceUnavailable)
		return
	}

	// ── Permission Check ──
	// First check screen.control (implies screen.view too).
	// If user has screen.view but NOT screen.control, we connect read-only.
	hasControl := p.checkPerm(userLabel, targetNode, "screen.control")
	hasView := hasControl || p.checkPerm(userLabel, targetNode, "screen.view")

	if !hasView {
		http.Error(w, fmt.Sprintf("access denied: you do not have permission to view device %s", targetNode),
			http.StatusForbidden)
		return
	}

	// Get VNC address
	p.nodeVNCMu.RLock()
	vncAddr, ok := p.nodeVNC[targetNode]
	p.nodeVNCMu.RUnlock()

	if !ok {
		// If no explicit VNC registration exists, assume VNC runs locally inside the Cell.
		node := p.manager.GetNode(targetNode)
		if node == nil {
			http.Error(w, "unknown node", http.StatusNotFound)
			return
		}
		if p.dial != nil {
			vncAddr = net.JoinHostPort("127.0.0.1", DefaultVNCPort)
		} else {
			vncAddr = net.JoinHostPort(targetNode, DefaultVNCPort)
		}
	}

	// Upgrade to WebSocket
	ws, err := p.upgrader.Upgrade(w, r, nil)
	if err != nil {
		log.Printf("[VNC] Upgrade error: %v", err)
		return
	}
	defer ws.Close()

	// Connect to VNC server. Universal mode uses the reverse Cell stream so no
	// inbound VNC port is required on the provider.
	var conn net.Conn
	if p.dial != nil {
		conn, err = p.dial(r.Context(), targetNode, vncAddr)
	} else {
		conn, err = net.DialTimeout("tcp", vncAddr, 5*time.Second)
	}
	if err != nil {
		log.Printf("[VNC] Connection to %s failed: %v", vncAddr, err)
		ws.WriteMessage(websocket.TextMessage,
			[]byte(fmt.Sprintf("ERROR: cannot connect to VNC at %s: %v", vncAddr, err)))
		return
	}
	defer conn.Close()

	// Create session
	sessID := fmt.Sprintf("vnc-%s-%d", targetNode, time.Now().UnixNano())
	sess := &session{id: sessID, nodeID: targetNode, bridgeCh: make(chan struct{}), created: time.Now()}

	p.sessionsMu.Lock()
	p.sessions[sessID] = sess
	p.sessionsMu.Unlock()

	defer func() {
		p.sessionsMu.Lock()
		delete(p.sessions, sessID)
		p.sessionsMu.Unlock()
	}()

	log.Printf("[VNC] Session %s: browser ↔ %s (via WebSocket)", sessID, vncAddr)

	// Bridge WebSocket ↔ TCP (bidirectional)
	var wg sync.WaitGroup
	wg.Add(2)

	// WebSocket → TCP (only if user has screen.control permission)
	if hasControl {
		go func() {
			defer wg.Done()
			for {
				_, msg, err := ws.ReadMessage()
				if err != nil {
					return
				}
				// VNC protocol messages are binary (RFB protocol)
				conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
				if _, err := conn.Write(msg); err != nil {
					return
				}
			}
		}()
	} else {
		// Read-only: don't forward WebSocket messages to TCP
		// But still need to drain to prevent WebSocket buffer buildup
		go func() {
			defer wg.Done()
			for {
				if _, _, err := ws.ReadMessage(); err != nil {
					return
				}
				// Silently drop input — view-only mode
			}
		}()
		log.Printf("[VNC] Read-only session for %s → %s", userLabel, targetNode)
	}

	// TCP → WebSocket (always allowed — screen display)
	go func() {
		defer wg.Done()
		buf := make([]byte, bufferSize)
		for {
			conn.SetReadDeadline(time.Now().Add(30 * time.Second))
			n, err := conn.Read(buf)
			if err != nil {
				// Send close to browser
				ws.WriteMessage(websocket.CloseMessage,
					websocket.FormatCloseMessage(websocket.CloseNormalClosure, "VNC disconnected"))
				return
			}
			// Write VNC frame data as binary message
			if err := ws.WriteMessage(websocket.BinaryMessage, buf[:n]); err != nil {
				return
			}
		}
	}()

	wg.Wait()
}

// resolveTarget picks the best node for VNC access.
// Prefers nodes with GPU (for hardware-accelerated VNC) or the most resources.
func (p *Proxy) resolveTarget(nodeID, group string) string {
	if nodeID != "" {
		// Explicit node requested
		n := p.manager.GetNode(nodeID)
		if n != nil && n.Status == fleet.StatusAlive {
			return n.ID
		}
		return ""
	}

	if group != "" {
		// Pick best node in the group
		nodes := p.manager.ListNodesInGroup(group)
		var best string
		var bestScore float64
		for _, n := range nodes {
			if n.Status != fleet.StatusAlive {
				continue
			}
			score := n.CPUUsage*-0.3 + n.RAMTotal*0.1 + float64(n.Offering.GPUs)*50
			if n.Offering.GPUModel != "" {
				score += 100 // prefer GPU nodes
			}
			if score > bestScore {
				bestScore = score
				best = n.ID
			}
		}
		return best
	}

	// Pick best overall node
	nodes := p.manager.ListNodes()
	var best string
	var bestScore float64
	for _, n := range nodes {
		if n.Status != fleet.StatusAlive {
			continue
		}
		score := n.RAMTotal*0.1 + float64(n.Offering.GPUs)*50
		if n.Offering.GPUModel != "" {
			score += 100
		}
		if score > bestScore {
			bestScore = score
			best = n.ID
		}
	}
	return best
}

// GetActiveSessions returns all active VNC sessions.
func (p *Proxy) GetActiveSessions() []map[string]interface{} {
	p.sessionsMu.RLock()
	defer p.sessionsMu.RUnlock()

	out := make([]map[string]interface{}, 0, len(p.sessions))
	for _, s := range p.sessions {
		out = append(out, map[string]interface{}{
			"id":        s.id,
			"node_id":   s.nodeID,
			"created":   s.created.Unix(),
			"duration":  int(time.Since(s.created).Seconds()),
		})
	}
	return out
}

// ── HTTP Handlers ──

// HandleNoVNC serves the noVNC client HTML page.
// This is the "second URL" the user can open for RDP-like access.
func (p *Proxy) HandleNoVNC(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	fmt.Fprint(w, vncHTML)
}

// ── Stats endpoint ──

// VNCStatsResponse is the JSON response for VNC status.
type VNCStatsResponse struct {
	ActiveSessions []map[string]interface{} `json:"active_sessions"`
	Nodes          []map[string]interface{} `json:"nodes"`
}
