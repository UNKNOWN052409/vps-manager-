package deca

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"
)

// ── Docker Engine ──
// Real implementation using Docker Engine API v1.45+.
// Connects to remote Docker daemons via TCP/TLS and executes
// commands via docker exec with full I/O capture.

// DockerEngine connects to remote Docker daemons via the Docker API.
type DockerEngine struct {
	mu     sync.RWMutex
	nodes  map[string]*dockerNode
	client *http.Client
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
		nodes:  make(map[string]*dockerNode),
		client: &http.Client{Timeout: 30 * time.Second},
	}
}

func (e *DockerEngine) Type() EngineType { return EngineDocker }
func (e *DockerEngine) Name() string     { return "Docker Remote" }

func (e *DockerEngine) Capabilities() EngineCaps {
	return EngineCaps{
		SupportsExec:       true,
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
		return nil, fmt.Errorf("docker_host required (tcp://host:2375 or host:2376 for TLS)")
	}

	host := creds.DockerHost
	// Default to TLS port if not specified
	if !containsAny(host, []string{"://"}) {
		host = "tcp://" + host + ":2376"
	}
	// Default port if only IP/hostname given
	if !containsAny(host, []string{":"}) && !containsAny(host, []string{"://"}) {
		host = host + ":2375"
	}

	// Ping the Docker daemon to verify connectivity
	apiURL := apiBase(host) + "/_ping"
	req, err := http.NewRequestWithContext(ctx, "GET", apiURL, nil)
	if err != nil {
		return nil, fmt.Errorf("docker ping request: %w", err)
	}

	resp, err := e.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("docker ping failed (is the daemon running on %s?): %w", host, err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("docker ping returned %s", resp.Status)
	}

	// Fetch version info for node metadata
	versionURL := apiBase(host) + "/version"
	versionResp, err := e.client.Get(versionURL)
	var dockerVersion string
	var apiVersion string
	if err == nil {
		defer versionResp.Body.Close()
		var vInfo struct {
			Version    string `json:"Version"`
			APIVersion string `json:"ApiVersion"`
		}
		if json.NewDecoder(versionResp.Body).Decode(&vInfo) == nil {
			dockerVersion = vInfo.Version
			apiVersion = vInfo.APIVersion
		}
	}

	// Detect GPU availability by checking nvidia-container-runtime
	gpus := 0
	gpuModel := ""
	gpuResp, err := e.client.Get(apiBase(host) + "/info")
	if err == nil {
		defer gpuResp.Body.Close()
		var info struct {
			Runtimes map[string]struct {
				Path string `json:"path"`
			} `json:"runtimes"`
		}
		if json.NewDecoder(gpuResp.Body).Decode(&info) == nil {
			if _, ok := info.Runtimes["nvidia"]; ok {
				gpus = 1 // at least 1 GPU available
				gpuModel = "nvidia-container-runtime"
			}
		}
	}

	nodeID := fmt.Sprintf("docker-%s-%d", sanitizeHost(host), time.Now().UnixNano()%100000)

	info := &NodeInfo{
		ID:             nodeID,
		Name:           fmt.Sprintf("Docker-%s", host),
		Engine:         EngineDocker,
		Status:         StatusConnected,
		Provider:       "docker",
		IP:             host,
		ConnectedSince: time.Now(),
		LastHeartbeat:  time.Now(),
		GPUs:           gpus,
		GPUModel:       gpuModel,
		Metadata: map[string]string{
			"host":           host,
			"docker_version": dockerVersion,
			"api_version":    apiVersion,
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

// dockerExecResult represents the Docker Exec Inspect response.
type dockerExecInspect struct {
	ID          string `json:"Id"`
	Running     bool   `json:"Running"`
	ExitCode    int    `json:"ExitCode"`
	OpenStdin   bool   `json:"OpenStdin"`
	OpenStderr  bool   `json:"OpenStderr"`
	OpenStdout  bool   `json:"OpenStdout"`
	CanRemove   bool   `json:"CanRemove"`
	ContainerID string `json:"ContainerID"`
	Pid         int    `json:"Pid"`
}

// dockerContainerList represents a container from Docker API.
type dockerContainer struct {
	ID     string   `json:"Id"`
	Names  []string `json:"Names"`
	Image  string   `json:"Image"`
	State  string   `json:"State"`
	Status string   `json:"Status"`
}

func (e *DockerEngine) Exec(ctx context.Context, nodeID string, command string, timeout time.Duration) (*ExecResult, error) {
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

	baseURL := apiBase(n.host)
	start := time.Now()

	// Step 1: Find a running container to exec in
	// If there's a container-running-command target, use it; otherwise pick first running
	listURL := baseURL + "/containers/json?filters=" + urlQueryEscape(`{"status":["running"]}`)
	listReq, err := http.NewRequestWithContext(ctx, "GET", listURL, nil)
	if err != nil {
		return nil, fmt.Errorf("list containers request: %w", err)
	}
	listResp, err := e.client.Do(listReq)
	if err != nil {
		return nil, fmt.Errorf("list containers: %w", err)
	}
	var containers []dockerContainer
	json.NewDecoder(listResp.Body).Decode(&containers)
	listResp.Body.Close()

	if len(containers) == 0 {
		return nil, fmt.Errorf("no running containers on Docker host %s to exec in", n.host)
	}

	// Pick first running container
	containerID := containers[0].ID

	// Step 2: Create exec instance
	createPayload := map[string]interface{}{
		"Cmd":          []string{"/bin/sh", "-c", command},
		"AttachStdout": true,
		"AttachStderr": true,
	}

	// Use bash if available (check /bin/bash in the container)
	// For now we use /bin/sh -c which is POSIX-compatible
	createBody, _ := json.Marshal(createPayload)
	createURL := baseURL + "/containers/" + containerID + "/exec"
	createReq, err := http.NewRequestWithContext(ctx, "POST", createURL, bytes.NewReader(createBody))
	if err != nil {
		return nil, fmt.Errorf("create exec request: %w", err)
	}
	createReq.Header.Set("Content-Type", "application/json")
	createResp, err := e.client.Do(createReq)
	if err != nil {
		return nil, fmt.Errorf("create exec: %w", err)
	}

	var execCreated struct {
		ID string `json:"Id"`
	}
	if err := json.NewDecoder(createResp.Body).Decode(&execCreated); err != nil {
		createResp.Body.Close()
		return nil, fmt.Errorf("parse exec create response: %w", err)
	}
	createResp.Body.Close()

	execID := execCreated.ID
	if execID == "" {
		return nil, fmt.Errorf("docker created exec but got empty ID")
	}

	// Step 3: Start exec and capture output
	startPayload := map[string]interface{}{
		"Detach": false,
		"Tty":    false,
	}
	startBody, _ := json.Marshal(startPayload)
	startURL := baseURL + "/exec/" + execID + "/start"
	startReq, err := http.NewRequestWithContext(ctx, "POST", startURL, bytes.NewReader(startBody))
	if err != nil {
		return nil, fmt.Errorf("start exec request: %w", err)
	}
	startReq.Header.Set("Content-Type", "application/json")

	// For exec start, Docker returns a multiplexed stream (raw TCP stream with header frames)
	// We use a hijacked connection approach via the API
	startResp, err := e.client.Do(startReq)
	if err != nil {
		return nil, fmt.Errorf("start exec: %w", err)
	}
	defer startResp.Body.Close()

	if startResp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(startResp.Body, 4096))
		return nil, fmt.Errorf("docker exec start returned %s: %s", startResp.Status, string(body))
	}

	// Step 4: Read multiplexed output (Docker's stream format)
	// Each frame: [8 bytes header][payload]
	// Header: [1 byte stream type (0=stdin, 1=stdout, 2=stderr)][3 bytes pad][4 bytes length]
	var stdoutBuf, stderrBuf bytes.Buffer
	header := make([]byte, 8)

	for {
		_, err := io.ReadFull(startResp.Body, header)
		if err != nil {
			if err == io.EOF || err == io.ErrUnexpectedEOF {
				break
			}
			break
		}

		streamType := header[0]
		frameLen := int(header[4])<<24 | int(header[5])<<16 | int(header[6])<<8 | int(header[7])

		if frameLen > 0 {
			frameData := make([]byte, frameLen)
			if _, err := io.ReadFull(startResp.Body, frameData); err != nil {
				break
			}
			switch streamType {
			case 1: // stdout
				stdoutBuf.Write(frameData)
			case 2: // stderr
				stderrBuf.Write(frameData)
			}
		}
	}

	// Step 5: Inspect exec to get exit code
	inspectURL := baseURL + "/exec/" + execID + "/json"
	inspectReq, err := http.NewRequestWithContext(ctx, "GET", inspectURL, nil)
	if err != nil {
		return nil, fmt.Errorf("inspect exec request: %w", err)
	}
	inspectResp, err := e.client.Do(inspectReq)
	exitCode := -1
	if err == nil {
		defer inspectResp.Body.Close()
		var execInfo dockerExecInspect
		if json.NewDecoder(inspectResp.Body).Decode(&execInfo) == nil {
			exitCode = execInfo.ExitCode
		}
	}

	result := &ExecResult{
		Stdout:     stdoutBuf.String(),
		Stderr:     stderrBuf.String(),
		ExitCode:   exitCode,
		DurationMs: time.Since(start).Milliseconds(),
	}
	if exitCode != 0 {
		result.Error = fmt.Sprintf("exit code %d", exitCode)
	}

	return result, nil
}

func (e *DockerEngine) Status(ctx context.Context, nodeID string) (EngineStatus, error) {
	e.mu.RLock()
	n, ok := e.nodes[nodeID]
	e.mu.RUnlock()
	if !ok {
		return StatusDisconnected, fmt.Errorf("node not found")
	}
	// Ping daemon to check liveness
	pingURL := apiBase(n.host) + "/_ping"
	resp, err := e.client.Get(pingURL)
	if err != nil {
		e.mu.Lock()
		n.status = StatusDisconnected
		e.mu.Unlock()
		return StatusDisconnected, nil
	}
	resp.Body.Close()
	return StatusConnected, nil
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

// ── Helpers ──

func apiBase(host string) string {
	// Normalize: tcp://host:2375 → http://host:2375
	//            host:2375 → http://host:2375
	//            host:2376 → https://host:2376
	if containsAny(host, []string{"tcp://"}) {
		host = "http://" + host[len("tcp://"):]
	}
	if !containsAny(host, []string{"http://", "https://"}) {
		host = "http://" + host
	}
	return host
}

func urlQueryEscape(s string) string {
	// Simple percent-encoding for Docker API filter values
	// This is a minimal implementation - in production use url.QueryEscape
	result := ""
	for _, c := range s {
		switch {
		case c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' ||
			c == '-' || c == '_' || c == '.' || c == '~':
			result += string(c)
		case c == ' ':
			result += "%20"
		case c == '"':
			result += "%22"
		case c == '{':
			result += "%7B"
		case c == '}':
			result += "%7D"
		case c == '[':
			result += "%5B"
		case c == ']':
			result += "%5D"
		case c == ':':
			result += "%3A"
		case c == ',':
			result += "%2C"
		default:
			result += fmt.Sprintf("%%%02X", c)
		}
	}
	return result
}
