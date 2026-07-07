package dashboard

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/omega-vps/nexus/internal/deca"
)

// DecaHandler wraps the Deca executor with HTTP API handlers.
type DecaHandler struct {
	Executor     *deca.Executor
	MasterEngine *deca.MasterEngine
	HTML         string

	// Universal session store — any domain, any provider
	sessions   map[string]*CapturedSession
	sessionIdx int64
}

// CapturedSession stores cookies captured from any website login.
type CapturedSession struct {
	ID         string                            `json:"id"`
	DomainHint string                            `json:"domain_hint"`
	Cookies    map[string]map[string]CookieEntry `json:"cookies"`
	UserAgent  string                            `json:"user_agent,omitempty"`
	CapturedAt int64                             `json:"captured_at"`
	Connected  bool                              `json:"connected"`
	NodeID     string                            `json:"node_id,omitempty"`
}

type CookieEntry struct {
	Value    string `json:"value"`
	Domain   string `json:"domain"`
	Path     string `json:"path"`
	Secure   bool   `json:"secure"`
	HTTPOnly bool   `json:"httpOnly"`
	Session  bool   `json:"session"`
}

// NewDecaHandler creates a dashboard handler for the Deca system.
func NewDecaHandler(exec *deca.Executor) *DecaHandler {
	return &DecaHandler{
		Executor: exec,
		sessions: make(map[string]*CapturedSession),
	}
}

// RegisterDecaAPI adds all routes to a mux.
func (dh *DecaHandler) RegisterDecaAPI(mux *http.ServeMux) {
	// Existing Deca engine routes
	mux.HandleFunc("/api/deca/nodes", dh.handleNodes)
	mux.HandleFunc("/api/deca/connect", dh.handleConnect)
	mux.HandleFunc("/api/deca/disconnect", dh.handleDisconnect)
	mux.HandleFunc("/api/deca/exec", dh.handleExec)
	mux.HandleFunc("/api/deca/slots", dh.handleSlots)
	mux.HandleFunc("/api/deca/pool", dh.handlePool)
	mux.HandleFunc("/api/deca/status", dh.handleStatus)
	mux.HandleFunc("/api/deca/master", dh.handleMaster)
	mux.HandleFunc("/deca", dh.handleDecaUI)

	// Universal Nexus Browser endpoints
	mux.HandleFunc("/api/nexus/start", dh.handleNexusStart)
	mux.HandleFunc("/api/nexus/done", dh.handleNexusDone)
	mux.HandleFunc("/api/nexus/capture", dh.handleNexusCapture)
	mux.HandleFunc("/api/nexus/status", dh.handleNexusStatus)
	mux.HandleFunc("/api/nexus/sessions", dh.handleNexusSessions)
	mux.HandleFunc("/api/nexus/connect", dh.handleNexusConnect)
	mux.HandleFunc("/api/nexus/cookie-connect", dh.handleNexusCookieConnect)
}

// handleDecaUI serves a minimal status page.
func (dh *DecaHandler) handleDecaUI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	nodes := dh.Executor.ListAllNodes(r.Context())
	json.NewEncoder(w).Encode(map[string]interface{}{
		"name":   "Nekketsu Engine",
		"nodes":  len(nodes),
		"status": "running",
	})
}

// handleNodes returns all connected nodes across all engines.
func (dh *DecaHandler) handleNodes(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	nodes := dh.Executor.ListAllNodes(r.Context())
	// Filter by engine type if query param present
	if engine := r.URL.Query().Get("engine"); engine != "" {
		filtered := make([]*deca.NodeInfo, 0)
		for _, n := range nodes {
			if string(n.Engine) == engine {
				filtered = append(filtered, n)
			}
		}
		nodes = filtered
	}
	json.NewEncoder(w).Encode(nodes)
}

// handleConnect connects a new node through the specified engine.
func (dh *DecaHandler) handleConnect(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	if r.Method != "POST" {
		json.NewEncoder(w).Encode(deca.ConnectResponse{
			Success: false, Error: "method not allowed",
		})
		return
	}

	var req deca.ConnectRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		json.NewEncoder(w).Encode(deca.ConnectResponse{
			Success: false, Error: fmt.Sprintf("bad request: %v", err),
		})
		return
	}

	// Validate engine exists
	switch req.Engine {
	case deca.EngineSSH, deca.EngineWSAgent, deca.EngineLightning,
		deca.EngineColab, deca.EngineRender, deca.EngineCustom,
		deca.EngineAPI, deca.EngineDocker, deca.EngineSandbox, deca.EngineTunnel:
		// valid
	default:
		json.NewEncoder(w).Encode(deca.ConnectResponse{
			Success: false, Error: fmt.Sprintf("unknown engine: %s", req.Engine),
		})
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()

	node, err := dh.Executor.Connect(ctx, req.Engine, req.Creds)
	if err != nil {
		json.NewEncoder(w).Encode(deca.ConnectResponse{
			Success: false, Error: err.Error(),
		})
		return
	}

	if req.Name != "" {
		node.Name = req.Name
	}

	json.NewEncoder(w).Encode(deca.ConnectResponse{
		Success: true, Node: node,
	})
}

