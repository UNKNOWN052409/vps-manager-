package deca

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// ColabEngine reserves the Colab engine identity without claiming a provider
// integration. The former adapter assumed undocumented HTTP endpoints and
// treated a runtime ID as proof of a live, authenticated GPU connection. No
// verified runtime identity/capability protocol is available in this adapter.
// Use SSH or an enrolled WS agent for independently observed compute instead.
type ColabEngine struct {
	mu    sync.RWMutex
	nodes map[string]*colabNode
}

type colabNode struct {
	info      *NodeInfo
	cookie    string
	runtimeID string
	sessionID string
	kernelID  string
	status    EngineStatus
}

func NewColabEngine() *ColabEngine {
	return &ColabEngine{nodes: make(map[string]*colabNode)}
}

func (e *ColabEngine) Type() EngineType { return EngineColab }
func (e *ColabEngine) Name() string     { return "Google Colab" }

func (e *ColabEngine) Capabilities() EngineCaps {
	// Provider availability and GPU hardware have not been observed.
	return EngineCaps{MaxConcurrent: 2}
}

func colabUnavailable(operation string) error {
	return &CapabilityUnavailableError{
		Engine: EngineColab, Operation: operation, Status: StatusUnknown,
		Reason: "verified Colab runtime identity/capability protocol unavailable; use SSH or an enrolled WS agent",
	}
}

func (e *ColabEngine) Connect(ctx context.Context, creds Credentials) (*NodeInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if creds.ColabCookie == "" && creds.ColabRuntimeID == "" {
		return nil, fmt.Errorf("colab credentials required")
	}
	// A cookie or caller-supplied runtime ID is not a measured connection.
	// Do not insert inventory, consume a successful slot, or invent hardware.
	return nil, colabUnavailable("connect")
}

func (e *ColabEngine) Disconnect(ctx context.Context, nodeID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if _, ok := e.nodes[nodeID]; !ok {
		return fmt.Errorf("node %s not found", nodeID)
	}
	// This only forgets local bookkeeping; it makes no remote-close claim.
	delete(e.nodes, nodeID)
	return nil
}

func (e *ColabEngine) Exec(ctx context.Context, nodeID string, command string, timeout time.Duration) (*ExecResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// HTTP 200, arbitrary text, or an absent exit status cannot prove completion.
	return nil, colabUnavailable("exec")
}

func (e *ColabEngine) Status(ctx context.Context, nodeID string) (EngineStatus, error) {
	if err := ctx.Err(); err != nil {
		return StatusUnknown, err
	}
	e.mu.RLock()
	_, ok := e.nodes[nodeID]
	e.mu.RUnlock()
	if !ok {
		return StatusDisconnected, fmt.Errorf("node %s not found", nodeID)
	}
	return StatusUnknown, colabUnavailable("status")
}

// colabUnknownInfo never republishes historical placeholder inventory as fact.
func colabUnknownInfo(info *NodeInfo) *NodeInfo {
	if info == nil {
		return nil
	}
	return &NodeInfo{
		ID: info.ID, Name: info.Name, Engine: EngineColab,
		Provider: "google.colab", Status: StatusUnknown,
		Metadata: map[string]string{"hardware_status": "unknown", "provider_status": "unavailable"},
	}
}

// ListNodes lists local bookkeeping only; it does not enumerate the provider.
func (e *ColabEngine) ListNodes(ctx context.Context) ([]*NodeInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make([]*NodeInfo, 0, len(e.nodes))
	for _, n := range e.nodes {
		if n != nil {
			if info := colabUnknownInfo(n.info); info != nil {
				out = append(out, info)
			}
		}
	}
	return out, colabUnavailable("enumerate")
}

func (e *ColabEngine) GetNode(ctx context.Context, nodeID string) (*NodeInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	n, ok := e.nodes[nodeID]
	if !ok || n == nil || n.info == nil {
		return nil, fmt.Errorf("node %s not found", nodeID)
	}
	return colabUnknownInfo(n.info), nil
}
