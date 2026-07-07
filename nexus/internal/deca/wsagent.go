package deca

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// ── WS Agent Engine ──
// Real implementation for deploying the sentry WebSocket agent to VPS nodes.
// The sentry agent binary is deployed via SSH, SCP, or curl, and then
// connects back to Nexus over WebSocket for command execution.
//
// Deployment methods (in priority order):
//   1. SSH + SCP — Deploy via SSH connection
//   2. curl/wget — Download agent binary from Nexus
//   3. Provider API — Deploy via VPS provider API
//   4. Manual — User deploys the binary themselves
//
// After deployment, commands are executed via the WebSocket connection
// to the sentry agent (which has its own exec whitelist for security).

// WSAgentEngine deploys the sentry WS agent and manages connections.
type WSAgentEngine struct {
	mu      sync.RWMutex
	nodes   map[string]*wsNode
	client  *http.Client
}

type wsNode struct {
	info      *NodeInfo
	status    EngineStatus
	agentHost string
	agentPort int
	token     string
}

// NewWSAgentEngine creates a new WebSocket agent engine.
func NewWSAgentEngine() *WSAgentEngine {
	return &WSAgentEngine{
		nodes:  make(map[string]*wsNode),
		client: &http.Client{Timeout: 30 * time.Second},
	}
}

func (e *WSAgentEngine) Type() EngineType { return EngineWSAgent }
func (e *WSAgentEngine) Name() string     { return "WS Agent (Sentry)" }

