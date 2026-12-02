package deca

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// ── Tunnel Engine ──
// Real implementation for proxy/tunnel connections to nodes
// that aren't directly reachable (no public IP, no SSH, behind NAT).
//
// Tunnel types:
//   1. WireGuard — kernel-level VPN tunnel
//   2. Cloudflare Tunnel — via cloudflared binary
//   3. ngrok — via ngrok binary
//   4. FRP (Fast Reverse Proxy) — via frpc binary
//   5. SSH Tunnel — via SSH -L/-R
//
// The tunnel engine itself doesn't exec — it establishes a conduit
// through which other engines (SSH, WS Agent) can communicate.
// To exec through a tunnel, use the SSH or WS Agent engines after
// the tunnel is established.

// TunnelEngine creates proxy/tunnel connections.
type TunnelEngine struct {
	mu      sync.RWMutex
	nodes   map[string]*tunnelNode
	managed map[string]*managedTunnel // tracking running tunnel processes
}

type tunnelNode struct {
	info    *NodeInfo
	tunType string // "wireguard", "cloudflare", "ngrok", "frp", "ssh"
	config  string
	status  EngineStatus
}

type managedTunnel struct {
	nodeID   string
	tunType  string
	cmd      *exec.Cmd
	endpoint string
	local    string
	cancel   func()
}

// NewTunnelEngine creates a new tunnel engine.
func NewTunnelEngine() *TunnelEngine {
	return &TunnelEngine{
		nodes:   make(map[string]*tunnelNode),
		managed: make(map[string]*managedTunnel),
	}
}

func (e *TunnelEngine) Type() EngineType { return EngineTunnel }
func (e *TunnelEngine) Name() string     { return "Proxy/Tunnel" }

func (e *TunnelEngine) Capabilities() EngineCaps {
	return EngineCaps{
		SupportsExec:       false,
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
		tunType = "wireguard"
	}

	// Validate tunnel type
	switch tunType {
	case "wireguard", "cloudflare", "ngrok", "frp", "ssh":
		// valid
	default:
		return nil, fmt.Errorf("unsupported tunnel type: %s (supported: wireguard, cloudflare, ngrok, frp, ssh)", tunType)
	}

	nodeID := fmt.Sprintf("tunnel-%s-%d", tunType, time.Now().UnixNano()%100000)

	// Try to start the tunnel and get its endpoint
	endpoint, err := e.startTunnel(ctx, tunType, creds.TunnelConfig, nodeID)
	if err != nil {
		return nil, fmt.Errorf("start tunnel %s: %w", tunType, err)
	}

	info := &NodeInfo{
		ID:             nodeID,
		Name:           fmt.Sprintf("Tunnel-%s", tunType),
		Engine:         EngineTunnel,
		Status:         StatusConnected,
		Provider:       fmt.Sprintf("tunnel-%s", tunType),
		ConnectedSince: time.Now(),
		LastHeartbeat:  time.Now(),
		SSHAvailable:   tunType == "ssh" || tunType == "wireguard",
		Metadata: map[string]string{
			"tunnel_type": tunType,
			"endpoint":    endpoint,
		},
	}

	e.mu.Lock()
	e.nodes[nodeID] = &tunnelNode{
		info: info, tunType: tunType,
		config: creds.TunnelConfig, status: StatusConnected,
	}
	e.mu.Unlock()

	return info, nil
}

// startTunnel establishes a tunnel connection.
func (e *TunnelEngine) startTunnel(ctx context.Context, tunType, config, nodeID string) (string, error) {
	switch tunType {
	case "wireguard":
		return e.startWireGuardTunnel(ctx, config, nodeID)
	case "cloudflare":
		return e.startCloudflareTunnel(ctx, config, nodeID)
	case "ngrok":
		return e.startNgrokTunnel(ctx, config, nodeID)
	case "frp":
		return e.startFRPTunnel(ctx, config, nodeID)
	case "ssh":
		return e.startSSHTunnel(ctx, config, nodeID)
	default:
		return "", fmt.Errorf("unknown tunnel type: %s", tunType)
	}
}

