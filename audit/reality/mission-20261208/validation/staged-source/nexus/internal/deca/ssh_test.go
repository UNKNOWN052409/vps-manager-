package deca

import (
	"context"
	"testing"
)

func TestSSHEngineType(t *testing.T) {
	e := NewSSHEngine()
	if e.Type() != EngineSSH {
		t.Errorf("expected EngineSSH, got %v", e.Type())
	}
	if e.Name() == "" {
		t.Error("expected non-empty name")
	}
}

func TestSSHEngineCapabilities(t *testing.T) {
	e := NewSSHEngine()
	caps := e.Capabilities()
	if !caps.SupportsExec {
		t.Error("SSH should support exec")
	}
	if !caps.SupportsFiles {
		t.Error("SSH should support file transfer")
	}
	if caps.MaxConcurrent <= 0 {
		t.Error("MaxConcurrent should be > 0")
	}
}

func TestSSHEngineConnect_NoCreds(t *testing.T) {
	e := NewSSHEngine()
	_, err := e.Connect(context.Background(), Credentials{})
	if err == nil {
		t.Error("expected error with empty credentials")
	}
}

func TestSSHEngineDisconnect_NotFound(t *testing.T) {
	e := NewSSHEngine()
	err := e.Disconnect(context.Background(), "nonexistent")
	if err == nil {
		t.Error("expected error for nonexistent node")
	}
}

func TestSSHEngineExec_NotFound(t *testing.T) {
	e := NewSSHEngine()
	_, err := e.Exec(context.Background(), "nonexistent", "echo hi", 0)
	if err == nil {
		t.Error("expected error for nonexistent node")
	}
}

func TestSSHEngineStatus_NotFound(t *testing.T) {
	e := NewSSHEngine()
	_, err := e.Status(context.Background(), "nonexistent")
	if err == nil {
		t.Error("expected error for nonexistent node")
	}
}

func TestSSHEngineListNodes_Empty(t *testing.T) {
	e := NewSSHEngine()
	nodes, err := e.ListNodes(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(nodes) != 0 {
		t.Errorf("expected 0 nodes, got %d", len(nodes))
	}
}

func TestSSHEngineGetNode_NotFound(t *testing.T) {
	e := NewSSHEngine()
	_, err := e.GetNode(context.Background(), "nonexistent")
	if err == nil {
		t.Error("expected error for nonexistent node")
	}
}