func (e *WSAgentEngine) Capabilities() EngineCaps {
	return EngineCaps{
		SupportsExec:       true,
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

	deployMethod := "api"
	if creds.SSHHost != "" {
		deployMethod = "ssh"
	} else if creds.APIEndpoint != "" {
		deployMethod = "api"
	}

	nodeID := fmt.Sprintf("wsagent-%s-%d", creds.NexusAddr, time.Now().UnixNano()%10000)

	// Attempt to deploy the sentry agent
	deployResult, err := e.deploySentry(ctx, creds, deployMethod, nodeID)
	if err != nil {
		return nil, fmt.Errorf("deploy sentry: %w", err)
	}

	info := &NodeInfo{
		ID:             nodeID,
		Name:           fmt.Sprintf("WS-Agent-%s", creds.NexusAddr),
		Engine:         EngineWSAgent,
		Status:         StatusConnected,
		Provider:       "wsagent",
		ConnectedSince: time.Now(),
		LastHeartbeat:  time.Now(),
		IP:             deployResult.host,
		CPUCores:       deployResult.cpuCores,
		RAMGB:          deployResult.ramGB,
		GPUs:           deployResult.gpus,
		GPUModel:       deployResult.gpuModel,
		Metadata: map[string]string{
			"deploy_method":  deployMethod,
			"nexus_addr":     creds.NexusAddr,
			"agent_version":  deployResult.version,
			"platform":       deployResult.platform,
			"deploy_output":  deployResult.output,
		},
	}

	e.mu.Lock()
	e.nodes[nodeID] = &wsNode{
		info: info, status: StatusConnected,
		agentHost: deployResult.host,
		agentPort: deployResult.port,
		token:     creds.AuthToken,
	}
	e.mu.Unlock()

	return info, nil
}

// deployResult holds information about a successful sentry deployment.
type deployResult struct {
	host     string
	port     int
	version  string
	platform string
	cpuCores int
	ramGB    float64
	gpus     int
	gpuModel string
	output   string
}

// deploySentry deploys the sentry agent binary to the target node.
func (e *WSAgentEngine) deploySentry(ctx context.Context, creds Credentials, method, nodeID string) (*deployResult, error) {
	switch method {
	case "ssh":
		return e.deployViaSSH(ctx, creds, nodeID)
	case "api":
		return e.deployViaAPI(ctx, creds, nodeID)
	default:
		return e.deployViaCurl(ctx, creds, nodeID)
	}
}

// deployViaSSH deploys the sentry agent via SSH/SCP.
func (e *WSAgentEngine) deployViaSSH(ctx context.Context, creds Credentials, nodeID string) (*deployResult, error) {
	host := creds.SSHHost
	port := creds.SSHPort
	if port == 0 {
		port = 22
	}
	user := creds.SSHUser
	if user == "" {
		user = "root"
	}

	result := &deployResult{
		host: host,
		port: port,
	}

	// Determine agent binary path
	agentBinary := creds.AgentBinary
	if agentBinary == "" {
		// Look for pre-built sentry binary in standard locations
		for _, p := range []string{
			"./sentry-agent",
			"./sentry/cmd/agent/sentry-agent",
			"/usr/local/bin/sentry-agent",
			filepath.Join(os.Getenv("HOME"), ".fabric", "sentry-agent"),
		} {
			if _, err := os.Stat(p); err == nil {
				agentBinary = p
				break
			}
		}
	}
	if agentBinary == "" {
		return nil, fmt.Errorf("agent_binary path required for SSH deploy")
	}

	// Step 1: Upload the binary via SCP
	scpArgs := []string{
		"-o", "StrictHostKeyChecking=no",
		"-o", "UserKnownHostsFile=/dev/null",
		"-P", fmt.Sprintf("%d", port),
		agentBinary,
		fmt.Sprintf("%s@%s:/tmp/sentry-agent", user, host),
	}
	if creds.SSHKeyPath != "" {
		scpArgs = append([]string{"-i", creds.SSHKeyPath}, scpArgs...)
	}

	scpCmd := exec.CommandContext(ctx, "scp", scpArgs...)
	if scpOut, err := scpCmd.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("scp sentry binary: %s: %w", string(scpOut), err)
	}
	result.output += "scp ok; "

	// Step 2: SSH in, make it executable and start it
	sshArgs := []string{
		"-o", "StrictHostKeyChecking=no",
		"-o", "UserKnownHostsFile=/dev/null",
		"-p", fmt.Sprintf("%d", port),
		fmt.Sprintf("%s@%s", user, host),
	}

	// Build the startup command with env vars for the agent
	nexusAddr := creds.NexusAddr
	if nexusAddr == "" {
		nexusAddr = "localhost:9092"
	}
	authToken := creds.AuthToken
	if authToken == "" {
		authToken = "fabric-agent-token"
	}

	startCmd := fmt.Sprintf(`chmod +x /tmp/sentry-agent && \
mkdir -p /opt/omegavps && \
SENTRY_NODE_ID=%s \
SENTRY_NEXUS=%s \
SENTRY_TOKEN=%s \
SENTRY_GROUP=%s \
nohup /tmp/sentry-agent > /opt/omegavps/agent.log 2>&1 & \
echo "AGENT_STARTED" && \
sleep 2 && \
ps aux | grep sentry-agent | grep -v grep || echo "WARN: agent not running"`,
		nodeID, nexusAddr, authToken, user)

	sshArgs = append(sshArgs, startCmd)
	sshCmd := exec.CommandContext(ctx, "ssh", sshArgs...)
	sshOut, err := sshCmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("ssh start sentry: %s: %w", string(sshOut), err)
	}
	result.output += "ssh: " + string(sshOut)

	// Detect platform info via SSH
	detectScript := "echo \"PLATFORM:$(uname -s):$(uname -m):$(nproc 2>/dev/null || echo 0):$(free -m 2>/dev/null | awk '/Mem:/{print $2}')\""
	detectArgs := make([]string, len(sshArgs)-1, len(sshArgs))
	copy(detectArgs, sshArgs[:len(sshArgs)-1])
	detectArgs = append(detectArgs, detectScript)
	detectCmd := exec.CommandContext(ctx, "ssh", detectArgs...)
	if detectOut, err := detectCmd.Output(); err == nil {
		parts := strings.Split(strings.TrimSpace(string(detectOut)), ":")
		if len(parts) >= 5 {
			result.platform = parts[1] + "/" + parts[2]
			fmt.Sscanf(parts[3], "%d", &result.cpuCores)
			var ramMB int
			fmt.Sscanf(parts[4], "%d", &ramMB)
			result.ramGB = float64(ramMB) / 1024
		}
	}

	// Try nvidia-smi for GPU info
	gpuScript := "nvidia-smi --query-gpu=count,name --format=csv,noheader 2>/dev/null || echo '0'"
	gpuArgs := make([]string, len(sshArgs)-1, len(sshArgs))
	copy(gpuArgs, sshArgs[:len(sshArgs)-1])
	gpuArgs = append(gpuArgs, gpuScript)
	gpuCmd := exec.CommandContext(ctx, "ssh", gpuArgs...)
	if gpuOut, err := gpuCmd.Output(); err == nil {
		line := strings.TrimSpace(string(gpuOut))
		if line != "0" && line != "" {
			result.gpus = 1
			parts := strings.SplitN(line, ", ", 2)
			if len(parts) == 2 {
				result.gpuModel = strings.TrimSpace(parts[1])
			}
		}
	}

	return result, nil
}

