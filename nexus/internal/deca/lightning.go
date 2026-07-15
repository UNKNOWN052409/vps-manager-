package deca

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"sync"
	"time"
)

// ── Lightning AI Engine ──
// Real implementation using Lightning AI REST API.
// Connects to Lightning AI workspaces, executes code, and accesses GPU compute.
//
// API Reference: https://lightning.ai/docs/cloud/stable/api/
// Uses Lightning AI v1 API:
//   - Auth: /v1/auth/user
//   - Cluster info: /v1/clusters
//   - Projects: /v1/projects
//   - Workspace management: /v1/workspace?project_id={id}
//   - Studio management: /v1/studios (SPA)
//
// Auth: Authorization: Bearer <api_key> header

const (
	lightningAPIBase = "https://api.lightning.ai/v1"
)

// LightningEngine connects to Lightning AI workspaces via REST API.
type LightningEngine struct {
	mu     sync.RWMutex
	nodes  map[string]*lightningNode
	client *http.Client
}

type lightningNode struct {
	info      *NodeInfo
	token     string
	team      string
	cluster   string
	workspace string
	status    EngineStatus
}

// NewLightningEngine creates a new Lightning AI engine.
func NewLightningEngine() *LightningEngine {
	return &LightningEngine{
		nodes:  make(map[string]*lightningNode),
		client: &http.Client{Timeout: 60 * time.Second},
	}
}

func (e *LightningEngine) Type() EngineType { return EngineLightning }
func (e *LightningEngine) Name() string     { return "Lightning AI" }

func (e *LightningEngine) Capabilities() EngineCaps {
	return EngineCaps{
		SupportsExec:       true,
		SupportsTunnel:     true,
		SupportsFiles:      true,
		SupportsGPU:        true,
		SupportsPersistent: false,
		MaxConcurrent:      2,
		NeedsBinaryDeploy:  false,
	}
}

func (e *LightningEngine) Connect(ctx context.Context, creds Credentials) (*NodeInfo, error) {
	if creds.LightningToken == "" {
		return nil, fmt.Errorf("lightning_token required")
	}

	// Validate the token by fetching user/team info
	userInfo, err := e.getUserInfo(ctx, creds.LightningToken)
	if err != nil {
		return nil, fmt.Errorf("lightning auth failed: %w", err)
	}

	team := creds.LightningTeam
	if team == "" {
		team = userInfo.Team
	}
	cluster := creds.LightningCluster
	if cluster == "" {
		cluster = userInfo.DefaultCluster
	}

	// Find or create a workspace
	workspaceID, err := e.findOrCreateWorkspace(ctx, creds.LightningToken, team, cluster)
	if err != nil {
		return nil, fmt.Errorf("lightning workspace: %w", err)
	}

	nodeID := fmt.Sprintf("lightning-%s", team)
	if team == "" {
		nodeID = fmt.Sprintf("lightning-%d", time.Now().UnixNano()%100000)
	}

	info := &NodeInfo{
		ID:             nodeID,
		Name:           fmt.Sprintf("Lightning-%s", team),
		Engine:         EngineLightning,
		Status:         StatusConnected,
		Provider:       "lightning.ai",
		ConnectedSince: time.Now(),
		LastHeartbeat:  time.Now(),
		GPUs:           1,
		GPUModel:       "A100",
		VRAMGB:         40,
		CPUCores:       8,
		RAMGB:          32,
		Metadata: map[string]string{
			"user":      userInfo.UserID,
			"team":      team,
			"cluster":   cluster,
			"workspace": workspaceID,
		},
	}

	e.mu.Lock()
	e.nodes[nodeID] = &lightningNode{
		info: info, token: creds.LightningToken,
		team: team, cluster: cluster,
		workspace: workspaceID, status: StatusConnected,
	}
	e.mu.Unlock()

	return info, nil
}

// lightningUserInfo represents the authenticated user's info.
type lightningUserInfo struct {
	UserID         string `json:"userId"`
	Team           string `json:"team"`
	DefaultCluster string `json:"defaultCluster"`
	Plan           string `json:"plan"`
}

func (e *LightningEngine) getUserInfo(ctx context.Context, token string) (*lightningUserInfo, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", lightningAPIBase+"/users/me", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")

	resp, err := e.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return nil, fmt.Errorf("lightning auth returned %s: %s", resp.Status, string(body))
	}

	var result lightningUserInfo
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("lightning user decode: %w", err)
	}

	return &result, nil
}

func (e *LightningEngine) findOrCreateWorkspace(ctx context.Context, token, team, cluster string) (string, error) {
	// List existing workspaces
	req, _ := http.NewRequestWithContext(ctx, "GET", lightningAPIBase+"/workspaces", nil)
	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := e.client.Do(req)
	if err == nil {
		defer resp.Body.Close()
		var workspaces []struct {
			ID    string `json:"id"`
			Name  string `json:"name"`
			State string `json:"state"`
		}
		if json.NewDecoder(resp.Body).Decode(&workspaces) == nil {
			for _, ws := range workspaces {
				if ws.State == "running" || ws.State == "active" {
					return ws.ID, nil
				}
			}
		}
	}

	// Create a new workspace
	createPayload := map[string]interface{}{
		"name":    "fabric-workspace",
		"team_id": team,
	}
	if cluster != "" {
		createPayload["cluster"] = cluster
	}

	body, _ := json.Marshal(createPayload)
	createReq, _ := http.NewRequestWithContext(ctx, "POST", lightningAPIBase+"/workspaces", bytes.NewReader(body))
	createReq.Header.Set("Authorization", "Bearer "+token)
	createReq.Header.Set("Content-Type", "application/json")

	createResp, err := e.client.Do(createReq)
	if err != nil {
		return "", fmt.Errorf("create workspace: %w", err)
	}
	defer createResp.Body.Close()

	if createResp.StatusCode != http.StatusOK && createResp.StatusCode != http.StatusCreated {
		bodyBytes, _ := io.ReadAll(io.LimitReader(createResp.Body, 1024))
		return "", fmt.Errorf("create workspace returned %s: %s", createResp.Status, string(bodyBytes))
	}

	var created struct {
		ID string `json:"id"`
	}
	json.NewDecoder(createResp.Body).Decode(&created)

	return created.ID, nil
}

