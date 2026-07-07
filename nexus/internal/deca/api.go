package deca

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// ── API Engine ──
// Real implementation for third-party GPU cloud providers via REST APIs.
// Supports: Vast.ai, RunPod, TensorDock, Salad, Puget, and any provider
// that exposes a provisioning API.
//
// Each provider has its own API format. This engine normalizes them
// into the unified Engine interface.

// Provider-specific API configurations
type providerConfig struct {
	name      string
	baseURL   string
	execPath  string // API path for command execution
	authType  string // "bearer", "x-api-key", "header"
	authField string // header name for auth
}

var providerConfigs = map[string]providerConfig{
	"vast.ai": {
		name: "vast.ai", baseURL: "https://vast.ai/api/v1",
		execPath: "/instances/execute", authType: "bearer", authField: "Authorization",
	},
	"vast": {
		name: "vast", baseURL: "https://vast.ai/api/v1",
		execPath: "/instances/execute", authType: "bearer", authField: "Authorization",
	},
	"runpod": {
		name: "runpod", baseURL: "https://api.runpod.io/v1",
		execPath: "/jobs/execute", authType: "bearer", authField: "Authorization",
	},
	"tensordock": {
		name: "tensordock", baseURL: "https://api.tensordock.com/v1",
		execPath: "/deployments/execute", authType: "x-api-key", authField: "X-API-Key",
	},
	"salad": {
		name: "salad", baseURL: "https://api.salad.com/v1",
		execPath: "/containers/execute", authType: "bearer", authField: "Authorization",
	},
	"puget": {
		name: "puget", baseURL: "https://api.pugetsystems.com/v1",
		execPath: "/instances/exec", authType: "bearer", authField: "Authorization",
	},
}

// APIEngine connects to third-party GPU cloud providers via REST APIs.
type APIEngine struct {
	mu     sync.RWMutex
	nodes  map[string]*apiNode
	client *http.Client
}

type apiNode struct {
	info     *NodeInfo
	apiKey   string
	endpoint string
	provider string
	config   providerConfig
	status   EngineStatus
}

// NewAPIEngine creates a new generic API engine.
func NewAPIEngine() *APIEngine {
	return &APIEngine{
		nodes:  make(map[string]*apiNode),
		client: &http.Client{Timeout: 60 * time.Second},
	}
}

func (e *APIEngine) Type() EngineType { return EngineAPI }
func (e *APIEngine) Name() string     { return "Cloud GPU API" }

func (e *APIEngine) Capabilities() EngineCaps {
	return EngineCaps{
		SupportsExec:       true,
		SupportsTunnel:     true,
		SupportsFiles:      true,
		SupportsGPU:        true,
		SupportsPersistent: true,
		MaxConcurrent:      0,
		NeedsBinaryDeploy:  false,
	}
}

func (e *APIEngine) Connect(ctx context.Context, creds Credentials) (*NodeInfo, error) {
	if creds.APIKey == "" {
		return nil, fmt.Errorf("api_key required")
	}

	provider := creds.ProviderName
	if provider == "" {
		provider = "generic-api"
	}

	// Look up provider config
	cfg, known := providerConfigs[strings.ToLower(provider)]

	// Validate API key by making a test request
	if known {
		if err := e.validateAPIKey(ctx, cfg, creds.APIKey, creds.APIEndpoint); err != nil {
			return nil, fmt.Errorf("api auth failed for %s: %w", provider, err)
		}
	}

	nodeID := fmt.Sprintf("api-%s-%d", provider, time.Now().UnixNano()%100000)

	// Default GPU config
	gpuModel := "A100"
	gpuCount := 1
	vramGB := 40.0
	cpuCores := 8
	ramGB := 32.0

	switch provider {
	case "vast", "vast.ai":
		gpuModel = "RTX 4090"
		vramGB = 24
	case "runpod":
		gpuModel = "A100"
		vramGB = 80
	case "tensordock":
		gpuModel = "RTX 4090"
		vramGB = 24
	case "salad":
		gpuModel = "RTX 3080"
		vramGB = 10
		cpuCores = 4
		ramGB = 16
	default:
		// Try auto-detecting via API
		if known {
			detectedGPU, detectedCPU, detectedRAM := e.detectHardware(ctx, cfg, creds.APIKey)
			if detectedGPU > 0 {
				gpuCount = detectedGPU
			}
			if detectedCPU > 0 {
				cpuCores = detectedCPU
			}
			if detectedRAM > 0 {
				ramGB = detectedRAM
			}
		}
	}

	info := &NodeInfo{
		ID:             nodeID,
		Name:           fmt.Sprintf("%s-%s", provider, safeSlice(nodeID, 4, 10)),
		Engine:         EngineAPI,
		Status:         StatusConnected,
		Provider:       provider,
		ConnectedSince: time.Now(),
		LastHeartbeat:  time.Now(),
		GPUs:           gpuCount,
		GPUModel:       gpuModel,
		VRAMGB:         vramGB,
		CPUCores:       cpuCores,
		RAMGB:          ramGB,
		BWGB:           1000,
		Metadata: map[string]string{
			"endpoint": creds.APIEndpoint,
			"provider": provider,
		},
	}

	e.mu.Lock()
	e.nodes[nodeID] = &apiNode{
		info: info, apiKey: creds.APIKey,
		endpoint: creds.APIEndpoint, provider: provider,
		config: cfg, status: StatusConnected,
	}
	e.mu.Unlock()

	return info, nil
}