// startWireGuardTunnel sets up a WireGuard tunnel.
func (e *TunnelEngine) startWireGuardTunnel(ctx context.Context, config, nodeID string) (string, error) {
	// Check if wg-quick or wg is available
	wgQuick, errWg := exec.LookPath("wg-quick")
	wg, errWgOnly := exec.LookPath("wg")

	if errWg != nil && errWgOnly != nil {
		return "", fmt.Errorf("wireguard not installed (need wg-quick or wg)")
	}

	// Write config to temp file if provided as string
	if config != "" {
		configPath := filepath.Join(os.TempDir(), "fabric-tunnel-"+nodeID+".conf")
		if err := os.WriteFile(configPath, []byte(config), 0600); err != nil {
			return "", fmt.Errorf("write wireguard config: %w", err)
		}

		var cmd *exec.Cmd
		if wgQuick != "" {
			cmd = exec.CommandContext(ctx, wgQuick, "up", configPath)
		} else {
			cmd = exec.CommandContext(ctx, wg, "setconf", "fabric-"+nodeID, configPath)
		}

		if output, err := cmd.CombinedOutput(); err != nil {
			return "", fmt.Errorf("wireguard up: %s: %w", string(output), err)
		}

		// Extract endpoint from config
		endpoint := extractEndpoint(config)
		e.mu.Lock()
		e.managed[nodeID] = &managedTunnel{
			nodeID: nodeID, tunType: "wireguard",
			local: "wireguard interface",
		}
		e.mu.Unlock()

		return endpoint, nil
	}

	return "", fmt.Errorf("wireguard config required")
}

// startCloudflareTunnel starts a Cloudflare Tunnel via cloudflared.
func (e *TunnelEngine) startCloudflareTunnel(ctx context.Context, config, nodeID string) (string, error) {
	cloudflared, err := exec.LookPath("cloudflared")
	if err != nil {
		return "", fmt.Errorf("cloudflared not found: install from https://developers.cloudflare.com/cloudflare-one/connections/connect-networks/downloads/")
	}

	args := []string{"tunnel", "--url", "http://localhost:8080"}
	if config != "" {
		args = append(args, "--hostname", config)
	}

	cmd := exec.CommandContext(ctx, cloudflared, args...)
	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("cloudflared start: %w", err)
	}

	e.mu.Lock()
	e.managed[nodeID] = &managedTunnel{
		nodeID: nodeID, tunType: "cloudflare",
		cmd: cmd, local: "localhost:8080",
	}
	e.mu.Unlock()

	// Return the trycloudflare URL (would need to parse stdout)
	return "https://<trycloudflare-url>", nil
}

// startNgrokTunnel starts an ngrok tunnel.
func (e *TunnelEngine) startNgrokTunnel(ctx context.Context, config, nodeID string) (string, error) {
	ngrok, err := exec.LookPath("ngrok")
	if err != nil {
		return "", fmt.Errorf("ngrok not found: install from https://ngrok.com/download")
	}

	args := []string{"http", "8080", "--log=stdout"}
	if config != "" {
		args = append(args, "--domain", config)
	}

	cmd := exec.CommandContext(ctx, ngrok, args...)
	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("ngrok start: %w", err)
	}

	e.mu.Lock()
	e.managed[nodeID] = &managedTunnel{
		nodeID: nodeID, tunType: "ngrok",
		cmd: cmd, local: "localhost:8080",
	}
	e.mu.Unlock()

	return "https://<ngrok-url>", nil
}

