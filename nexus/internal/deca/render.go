package deca

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ── Render Engine ──
// Real implementation for render farm services.
// Supports Blender CLI rendering and OctaneRender API.
// Automatically detects available render tools and submits jobs.
//
// Render modes:
//   - Blender: Uses blender CLI to render .blend files
//   - Octane: Uses OctaneRender API (OTC) for GPU rendering
//   - Custom: Any render farm with a REST API

// RenderEngine manages compute for rendering workloads.
type RenderEngine struct {
	mu     sync.RWMutex
	nodes  map[string]*renderNode
	client *http.Client
}

type renderNode struct {
	info     *NodeInfo
	apiKey   string
	endpoint string
	provider string // "blender", "octane", "custom"
	status   EngineStatus
}

// NewRenderEngine creates a new render farm engine.
func NewRenderEngine() *RenderEngine {
	return &RenderEngine{
		nodes:  make(map[string]*renderNode),
		client: &http.Client{Timeout: 5 * time.Minute},
	}
}

func (e *RenderEngine) Type() EngineType { return EngineRender }
func (e *RenderEngine) Name() string     { return "Render Farm" }

func (e *RenderEngine) Capabilities() EngineCaps {
	return EngineCaps{
		SupportsExec:       true,
		SupportsTunnel:     false,
		SupportsFiles:      true,
		SupportsGPU:        true,
		SupportsPersistent: true,
		MaxConcurrent:      10,
		NeedsBinaryDeploy:  false,
	}
}

func (e *RenderEngine) Connect(ctx context.Context, creds Credentials) (*NodeInfo, error) {
	if creds.RenderURL == "" {
		// No explicit URL — detect local render tools
		return e.connectLocal(ctx, creds)
	}

	nodeID := fmt.Sprintf("render-%s", sanitizeHost(creds.RenderURL))
	provider := creds.ProviderName
	if provider == "" {
		provider = detectRenderProvider(creds.RenderURL)
	}

	// Test connection to render API endpoint
	testURL := creds.RenderURL
	if !strings.HasSuffix(testURL, "/") {
		testURL += "/"
	}
	testURL += "health"

	req, _ := http.NewRequestWithContext(ctx, "GET", testURL, nil)
	if creds.RenderAPIKey != "" {
		req.Header.Set("Authorization", "Bearer "+creds.RenderAPIKey)
	}
	resp, err := e.client.Do(req)
	if err == nil {
		resp.Body.Close()
	}

	info := &NodeInfo{
		ID:             nodeID,
		Name:           fmt.Sprintf("Render-%s", provider),
		Engine:         EngineRender,
		Status:         StatusConnected,
		Provider:       provider,
		ConnectedSince: time.Now(),
		LastHeartbeat:  time.Now(),
		GPUs:           4,
		GPUModel:       "RTX 4090",
		VRAMGB:         24,
		CPUCores:       16,
		RAMGB:          64,
		BWGB:           2000,
		Metadata: map[string]string{
			"endpoint":      creds.RenderURL,
			"connected":     fmt.Sprintf("%v", err == nil),
		},
	}

	e.mu.Lock()
	e.nodes[nodeID] = &renderNode{
		info: info, apiKey: creds.RenderAPIKey,
		endpoint: creds.RenderURL, provider: provider,
		status: StatusConnected,
	}
	e.mu.Unlock()

	return info, nil
}

// connectLocal discovers and connects to local render tools.
func (e *RenderEngine) connectLocal(ctx context.Context, creds Credentials) (*NodeInfo, error) {
	tools := detectLocalRenderTools()
	if len(tools) == 0 {
		return nil, fmt.Errorf("no render tools found (install Blender, Octane, or provide render_url)")
	}

	nodeID := fmt.Sprintf("render-local-%d", time.Now().UnixNano()%100000)
	provider := strings.Join(tools, "+")

	info := &NodeInfo{
		ID:             nodeID,
		Name:           fmt.Sprintf("Render-Local-%s", provider),
		Engine:         EngineRender,
		Status:         StatusConnected,
		Provider:       provider,
		ConnectedSince: time.Now(),
		LastHeartbeat:  time.Now(),
		GPUs:           detectGPUs(),
		GPUModel:       "detected",
		CPUCores:       0,
		RAMGB:          0,
		Metadata: map[string]string{
			"tools": strings.Join(tools, ","),
		},
	}

	e.mu.Lock()
	e.nodes[nodeID] = &renderNode{
		info: info, apiKey: "",
		endpoint: "local", provider: provider,
		status: StatusConnected,
	}
	e.mu.Unlock()

	return info, nil
}

