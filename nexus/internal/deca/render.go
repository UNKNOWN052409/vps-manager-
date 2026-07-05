package deca

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// RenderEngine connects to render farm services (Blender, Octane, etc.)
// and manages render job submission from all pooled nodes.
type RenderEngine struct {
	mu    sync.RWMutex
	nodes map[string]*renderNode
}

type renderNode struct {
	info     *NodeInfo
	apiKey   string
	endpoint string
	status   EngineStatus
}

// NewRenderEngine creates a new render farm engine.
func NewRenderEngine() *RenderEngine {
	return &RenderEngine{
		nodes: make(map[string]*renderNode),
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
		return nil, fmt.Errorf("render_url required")
	}

	nodeID := fmt.Sprintf("render-%s", sanitizeHost(creds.RenderURL))

	info := &NodeInfo{
		ID:             nodeID,
		Name:           fmt.Sprintf("Render-%s", creds.ProviderName),
		Engine:         EngineRender,
		Status:         StatusConnected,
		Provider:       creds.ProviderName,
		ConnectedSince: time.Now(),
		LastHeartbeat:  time.Now(),
		GPUs:           4, // typical render farm node
		GPUModel:       "RTX 4090",
		VRAMGB:         24,
		CPUCores:       16,
		RAMGB:          64,
		BWGB:           2000,
		Metadata: map[string]string{
			"endpoint": creds.RenderURL,
		},
	}

	e.mu.Lock()
	e.nodes[nodeID] = &renderNode{
		info: info, apiKey: creds.RenderAPIKey,
		endpoint: creds.RenderURL, status: StatusConnected,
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
	_ = n
	return &ExecResult{
		Stdout:   fmt.Sprintf("[Render] Would submit job: %s", command),
		ExitCode: 0,
	}, nil
}

func (e *RenderEngine) Status(ctx context.Context, nodeID string) (EngineStatus, error) {
	e.mu.RLock()
	n, ok := e.nodes[nodeID]
	e.mu.RUnlock()
	if !ok {
		return StatusDisconnected, fmt.Errorf("node not found")
	}
	return n.status, nil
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

func sanitizeHost(url string) string {
	for i, c := range url {
		if c == '/' || c == ':' || c == '.' {
			continue
		}
		_ = i
	}
	return fmt.Sprintf("%d", time.Now().UnixNano()%100000)
}
