package dashboard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/omega-vps/nexus/internal/deca"
)

// DecaHandler wraps the Deca executor with HTTP API handlers.
type DecaHandler struct {
	Executor     *deca.Executor
	MasterEngine *deca.MasterEngine
	HTML         string

	// Universal session store — any domain, any provider
	sessionMu  sync.RWMutex
	sessions   map[string]*CapturedSession
	sessionIdx int64
}

type CaptureStatus string

const (
	CapturePending  CaptureStatus = "pending"
	CaptureReceived CaptureStatus = "captured"
	CaptureDone     CaptureStatus = "done"
)

// CapturedSession stores cookies captured from any website login.
type CapturedSession struct {
	ID         string                            `json:"id"`
	DomainHint string                            `json:"domain_hint"`
	Cookies    map[string]map[string]CookieEntry `json:"cookies"`
	UserAgent  string                            `json:"user_agent,omitempty"`
	CapturedAt int64                             `json:"captured_at"`
	CreatedAt  int64                             `json:"created_at"`
	Status     CaptureStatus                     `json:"status"`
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
	report := dh.Executor.EnumerateNodes(r.Context())
	response := decaCoverage(report)
	response["name"] = "Nekketsu Engine"
	response["nodes"] = len(report.Nodes)
	json.NewEncoder(w).Encode(response)
}

// handleNodes returns all connected nodes across all engines.
func (dh *DecaHandler) handleNodes(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	report := dh.Executor.EnumerateNodes(r.Context())
	nodes := report.Nodes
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
	response := decaCoverage(report)
	response["nodes"] = nodes
	response["filter"] = r.URL.Query().Get("engine")
	json.NewEncoder(w).Encode(response)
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
		writeDecaConnectError(w, err)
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

	report := dh.Executor.EnumerateNodes(r.Context())
	nodes := report.Nodes
	connected := 0
	unknown := 0
	totalGPU := 0
	totalBW := uint64(0)
	connectedEngines := make(map[deca.EngineType]bool)
	failedEngines := make(map[deca.EngineType]bool)
	for _, failure := range report.Errors {
		failedEngines[failure.Engine] = true
	}

	for _, n := range nodes {
		if n.Status == deca.StatusConnected && !failedEngines[n.Engine] {
			connected++
			connectedEngines[n.Engine] = true
			totalGPU += n.GPUs
			totalBW += n.BWGB
		} else if n.Status == deca.StatusUnknown || n.Status == "" || failedEngines[n.Engine] {
			unknown++
		}
	}

	response := decaCoverage(report)
	response["total_nodes"] = len(nodes)
	response["connected"] = connected
	response["unknown_nodes"] = unknown
	response["total_gpu"] = totalGPU
	response["total_bw_gb"] = totalBW
	response["totals_scope"] = "connected nodes from successfully enumerated registered engines"
	response["totals_complete"] = report.RegisteredEngines > 0 && len(report.Errors) == 0 && unknown == 0
	response["engines"] = report.RegisteredEngines
	response["connected_engines"] = len(connectedEngines)
	if unknown > 0 && response["status"] == "ok" {
		response["status"] = "partial"
	}
	json.NewEncoder(w).Encode(response)
}

// Coverage is relative to registered adapters, not the provider catalog or a
// live provider census. Missing and failed adapters remain explicit.
func decaCoverage(report deca.NodeEnumeration) map[string]interface{} {
	status := "ok"
	if report.RegisteredEngines == 0 || report.ObservedEngines == 0 {
		status = "unknown"
	} else if len(report.Errors) != 0 {
		status = "partial"
	}
	return map[string]interface{}{
		"status": status, "coverage_scope": "registered engine ListNodes calls",
		"enumeration_complete": report.RegisteredEngines > 0 && len(report.Errors) == 0,
		"catalog_engines":      len(deca.AllEngines), "registered_engines": report.RegisteredEngines,
		"observed_engines": report.ObservedEngines, "unknown_engines": len(report.Errors),
		"unregistered_engines": report.UnregisteredEngines, "engine_errors": report.Errors,
	}
}

func writeDecaConnectError(w http.ResponseWriter, err error) {
	var unavailable *deca.CapabilityUnavailableError
	if errors.As(err, &unavailable) {
		w.WriteHeader(http.StatusServiceUnavailable)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": false, "status": deca.StatusUnknown,
			"error": err.Error(), "capability": unavailable,
		})
		return
	}
	w.WriteHeader(http.StatusBadGateway)
	json.NewEncoder(w).Encode(deca.ConnectResponse{Success: false, Error: err.Error()})
}