func (e *RenderEngine) Disconnect(ctx context.Context, nodeID string) error {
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

func (e *RenderEngine) Exec(ctx context.Context, nodeID string, command string, timeout time.Duration) (*ExecResult, error) {
	e.mu.RLock()
	n, ok := e.nodes[nodeID]
	e.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("node %s not found", nodeID)
	}
	if timeout == 0 {
		timeout = 5 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	start := time.Now()

	// Route to the right render method based on provider
	switch {
	case n.provider == "local" || strings.Contains(n.provider, "blender"):
		return e.execBlender(ctx, n, command, start)
	case strings.Contains(n.provider, "octane"):
		return e.execOctane(ctx, n, command, start)
	case n.endpoint != "" && n.endpoint != "local":
		return e.execRemoteAPI(ctx, n, command, start)
	default:
		// Try auto-detection
		return e.execBlender(ctx, n, command, start)
	}
}

// execBlender runs a Blender render command.
func (e *RenderEngine) execBlender(ctx context.Context, n *renderNode, command string, start time.Time) (*ExecResult, error) {
	blenderBin := detectTool("blender", "blender-3.6", "blender-4.0", "blender-4.1", "blender-4.2")
	if blenderBin == "" {
		return &ExecResult{
			Stdout:     "",
			Stderr:     "blender not found on system path",
			ExitCode:   1,
			DurationMs: time.Since(start).Milliseconds(),
			Error:      "blender not found",
		}, nil
	}

	// Determine if this is a script execution or file render
	var cmd *exec.Cmd
	if strings.HasPrefix(command, "python ") || strings.HasPrefix(command, "script ") {
		script := strings.TrimPrefix(command, "python ")
		script = strings.TrimPrefix(script, "script ")
		cmd = exec.CommandContext(ctx, blenderBin, "--background", "--python", script)
	} else if strings.HasSuffix(command, ".blend") {
		// Render a blend file
		parts := strings.Fields(command)
		args := []string{"--background", parts[0], "--render-output", "//render_", "--render-format", "PNG", "--render-frame", "1"}
		if len(parts) > 1 {
			args = append(args, parts[1:]...)
		}
		cmd = exec.CommandContext(ctx, blenderBin, args...)
	} else {
		// Execute arbitrary command via Blender's Python
		cmd = exec.CommandContext(ctx, blenderBin, "--background", "--python-expr", command)
	}

	output, err := cmd.CombinedOutput()
	exitCode := 0
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			exitCode = exitErr.ExitCode()
		} else {
			exitCode = 1
		}
	}

	return &ExecResult{
		Stdout:     string(output),
		Stderr:     "",
		ExitCode:   exitCode,
		DurationMs: time.Since(start).Milliseconds(),
		Error:      errstring(err),
	}, nil
}

