package deca

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestNewLightningEngine(t *testing.T) {
	e := NewLightningEngine()
	if e == nil {
		t.Fatal("NewLightningEngine returned nil")
	}
	if e.nodes == nil {
		t.Error("nodes map not initialized")
	}
	if e.Type() != EngineLightning {
		t.Errorf("Type() = %v, want %v", e.Type(), EngineLightning)
	}
	if e.Name() != "Lightning AI" {
		t.Errorf("Name() = %q, want %q", e.Name(), "Lightning AI")
	}
	if e.client == nil {
		t.Error("http client not initialized")
	}
}

func TestLightningEngineCapabilities(t *testing.T) {
	e := NewLightningEngine()
	caps := e.Capabilities()

	if !caps.SupportsExec {
		t.Error("should support exec")
	}
	if !caps.SupportsGPU {
		t.Error("should support GPU")
	}
	if caps.SupportsPersistent {
		t.Error("should not support persistent")
	}
	if caps.MaxConcurrent != 2 {
		t.Errorf("MaxConcurrent = %d, want 2", caps.MaxConcurrent)
	}
	if caps.NeedsBinaryDeploy {
		t.Error("should not need binary deploy")
	}
}

func TestLightningEngineConnectNoToken(t *testing.T) {
	e := NewLightningEngine()
	ctx := context.Background()

	creds := Credentials{}
	_, err := e.Connect(ctx, creds)
	if err == nil {
		t.Error("Connect should fail with empty token")
	}
	if err != nil && !strings.Contains(err.Error(), "lightning_token required") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestLightningEngineConnectInvalidToken(t *testing.T) {
	e := NewLightningEngine()
	ctx := context.Background()

	creds := Credentials{LightningToken: "invalid-token-12345"}
	_, err := e.Connect(ctx, creds)
	if err == nil {
		t.Error("Connect should fail with invalid token")
	}
}

func TestLightningEngineDisconnect(t *testing.T) {
	e := NewLightningEngine()
	ctx := context.Background()

	creds := Credentials{LightningToken: "test-token"}
	_, err := e.Connect(ctx, creds)
	if err != nil {
		t.Logf("Connect failed (expected with invalid token): %v", err)
		// Set up a node manually for disconnect test
		e.mu.Lock()
		e.nodes["lightning-test"] = &lightningNode{
			info: &NodeInfo{
				ID: "lightning-test", Engine: EngineLightning, Status: StatusConnected,
			},
			token: "test-token", status: StatusConnected,
		}
		e.mu.Unlock()
	}

	err = e.Disconnect(ctx, "lightning-test")
	if err != nil {
		t.Fatalf("Disconnect failed: %v", err)
	}

	e.mu.RLock()
	_, ok := e.nodes["lightning-test"]
	e.mu.RUnlock()
	if ok {
		t.Error("node still exists after disconnect")
	}
}

func TestLightningEngineDisconnectNotFound(t *testing.T) {
	e := NewLightningEngine()
	ctx := context.Background()
	err := e.Disconnect(ctx, "nonexistent")
	if err == nil {
		t.Error("Disconnect should fail for nonexistent node")
	}
}

func TestLightningEngineExecNotFound(t *testing.T) {
	e := NewLightningEngine()
	ctx := context.Background()
	_, err := e.Exec(ctx, "nonexistent", "echo test", 0)
	if err == nil {
		t.Error("Exec should fail for nonexistent node")
	}
}

func TestLightningEngineStatusNotFound(t *testing.T) {
	e := NewLightningEngine()
	ctx := context.Background()

	status, err := e.Status(ctx, "nonexistent")
	if err == nil {
		t.Error("Status should fail for nonexistent node")
	}
	if status != StatusDisconnected {
		t.Errorf("Status = %v, want %v", status, StatusDisconnected)
	}
}

func TestLightningEngineListNodes(t *testing.T) {
	e := NewLightningEngine()
	ctx := context.Background()

	nodes, err := e.ListNodes(ctx)
	if err != nil {
		t.Fatalf("ListNodes failed: %v", err)
	}
	if len(nodes) != 0 {
		t.Errorf("ListNodes returned %d nodes, want 0", len(nodes))
	}

	e.mu.Lock()
	e.nodes["ln1"] = &lightningNode{
		info:   &NodeInfo{ID: "ln1", Engine: EngineLightning, Status: StatusConnected},
		status: StatusConnected,
	}
	e.nodes["ln2"] = &lightningNode{
		info:   &NodeInfo{ID: "ln2", Engine: EngineLightning, Status: StatusConnected},
		status: StatusConnected,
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

func TestLightningEngineGetNode(t *testing.T) {
	e := NewLightningEngine()
	ctx := context.Background()

	e.mu.Lock()
	e.nodes["ln-get"] = &lightningNode{
		info: &NodeInfo{
			ID: "ln-get", Engine: EngineLightning, Status: StatusConnected, Provider: "lightning.ai",
		},
		status: StatusConnected,
	}
	e.mu.Unlock()

	retrieved, err := e.GetNode(ctx, "ln-get")
	if err != nil {
		t.Fatalf("GetNode failed: %v", err)
	}
	if retrieved.ID != "ln-get" {
		t.Errorf("ID = %q, want 'ln-get'", retrieved.ID)
	}
	if retrieved.Engine != EngineLightning {
		t.Errorf("Engine = %v, want %v", retrieved.Engine, EngineLightning)
	}
	if retrieved.Provider != "lightning.ai" {
		t.Errorf("Provider = %q, want 'lightning.ai'", retrieved.Provider)
	}

	_, err = e.GetNode(ctx, "nonexistent")
	if err == nil {
		t.Error("GetNode should fail for nonexistent node")
	}
}

func TestLightningEngineExecWithNode(t *testing.T) {
	e := NewLightningEngine()
	ctx := context.Background()

	e.mu.Lock()
	e.nodes["ln-exec"] = &lightningNode{
		info: &NodeInfo{
			ID: "ln-exec", Engine: EngineLightning, Status: StatusConnected,
		},
		token: "test-token", workspace: "test-ws", status: StatusConnected,
	}
	e.mu.Unlock()

	result, err := e.Exec(ctx, "ln-exec", "echo hello", 5*time.Second)
	if err != nil {
		t.Logf("Exec with bad API token: %v", err)
	}
	if result != nil {
		t.Logf("Exec returned result: exit=%d, stdout_len=%d", result.ExitCode, len(result.Stdout))
	}
}
