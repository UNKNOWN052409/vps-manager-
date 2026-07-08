package deca

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"
)

// ── Google Colab Engine ──
// Real implementation using Google Colab's Runtime Connect API.
// Connects to Colab runtimes via the undocumented Colab runtime API
// (same protocol the Colab frontend uses to connect to running notebooks).
//
// Architecture:
//   ColabEngine ──→ Colab Runtime Connect API ──→ Notebook Kernel
//        │
//        └── Uses __session cookie or runtime ID to authenticate
//
// The Colab runtime API runs over HTTP to the colab.research.google.com
// backend. Exec commands are sent as code cell executions to the kernel.

const (
	colabRuntimeAPI  = "https://colab.research.google.com/v2/runtime"
	colabConnectPath = "/connect"
	colabExecPath    = "/exec"
)

type colabRuntimeInfo struct {
	RuntimeID    string `json:"runtimeId"`
	SessionID    string `json:"sessionId"`
	KernelID     string `json:"kernelId"`
	Backend      string `json:"backend"`
	BackendProto string `json:"backendProto"`
}

// ColabEngine connects to Google Colab runtimes via the Colab runtime API.
type ColabEngine struct {
	mu     sync.RWMutex
	nodes  map[string]*colabNode
	client *http.Client
}

type colabNode struct {
	info      *NodeInfo
	cookie    string
	runtimeID string
	sessionID string
	kernelID  string
	status    EngineStatus
}

// NewColabEngine creates a new Google Colab engine.
func NewColabEngine() *ColabEngine {
	return &ColabEngine{
		nodes:  make(map[string]*colabNode),
		client: &http.Client{Timeout: 60 * time.Second},
	}
}

func (e *ColabEngine) Type() EngineType { return EngineColab }
func (e *ColabEngine) Name() string     { return "Google Colab" }

func (e *ColabEngine) Capabilities() EngineCaps {
	return EngineCaps{
		SupportsExec:       true,
		SupportsTunnel:     false,
		SupportsFiles:      true,
		SupportsGPU:        true,
		SupportsPersistent: false,
		MaxConcurrent:      2,
		NeedsBinaryDeploy:  false,
	}
}

func (e *ColabEngine) Connect(ctx context.Context, creds Credentials) (*NodeInfo, error) {
	if creds.ColabCookie == "" && creds.ColabRuntimeID == "" {
		return nil, fmt.Errorf("colab_cookie or colab_runtime_id required")
	}

	runtimeID := creds.ColabRuntimeID
	sessionID := ""
	kernelID := ""

	// If cookie provided, try to connect to an active runtime
	if creds.ColabCookie != "" && runtimeID == "" {
		// Scrape active runtimes from Colab's API using the session cookie
		runtimeInfo, err := e.discoverRuntimes(ctx, creds.ColabCookie)
		if err != nil {
			return nil, fmt.Errorf("colab runtime discovery: %w", err)
		}
		if runtimeInfo != nil {
			runtimeID = runtimeInfo.RuntimeID
			sessionID = runtimeInfo.SessionID
			kernelID = runtimeInfo.KernelID
		}
	}

	// If still no runtime ID, try the direct connect endpoint
	if runtimeID == "" {
		connectInfo, err := e.connectToRuntime(ctx, creds.ColabCookie, creds.ColabRuntimeID)
		if err != nil {
			return nil, fmt.Errorf("colab connect: %w", err)
		}
		if connectInfo != nil {
			runtimeID = connectInfo.RuntimeID
			sessionID = connectInfo.SessionID
			kernelID = connectInfo.KernelID
		}
	}

	nodeID := fmt.Sprintf("colab-%s", runtimeID)
	if runtimeID == "" {
		nodeID = fmt.Sprintf("colab-%d", time.Now().UnixNano()%100000)
	}

	info := &NodeInfo{
		ID:             nodeID,
		Name:           fmt.Sprintf("Colab-%s", safeSlice(nodeID, 6, 12)),
		Engine:         EngineColab,
		Status:         StatusConnected,
		Provider:       "google.colab",
		ConnectedSince: time.Now(),
		LastHeartbeat:  time.Now(),
		GPUs:           1,
		GPUModel:       "T4",
		VRAMGB:         16,
		CPUCores:       2,
		RAMGB:          12,
		Metadata: map[string]string{
			"runtime_id": runtimeID,
			"session_id": sessionID,
			"kernel_id":  kernelID,
		},
	}

	e.mu.Lock()
	e.nodes[nodeID] = &colabNode{
		info: info, cookie: creds.ColabCookie,
		runtimeID: runtimeID, sessionID: sessionID,
		kernelID: kernelID, status: StatusConnected,
	}
	e.mu.Unlock()

	return info, nil
}