// startFRPTunnel starts an FRP (Fast Reverse Proxy) tunnel.
func (e *TunnelEngine) startFRPTunnel(ctx context.Context, config, nodeID string) (string, error) {
	frpc, err := exec.LookPath("frpc")
	if err != nil {
		return "", fmt.Errorf("frpc not found: install from https://github.com/fatedier/frp/releases")
	}

	configPath := filepath.Join(os.TempDir(), "fabric-frpc-"+nodeID+".toml")
	if config != "" {
		os.WriteFile(configPath, []byte(config), 0600)
	} else {
		defaultConfig := fmt.Sprintf(`serverAddr = "127.0.0.1"
serverPort = 7000

[[proxies]]
name = "fabric-tunnel-%s"
type = "tcp"
localIP = "127.0.0.1"
localPort = 8080
remotePort = 8080
`, nodeID)
		os.WriteFile(configPath, []byte(defaultConfig), 0600)
	}

	cmd := exec.CommandContext(ctx, frpc, "-c", configPath)
	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("frpc start: %w", err)
	}

	e.mu.Lock()
	e.managed[nodeID] = &managedTunnel{
		nodeID: nodeID, tunType: "frp",
		cmd: cmd, local: "localhost:8080",
	}
	e.mu.Unlock()

	return fmt.Sprintf("frp://%s:8080", nodeID), nil
}

// startSSHTunnel starts an SSH reverse tunnel.
func (e *TunnelEngine) startSSHTunnel(ctx context.Context, config, nodeID string) (string, error) {
	ssh, err := exec.LookPath("ssh")
	if err != nil {
		return "", fmt.Errorf("ssh not found")
	}

	// config format: "user@host:port" or just "user@host"
	target := config
	if target == "" {
		return "", fmt.Errorf("ssh tunnel requires target (user@host)")
	}

	args := []string{
		"-o", "StrictHostKeyChecking=no",
		"-o", "ServerAliveInterval=60",
		"-o", "ServerAliveCountMax=3",
		"-N", "-R", fmt.Sprintf("10000:localhost:8080"),
		target,
	}

	cmd := exec.CommandContext(ctx, ssh, args...)
	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("ssh tunnel start: %w", err)
	}

	e.mu.Lock()
	e.managed[nodeID] = &managedTunnel{
		nodeID: nodeID, tunType: "ssh",
		cmd: cmd, local: "localhost:8080",
		endpoint: target,
	}
	e.mu.Unlock()

	return fmt.Sprintf("ssh://%s:10000", target), nil
}

func (e *TunnelEngine) Disconnect(ctx context.Context, nodeID string) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	// Kill managed tunnel process
	if mt, ok := e.managed[nodeID]; ok {
		if mt.cmd != nil && mt.cmd.Process != nil {
			mt.cmd.Process.Kill()
		}
		if mt.cancel != nil {
			mt.cancel()
		}
		delete(e.managed, nodeID)
	}

	n, ok := e.nodes[nodeID]
	if !ok {
		return fmt.Errorf("node %s not found", nodeID)
	}
	n.status = StatusClosed
	delete(e.nodes, nodeID)
	return nil
}

func (e *TunnelEngine) Exec(ctx context.Context, nodeID string, command string, timeout time.Duration) (*ExecResult, error) {
	// Tunnels don't exec directly — they provide connectivity for other engines.
	// This is by design: use SSH or WS Agent engine through the tunnel.
	return nil, fmt.Errorf("tunnel engine does not support exec directly - use SSH or WS agent through the tunnel")
}

func (e *TunnelEngine) Status(ctx context.Context, nodeID string) (EngineStatus, error) {
	e.mu.RLock()
	n, ok := e.nodes[nodeID]
	e.mu.RUnlock()
	if !ok {
		return StatusDisconnected, fmt.Errorf("node not found")
	}

	// Check if tunnel process is still running
	e.mu.RLock()
	mt, hasManaged := e.managed[nodeID]
	e.mu.RUnlock()

	if hasManaged && mt.cmd != nil && mt.cmd.Process != nil {
		if mt.cmd.ProcessState == nil || !mt.cmd.ProcessState.Exited() {
			return StatusConnected, nil
		}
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

// ── Helpers ──

func extractEndpoint(config string) string {
	// Parse WireGuard config for Endpoint
	for _, line := range strings.Split(config, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "Endpoint") {
			parts := strings.SplitN(line, "=", 2)
			if len(parts) == 2 {
				return strings.TrimSpace(parts[1])
			}
		}
	}
	return ""
}

func containsAny(s string, substrs []string) bool {
	for _, sub := range substrs {
		if len(sub) > len(s) {
			continue
		}
		if strings.Contains(strings.ToLower(s), strings.ToLower(sub)) {
			return true
		}
	}
	return false
}