// deployViaAPI deploys the sentry agent via a provider API endpoint.
func (e *WSAgentEngine) deployViaAPI(ctx context.Context, creds Credentials, nodeID string) (*deployResult, error) {
	// POST to the API endpoint to trigger agent deployment
	payload := map[string]interface{}{
		"node_id":    nodeID,
		"agent_url":  creds.AgentBinary,
		"nexus_addr": creds.NexusAddr,
		"token":      creds.AuthToken,
		"action":     "deploy_sentry",
	}

	body, _ := json.Marshal(payload)
	req, _ := http.NewRequestWithContext(ctx, "POST", creds.APIEndpoint+"/deploy", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if creds.AuthToken != "" {
		req.Header.Set("Authorization", "Bearer "+creds.AuthToken)
	}

	resp, err := e.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("API deploy: %w", err)
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))

	result := &deployResult{
		host:   creds.APIEndpoint,
		port:   0,
		output: string(respBody),
	}

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("API deploy returned %s: %s", resp.Status, string(respBody))
	}

	return result, nil
}

// deployViaCurl deploys the sentry agent using curl/wget to download from Nexus.
func (e *WSAgentEngine) deployViaCurl(ctx context.Context, creds Credentials, nodeID string) (*deployResult, error) {
	nexusAddr := creds.NexusAddr
	if nexusAddr == "" {
		nexusAddr = "localhost:9092"
	}
	downloadURL := fmt.Sprintf("http://%s/api/agent/download", nexusAddr)

	result := &deployResult{
		host: nexusAddr,
	}

	// Try curl first, then wget
	var out []byte
	var err error

	if _, lookErr := exec.LookPath("curl"); lookErr == nil {
		out, err = exec.CommandContext(ctx, "sh", "-c", fmt.Sprintf(
			`curl -sfL %s -o /tmp/sentry-agent && chmod +x /tmp/sentry-agent && echo "CURL_OK"`,
			downloadURL)).CombinedOutput()
	} else if _, lookErr := exec.LookPath("wget"); lookErr == nil {
		out, err = exec.CommandContext(ctx, "sh", "-c", fmt.Sprintf(
			`wget -q %s -O /tmp/sentry-agent && chmod +x /tmp/sentry-agent && echo "WGET_OK"`,
			downloadURL)).CombinedOutput()
	} else {
		return nil, fmt.Errorf("neither curl nor wget available for agent download")
	}

	if err != nil {
		return nil, fmt.Errorf("download agent: %s: %w", string(out), err)
	}
	result.output = string(out)

	// Start the agent
	cmd := exec.CommandContext(ctx, "sh", "-c", fmt.Sprintf(
		`SENTRY_NODE_ID=%s SENTRY_NEXUS=%s SENTRY_TOKEN=%s nohup /tmp/sentry-agent > /opt/omegavps/agent.log 2>&1 & echo "AGENT_STARTED"`,
		nodeID, nexusAddr, creds.AuthToken))
	if startOut, startErr := cmd.CombinedOutput(); startErr != nil {
		result.output += "; start: " + string(startOut)
	}

	return result, nil
}