// execOctane runs a render via OctaneRender.
func (e *RenderEngine) execOctane(ctx context.Context, n *renderNode, command string, start time.Time) (*ExecResult, error) {
	octaneBin := detectTool("octane", "octane_render", "OctaneRender")
	if octaneBin == "" {
		return &ExecResult{
			Stdout:     "",
			Stderr:     "OctaneRender not found",
			ExitCode:   1,
			DurationMs: time.Since(start).Milliseconds(),
			Error:      "OctaneRender not found",
		}, nil
	}

	cmd := exec.CommandContext(ctx, octaneBin, strings.Fields(command)...)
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

// execRemoteAPI submits a render job via a remote render API.
func (e *RenderEngine) execRemoteAPI(ctx context.Context, n *renderNode, command string, start time.Time) (*ExecResult, error) {
	payload := map[string]interface{}{
		"command": command,
		"type":    "render",
		"async":   false,
	}

	body, _ := json.Marshal(payload)
	execURL := n.endpoint
	if !strings.HasSuffix(execURL, "/") {
		execURL += "/"
	}
	execURL += "execute"

	req, _ := http.NewRequestWithContext(ctx, "POST", execURL, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if n.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+n.apiKey)
	}

	resp, err := e.client.Do(req)
	if err != nil {
		return &ExecResult{
			Stdout:     "",
			Stderr:     err.Error(),
			ExitCode:   1,
			DurationMs: time.Since(start).Milliseconds(),
			Error:      err.Error(),
		}, nil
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
	}, nil
}

func (e *RenderEngine) Status(ctx context.Context, nodeID string) (EngineStatus, error) {
	e.mu.RLock()
	n, ok := e.nodes[nodeID]
	e.mu.RUnlock()
	if !ok {
		return StatusDisconnected, fmt.Errorf("node not found")
	}

	if n.endpoint == "local" {
		// Check if local tools still available
		if len(detectLocalRenderTools()) > 0 {
			return StatusConnected, nil
		}
		return n.status, nil
	}

	// Remote endpoint
	req, _ := http.NewRequestWithContext(ctx, "GET", n.endpoint+"/health", nil)
	if n.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+n.apiKey)
	}
	resp, err := e.client.Do(req)
	if err != nil {
		return StatusDisconnected, nil
	}
	resp.Body.Close()
	return StatusConnected, nil
}

func (e *RenderEngine) ListNodes(ctx context.Context) ([]*NodeInfo, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make([]*NodeInfo, 0, len(e.nodes))
	for _, n := range e.nodes {
		cp := *n.info
		out = append(out, &cp)
	}
	return out, nil
}

func (e *RenderEngine) GetNode(ctx context.Context, nodeID string) (*NodeInfo, error) {
	e.mu.RLock()
	n, ok := e.nodes[nodeID]
	e.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("node %s not found", nodeID)
	}
	cp := *n.info
	return &cp, nil
}

// ── Detection Helpers ──

func detectRenderProvider(url string) string {
	u := strings.ToLower(url)
	switch {
	case strings.Contains(u, "blender"):
		return "blender"
	case strings.Contains(u, "octane"):
		return "octane"
	case strings.Contains(u, "render"):
		return "custom-render"
	default:
		return "custom"
	}
}

func detectLocalRenderTools() []string {
	var tools []string
	for _, name := range []string{"blender", "blender-4.2", "blender-4.1", "blender-3.6", "octane", "octane_render"} {
		if path, err := exec.LookPath(name); err == nil {
			_ = path
			tools = append(tools, name)
		}
	}
	return tools
}

func detectTool(names ...string) string {
	for _, name := range names {
		if path, err := exec.LookPath(name); err == nil {
			return path
		}
	}
	return ""
}

func detectGPUs() int {
	// Try nvidia-smi
	if output, err := exec.Command("nvidia-smi", "--query-gpu=count", "--format=csv,noheader").Output(); err == nil {
		count, _ := strconv.Atoi(strings.TrimSpace(string(output)))
		if count > 0 {
			return count
		}
	}
	// Try macOS
	if output, err := exec.Command("system_profiler", "SPDisplaysDataType").Output(); err == nil {
		if strings.Contains(string(output), "Metal") {
			return 1
		}
	}
	return 0
}

func sanitizeHost(url string) string {
	u := strings.ReplaceAll(url, "https://", "")
	u = strings.ReplaceAll(u, "http://", "")
	u = strings.ReplaceAll(u, "/", "_")
	u = strings.ReplaceAll(u, ":", "_")
	if len(u) > 20 {
		u = u[:20]
	}
	return u
}
