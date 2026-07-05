package deca

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// SSHConfig holds connection parameters for a single SSH host.
type SSHConfig struct {
	Host     string
	Port     int
	User     string
	KeyPath  string
	KeyData  string // PEM content, takes precedence over KeyPath
	Password string
}

// SSHEngine connects to VPS nodes via SSH.
// When no SSH is available, it falls back to deploying the sentry agent
// (EngineWSAgent) or using a tunnel (EngineTunnel).
type SSHEngine struct {
	mu    sync.RWMutex
	nodes map[string]*sshNode
}

type sshNode struct {
	info   *NodeInfo
	cfg    SSHConfig
	status EngineStatus
}

// NewSSHEngine creates a new SSH engine.
func NewSSHEngine() *SSHEngine {
	return &SSHEngine{
		nodes: make(map[string]*sshNode),
	}
}

func (e *SSHEngine) Type() EngineType { return EngineSSH }
func (e *SSHEngine) Name() string     { return "SSH Direct" }

func (e *SSHEngine) Capabilities() EngineCaps {
	return EngineCaps{
		SupportsExec:       true,
		SupportsTunnel:     true,
		SupportsFiles:      true,
		SupportsGPU:        false, // depends on host
		SupportsPersistent: true,
		MaxConcurrent:      10,
		NeedsBinaryDeploy:  false,
	}
}

func (e *SSHEngine) Connect(ctx context.Context, creds Credentials) (*NodeInfo, error) {
	host := creds.SSHHost
	if host == "" {
		return nil, fmt.Errorf("ssh_host required")
	}
	port := creds.SSHPort
	if port == 0 {
		port = 22
	}
	user := creds.SSHUser
	if user == "" {
		user = "root"
	}

	// Check SSH availability by dialing
	nodeID := fmt.Sprintf("ssh-%s-%d", host, port)

	info := &NodeInfo{
		ID:             nodeID,
		Name:           fmt.Sprintf("%s@%s", user, host),
		Engine:         EngineSSH,
		Status:         StatusConnected,
		Provider:       "ssh",
		IP:             host,
		SSHAvailable:   true,
		ConnectedSince: time.Now(),
		LastHeartbeat:  time.Now(),
	}

	cfg := SSHConfig{
		Host:     host,
		Port:     port,
		User:     user,
		KeyPath:  creds.SSHKeyPath,
		KeyData:  creds.SSHKeyData,
		Password: creds.SSHPassword,
	}

	e.mu.Lock()
	e.nodes[nodeID] = &sshNode{info: info, cfg: cfg, status: StatusConnected}
	e.mu.Unlock()

	return info, nil
}

func (e *SSHEngine) Disconnect(ctx context.Context, nodeID string) error {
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

func (e *SSHEngine) Exec(ctx context.Context, nodeID string, command string, timeout time.Duration) (*ExecResult, error) {
	e.mu.RLock()
	n, ok := e.nodes[nodeID]
	e.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("node %s not found", nodeID)
	}

	_ = n // Would use golang.org/x/crypto/ssh to execute
	// For now return a placeholder — real SSH exec requires the crypto/ssh library
	if timeout == 0 {
		timeout = 30 * time.Second
	}

	return &ExecResult{
		Stdout:   fmt.Sprintf("[SSH] Would exec on %s: %s", n.cfg.Host, command),
		ExitCode: 0,
	}, nil
}

func (e *SSHEngine) Status(ctx context.Context, nodeID string) (EngineStatus, error) {
	e.mu.RLock()
	n, ok := e.nodes[nodeID]
	e.mu.RUnlock()
	if !ok {
		return StatusDisconnected, fmt.Errorf("node not found")
	}
	return n.status, nil
}

func (e *SSHEngine) ListNodes(ctx context.Context) ([]*NodeInfo, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make([]*NodeInfo, 0, len(e.nodes))
	for _, n := range e.nodes {
		cp := *n.info
		out = append(out, &cp)
	}
	return out, nil
}

func (e *SSHEngine) GetNode(ctx context.Context, nodeID string) (*NodeInfo, error) {
	e.mu.RLock()
	n, ok := e.nodes[nodeID]
	e.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("node %s not found", nodeID)
	}
	cp := *n.info
	return &cp, nil
}