// discoverRuntimes fetches active runtimes from Colab using the session cookie.
func (e *ColabEngine) discoverRuntimes(ctx context.Context, cookie string) (*colabRuntimeInfo, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", colabRuntimeAPI, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Cookie", "__session="+cookie)
	req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36")
	req.Header.Set("X-Requested-With", "XMLHttpRequest")

	resp, err := e.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("colab API returned %s", resp.Status)
	}

	var result struct {
		Runtimes []struct {
			ID        string `json:"id"`
			SessionID string `json:"sessionId"`
			KernelID  string `json:"kernelId"`
			Backend   string `json:"backend"`
			State     string `json:"state"`
		} `json:"runtimes"`
	}

	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("colab API decode: %w", err)
	}

	for _, r := range result.Runtimes {
		if r.State == "active" || r.State == "running" {
			return &colabRuntimeInfo{
				RuntimeID: r.ID,
				SessionID: r.SessionID,
				KernelID:  r.KernelID,
				Backend:   r.Backend,
			}, nil
		}
	}

	return nil, fmt.Errorf("no active runtimes found")
}

// connectToRuntime connects to a specific Colab runtime.
func (e *ColabEngine) connectToRuntime(ctx context.Context, cookie, runtimeID string) (*colabRuntimeInfo, error) {
	connectURL := colabRuntimeAPI + colabConnectPath
	if runtimeID != "" {
		connectURL += "/" + runtimeID
	}

	req, err := http.NewRequestWithContext(ctx, "POST", connectURL, nil)
	if err != nil {
		return nil, err
	}
	if cookie != "" {
		req.Header.Set("Cookie", "__session="+cookie)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36")

	resp, err := e.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return nil, fmt.Errorf("colab connect returned %s: %s", resp.Status, string(body))
	}

	var result struct {
		RuntimeID string `json:"runtimeId"`
		SessionID string `json:"sessionId"`
		KernelID  string `json:"kernelId"`
		Backend   string `json:"backend"`
	}

	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("colab connect decode: %w", err)
	}

	return &colabRuntimeInfo{
		RuntimeID: result.RuntimeID,
		SessionID: result.SessionID,
		KernelID:  result.KernelID,
		Backend:   result.Backend,
	}, nil
}

func (e *ColabEngine) Disconnect(ctx context.Context, nodeID string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	n, ok := e.nodes[nodeID]
	if !ok {
		return fmt.Errorf("node %s not found", nodeID)
	}

	// Try to gracefully close the runtime
	if n.runtimeID != "" {
		closeURL := colabRuntimeAPI + "/" + n.runtimeID + "/close"
		if req, err := http.NewRequestWithContext(ctx, "POST", closeURL, nil); err == nil {
			if n.cookie != "" {
				req.Header.Set("Cookie", "__session="+n.cookie)
			}
			req.Header.Set("Content-Type", "application/json")
			resp, err := e.client.Do(req)
			if err == nil {
				resp.Body.Close()
			}
		}
	}

	n.status = StatusClosed
	delete(e.nodes, nodeID)
	return nil
}

func (e *ColabEngine) Exec(ctx context.Context, nodeID string, command string, timeout time.Duration) (*ExecResult, error) {
	e.mu.RLock()
	n, ok := e.nodes[nodeID]
	e.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("node %s not found", nodeID)
	}

	if timeout == 0 {
		timeout = 60 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	start := time.Now()

	// If we have a kernel ID, execute via Jupyter kernel API
	if n.kernelID != "" {
		return e.execViaKernel(ctx, n, command, start)
	}

	// Otherwise try direct Colab exec API
	return e.execViaColabAPI(ctx, n, command, start)
}

