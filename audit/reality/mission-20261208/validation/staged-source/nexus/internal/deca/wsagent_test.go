package deca

import (
	"context"
	"testing"
)

func TestNewWSAgentEngine(t *testing.T) {
	e := NewWSAgentEngine()
	if e == nil {
		t.Fatal("NewWSAgentEngine returned nil")
	}
	if e.nodes == nil {
		t.Error("nodes map not initialized")
	}
	if e.Type() != EngineWSAgent {
		t.Errorf("Type() = %v, want %v", e.Type(), EngineWSAgent)
	}
	if e.Name() != "WS Agent (Sentry)" {
		t.Errorf("Name() = %q, want %q", e.Name(), "WS Agent (Sentry)")
	}
}

func TestWSAgentEngineCapabilities(t *testing.T) {
	e := NewWSAgentEngine()
	caps := e.Capabilities()
	if !caps.SupportsExec {
		t.Error("should support exec")
	}
	if !caps.NeedsBinaryDeploy {
		t.Error("should need binary deploy (sentry agent)")
	}
}

func TestWSAgentEngineDisconnectNotFound(t *testing.T) {
	e := NewWSAgentEngine()
	ctx := context.Background()
	err := e.Disconnect(ctx, "nonexistent")
	if err == nil {
		t.Error("Disconnect should fail for nonexistent node")
	}
}

func TestWSAgentEngineDisconnect(t *testing.T) {
	e := NewWSAgentEngine()
	// Use a node without agentHost/agentPort to skip HTTP call
	e.mu.Lock()
	e.nodes["test-ws"] = &wsNode{
		info:   &NodeInfo{ID: "test-ws", Engine: EngineWSAgent, Status: StatusConnected, Provider: "ws-agent"},
		status: StatusConnected,
	}
	e.mu.Unlock()

	ctx := context.Background()
	err := e.Disconnect(ctx, "test-ws")
	if err != nil {
		t.Errorf("Disconnect failed: %v", err)
	}
	e.mu.RLock()
	_, ok := e.nodes["test-ws"]
	e.mu.RUnlock()
	if ok {
		t.Error("node still exists after disconnect")
	}
}

func TestWSAgentEngineExecNotFound(t *testing.T) {
	e := NewWSAgentEngine()
	ctx := context.Background()
	_, err := e.Exec(ctx, "nonexistent", "echo test", 0)
	if err == nil {
		t.Error("Exec should fail for nonexistent node")
	}
}

func TestWSAgentEngineStatus(t *testing.T) {
	e := NewWSAgentEngine()
	ctx := context.Background()

	e.mu.Lock()
	e.nodes["test-ws-st"] = &wsNode{
		info:   &NodeInfo{ID: "test-ws-st", Engine: EngineWSAgent, Status: StatusConnected},
		status: StatusConnected,
	}
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		delete(e.nodes, "test-ws-st")
		e.mu.Unlock()
	}()

	status, err := e.Status(ctx, "test-ws-st")
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	if status != StatusConnected {
		t.Errorf("Status = %v, want %v", status, StatusConnected)
	}
}

func TestWSAgentEngineStatusNotFound(t *testing.T) {
	e := NewWSAgentEngine()
	ctx := context.Background()
	status, err := e.Status(ctx, "nonexistent")
	if err == nil {
		t.Error("Status should fail for nonexistent node")
	}
	if status != StatusDisconnected {
		t.Errorf("Status = %v, want %v", status, StatusDisconnected)
	}
}

func TestWSAgentEngineListNodes(t *testing.T) {
	e := NewWSAgentEngine()
	ctx := context.Background()

	nodes, err := e.ListNodes(ctx)
	if err != nil {
		t.Fatalf("ListNodes failed: %v", err)
	}
	if len(nodes) != 0 {
		t.Errorf("ListNodes returned %d nodes, want 0", len(nodes))
	}

	e.mu.Lock()
	e.nodes["ws1"] = &wsNode{
		info: &NodeInfo{ID: "ws1", Engine: EngineWSAgent, Status: StatusConnected}, status: StatusConnected,
	}
	e.nodes["ws2"] = &wsNode{
		info: &NodeInfo{ID: "ws2", Engine: EngineWSAgent, Status: StatusConnected}, status: StatusConnected,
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

func TestWSAgentEngineGetNode(t *testing.T) {
	e := NewWSAgentEngine()
	ctx := context.Background()

	e.mu.Lock()
	e.nodes["test-ws-get"] = &wsNode{
		info:   &NodeInfo{ID: "test-ws-get", Engine: EngineWSAgent, Status: StatusConnected, Provider: "ws-agent"},
		status: StatusConnected,
	}
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		delete(e.nodes, "test-ws-get")
		e.mu.Unlock()
	}()

	retrieved, err := e.GetNode(ctx, "test-ws-get")
	if err != nil {
		t.Fatalf("GetNode failed: %v", err)
	}
	if retrieved.ID != "test-ws-get" {
		t.Errorf("ID = %q, want 'test-ws-get'", retrieved.ID)
	}
	if retrieved.Provider != "ws-agent" {
		t.Errorf("Provider = %q, want 'ws-agent'", retrieved.Provider)
	}
	_, err = e.GetNode(ctx, "nonexistent")
	if err == nil {
		t.Error("GetNode should fail for nonexistent node")
	}
}
