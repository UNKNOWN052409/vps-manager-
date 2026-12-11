package deca

import (
	"context"
	"strings"
	"testing"
)

func TestNewDockerEngine(t *testing.T) {
	e := NewDockerEngine()
	if e == nil {
		t.Fatal("NewDockerEngine returned nil")
	}
	if e.nodes == nil {
		t.Error("nodes map not initialized")
	}
	if e.Type() != EngineDocker {
		t.Errorf("Type() = %v, want %v", e.Type(), EngineDocker)
	}
	if e.Name() != "Docker Remote" {
		t.Errorf("Name() = %q, want %q", e.Name(), "Docker Remote")
	}
}

func TestDockerEngineCapabilities(t *testing.T) {
	e := NewDockerEngine()
	caps := e.Capabilities()
	if !caps.SupportsExec {
		t.Error("should support exec")
	}
	if !caps.SupportsGPU {
		t.Error("should support GPU")
	}
	if !caps.SupportsPersistent {
		t.Error("should support persistent")
	}
	if caps.MaxConcurrent != 5 {
		t.Errorf("MaxConcurrent = %d, want 5", caps.MaxConcurrent)
	}
	if caps.NeedsBinaryDeploy {
		t.Error("should not need binary deploy")
	}
}

func TestDockerEngineConnectNoHost(t *testing.T) {
	e := NewDockerEngine()
	ctx := context.Background()

	creds := Credentials{}
	_, err := e.Connect(ctx, creds)
	if err == nil {
		t.Error("Connect should fail with empty docker_host")
	}
	if err != nil && !strings.Contains(err.Error(), "docker_host required") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestDockerEngineConnectUnreachable(t *testing.T) {
	e := NewDockerEngine()
	ctx := context.Background()

	creds := Credentials{DockerHost: "localhost:29999"}
	_, err := e.Connect(ctx, creds)
	if err == nil {
		t.Error("Connect should fail for unreachable host")
	}
}

func TestDockerEngineDisconnect(t *testing.T) {
	e := NewDockerEngine()
	ctx := context.Background()

	e.mu.Lock()
	e.nodes["test-dkr"] = &dockerNode{
		info: &NodeInfo{ID: "test-dkr", Engine: EngineDocker, Status: StatusConnected, Provider: "docker"},
		host: "tcp://localhost:2375", status: StatusConnected,
	}
	e.mu.Unlock()

	err := e.Disconnect(ctx, "test-dkr")
	if err != nil {
		t.Errorf("Disconnect failed: %v", err)
	}

	e.mu.RLock()
	_, ok := e.nodes["test-dkr"]
	e.mu.RUnlock()
	if ok {
		t.Error("node still exists after disconnect")
	}
}

func TestDockerEngineDisconnectNotFound(t *testing.T) {
	e := NewDockerEngine()
	ctx := context.Background()
	err := e.Disconnect(ctx, "nonexistent")
	if err == nil {
		t.Error("Disconnect should fail for nonexistent node")
	}
}

func TestDockerEngineExecNotFound(t *testing.T) {
	e := NewDockerEngine()
	ctx := context.Background()
	_, err := e.Exec(ctx, "nonexistent", "echo test", 0)
	if err == nil {
		t.Error("Exec should fail for nonexistent node")
	}
}

func TestDockerEngineStatus(t *testing.T) {
	e := NewDockerEngine()
	ctx := context.Background()

	e.mu.Lock()
	e.nodes["test-dkr-status"] = &dockerNode{
		info: &NodeInfo{ID: "test-dkr-status", Engine: EngineDocker, Status: StatusConnected},
		host: "tcp://localhost:2375", status: StatusConnected,
	}
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		delete(e.nodes, "test-dkr-status")
		e.mu.Unlock()
	}()

	status, err := e.Status(ctx, "test-dkr-status")
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	if status != StatusConnected && status != StatusDisconnected {
		t.Errorf("Status = %v, want connected or disconnected", status)
	}
	t.Logf("Docker status for test daemon: %v", status)
}

func TestDockerEngineStatusNotFound(t *testing.T) {
	e := NewDockerEngine()
	ctx := context.Background()
	status, err := e.Status(ctx, "nonexistent")
	if err == nil {
		t.Error("Status should fail for nonexistent node")
	}
	if status != StatusDisconnected {
		t.Errorf("Status = %v, want %v", status, StatusDisconnected)
	}
}

func TestDockerEngineListNodes(t *testing.T) {
	e := NewDockerEngine()
	ctx := context.Background()

	nodes, err := e.ListNodes(ctx)
	if err != nil {
		t.Fatalf("ListNodes failed: %v", err)
	}
	if len(nodes) != 0 {
		t.Errorf("ListNodes returned %d nodes, want 0", len(nodes))
	}

	e.mu.Lock()
	e.nodes["dkr1"] = &dockerNode{
		info: &NodeInfo{ID: "dkr1", Engine: EngineDocker, Status: StatusConnected}, status: StatusConnected,
	}
	e.nodes["dkr2"] = &dockerNode{
		info: &NodeInfo{ID: "dkr2", Engine: EngineDocker, Status: StatusConnected}, status: StatusConnected,
	}
	e.mu.Unlock()

	nodes, err = e.ListNodes(ctx)
	if err != nil {
		t.Fatalf("ListNodes failed: %v", err)
	}
	if len(nodes) != 2 {
		t.Errorf("ListNodes returned %d nodes, want 2", len(nodes))
	}
}

func TestDockerEngineGetNode(t *testing.T) {
	e := NewDockerEngine()
	ctx := context.Background()

	e.mu.Lock()
	e.nodes["test-dkr-get"] = &dockerNode{
		info: &NodeInfo{ID: "test-dkr-get", Engine: EngineDocker, Status: StatusConnected, Provider: "docker"},
		host: "tcp://localhost:2375", status: StatusConnected,
	}
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		delete(e.nodes, "test-dkr-get")
		e.mu.Unlock()
	}()

	retrieved, err := e.GetNode(ctx, "test-dkr-get")
	if err != nil {
		t.Fatalf("GetNode failed: %v", err)
	}
	if retrieved.ID != "test-dkr-get" {
		t.Errorf("ID = %q, want 'test-dkr-get'", retrieved.ID)
	}
	if retrieved.Provider != "docker" {
		t.Errorf("Provider = %q, want 'docker'", retrieved.Provider)
	}

	_, err = e.GetNode(ctx, "nonexistent")
	if err == nil {
		t.Error("GetNode should fail for nonexistent node")
	}
}