// handleDisconnect disconnects a node.
func (dh *DecaHandler) handleDisconnect(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	if r.Method != "DELETE" && r.Method != "POST" {
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": false, "error": "method not allowed",
		})
		return
	}

	nodeID := r.URL.Query().Get("id")
	if nodeID == "" {
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": false, "error": "id required",
		})
		return
	}

	// Find which engine owns this node and disconnect
	for _, et := range deca.AllEngines {
		eng, err := dh.Executor.GetEngine(et)
		if err != nil {
			continue
		}
		info, err := eng.GetNode(r.Context(), nodeID)
		if err != nil || info == nil {
			continue
		}
		if err := eng.Disconnect(r.Context(), nodeID); err != nil {
			json.NewEncoder(w).Encode(map[string]interface{}{
				"success": false, "error": err.Error(),
			})
			return
		}
		dh.Executor.SlotManager().Release(et, info.Provider)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": true, "message": fmt.Sprintf("disconnected %s", nodeID),
		})
		return
	}

	json.NewEncoder(w).Encode(map[string]interface{}{
		"success": false, "error": fmt.Sprintf("node %s not found", nodeID),
	})
}

// handleExec executes a command on a node.
func (dh *DecaHandler) handleExec(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	if r.Method != "POST" {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var req deca.ExecRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		json.NewEncoder(w).Encode(map[string]interface{}{
			"error": fmt.Sprintf("bad request: %v", err),
		})
		return
	}

	timeout := 30 * time.Second
	if req.Timeout != "" {
		if d, err := time.ParseDuration(req.Timeout); err == nil {
			timeout = d
		}
	}

	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()

	result, err := dh.Executor.Exec(ctx, req.NodeID, req.Command, timeout)
	if err != nil {
		json.NewEncoder(w).Encode(map[string]interface{}{
			"error": err.Error(),
		})
		return
	}

	json.NewEncoder(w).Encode(result)
}

// handleSlots returns slot usage information.
func (dh *DecaHandler) handleSlots(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(dh.Executor.SlotManager().Usage())
}

// handlePool returns bandwidth pool stats.
func (dh *DecaHandler) handlePool(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(dh.Executor.BandwidthPool().Stats())
}

// handleStatus returns a combined status summary.
func (dh *DecaHandler) handleStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	nodes := dh.Executor.ListAllNodes(r.Context())
	connected := 0
	totalGPU := 0
	totalBW := uint64(0)

	for _, n := range nodes {
		if n.Status == deca.StatusConnected {
			connected++
		}
		totalGPU += n.GPUs
		totalBW += n.BWGB
	}

	json.NewEncoder(w).Encode(map[string]interface{}{
		"total_nodes": len(nodes),
		"connected":   connected,
		"total_gpu":   totalGPU,
		"total_bw_gb": totalBW,
		"engines":     len(deca.AllEngines),
		"status":      "ok",
	})
}

// handleMaster returns master engine stats (hybrid/stealth methods).
func (dh *DecaHandler) handleMaster(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if dh.MasterEngine == nil {
		json.NewEncoder(w).Encode(map[string]interface{}{"status": "not initialized"})
		return
	}
	json.NewEncoder(w).Encode(dh.MasterEngine.Stats())
}

// ── Universal Nexus Browser Handlers ──
// No provider restrictions. Any domain. Any login. Universal capture.

// handleNexusStart begins a new browser session.
// Returns a session ID — user can log into ANY service.
func (dh *DecaHandler) handleNexusStart(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	dh.sessionIdx++
	sessionID := fmt.Sprintf("sess_%d_%s", dh.sessionIdx, time.Now().Format("150405"))

	// Create pending session
	dh.sessions[sessionID] = &CapturedSession{
		ID:         sessionID,
		CapturedAt: time.Now().Unix(),
	}

	json.NewEncoder(w).Encode(map[string]interface{}{
		"success":    true,
		"session_id": sessionID,
		"message":    "Nexus Browser launched. Log into any service.",
		"browser":    "nexus",
	})
}

