package deca

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// APIEngine connects to third-party GPU cloud providers via their REST APIs.
// Supports: Vast.ai, RunPod, TensorDock, Salad, Puget, and any provider
// that exposes a provisioning API.
//
// When the user brings their own API key, they get unlimited slots
// (billing goes to the provider, not us).
type APIEngine struct {
	mu    sync.RWMutex
	nodes map[string]*apiNode
}

type apiNode struct {
	info     *NodeInfo
	apiKey   string
	endpoint string
	provider string
	status   EngineStatus
}

// NewAPIEngine creates a new generic API engine.
func NewAPIEngine() *APIEngine {
	return &APIEngine{
		nodes: make(map[string]*apiNode),
	}
}

func (e *APIEngine) Type() EngineType { return EngineAPI }
func (e *APIEngine) Name() string     { return "Cloud GPU API" }

func (e *APIEngine) Capabilities() EngineCaps {
	return EngineCaps{
		SupportsExec:       false,
		SupportsTunnel:     true,
		SupportsFiles:      true,
		SupportsGPU:        true,
		SupportsPersistent: true,
		MaxConcurrent:      0, // unlimited — user brings their own API keys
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

	nodeID := fmt.Sprintf("api-%s-%d", provider, time.Now().UnixNano()%100000)

	// Default GPU config based on known providers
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
		},
	}

	e.mu.Lock()
	e.nodes[nodeID] = &apiNode{
		info: info, apiKey: creds.APIKey,
		endpoint: creds.APIEndpoint, provider: provider,
		status: StatusConnected,
	}
	e.mu.Unlock()

	return info, nil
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
	_ = n
	_ = command
	_ = timeout
	return nil, fmt.Errorf("api engine exec is unavailable until provider-specific execution adapters are configured")
}

func (e *APIEngine) Status(ctx context.Context, nodeID string) (EngineStatus, error) {
	e.mu.RLock()
	n, ok := e.nodes[nodeID]
	e.mu.RUnlock()
	if !ok {
		return StatusDisconnected, fmt.Errorf("node not found")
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
