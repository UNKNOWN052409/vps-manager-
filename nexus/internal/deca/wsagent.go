package deca

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// WSAgentEngine connects VPS nodes by deploying the sentry WebSocket agent.
// This is the primary method when SSH is unavailable — the agent binary
// is deployed via any available channel (curl, SCP, provider API) and
// connects back to Nexus over WebSocket.
type WSAgentEngine struct {
	mu    sync.RWMutex
	nodes map[string]*wsNode
}

type wsNode struct {
	info   *NodeInfo
	status EngineStatus
}

// NewWSAgentEngine creates a new WebSocket agent engine.
func NewWSAgentEngine() *WSAgentEngine {
	return &WSAgentEngine{
		nodes: make(map[string]*wsNode),
	}
}

func (e *WSAgentEngine) Type() EngineType { return EngineWSAgent }
func (e *WSAgentEngine) Name() string     { return "WS Agent (Sentry)" }

func (e *WSAgentEngine) Capabilities() EngineCaps {
	return EngineCaps{
		SupportsExec:       false,
		SupportsTunnel:     true,
		SupportsFiles:      true,
		SupportsGPU:        true,
		SupportsPersistent: true,
		MaxConcurrent:      10,
		NeedsBinaryDeploy:  true,
	}
}

func (e *WSAgentEngine) Connect(ctx context.Context, creds Credentials) (*NodeInfo, error) {
	if creds.AgentBinary == "" && creds.SSHHost == "" && creds.APIEndpoint == "" {
		return nil, fmt.Errorf("wsagent: need agent_binary, ssh_host, or api_endpoint to deploy")
	}

	// If SSH credentials are provided, use them to deploy the agent.
	// Otherwise, use the API endpoint or custom script.
	deployMethod := "api"
	if creds.SSHHost != "" {
		deployMethod = "ssh"
	} else if creds.APIEndpoint != "" {
		deployMethod = "api"
	}

	nodeID := fmt.Sprintf("wsagent-%s-%d", creds.NexusAddr, time.Now().UnixNano()%10000)

	info := &NodeInfo{
		ID:             nodeID,
		Name:           fmt.Sprintf("WS-Agent-%s", creds.NexusAddr),
		Engine:         EngineWSAgent,
		Status:         StatusConnected,
		Provider:       "wsagent",
		ConnectedSince: time.Now(),
		LastHeartbeat:  time.Now(),
		Metadata: map[string]string{
			"deploy_method": deployMethod,
			"nexus_addr":    creds.NexusAddr,
		},
	}

	e.mu.Lock()
	e.nodes[nodeID] = &wsNode{info: info, status: StatusConnected}
	e.mu.Unlock()

	return info, nil
}

func (e *WSAgentEngine) Disconnect(ctx context.Context, nodeID string) error {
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

func (e *WSAgentEngine) Exec(ctx context.Context, nodeID string, command string, timeout time.Duration) (*ExecResult, error) {
	e.mu.RLock()
	n, ok := e.nodes[nodeID]
	e.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("node %s not found", nodeID)
	}
	_ = n
	_ = command
	_ = timeout
	return nil, fmt.Errorf("ws-agent engine exec is handled by the Core connection registry, not this Deca adapter")
}

func (e *WSAgentEngine) Status(ctx context.Context, nodeID string) (EngineStatus, error) {
	e.mu.RLock()
	n, ok := e.nodes[nodeID]
	e.mu.RUnlock()
	if !ok {
		return StatusDisconnected, fmt.Errorf("node not found")
	}
	return n.status, nil
}

func (e *WSAgentEngine) ListNodes(ctx context.Context) ([]*NodeInfo, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make([]*NodeInfo, 0, len(e.nodes))
	for _, n := range e.nodes {
		cp := *n.info
		out = append(out, &cp)
	}
	return out, nil
}

func (e *WSAgentEngine) GetNode(ctx context.Context, nodeID string) (*NodeInfo, error) {
	e.mu.RLock()
	n, ok := e.nodes[nodeID]
	e.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("node %s not found", nodeID)
	}
	cp := *n.info
	return &cp, nil
}