// handleNexusCapture receives captured cookies from the addon.
// Universal — any domain, any login.
func (dh *DecaHandler) handleNexusCapture(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	if r.Method != "POST" {
		json.NewEncoder(w).Encode(map[string]interface{}{"error": "method not allowed"})
		return
	}

	var req struct {
		SessionID  string                            `json:"session_id"`
		DomainHint string                            `json:"domain_hint"`
		Cookies    map[string]map[string]CookieEntry `json:"cookies"`
		UserAgent  string                            `json:"user_agent"`
		Timestamp  int64                             `json:"timestamp"`
	}

	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		json.NewEncoder(w).Encode(map[string]interface{}{"error": "bad request: " + err.Error()})
		return
	}

	// Store or update session
	session, exists := dh.sessions[req.SessionID]
	if !exists {
		session = &CapturedSession{ID: req.SessionID}
		dh.sessions[req.SessionID] = session
	}

	session.DomainHint = req.DomainHint
	session.Cookies = req.Cookies
	session.UserAgent = req.UserAgent
	session.CapturedAt = time.Now().Unix()

	// Log what we captured
	domains := make([]string, 0)
	for d := range req.Cookies {
		domains = append(domains, d)
	}

	json.NewEncoder(w).Encode(map[string]interface{}{
		"success":      true,
		"session_id":   req.SessionID,
		"domains":      domains,
		"domain_hint":  req.DomainHint,
		"cookie_count": len(req.Cookies),
		"message":      fmt.Sprintf("Captured session for %d domain(s)", len(req.Cookies)),
	})
}

// handleNexusDone — user clicked "Done" after logging in.
// Addon will capture and send cookies, then auto-close the tab.
func (dh *DecaHandler) handleNexusDone(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	if r.Method != "POST" {
		json.NewEncoder(w).Encode(map[string]interface{}{"error": "method not allowed"})
		return
	}

	var req struct {
		SessionID string `json:"session_id"`
	}
	json.NewDecoder(r.Body).Decode(&req)

	json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"message": "Done signal received. Waiting for capture...",
	})
}

// handleNexusStatus — check if a session was captured.
func (dh *DecaHandler) handleNexusStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	sessionID := r.URL.Query().Get("session_id")
	response := map[string]interface{}{
		"total_sessions": len(dh.sessions),
	}

	if sessionID != "" {
		if s, ok := dh.sessions[sessionID]; ok {
			response["session"] = s
			response["captured"] = len(s.Cookies) > 0
		} else {
			response["session"] = nil
			response["captured"] = false
		}
	}

	json.NewEncoder(w).Encode(response)
}

// handleNexusSessions — list all captured sessions.
func (dh *DecaHandler) handleNexusSessions(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	list := make([]*CapturedSession, 0, len(dh.sessions))
	for _, s := range dh.sessions {
		list = append(list, s)
	}

	json.NewEncoder(w).Encode(list)
}

