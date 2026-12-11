package deca

import (
	"context"
	"testing"
)

func TestNewRenderEngine(t *testing.T) {
	e := NewRenderEngine()
	if e == nil {
		t.Fatal("NewRenderEngine returned nil")
	}
	if e.nodes == nil {
		t.Error("nodes map not initialized")
	}
	if e.Type() != EngineRender {
		t.Errorf("Type() = %v, want %v", e.Type(), EngineRender)
	}
	if e.Name() != "Render Farm" {
		t.Errorf("Name() = %q, want %q", e.Name(), "Render Farm")
	}
}

func TestRenderEngineCapabilities(t *testing.T) {
	e := NewRenderEngine()
	caps := e.Capabilities()
	if !caps.SupportsExec {
		t.Error("should support exec")
	}
	if caps.SupportsTunnel {
		t.Error("should not support tunnel")
	}
	if !caps.SupportsGPU {
		t.Error("should support GPU")
	}
	if caps.MaxConcurrent != 10 {
		t.Errorf("MaxConcurrent = %d, want 10", caps.MaxConcurrent)
	}
}

func TestRenderEngineDisconnect(t *testing.T) {
	e := NewRenderEngine()
	ctx := context.Background()

	e.mu.Lock()
	e.nodes["test-render"] = &renderNode{
		info:     &NodeInfo{ID: "test-render", Engine: EngineRender, Status: StatusConnected, Provider: "blender"},
		provider: "blender", status: StatusConnected,
	}
	e.mu.Unlock()

	err := e.Disconnect(ctx, "test-render")
	if err != nil {
		t.Errorf("Disconnect failed: %v", err)
	}
	e.mu.RLock()
	_, ok := e.nodes["test-render"]
	e.mu.RUnlock()
	if ok {
		t.Error("node still exists after disconnect")
	}
}

func TestRenderEngineDisconnectNotFound(t *testing.T) {
	e := NewRenderEngine()
	ctx := context.Background()
	err := e.Disconnect(ctx, "nonexistent")
	if err == nil {
		t.Error("Disconnect should fail for nonexistent node")
	}
}

func TestRenderEngineExecNotFound(t *testing.T) {
	e := NewRenderEngine()
	ctx := context.Background()
	_, err := e.Exec(ctx, "nonexistent", "render", 0)
	if err == nil {
		t.Error("Exec should fail for nonexistent node")
	}
}

func TestRenderEngineStatus(t *testing.T) {
	e := NewRenderEngine()
	ctx := context.Background()

	e.mu.Lock()
	e.nodes["test-render-st"] = &renderNode{
		info:     &NodeInfo{ID: "test-render-st", Engine: EngineRender, Status: StatusConnected},
		provider: "blender", endpoint: "local", status: StatusConnected,
	}
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		delete(e.nodes, "test-render-st")
		e.mu.Unlock()
	}()

	status, err := e.Status(ctx, "test-render-st")
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	if status != StatusConnected {
		t.Errorf("Status = %v, want %v", status, StatusConnected)
	}
}

func TestRenderEngineStatusNotFound(t *testing.T) {
	e := NewRenderEngine()
	ctx := context.Background()
	status, err := e.Status(ctx, "nonexistent")
	if err == nil {
		t.Error("Status should fail for nonexistent node")
	}
	if status != StatusDisconnected {
		t.Errorf("Status = %v, want %v", status, StatusDisconnected)
	}
}

func TestRenderEngineListNodes(t *testing.T) {
	e := NewRenderEngine()
	ctx := context.Background()

	nodes, err := e.ListNodes(ctx)
	if err != nil {
		t.Fatalf("ListNodes failed: %v", err)
	}
	if len(nodes) != 0 {
		t.Errorf("ListNodes returned %d nodes, want 0", len(nodes))
	}

	e.mu.Lock()
	e.nodes["ren1"] = &renderNode{
		info: &NodeInfo{ID: "ren1", Engine: EngineRender, Status: StatusConnected}, status: StatusConnected,
	}
	e.nodes["ren2"] = &renderNode{
		info: &NodeInfo{ID: "ren2", Engine: EngineRender, Status: StatusConnected}, status: StatusConnected,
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

func TestRenderEngineGetNode(t *testing.T) {
	e := NewRenderEngine()
	ctx := context.Background()

	e.mu.Lock()
	e.nodes["test-render-get"] = &renderNode{
		info:     &NodeInfo{ID: "test-render-get", Engine: EngineRender, Status: StatusConnected, Provider: "octane"},
		provider: "octane", status: StatusConnected,
	}
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		delete(e.nodes, "test-render-get")
		e.mu.Unlock()
	}()

	retrieved, err := e.GetNode(ctx, "test-render-get")
	if err != nil {
		t.Fatalf("GetNode failed: %v", err)
	}
	if retrieved.ID != "test-render-get" {
		t.Errorf("ID = %q, want 'test-render-get'", retrieved.ID)
	}
	if retrieved.Provider != "octane" {
		t.Errorf("Provider = %q, want 'octane'", retrieved.Provider)
	}
	_, err = e.GetNode(ctx, "nonexistent")
	if err == nil {
		t.Error("GetNode should fail for nonexistent node")
	}
}