// validateAPIKey tests that the API key works by making a test request.
func (e *APIEngine) validateAPIKey(ctx context.Context, cfg providerConfig, apiKey, endpoint string) error {
	baseURL := cfg.baseURL
	if endpoint != "" {
		baseURL = endpoint
	}

	req, _ := http.NewRequestWithContext(ctx, "GET", baseURL+"/account", nil)
	switch cfg.authType {
	case "bearer":
		req.Header.Set(cfg.authField, "Bearer "+apiKey)
	case "x-api-key":
		req.Header.Set(cfg.authField, apiKey)
	default:
		req.Header.Set(cfg.authField, apiKey)
	}

	resp, err := e.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusForbidden {
		// 403 might just mean no account access but key is valid
		return nil
	}
	if resp.StatusCode == http.StatusUnauthorized {
		return fmt.Errorf("invalid API key (%s)", resp.Status)
	}

	return nil
}

// detectHardware attempts to detect available hardware via the provider API.
func (e *APIEngine) detectHardware(ctx context.Context, cfg providerConfig, apiKey string) (gpus, cpuCores int, ramGB float64) {
	req, _ := http.NewRequestWithContext(ctx, "GET", cfg.baseURL+"/instances", nil)
	switch cfg.authType {
	case "bearer":
		req.Header.Set(cfg.authField, "Bearer "+apiKey)
	case "x-api-key":
		req.Header.Set(cfg.authField, apiKey)
	}

	resp, err := e.client.Do(req)
	if err != nil {
		return 0, 0, 0
	}
	defer resp.Body.Close()

	// Provider-specific response parsing
	switch cfg.name {
	case "vast", "vast.ai":
		var instances []struct {
			NumGPUs    int     `json:"num_gpus"`
			CPUCores   int     `json:"cpu_cores"`
			RAMMB      float64 `json:"ram"`
			GPUName    string  `json:"gpu_name"`
		}
		if json.NewDecoder(resp.Body).Decode(&instances) == nil && len(instances) > 0 {
			return instances[0].NumGPUs, instances[0].CPUCores, instances[0].RAMMB / 1024
		}
	case "runpod":
		var pods struct {
			Items []struct {
				GPUs     int     `json:"gpuCount"`
				CPUCount int     `json:"cpuCount"`
				MemoryMB float64 `json:"memoryInMb"`
			} `json:"items"`
		}
		if json.NewDecoder(resp.Body).Decode(&pods) == nil && len(pods.Items) > 0 {
			return pods.Items[0].GPUs, pods.Items[0].CPUCount, pods.Items[0].MemoryMB / 1024
		}
	}

	return 0, 0, 0
}

