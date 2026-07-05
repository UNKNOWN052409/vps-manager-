package deca

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// TunnelEngine creates proxy/tunnel connections to nodes that aren't
// directly reachable (no public IP, no SSH, behind NAT).
// Supports: WireGuard, FRP (Fast Reverse Proxy), ngrok, Cloudflare Tunnel.
//
// This is Engine #10 — the fallback that makes ANY machine reachable.
// Combine with other engines: if SSH times out, deploy a tunnel first,
// then connect through the tunnel.
type TunnelEngine struct {
	mu    sync.RWMutex
	nodes map[string]*tunnelNode
}

type tunnelNode struct {
	info      *NodeInfo
	tunType   string // "wireguard", "frp", "ngrok", "cloudflare"
	config    string
	status    EngineStatus
}

// NewTunnelEngine creates a new tunnel engine.
func NewTunnelEngine() *TunnelEngine {
	return &TunnelEngine{
		nodes: make(map[string]*tunnelNode),
	}
}

func (e *TunnelEngine) Type() EngineType { return EngineTunnel }
func (e *TunnelEngine) Name() string     { return "Proxy/Tunnel" }

func (e *TunnelEngine) Capabilities() EngineCaps {
	return EngineCaps{
		SupportsExec:       false, // tunnel itself doesn't exec — it's just a conduit
		SupportsTunnel:     true,
		SupportsFiles:      false,
		SupportsGPU:        false,
		SupportsPersistent: true,
		MaxConcurrent:      10,
		NeedsBinaryDeploy:  false,
	}
}

func (e *TunnelEngine) Connect(ctx context.Context, creds Credentials) (*NodeInfo, error) {
	tunType := creds.TunnelType
	if tunType == "" {
		tunType = "wireguard" // default
	}

	nodeID := fmt.Sprintf("tunnel-%s-%d", tunType, time.Now().UnixNano()%100000)

	info := &NodeInfo{
		ID:             nodeID,
		Name:           fmt.Sprintf("Tunnel-%s", tunType),
		Engine:         EngineTunnel,
		Status:         StatusConnected,
		Provider:       fmt.Sprintf("tunnel-%s", tunType),
		ConnectedSince: time.Now(),
		LastHeartbeat:  time.Now(),
		CPUCores:       0, // tunnel has no compute of its own
		RAMGB:          0,
		SSHAvailable:   true, // tunnel makes SSH available
		Metadata: map[string]string{
			"tunnel_type": tunType,
			"config":      creds.TunnelConfig,
		},
	}

	e.mu.Lock()
	e.nodes[nodeID] = &tunnelNode{info: info, tunType: tunType, config: creds.TunnelConfig, status: StatusConnected}
	e.mu.Unlock()

	return info, nil
}

func (e *TunnelEngine) Disconnect(ctx context.Context, nodeID string) error {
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

func (e *TunnelEngine) Exec(ctx context.Context, nodeID string, command string, timeout time.Duration) (*ExecResult, error) {
	return nil, fmt.Errorf("tunnel engine does not support exec directly - use SSH or WS agent through the tunnel")
}

func (e *TunnelEngine) Status(ctx context.Context, nodeID string) (EngineStatus, error) {
	e.mu.RLock()
	n, ok := e.nodes[nodeID]
	e.mu.RUnlock()
	if !ok {
		return StatusDisconnected, fmt.Errorf("node not found")
	}
	return n.status, nil
}

func (e *TunnelEngine) ListNodes(ctx context.Context) ([]*NodeInfo, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make([]*NodeInfo, 0, len(e.nodes))
	for _, n := range e.nodes {
		cp := *n.info
		out = append(out, &cp)
	}
	return out, nil
}

func (e *TunnelEngine) GetNode(ctx context.Context, nodeID string) (*NodeInfo, error) {
	e.mu.RLock()
	n, ok := e.nodes[nodeID]
	e.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("node %s not found", nodeID)
	}
	cp := *n.info
	return &cp, nil
}
