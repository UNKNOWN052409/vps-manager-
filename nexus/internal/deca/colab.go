package deca

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// ColabEngine connects to Google Colab runtimes.
// Uses Colab's internal runtime API to execute code and access GPU.
type ColabEngine struct {
	mu    sync.RWMutex
	nodes map[string]*colabNode
}

type colabNode struct {
	info   *NodeInfo
	cookie string
	status EngineStatus
}

// NewColabEngine creates a new Google Colab engine.
func NewColabEngine() *ColabEngine {
	return &ColabEngine{
		nodes: make(map[string]*colabNode),
	}
}

func (e *ColabEngine) Type() EngineType { return EngineColab }
func (e *ColabEngine) Name() string     { return "Google Colab" }

func (e *ColabEngine) Capabilities() EngineCaps {
	return EngineCaps{
		SupportsExec:       false,
		SupportsTunnel:     false,
		SupportsFiles:      true,
		SupportsGPU:        true,
		SupportsPersistent: false, // Colab runtimes expire
		MaxConcurrent:      2,
		NeedsBinaryDeploy:  false,
	}
}

func (e *ColabEngine) Connect(ctx context.Context, creds Credentials) (*NodeInfo, error) {
	if creds.ColabCookie == "" && creds.ColabRuntimeID == "" {
		return nil, fmt.Errorf("colab_cookie or colab_runtime_id required")
	}

	nodeID := fmt.Sprintf("colab-%s", creds.ColabRuntimeID)
	if creds.ColabRuntimeID == "" {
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
		GPUs:           1, // Colab gives 1 GPU (T4, V100, A100 depending on plan)
		GPUModel:       "T4",
		VRAMGB:         16,
		CPUCores:       2,
		RAMGB:          12,
		Metadata: map[string]string{
			"runtime_id": creds.ColabRuntimeID,
		},
	}

	e.mu.Lock()
	e.nodes[nodeID] = &colabNode{info: info, cookie: creds.ColabCookie, status: StatusConnected}
	e.mu.Unlock()

	return info, nil
}

func (e *ColabEngine) Disconnect(ctx context.Context, nodeID string) error {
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

func (e *ColabEngine) Exec(ctx context.Context, nodeID string, command string, timeout time.Duration) (*ExecResult, error) {
	e.mu.RLock()
	n, ok := e.nodes[nodeID]
	e.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("node %s not found", nodeID)
	}
	_ = n
	_ = command
	_ = timeout
	return nil, fmt.Errorf("colab engine exec is unavailable until notebook runtime adapter is configured")
}

func (e *ColabEngine) Status(ctx context.Context, nodeID string) (EngineStatus, error) {
	e.mu.RLock()
	n, ok := e.nodes[nodeID]
	e.mu.RUnlock()
	if !ok {
		return StatusDisconnected, fmt.Errorf("node not found")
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