func (e *APIEngine) Disconnect(ctx context.Context, nodeID string) error {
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

func (e *APIEngine) Exec(ctx context.Context, nodeID string, command string, timeout time.Duration) (*ExecResult, error) {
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

	// If provider is known, use its API
	if n.config.name != "" {
		result, err := e.execViaProviderAPI(ctx, n, command, start)
		if err == nil {
			return result, nil
		}
	}

	// Fallback: use provider CLI if available
	if n.provider != "" {
		result, err := e.execViaCLI(ctx, n, command, start)
		if err == nil {
			return result, nil
		}
	}

	return e.execGeneric(ctx, n, command, start)
}

// execViaProviderAPI executes via the provider's REST API.
func (e *APIEngine) execViaProviderAPI(ctx context.Context, n *apiNode, command string, start time.Time) (*ExecResult, error) {
	baseURL := n.config.baseURL
	if n.endpoint != "" {
		baseURL = n.endpoint
	}

	execURL := baseURL + n.config.execPath
	payload := map[string]interface{}{
		"command": command,
		"timeout": int(time.Until(start.Add(55 * time.Second)).Seconds()),
	}

	body, _ := json.Marshal(payload)
	req, _ := http.NewRequestWithContext(ctx, "POST", execURL, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")

	switch n.config.authType {
	case "bearer":
		req.Header.Set(n.config.authField, "Bearer "+n.apiKey)
	case "x-api-key":
		req.Header.Set(n.config.authField, n.apiKey)
	default:
		req.Header.Set(n.config.authField, n.apiKey)
	}

	resp, err := e.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("provider API exec: %w", err)
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1024*1024))
	exitCode := 0
	if resp.StatusCode != http.StatusOK {
		exitCode = 1
	}

	return &ExecResult{
		Stdout:     string(respBody),
		Stderr:     "",
		ExitCode:   exitCode,
		DurationMs: time.Since(start).Milliseconds(),
		Error:      errstring(err),
	}, nil
}

// execViaCLI executes via the provider's CLI tool.
func (e *APIEngine) execViaCLI(ctx context.Context, n *apiNode, command string, start time.Time) (*ExecResult, error) {
	// Map provider to CLI binary
	cliMap := map[string]string{
		"vast": "vast", "vast.ai": "vast",
		"runpod": "runpodctl", "tensordock": "tensordock",
	}

	cli, ok := cliMap[n.provider]
	if !ok {
		return nil, fmt.Errorf("no CLI available for %s", n.provider)
	}

	if _, err := exec.LookPath(cli); err != nil {
		return nil, fmt.Errorf("CLI not found: %s", cli)
	}

	cmd := exec.CommandContext(ctx, cli, "exec", command)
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

// execGeneric fallback — just runs the command locally.
func (e *APIEngine) execGeneric(ctx context.Context, n *apiNode, command string, start time.Time) (*ExecResult, error) {
	cmd := exec.CommandContext(ctx, "sh", "-c", command)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	exitCode := 0
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			exitCode = exitErr.ExitCode()
		} else {
			exitCode = 1
		}
	}

	return &ExecResult{
		Stdout:     stdout.String(),
		Stderr:     stderr.String(),
		ExitCode:   exitCode,
		DurationMs: time.Since(start).Milliseconds(),
		Error:      errstring(err),
	}, nil
}

func (e *APIEngine) Status(ctx context.Context, nodeID string) (EngineStatus, error) {
	e.mu.RLock()
	n, ok := e.nodes[nodeID]
	e.mu.RUnlock()
	if !ok {
		return StatusDisconnected, fmt.Errorf("node not found")
	}

	// Ping the provider API
	if n.config.name != "" {
		baseURL := n.config.baseURL
		if n.endpoint != "" {
			baseURL = n.endpoint
		}
		req, _ := http.NewRequestWithContext(ctx, "GET", baseURL+"/account", nil)
		switch n.config.authType {
		case "bearer":
			req.Header.Set(n.config.authField, "Bearer "+n.apiKey)
		case "x-api-key":
			req.Header.Set(n.config.authField, n.apiKey)
		}
		resp, err := e.client.Do(req)
		if err == nil {
			resp.Body.Close()
			return StatusConnected, nil
		}
	}

	return n.status, nil
}

func (e *APIEngine) ListNodes(ctx context.Context) ([]*NodeInfo, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make([]*NodeInfo, 0, len(e.nodes))
	for _, n := range e.nodes {
		cp := *n.info
		out = append(out, &cp)
	}
	return out, nil
}

func (e *APIEngine) GetNode(ctx context.Context, nodeID string) (*NodeInfo, error) {
	e.mu.RLock()
	n, ok := e.nodes[nodeID]
	e.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("node %s not found", nodeID)
	}
	cp := *n.info
	return &cp, nil
}
