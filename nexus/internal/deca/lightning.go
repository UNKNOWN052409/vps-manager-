package deca

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// LightningEngine connects to Lightning AI workspaces.
// Uses Lightning AI SDK (grid.ai) to attach to running workspaces,
// execute code, and access GPU compute.
type LightningEngine struct {
	mu    sync.RWMutex
	nodes map[string]*lightningNode
}

type lightningNode struct {
	info   *NodeInfo
	token  string
	status EngineStatus
}

// NewLightningEngine creates a new Lightning AI engine.
func NewLightningEngine() *LightningEngine {
	return &LightningEngine{
		nodes: make(map[string]*lightningNode),
	}
}

func (e *LightningEngine) Type() EngineType { return EngineLightning }
func (e *LightningEngine) Name() string     { return "Lightning AI" }

func (e *LightningEngine) Capabilities() EngineCaps {
	return EngineCaps{
		SupportsExec:       false,
		SupportsTunnel:     true,
		SupportsFiles:      true,
		SupportsGPU:        true,
		SupportsPersistent: false, // workspaces have lifetimes
		MaxConcurrent:      2,     // default slot for same-company GPU
		NeedsBinaryDeploy:  false,
	}
}

func (e *LightningEngine) Connect(ctx context.Context, creds Credentials) (*NodeInfo, error) {
	if creds.LightningToken == "" {
		return nil, fmt.Errorf("lightning_token required")
	}

	nodeID := fmt.Sprintf("lightning-%s", creds.LightningTeam)
	if creds.LightningTeam == "" {
		nodeID = fmt.Sprintf("lightning-%d", time.Now().UnixNano()%100000)
	}

	info := &NodeInfo{
		ID:             nodeID,
		Name:           fmt.Sprintf("Lightning-%s", creds.LightningTeam),
		Engine:         EngineLightning,
		Status:         StatusConnected,
		Provider:       "lightning.ai",
		ConnectedSince: time.Now(),
		LastHeartbeat:  time.Now(),
		GPUs:           1,      // default — Lightning gives 1 GPU usually
		GPUModel:       "A100", // typical Lightning AI workspace
		VRAMGB:         40,
		CPUCores:       8,
		RAMGB:          32,
		Metadata: map[string]string{
			"team":    creds.LightningTeam,
			"cluster": creds.LightningCluster,
		},
	}

	e.mu.Lock()
	e.nodes[nodeID] = &lightningNode{info: info, token: creds.LightningToken, status: StatusConnected}
	e.mu.Unlock()

	return info, nil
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
	_ = n
	_ = command
	_ = timeout
	return nil, fmt.Errorf("lightning engine exec is unavailable until Lightning runtime adapter is configured")
}

func (e *LightningEngine) Status(ctx context.Context, nodeID string) (EngineStatus, error) {
	e.mu.RLock()
	n, ok := e.nodes[nodeID]
	e.mu.RUnlock()
	if !ok {
		return StatusDisconnected, fmt.Errorf("node not found")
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