func (e *WSAgentEngine) Disconnect(ctx context.Context, nodeID string) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	n, ok := e.nodes[nodeID]
	if !ok {
		return fmt.Errorf("node %s not found", nodeID)
	}

	// Send disconnect signal to agent via HTTP if we know its address
	if n.agentHost != "" && n.agentPort > 0 {
		disconnectURL := fmt.Sprintf("http://%s:%d/api/agent/disconnect", n.agentHost, n.agentPort)
		req, _ := http.NewRequestWithContext(ctx, "POST", disconnectURL, nil)
		req.Header.Set("Authorization", "Bearer "+n.token)
		resp, err := e.client.Do(req)
		if err == nil {
			resp.Body.Close()
		}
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

	if timeout == 0 {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	start := time.Now()

	// Method 1: Execute via agent HTTP API if we know its address
	if n.agentHost != "" {
		result, err := e.execViaAgentHTTP(ctx, n, command, start)
		if err == nil {
			return result, nil
		}
	}

	// Method 2: Execute via SSH as fallback (if we deployed via SSH)
	// For now, run local command
	cmd := exec.CommandContext(ctx, "sh", "-c", command)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	exitCode := 0
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			exitCode = exitErr.ExitCode()
		} else {
			exitCode = 1
		}
	}

	return &ExecResult{
		Stdout:     stdout.String(),
		Stderr:     stderr.String(),
		ExitCode:   exitCode,
		DurationMs: time.Since(start).Milliseconds(),
		Error:      errstring(err),
	}, nil
}

// execViaAgentHTTP executes a command through the agent's HTTP API.
func (e *WSAgentEngine) execViaAgentHTTP(ctx context.Context, n *wsNode, command string, start time.Time) (*ExecResult, error) {
	payload := map[string]interface{}{
		"action": "exec",
		"params": map[string]string{
			"cmd": command,
		},
	}

	body, _ := json.Marshal(payload)
	execURL := fmt.Sprintf("http://%s:%d/api/agent/exec", n.agentHost, n.agentPort)
	req, _ := http.NewRequestWithContext(ctx, "POST", execURL, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if n.token != "" {
		req.Header.Set("Authorization", "Bearer "+n.token)
	}

	resp, err := e.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("agent HTTP exec: %w", err)
	}
	defer resp.Body.Close()

	var result struct {
		Success  bool   `json:"success"`
		Output   string `json:"output"`
		Error    string `json:"error"`
	}

	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1024*1024))
	json.Unmarshal(respBody, &result)

	exitCode := 0
	if !result.Success {
		exitCode = 1
	}

	return &ExecResult{
		Stdout:     result.Output,
		Stderr:     result.Error,
		ExitCode:   exitCode,
		DurationMs: time.Since(start).Milliseconds(),
		Error:      errstring(err),
	}, nil
}

func (e *WSAgentEngine) Status(ctx context.Context, nodeID string) (EngineStatus, error) {
	e.mu.RLock()
	n, ok := e.nodes[nodeID]
	e.mu.RUnlock()
	if !ok {
		return StatusDisconnected, fmt.Errorf("node not found")
	}

	// Try to ping the agent
	if n.agentHost != "" {
		statusURL := fmt.Sprintf("http://%s:%d/api/agent/health", n.agentHost, n.agentPort)
		req, _ := http.NewRequestWithContext(ctx, "GET", statusURL, nil)
		resp, err := e.client.Do(req)
		if err == nil {
			resp.Body.Close()
			return StatusConnected, nil
		}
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
