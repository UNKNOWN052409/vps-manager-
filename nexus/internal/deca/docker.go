package deca

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// DockerEngine connects to remote Docker daemons.
// Executes commands via `docker exec` or container management.
type DockerEngine struct {
	mu    sync.RWMutex
	nodes map[string]*dockerNode
}

type dockerNode struct {
	info   *NodeInfo
	host   string
	cert   string
	status EngineStatus
}

// NewDockerEngine creates a new Docker engine.
func NewDockerEngine() *DockerEngine {
	return &DockerEngine{
		nodes: make(map[string]*dockerNode),
	}
}

func (e *DockerEngine) Type() EngineType { return EngineDocker }
func (e *DockerEngine) Name() string     { return "Docker Remote" }

func (e *DockerEngine) Capabilities() EngineCaps {
	return EngineCaps{
		SupportsExec:       false,
		SupportsTunnel:     true,
		SupportsFiles:      true,
		SupportsGPU:        true,
		SupportsPersistent: true,
		MaxConcurrent:      5,
		NeedsBinaryDeploy:  false,
	}
}

func (e *DockerEngine) Connect(ctx context.Context, creds Credentials) (*NodeInfo, error) {
	if creds.DockerHost == "" {
		return nil, fmt.Errorf("docker_host required (tcp://host:2375)")
	}

	host := creds.DockerHost
	nodeID := fmt.Sprintf("docker-%d", time.Now().UnixNano()%100000)

	info := &NodeInfo{
		ID:             nodeID,
		Name:           fmt.Sprintf("Docker-%s", host),
		Engine:         EngineDocker,
		Status:         StatusConnected,
		Provider:       "docker",
		IP:             host,
		ConnectedSince: time.Now(),
		LastHeartbeat:  time.Now(),
		GPUs:           0, // depends on host
		CPUCores:       0, // detected at runtime
		Metadata: map[string]string{
			"host": host,
		},
	}

	e.mu.Lock()
	e.nodes[nodeID] = &dockerNode{info: info, host: host, cert: creds.DockerCert, status: StatusConnected}
	e.mu.Unlock()

	return info, nil
}

func (e *DockerEngine) Disconnect(ctx context.Context, nodeID string) error {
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

func (e *DockerEngine) Exec(ctx context.Context, nodeID string, command string, timeout time.Duration) (*ExecResult, error) {
	e.mu.RLock()
	n, ok := e.nodes[nodeID]
	e.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("node %s not found", nodeID)
	}
	_ = n
	_ = command
	_ = timeout
	return nil, fmt.Errorf("docker engine exec is unavailable until Docker API exec adapter is configured")
}

func (e *DockerEngine) Status(ctx context.Context, nodeID string) (EngineStatus, error) {
	e.mu.RLock()
	n, ok := e.nodes[nodeID]
	e.mu.RUnlock()
	if !ok {
		return StatusDisconnected, fmt.Errorf("node not found")
	}
	return n.status, nil
}

func (e *DockerEngine) ListNodes(ctx context.Context) ([]*NodeInfo, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make([]*NodeInfo, 0, len(e.nodes))
	for _, n := range e.nodes {
		cp := *n.info
		out = append(out, &cp)
	}
	return out, nil
}

func (e *DockerEngine) GetNode(ctx context.Context, nodeID string) (*NodeInfo, error) {
	e.mu.RLock()
	n, ok := e.nodes[nodeID]
	e.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("node %s not found", nodeID)
	}
	cp := *n.info
	return &cp, nil
}