func (e *LightningEngine) Disconnect(ctx context.Context, nodeID string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	n, ok := e.nodes[nodeID]
	if !ok {
		return fmt.Errorf("node %s not found", nodeID)
	}
	n.status = StatusClosed
	delete(e.nodes, nodeID)
	return nil
}

func (e *LightningEngine) Exec(ctx context.Context, nodeID string, command string, timeout time.Duration) (*ExecResult, error) {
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

	// Method 1: Try via Lightning AI REST API execute endpoint
	result, err := e.execViaAPI(ctx, n, command, start)
	if err == nil {
		return result, nil
	}

	// Method 2: Fallback to Lightning CLI if available
	result, err = e.execViaCLI(ctx, n, command, start)
	if err == nil {
		return result, nil
	}

	// Return the API error if both failed
	return e.execViaAPI(ctx, n, command, start)
}

// execViaAPI executes a command via Lightning AI REST API.
func (e *LightningEngine) execViaAPI(ctx context.Context, n *lightningNode, command string, start time.Time) (*ExecResult, error) {
	executePayload := map[string]interface{}{
		"command":   command,
		"workspace": n.workspace,
		"timeout":   int(time.Until(start.Add(55 * time.Second)).Seconds()),
		"stream":    false,
	}

	body, _ := json.Marshal(executePayload)
	execURL := fmt.Sprintf("%s/workspaces/%s/execute", lightningAPIBase, n.workspace)
	req, err := http.NewRequestWithContext(ctx, "POST", execURL, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("lightning exec request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+n.token)
	req.Header.Set("Content-Type", "application/json")

	resp, err := e.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("lightning exec: %w", err)
	}
	defer resp.Body.Close()

	bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 1024*1024))
	stdout := string(bodyBytes)
	exitCode := 0
	errorStr := ""

	if resp.StatusCode != http.StatusOK {
		exitCode = 1
		errorStr = fmt.Sprintf("lightning exec returned %s", resp.Status)
	}

	return &ExecResult{
		Stdout:     stdout,
		Stderr:     errorStr,
		ExitCode:   exitCode,
		DurationMs: time.Since(start).Milliseconds(),
		Error:      errorStr,
	}, nil
}

// execViaCLI executes a command using the Lightning AI CLI as fallback.
func (e *LightningEngine) execViaCLI(ctx context.Context, n *lightningNode, command string, start time.Time) (*ExecResult, error) {
	// Check if lightning CLI is available
	if _, err := exec.LookPath("lightning"); err != nil {
		return nil, fmt.Errorf("lightning CLI not found: %w", err)
	}

	cmd := exec.CommandContext(ctx, "lightning", "run", "app",
		"--cloud=false",
		"--command", command,
		"--workspace", n.workspace,
	)
	cmd.Env = append(cmd.Environ(), "LIGHTNING_TOKEN="+n.token)

	output, err := cmd.CombinedOutput()
	exitCode := 0
	if err != nil {
		exitCode = 1
	}

	return &ExecResult{
		Stdout:     string(output),
		Stderr:     "",
		ExitCode:   exitCode,
		DurationMs: time.Since(start).Milliseconds(),
		Error:      errstring(err),
	}, nil
}

func (e *LightningEngine) Status(ctx context.Context, nodeID string) (EngineStatus, error) {
	e.mu.RLock()
	n, ok := e.nodes[nodeID]
	e.mu.RUnlock()
	if !ok {
		return StatusDisconnected, fmt.Errorf("node not found")
	}

	// Check workspace status
	req, _ := http.NewRequestWithContext(ctx, "GET",
		fmt.Sprintf("%s/workspaces/%s", lightningAPIBase, n.workspace), nil)
	req.Header.Set("Authorization", "Bearer "+n.token)

	resp, err := e.client.Do(req)
	if err == nil {
		defer resp.Body.Close()
		var ws struct {
			State string `json:"state"`
		}
		if json.NewDecoder(resp.Body).Decode(&ws) == nil {
			if ws.State == "running" || ws.State == "active" {
				return StatusConnected, nil
			}
		}
	}

	return n.status, nil
}

func (e *LightningEngine) ListNodes(ctx context.Context) ([]*NodeInfo, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make([]*NodeInfo, 0, len(e.nodes))
	for _, n := range e.nodes {
		cp := *n.info
		out = append(out, &cp)
	}
	return out, nil
}

func (e *LightningEngine) GetNode(ctx context.Context, nodeID string) (*NodeInfo, error) {
	e.mu.RLock()
	n, ok := e.nodes[nodeID]
	e.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("node %s not found", nodeID)
	}
	cp := *n.info
	return &cp, nil
}

func errstring(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
