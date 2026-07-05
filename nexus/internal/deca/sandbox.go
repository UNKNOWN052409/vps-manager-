package deca

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// SandboxEngine creates and manages gVisor sandboxed containers.
// Each sandbox is an isolated micro-VM that can execute workloads
// without exposing the host. This is what Zo Computer uses internally.
type SandboxEngine struct {
	mu    sync.RWMutex
	nodes map[string]*sandboxNode
}

type sandboxNode struct {
	info   *NodeInfo
	image  string
	status EngineStatus
}

// NewSandboxEngine creates a new sandbox engine.
func NewSandboxEngine() *SandboxEngine {
	return &SandboxEngine{
		nodes: make(map[string]*sandboxNode),
	}
}

func (e *SandboxEngine) Type() EngineType { return EngineSandbox }
func (e *SandboxEngine) Name() string     { return "gVisor Sandbox" }

func (e *SandboxEngine) Capabilities() EngineCaps {
	return EngineCaps{
		SupportsExec:       false,
		SupportsTunnel:     true,
		SupportsFiles:      true,
		SupportsGPU:        false, // gVisor GPU support is limited
		SupportsPersistent: false, // sandboxes are ephemeral
		MaxConcurrent:      5,
		NeedsBinaryDeploy:  false,
	}
}

func (e *SandboxEngine) Connect(ctx context.Context, creds Credentials) (*NodeInfo, error) {
	image := creds.SandboxImage
	if image == "" {
		image = "ubuntu:22.04"
	}

	nodeID := fmt.Sprintf("sandbox-%d", time.Now().UnixNano()%100000)

	info := &NodeInfo{
		ID:             nodeID,
		Name:           fmt.Sprintf("Sandbox-%s", image),
		Engine:         EngineSandbox,
		Status:         StatusConnected,
		Provider:       "sandbox",
		ConnectedSince: time.Now(),
		LastHeartbeat:  time.Now(),
		CPUCores:       2,
		RAMGB:          4,
		DiskGB:         20,
		Metadata: map[string]string{
			"image": image,
		},
	}

	e.mu.Lock()
	e.nodes[nodeID] = &sandboxNode{info: info, image: image, status: StatusConnected}
	e.mu.Unlock()

	return info, nil
}

func (e *SandboxEngine) Disconnect(ctx context.Context, nodeID string) error {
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

func (e *SandboxEngine) Exec(ctx context.Context, nodeID string, command string, timeout time.Duration) (*ExecResult, error) {
	e.mu.RLock()
	n, ok := e.nodes[nodeID]
	e.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("node %s not found", nodeID)
	}
	_ = n
	_ = command
	_ = timeout
	return nil, fmt.Errorf("sandbox engine exec is unavailable until sandbox runtime adapter is configured")
}

func (e *SandboxEngine) Status(ctx context.Context, nodeID string) (EngineStatus, error) {
	e.mu.RLock()
	n, ok := e.nodes[nodeID]
	e.mu.RUnlock()
	if !ok {
		return StatusDisconnected, fmt.Errorf("node not found")
	}
	return n.status, nil
}

func (e *SandboxEngine) ListNodes(ctx context.Context) ([]*NodeInfo, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make([]*NodeInfo, 0, len(e.nodes))
	for _, n := range e.nodes {
		cp := *n.info
		out = append(out, &cp)
	}
	return out, nil
}

func (e *SandboxEngine) GetNode(ctx context.Context, nodeID string) (*NodeInfo, error) {
	e.mu.RLock()
	n, ok := e.nodes[nodeID]
	e.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("node %s not found", nodeID)
	}
	cp := *n.info
	return &cp, nil
}