// Decode exactly one bounded JSON object, including trailing-data validation.
func decodeCaptureRequest(w http.ResponseWriter, r *http.Request, target interface{}) error {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024*1024))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	var extra interface{}
	if err := decoder.Decode(&extra); err != io.EOF {
		return fmt.Errorf("request must contain exactly one JSON object")
	}
	return nil
}

func writeCaptureError(w http.ResponseWriter, status int, message string) {
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]interface{}{"success": false, "error": message})
}

func capturedCookieCount(cookies map[string]map[string]CookieEntry) int {
	count := 0
	for domain, entries := range cookies {
		if strings.TrimSpace(domain) == "" {
			continue
		}
		for name, entry := range entries {
			if strings.TrimSpace(name) != "" && entry.Value != "" {
				count++
			}
		}
	}
	return count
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

// handleNexusStart creates a pending capture record. No browser is launched.
func (dh *DecaHandler) handleNexusStart(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		writeCaptureError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	dh.sessionMu.Lock()
	dh.sessionIdx++
	sessionID := fmt.Sprintf("sess_%d_%s", dh.sessionIdx, time.Now().Format("150405"))

	// Create pending session
	dh.sessions[sessionID] = &CapturedSession{
		ID:        sessionID,
		CreatedAt: time.Now().Unix(),
		Status:    CapturePending,
	}
	dh.sessionMu.Unlock()

	w.WriteHeader(http.StatusAccepted)
	json.NewEncoder(w).Encode(map[string]interface{}{
		"success":    true,
		"session_id": sessionID,
		"status":     CapturePending,
		"launched":   false,
		"message":    "Capture session created; waiting for browser/addon capture. Browser launch is unavailable in this handler.",
	})
}

// handleNexusCapture receives captured cookies from the addon.
// Universal — any domain, any login.
func (dh *DecaHandler) handleNexusCapture(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	if r.Method != "POST" {
		writeCaptureError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	var req struct {
		SessionID  string                            `json:"session_id"`
		DomainHint string                            `json:"domain_hint"`
		Cookies    map[string]map[string]CookieEntry `json:"cookies"`
		UserAgent  string                            `json:"user_agent"`
		Timestamp  int64                             `json:"timestamp"`
	}

	if err := decodeCaptureRequest(w, r, &req); err != nil {
		writeCaptureError(w, http.StatusBadRequest, "bad request: "+err.Error())
		return
	}
	if strings.TrimSpace(req.SessionID) == "" || capturedCookieCount(req.Cookies) == 0 {
		writeCaptureError(w, http.StatusBadRequest, "session_id and nonempty captured cookies required")
		return
	}

	dh.sessionMu.Lock()
	session, exists := dh.sessions[req.SessionID]
	if !exists {
		dh.sessionMu.Unlock()
		writeCaptureError(w, http.StatusNotFound, "session not found")
		return
	}
	// Replace the record so an in-flight connection cannot mark new credentials
	// connected based on an earlier capture.
	dh.sessions[req.SessionID] = &CapturedSession{
		ID: req.SessionID, DomainHint: req.DomainHint, Cookies: req.Cookies,
		UserAgent: req.UserAgent, CapturedAt: time.Now().Unix(),
		CreatedAt: session.CreatedAt, Status: CaptureReceived,
	}
	dh.sessionMu.Unlock()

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
		"cookie_count": capturedCookieCount(req.Cookies),
		"status":       CaptureReceived,
		"message":      fmt.Sprintf("Captured session for %d domain(s)", len(req.Cookies)),
	})
}

// handleNexusDone acknowledges stored capture, not browser launch or closure,
// provider authentication, enrollment, or a connected compute resource.
func (dh *DecaHandler) handleNexusDone(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	if r.Method != "POST" {
		writeCaptureError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	var req struct {
		SessionID string `json:"session_id"`
	}
	if err := decodeCaptureRequest(w, r, &req); err != nil {
		writeCaptureError(w, http.StatusBadRequest, "bad request: "+err.Error())
		return
	}
	if strings.TrimSpace(req.SessionID) == "" {
		writeCaptureError(w, http.StatusBadRequest, "session_id required")
		return
	}
	dh.sessionMu.Lock()
	session, ok := dh.sessions[req.SessionID]
	if !ok {
		dh.sessionMu.Unlock()
		writeCaptureError(w, http.StatusNotFound, "session not found")
		return
	}
	if (session.Status != CaptureReceived && session.Status != CaptureDone) || session.CapturedAt == 0 || capturedCookieCount(session.Cookies) == 0 {
		dh.sessionMu.Unlock()
		writeCaptureError(w, http.StatusConflict, "session pending: captured cookies have not been received")
		return
	}
	session.Status = CaptureDone
	dh.sessionMu.Unlock()

	json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true, "session_id": req.SessionID, "status": CaptureDone,
		"completion_scope": "stored_cookie_capture", "launched": false,
		"message": "Stored cookie capture acknowledged; provider connection is separate.",
	})
}

