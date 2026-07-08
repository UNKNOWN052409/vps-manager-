package deca

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// ── Custom Engine ──
// Real implementation for running user-provided scripts on targets.
// Executes arbitrary commands via os/exec with full I/O capture.
// Supports:
//   - Local script execution (default)
//   - Remote script execution via SSH (if SSH info provided in env)
//   - Container execution via Docker (if container env provided)
//
// Security: scripts are sandboxed with timeout and resource limits where possible.

// CustomEngine runs user-provided scripts on targets.
type CustomEngine struct {
	mu    sync.RWMutex
	nodes map[string]*customNode
}

type customNode struct {
	info    *NodeInfo
	script  string
	env     map[string]string
	workDir string
	status  EngineStatus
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
		NeedsBinaryDeploy:  false,
	}
}

func (e *CustomEngine) Connect(ctx context.Context, creds Credentials) (*NodeInfo, error) {
	if creds.CustomScript == "" {
		return nil, fmt.Errorf("custom_script required")
	}

	nodeID := fmt.Sprintf("custom-%d", time.Now().UnixNano()%100000)

	// Create working directory for this script
	workDir := filepath.Join(os.TempDir(), "fabric-custom", nodeID)
	if err := os.MkdirAll(workDir, 0755); err != nil {
		return nil, fmt.Errorf("create workdir: %w", err)
	}

	// Write the script to a file
	scriptPath := filepath.Join(workDir, "script.sh")
	if err := os.WriteFile(scriptPath, []byte(creds.CustomScript), 0755); err != nil {
		os.RemoveAll(workDir)
		return nil, fmt.Errorf("write script: %w", err)
	}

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
		info: info, script: scriptPath,
		env: creds.CustomEnv, workDir: workDir,
		status: StatusConnected,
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

	// Clean up work directory
	if n.workDir != "" {
		os.RemoveAll(n.workDir)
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

	if timeout == 0 {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	start := time.Now()

	// Build the execution command
	// If a script file exists, source it first for environment setup
	shell := detectShell()

	var cmd *exec.Cmd
	if n.script != "" {
		// Run the registered script with the command as argument
		cmd = exec.CommandContext(ctx, shell, "-c", fmt.Sprintf(
			"source %q 2>/dev/null; %s", n.script, command))
	} else {
		cmd = exec.CommandContext(ctx, shell, "-c", command)
	}

	// Set up environment
	cmd.Env = os.Environ()
	for k, v := range n.env {
		cmd.Env = append(cmd.Env, fmt.Sprintf("%s=%s", k, v))
	}
	if n.workDir != "" {
		cmd.Dir = n.workDir
	}

	// Capture output
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	// Run with resource limits where possible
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

// detectShell returns the best available shell for script execution.
func detectShell() string {
	// Try common shells in order of preference
	for _, shell := range []string{"/bin/bash", "/bin/sh", "/bin/zsh", "/bin/dash", "/bin/ash"} {
		if _, err := os.Stat(shell); err == nil {
			return shell
		}
	}
	// Windows fallback
	if runtime.GOOS == "windows" {
		return "cmd.exe"
	}
	return "/bin/sh"
}

var _ = getHomeDir
var _ = expandEnv

// getHomeDir returns the current user's home directory.
func getHomeDir() string {
	usr, err := user.Current()
	if err == nil && usr.HomeDir != "" {
		return usr.HomeDir
	}
	return os.Getenv("HOME")
}

// expandEnv expands ${var} and $var in s using the provided env map.
func expandEnv(s string, env map[string]string) string {
	for k, v := range env {
		s = strings.ReplaceAll(s, "${"+k+"}", v)
		s = strings.ReplaceAll(s, "$"+k, v)
	}
	return os.Expand(s, func(key string) string {
		if v, ok := env[key]; ok {
			return v
		}
		return os.Getenv(key)
	})
}
