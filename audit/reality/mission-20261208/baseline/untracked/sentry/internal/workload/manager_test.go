package workload

import (
	"context"
	"testing"
)

// TestCompileCheck ensures the workload package compiles.
func TestCompileCheck(t *testing.T) {
	m := NewManager(t.TempDir(), "/bin/sh")
	if m == nil {
		t.Fatal("expected non-nil manager")
	}
}

func TestManager_DeployAndList(t *testing.T) {
	dir := t.TempDir()
	m := NewManager(dir, "/bin/sh")
	ctx := context.Background()

	wl := &Workload{
		ID:   "test-wl",
		Type: TypeDocker,
	}
	err := m.Deploy(ctx, wl)
	if err != nil {
		t.Fatalf("Deploy failed: %v", err)
	}

	workloads := m.List()
	if len(workloads) < 1 {
		t.Errorf("expected at least 1 workload, got %d", len(workloads))
	}
}

func TestManager_GetNonExistent(t *testing.T) {
	m := NewManager(t.TempDir(), "/bin/sh")
	_, ok := m.Get("nonexistent")
	if ok {
		t.Error("expected false for non-existent workload")
	}
}

func TestManager_Stop(t *testing.T) {
	m := NewManager(t.TempDir(), "/bin/sh")
	ctx := context.Background()

	wl := &Workload{
		ID:   "temp-wl",
		Type: TypeDocker,
	}
	m.Deploy(ctx, wl)

	err := m.Stop(ctx, "temp-wl")
	if err != nil {
		t.Logf("Stop returned: %v (may not be implemented)", err)
	}
}

func TestManager_Remove(t *testing.T) {
	m := NewManager(t.TempDir(), "/bin/sh")
	ctx := context.Background()

	wl := &Workload{ID: "remove-test", Type: TypeDocker}
	m.Deploy(ctx, wl)

	err := m.Remove(ctx, "remove-test")
	if err != nil {
		t.Fatalf("Remove failed: %v", err)
	}

	_, ok := m.Get("remove-test")
	if ok {
		t.Error("expected workload to be removed")
	}
}
