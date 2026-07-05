package deca

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// CustomEngine runs user-provided scripts on targets.
// The script can deploy the sentry agent, set up tunnels, or
// execute arbitrary setup/management code on the target.
type CustomEngine struct {
	mu    sync.RWMutex
	nodes map[string]*customNode
}

type customNode struct {
	info   *NodeInfo
	script string
	env    map[string]string
	status EngineStatus
}

// NewCustomEngine creates a new custom script engine.
func NewCustomEngine() *CustomEngine {
	return &CustomEngine{
		nodes: make(map[string]*customNode),
	}
}

func (e *CustomEngine) Type() EngineType { return EngineCustom }
func (e *CustomEngine) Name() string     { return "Custom Script" }

func (e *CustomEngine) Capabilities() EngineCaps {
	return EngineCaps{
		SupportsExec:       true,
		SupportsTunnel:     true,
		SupportsFiles:      true,
		SupportsGPU:        false,
		SupportsPersistent: true,
		MaxConcurrent:      5,
		NeedsBinaryDeploy:  false, // script handles deployment
	}
}

func (e *CustomEngine) Connect(ctx context.Context, creds Credentials) (*NodeInfo, error) {
	if creds.CustomScript == "" {
		return nil, fmt.Errorf("custom_script required")
	}

	nodeID := fmt.Sprintf("custom-%d", time.Now().UnixNano()%100000)

	info := &NodeInfo{
		ID:             nodeID,
		Name:           fmt.Sprintf("Custom-%s", safeSlice(nodeID, 7, len(nodeID))),
		Engine:         EngineCustom,
		Status:         StatusConnected,
		Provider:       "custom",
		ConnectedSince: time.Now(),
		LastHeartbeat:  time.Now(),
		Metadata:       creds.CustomEnv,
	}

	e.mu.Lock()
	e.nodes[nodeID] = &customNode{
		info: info, script: creds.CustomScript,
		env: creds.CustomEnv, status: StatusConnected,
	}
	e.mu.Unlock()

	return info, nil
}

func (e *CustomEngine) Disconnect(ctx context.Context, nodeID string) error {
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

func (e *CustomEngine) Exec(ctx context.Context, nodeID string, command string, timeout time.Duration) (*ExecResult, error) {
	e.mu.RLock()
	n, ok := e.nodes[nodeID]
	e.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("node %s not found", nodeID)
	}
	_ = n
	return &ExecResult{
		Stdout:   fmt.Sprintf("[Custom] Would run: %s", command),
		ExitCode: 0,
	}, nil
}

func (e *CustomEngine) Status(ctx context.Context, nodeID string) (EngineStatus, error) {
	e.mu.RLock()
	n, ok := e.nodes[nodeID]
	e.mu.RUnlock()
	if !ok {
		return StatusDisconnected, fmt.Errorf("node not found")
	}
	return n.status, nil
}

func (e *CustomEngine) ListNodes(ctx context.Context) ([]*NodeInfo, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make([]*NodeInfo, 0, len(e.nodes))
	for _, n := range e.nodes {
		cp := *n.info
		out = append(out, &cp)
	}
	return out, nil
}

func (e *CustomEngine) GetNode(ctx context.Context, nodeID string) (*NodeInfo, error) {
	e.mu.RLock()
	n, ok := e.nodes[nodeID]
	e.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("node %s not found", nodeID)
	}
	cp := *n.info
	return &cp, nil
}