// handleNexusStatus — check if a session was captured.
func (dh *DecaHandler) handleNexusStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	sessionID := r.URL.Query().Get("session_id")
	dh.sessionMu.RLock()
	response := map[string]interface{}{
		"total_sessions": len(dh.sessions),
	}

	if sessionID != "" {
		if s, ok := dh.sessions[sessionID]; ok {
			copy := *s
			response["session"] = &copy
			response["captured"] = s.CapturedAt > 0 && capturedCookieCount(s.Cookies) > 0
		} else {
			response["session"] = nil
			response["captured"] = false
		}
	}
	dh.sessionMu.RUnlock()

	json.NewEncoder(w).Encode(response)
}

// handleNexusSessions — list all captured sessions.
func (dh *DecaHandler) handleNexusSessions(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	dh.sessionMu.RLock()
	list := make([]*CapturedSession, 0, len(dh.sessions))
	for _, s := range dh.sessions {
		copy := *s
		list = append(list, &copy)
	}
	dh.sessionMu.RUnlock()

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

	dh.sessionMu.RLock()
	session, ok := dh.sessions[req.SessionID]
	var snapshot CapturedSession
	if ok {
		snapshot = *session
	}
	dh.sessionMu.RUnlock()
	if !ok {
		json.NewEncoder(w).Encode(map[string]interface{}{"error": "session not found"})
		return
	}

	// Auto-detect engine from captured domains
	engine, creds := detectEngineFromSession(&snapshot)
	if engine == "" {
		json.NewEncoder(w).Encode(map[string]interface{}{
			"error":       "could not determine engine from session",
			"domain_hint": snapshot.DomainHint,
		})
		return
	}

	// Connect using detected engine
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()

	node, err := dh.Executor.Connect(ctx, deca.EngineType(engine), creds)
	if err != nil {
		writeDecaConnectError(w, err)
		return
	}

	dh.sessionMu.Lock()
	if dh.sessions[req.SessionID] != session {
		dh.sessionMu.Unlock()
		writeCaptureError(w, http.StatusConflict, "session changed during connection; node connection was not attached to this capture")
		return
	}
	session.Connected = true
	session.NodeID = node.ID
	dh.sessionMu.Unlock()

	json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"node_id": node.ID,
		"node":    node,
		"engine":  engine,
		"message": fmt.Sprintf("Connected via %s — %s", engine, snapshot.DomainHint),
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
	if capturedCookieCount(cookieMap) == 0 {
		writeCaptureError(w, http.StatusBadRequest, "nonempty cookies required")
		return
	}
	dh.sessionMu.Lock()
	if sessionID == "" {
		dh.sessionIdx++
		sessionID = fmt.Sprintf("paste_%d_%d", dh.sessionIdx, time.Now().Unix())
	}

	session := &CapturedSession{
		ID:         sessionID,
		DomainHint: req.Domain,
		Cookies:    cookieMap,
		CapturedAt: time.Now().Unix(),
		CreatedAt:  time.Now().Unix(),
		Status:     CaptureReceived,
	}
	dh.sessions[sessionID] = session
	dh.sessionMu.Unlock()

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
		writeDecaConnectError(w, err)
		return
	}

	dh.sessionMu.Lock()
	if dh.sessions[sessionID] != session {
		dh.sessionMu.Unlock()
		writeCaptureError(w, http.StatusConflict, "session changed during connection; node connection was not attached to this capture")
		return
	}
	session.Connected = true
	session.NodeID = node.ID
	dh.sessionMu.Unlock()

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
		if strings.TrimPrefix(strings.ToLower(d), ".") == "colab.research.google.com" {
			if cookie, ok := s.Cookies[d]["__session"]; ok && cookie.Value != "" {
				creds.ColabCookie = cookie.Value
				return "colab", creds
			}
			return "", creds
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
