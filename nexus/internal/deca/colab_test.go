package deca

import (
	"context"
	"testing"
)

func TestNewColabEngine(t *testing.T) {
	e := NewColabEngine()
	if e == nil {
		t.Fatal("NewColabEngine returned nil")
	}
	if e.nodes == nil {
		t.Error("nodes map not initialized")
	}
	if e.Type() != EngineColab {
		t.Errorf("Type() = %v, want %v", e.Type(), EngineColab)
	}
	if e.Name() != "Google Colab" {
		t.Errorf("Name() = %q, want %q", e.Name(), "Google Colab")
	}
}

func TestColabEngineCapabilities(t *testing.T) {
	e := NewColabEngine()
	caps := e.Capabilities()
	if !caps.SupportsGPU {
		t.Error("should support GPU")
	}
	if caps.NeedsBinaryDeploy {
		t.Error("should not need binary deploy")
	}
}

func TestColabEngineConnectNoCookie(t *testing.T) {
	e := NewColabEngine()
	ctx := context.Background()
	creds := Credentials{}
	_, err := e.Connect(ctx, creds)
	if err == nil {
		t.Error("Connect should fail without colab cookie")
	}
}

func TestColabEngineDisconnect(t *testing.T) {
	e := NewColabEngine()
	ctx := context.Background()

	e.mu.Lock()
	e.nodes["test-colab"] = &colabNode{
		info:   &NodeInfo{ID: "test-colab", Engine: EngineColab, Status: StatusConnected, Provider: "colab"},
		cookie: "test-cookie", status: StatusConnected,
	}
	e.mu.Unlock()

	err := e.Disconnect(ctx, "test-colab")
	if err != nil {
		t.Errorf("Disconnect failed: %v", err)
	}
	e.mu.RLock()
	_, ok := e.nodes["test-colab"]
	e.mu.RUnlock()
	if ok {
		t.Error("node still exists after disconnect")
	}
}

func TestColabEngineDisconnectNotFound(t *testing.T) {
	e := NewColabEngine()
	ctx := context.Background()
	err := e.Disconnect(ctx, "nonexistent")
	if err == nil {
		t.Error("Disconnect should fail for nonexistent node")
	}
}

func TestColabEngineExecNotFound(t *testing.T) {
	e := NewColabEngine()
	ctx := context.Background()
	_, err := e.Exec(ctx, "nonexistent", "print('hello')", 0)
	if err == nil {
		t.Error("Exec should fail for nonexistent node")
	}
}

func TestColabEngineStatus(t *testing.T) {
	e := NewColabEngine()
	ctx := context.Background()

	e.mu.Lock()
	e.nodes["test-colab-st"] = &colabNode{
		info:   &NodeInfo{ID: "test-colab-st", Engine: EngineColab, Status: StatusConnected},
		cookie: "test-cookie", status: StatusConnected,
	}
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		delete(e.nodes, "test-colab-st")
		e.mu.Unlock()
	}()

	status, err := e.Status(ctx, "test-colab-st")
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	if status != StatusConnected {
		t.Errorf("Status = %v, want %v", status, StatusConnected)
	}
}

func TestColabEngineStatusNotFound(t *testing.T) {
	e := NewColabEngine()
	ctx := context.Background()
	status, err := e.Status(ctx, "nonexistent")
	if err == nil {
		t.Error("Status should fail for nonexistent node")
	}
	if status != StatusDisconnected {
		t.Errorf("Status = %v, want %v", status, StatusDisconnected)
	}
}

func TestColabEngineListNodes(t *testing.T) {
	e := NewColabEngine()
	ctx := context.Background()

	nodes, err := e.ListNodes(ctx)
	if err != nil {
		t.Fatalf("ListNodes failed: %v", err)
	}
	if len(nodes) != 0 {
		t.Errorf("ListNodes returned %d nodes, want 0", len(nodes))
	}

	e.mu.Lock()
	e.nodes["col1"] = &colabNode{
		info: &NodeInfo{ID: "col1", Engine: EngineColab, Status: StatusConnected}, status: StatusConnected,
	}
	e.nodes["col2"] = &colabNode{
		info: &NodeInfo{ID: "col2", Engine: EngineColab, Status: StatusConnected}, status: StatusConnected,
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

func TestColabEngineGetNode(t *testing.T) {
	e := NewColabEngine()
	ctx := context.Background()

	e.mu.Lock()
	e.nodes["test-colab-get"] = &colabNode{
		info:   &NodeInfo{ID: "test-colab-get", Engine: EngineColab, Status: StatusConnected, Provider: "colab"},
		cookie: "test-cookie", status: StatusConnected,
	}
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		delete(e.nodes, "test-colab-get")
		e.mu.Unlock()
	}()

	retrieved, err := e.GetNode(ctx, "test-colab-get")
	if err != nil {
		t.Fatalf("GetNode failed: %v", err)
	}
	if retrieved.ID != "test-colab-get" {
		t.Errorf("ID = %q, want 'test-colab-get'", retrieved.ID)
	}
	if retrieved.Provider != "colab" {
		t.Errorf("Provider = %q, want 'colab'", retrieved.Provider)
	}
	_, err = e.GetNode(ctx, "nonexistent")
	if err == nil {
		t.Error("GetNode should fail for nonexistent node")
	}
}