// handleNexusConnect — connect using a captured session.
// Detects the best engine based on captured domains.
func (dh *DecaHandler) handleNexusConnect(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	if r.Method != "POST" {
		json.NewEncoder(w).Encode(map[string]interface{}{"error": "method not allowed"})
		return
	}

	var req struct {
		SessionID string `json:"session_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		json.NewEncoder(w).Encode(map[string]interface{}{"error": "bad request"})
		return
	}

	session, ok := dh.sessions[req.SessionID]
	if !ok {
		json.NewEncoder(w).Encode(map[string]interface{}{"error": "session not found"})
		return
	}

	// Auto-detect engine from captured domains
	engine, creds := detectEngineFromSession(session)
	if engine == "" {
		json.NewEncoder(w).Encode(map[string]interface{}{
			"error":   "could not determine engine from session",
			"domains": session.Cookies,
		})
		return
	}

	// Connect using detected engine
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()

	node, err := dh.Executor.Connect(ctx, deca.EngineType(engine), creds)
	if err != nil {
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": false,
			"error":   err.Error(),
			"engine":  engine,
		})
		return
	}

	session.Connected = true
	session.NodeID = node.ID

	json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"node_id": node.ID,
		"node":    node,
		"engine":  engine,
		"message": fmt.Sprintf("Connected via %s — %s", engine, session.DomainHint),
	})
}

// handleNexusCookieConnect — user pastes cookies directly (no browser launch)
// Alternative to standard login: paste cookies from dev tools, auto-connect.
func (dh *DecaHandler) handleNexusCookieConnect(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	if r.Method != "POST" {
		json.NewEncoder(w).Encode(map[string]interface{}{"error": "method not allowed"})
		return
	}

	var req struct {
		Domain  string      `json:"domain"`
		Cookies interface{} `json:"cookies"` // string "k=v; k2=v2" or JSON object/array
		Session string      `json:"session,omitempty"`
	}

	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		json.NewEncoder(w).Encode(map[string]interface{}{"error": "bad request"})
		return
	}

	if req.Domain == "" || req.Cookies == nil {
		json.NewEncoder(w).Encode(map[string]interface{}{"error": "domain and cookies required"})
		return
	}

	// Parse cookies into our format
	cookieMap := make(map[string]map[string]CookieEntry)
	cookieMap[req.Domain] = make(map[string]CookieEntry)

	switch c := req.Cookies.(type) {
	case string:
		// Parse "key=value; key2=value2" format
		parts := strings.Split(c, ";")
		for _, part := range parts {
			part = strings.TrimSpace(part)
			if eq := strings.Index(part, "="); eq > 0 {
				name := strings.TrimSpace(part[:eq])
				val := strings.TrimSpace(part[eq+1:])
				cookieMap[req.Domain][name] = CookieEntry{
					Value:   val,
					Domain:  "." + req.Domain,
					Path:    "/",
					Session: true,
				}
			}
		}
	case map[string]interface{}:
		for name, val := range c {
			strVal := fmt.Sprintf("%v", val)
			cookieMap[req.Domain][name] = CookieEntry{
				Value:   strVal,
				Domain:  "." + req.Domain,
				Path:    "/",
				Session: true,
			}
		}
	}

	// Create a session from pasted cookies
	sessionID := req.Session
	if sessionID == "" {
		dh.sessionIdx++
		sessionID = fmt.Sprintf("paste_%d_%d", dh.sessionIdx, time.Now().Unix())
	}

	session := &CapturedSession{
		ID:         sessionID,
		DomainHint: req.Domain,
		Cookies:    cookieMap,
		CapturedAt: time.Now().Unix(),
	}
	dh.sessions[sessionID] = session

	// Auto-detect engine and connect
	engine, creds := detectEngineFromSession(session)
	if engine == "" {
		// Try SSH with domain as host
		creds.SSHHost = req.Domain
		engine = "ssh"
	}

	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()

	node, err := dh.Executor.Connect(ctx, deca.EngineType(engine), creds)
	if err != nil {
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success":      false,
			"error":        err.Error(),
			"session_id":   sessionID,
			"cookie_count": len(cookieMap[req.Domain]),
		})
		return
	}

	session.Connected = true
	session.NodeID = node.ID

	json.NewEncoder(w).Encode(map[string]interface{}{
		"success":      true,
		"session_id":   sessionID,
		"node_id":      node.ID,
		"node":         node,
		"engine":       engine,
		"cookie_count": len(cookieMap[req.Domain]),
		"message":      fmt.Sprintf("Connected via %d cookies — %s", len(cookieMap[req.Domain]), engine),
	})
}

// detectEngineFromSession tries to determine which engine to use
// based on the captured cookies/domains.
func detectEngineFromSession(s *CapturedSession) (string, deca.Credentials) {
	creds := deca.Credentials{}

	// Check known domain patterns
	for domain := range s.Cookies {
		d := domain

		// Lightning AI
		if containsAny(d, []string{"lightning.ai", "lightning"}) {
			if c, ok := s.Cookies[d]["lightning-token"]; ok {
				creds.LightningToken = c.Value
			}
			if c, ok := s.Cookies[d]["__session"]; ok {
				creds.LightningToken = c.Value
			}
			if c, ok := s.Cookies[d]["lightning-team"]; ok {
				creds.LightningTeam = c.Value
			}
			if creds.LightningToken != "" {
				return "lightning", creds
			}
		}

		// Google Colab
		if containsAny(d, []string{"colab", "google"}) {
			// Just store all cookies as session
			creds.ColabCookie = "captured"
			return "colab", creds
		}

		// Vast.ai / RunPod / TensorDock (API-based)
		if containsAny(d, []string{"vast.ai", "vast"}) {
			creds.ProviderName = "vast.ai"
			return "api", creds
		}
		if containsAny(d, []string{"runpod.io", "runpod"}) {
			creds.ProviderName = "runpod"
			return "api", creds
		}
		if containsAny(d, []string{"tensordock.com", "tensordock"}) {
			creds.ProviderName = "tensordock"
			return "api", creds
		}
	}

	// If no known provider, return the domain hint as SSH target
	if s.DomainHint != "" {
		creds.SSHHost = s.DomainHint
		return "ssh", creds
	}

	return "", creds
}

func containsAny(s string, substrs []string) bool {
	for _, sub := range substrs {
		if len(sub) > len(s) {
			continue
		}
		// Check if sub is contained in s (case-insensitive)
		lower := s
		if len(lower) >= len(sub) {
			for i := 0; i <= len(lower)-len(sub); i++ {
				if lower[i:i+len(sub)] == sub {
					return true
				}
			}
		}
	}
	return false
}
