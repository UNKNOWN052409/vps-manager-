package deca

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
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

	client, err := e.dial(ctx, cfg, 10*time.Second)
	if err != nil {
		return nil, err
	}
	_ = client.Close()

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
	if timeout == 0 {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	start := time.Now()
	client, err := e.dial(ctx, n.cfg, timeout)
	if err != nil {
		return nil, err
	}
	defer client.Close()

	session, err := client.NewSession()
	if err != nil {
		return nil, err
	}
	defer session.Close()

	var stdout, stderr bytes.Buffer
	session.Stdout = &stdout
	session.Stderr = &stderr

	done := make(chan error, 1)
	go func() { done <- session.Run(command) }()

	var runErr error
	select {
	case <-ctx.Done():
		_ = session.Signal(ssh.SIGKILL)
		_ = session.Close()
		runErr = ctx.Err()
	case runErr = <-done:
	}

	res := &ExecResult{
		Stdout:     stdout.String(),
		Stderr:     stderr.String(),
		ExitCode:   0,
		DurationMs: time.Since(start).Milliseconds(),
	}
	if runErr != nil {
		res.Error = runErr.Error()
		res.ExitCode = 1
		if exitErr, ok := runErr.(*ssh.ExitError); ok {
			res.ExitCode = exitErr.ExitStatus()
		}
	}
	return res, nil
}

func (e *SSHEngine) dial(ctx context.Context, cfg SSHConfig, timeout time.Duration) (*ssh.Client, error) {
	auth, err := sshAuthMethods(cfg)
	if err != nil {
		return nil, err
	}
	hostKeyCallback, err := sshHostKeyCallback()
	if err != nil {
		return nil, err
	}
	sshCfg := &ssh.ClientConfig{
		User:            cfg.User,
		Auth:            auth,
		HostKeyCallback: hostKeyCallback,
		Timeout:         timeout,
	}
	addr := net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port))
	dialer := &net.Dialer{Timeout: timeout}
	netConn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	conn, chans, reqs, err := ssh.NewClientConn(netConn, addr, sshCfg)
	if err != nil {
		_ = netConn.Close()
		return nil, err
	}
	return ssh.NewClient(conn, chans, reqs), nil
}

func sshAuthMethods(cfg SSHConfig) ([]ssh.AuthMethod, error) {
	var methods []ssh.AuthMethod
	if cfg.KeyData != "" {
		signer, err := ssh.ParsePrivateKey([]byte(cfg.KeyData))
		if err != nil {
			return nil, fmt.Errorf("parse ssh key data: %w", err)
		}
		methods = append(methods, ssh.PublicKeys(signer))
	} else if cfg.KeyPath != "" {
		key, err := os.ReadFile(cfg.KeyPath)
		if err != nil {
			return nil, fmt.Errorf("read ssh key %s: %w", cfg.KeyPath, err)
		}
		signer, err := ssh.ParsePrivateKey(key)
		if err != nil {
			return nil, fmt.Errorf("parse ssh key %s: %w", cfg.KeyPath, err)
		}
		methods = append(methods, ssh.PublicKeys(signer))
	}
	if cfg.Password != "" {
		methods = append(methods, ssh.Password(cfg.Password), ssh.KeyboardInteractive(func(user, instruction string, questions []string, echos []bool) ([]string, error) {
			answers := make([]string, len(questions))
			for i := range answers {
				answers[i] = cfg.Password
			}
			return answers, nil
		}))
	}
	if len(methods) == 0 {
		return nil, fmt.Errorf("ssh auth required: provide key or password")
	}
	return methods, nil
}

func sshHostKeyCallback() (ssh.HostKeyCallback, error) {
	if os.Getenv("FABRIC_SSH_INSECURE_HOST_KEY") == "true" {
		return ssh.InsecureIgnoreHostKey(), nil
	}
	knownHostsPath := os.Getenv("FABRIC_SSH_KNOWN_HOSTS")
	if knownHostsPath == "" {
		home, _ := os.UserHomeDir()
		knownHostsPath = filepath.Join(home, ".ssh", "known_hosts")
	}
	if _, err := os.Stat(knownHostsPath); err != nil {
		return nil, fmt.Errorf("known_hosts required at %s (or set FABRIC_SSH_KNOWN_HOSTS / FABRIC_SSH_INSECURE_HOST_KEY=true)", knownHostsPath)
	}
	return knownhosts.New(knownHostsPath)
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