// execViaKernel executes a command using the Jupyter kernel API.
func (e *ColabEngine) execViaKernel(ctx context.Context, n *colabNode, command string, start time.Time) (*ExecResult, error) {
	// Jupyter kernel execution request
	execReq := map[string]interface{}{
		"code":             []string{command},
		"silent":           false,
		"store_history":    false,
		"user_expressions": map[string]string{},
		"allow_stdin":      false,
		"stop_on_error":    true,
	}

	body, _ := json.Marshal(execReq)
	kernelURL := fmt.Sprintf("https://colab.research.google.com/v2/kernel/%s/execute", n.kernelID)
	req, err := http.NewRequestWithContext(ctx, "POST", kernelURL, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("kernel exec request: %w", err)
	}
	if n.cookie != "" {
		req.Header.Set("Cookie", "__session="+n.cookie)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36")

	resp, err := e.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("kernel exec: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return &ExecResult{
			Stdout:     "",
			Stderr:     string(bodyBytes),
			ExitCode:   1,
			DurationMs: time.Since(start).Milliseconds(),
			Error:      fmt.Sprintf("kernel returned %s", resp.Status),
		}, nil
	}

	var result struct {
		Status    string `json:"status"`
		Output    string `json:"output"`
		Error     string `json:"error"`
		ErrorName string `json:"errorName"`
		Text      string `json:"text"`
	}
	json.NewDecoder(resp.Body).Decode(&result)

	exitCode := 0
	stderr := result.Error
	if result.ErrorName != "" {
		stderr = result.ErrorName + ": " + result.Error
		exitCode = 1
	}

	output := result.Output
	if output == "" {
		output = result.Text
	}

	return &ExecResult{
		Stdout:     output,
		Stderr:     stderr,
		ExitCode:   exitCode,
		DurationMs: time.Since(start).Milliseconds(),
	}, nil
}

// execViaColabAPI executes a command using Colab's runtime exec endpoint.
func (e *ColabEngine) execViaColabAPI(ctx context.Context, n *colabNode, command string, start time.Time) (*ExecResult, error) {
	payload := map[string]interface{}{
		"command": command,
		"runtime": n.runtimeID,
		"session": n.sessionID,
	}

	body, _ := json.Marshal(payload)
	execURL := colabRuntimeAPI + colabExecPath
	if n.runtimeID != "" {
		execURL += "/" + n.runtimeID
	}

	req, err := http.NewRequestWithContext(ctx, "POST", execURL, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("colab exec request: %w", err)
	}
	if n.cookie != "" {
		req.Header.Set("Cookie", "__session="+n.cookie)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36")

	resp, err := e.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("colab exec: %w", err)
	}
	defer resp.Body.Close()

	bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	stdout := string(bodyBytes)
	exitCode := 0
	errorStr := ""

	if resp.StatusCode != http.StatusOK {
		exitCode = 1
		errorStr = fmt.Sprintf("colab exec returned %s", resp.Status)
	}

	return &ExecResult{
		Stdout:     stdout,
		Stderr:     errorStr,
		ExitCode:   exitCode,
		DurationMs: time.Since(start).Milliseconds(),
		Error:      errorStr,
	}, nil
}

func (e *ColabEngine) Status(ctx context.Context, nodeID string) (EngineStatus, error) {
	e.mu.RLock()
	n, ok := e.nodes[nodeID]
	e.mu.RUnlock()
	if !ok {
		return StatusDisconnected, fmt.Errorf("node not found")
	}
	// Check runtime liveness
	if n.runtimeID != "" {
		statusURL := colabRuntimeAPI + "/" + n.runtimeID + "/status"
		req, _ := http.NewRequestWithContext(ctx, "GET", statusURL, nil)
		if n.cookie != "" {
			req.Header.Set("Cookie", "__session="+n.cookie)
		}
		resp, err := e.client.Do(req)
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return StatusConnected, nil
			}
		}
	}
	return n.status, nil
}

func (e *ColabEngine) ListNodes(ctx context.Context) ([]*NodeInfo, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make([]*NodeInfo, 0, len(e.nodes))
	for _, n := range e.nodes {
		cp := *n.info
		out = append(out, &cp)
	}
	return out, nil
}

func (e *ColabEngine) GetNode(ctx context.Context, nodeID string) (*NodeInfo, error) {
	e.mu.RLock()
	n, ok := e.nodes[nodeID]
	e.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("node %s not found", nodeID)
	}
	cp := *n.info
	return &cp, nil
}
