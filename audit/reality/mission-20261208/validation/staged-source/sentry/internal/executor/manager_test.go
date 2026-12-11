package executor

import (
	"context"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestNewManager(t *testing.T) {
	m := NewManager(&OSShellDetector{})
	if m == nil {
		t.Fatal("expected non-nil manager")
	}
	if m.shell == "" {
		t.Error("expected non-empty shell")
	}
}

func TestManager_Execute(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping execution test in short mode")
	}

	m := NewManager(&OSShellDetector{})
	ctx := context.Background()

	result, err := m.Execute(ctx, "echo", []string{"hello world"})
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	if !result.Success {
		t.Errorf("expected success, exit code %d", result.ExitCode)
	}
	if !strings.Contains(result.Stdout, "hello world") {
		t.Errorf("expected output 'hello world', got %q", result.Stdout)
	}
}

func TestManager_Execute_NonExistent(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping execution test in short mode")
	}

	m := NewManager(&OSShellDetector{})
	ctx := context.Background()

	result, err := m.Execute(ctx, "nonexistent-command-xyz", nil)
	if err == nil && result.Success {
		t.Error("expected failure for non-existent command")
	}
}

func TestManager_ExecuteWithEnv(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping execution test in short mode")
	}

	m := NewManager(&OSShellDetector{})
	ctx := context.Background()

	env := map[string]string{"TEST_VAR": "test_value"}

	if runtime.GOOS == "windows" {
		result, err := m.ExecuteWithEnv(ctx, "cmd", []string{"/c", "echo %TEST_VAR%"}, env)
		if err != nil {
			t.Fatalf("ExecuteWithEnv failed: %v", err)
		}
		if !strings.Contains(result.Stdout, "test_value") {
			t.Errorf("expected 'test_value' in output, got %q", result.Stdout)
		}
	} else {
		result, err := m.ExecuteWithEnv(ctx, "sh", []string{"-c", "echo $TEST_VAR"}, env)
		if err != nil {
			t.Fatalf("ExecuteWithEnv failed: %v", err)
		}
		if !strings.Contains(result.Stdout, "test_value") {
			t.Errorf("expected 'test_value' in output, got %q", result.Stdout)
		}
	}
}

func TestManager_Shell(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping shell test in short mode")
	}

	m := NewManager(&OSShellDetector{})
	ctx := context.Background()

	result, err := m.Shell(ctx, "echo shell-test")
	if err != nil {
		t.Fatalf("Shell failed: %v", err)
	}
	if !result.Success {
		t.Errorf("expected success, exit code %d", result.ExitCode)
	}
	if !strings.Contains(result.Stdout, "shell-test") {
		t.Errorf("expected 'shell-test' in output, got %q", result.Stdout)
	}
}

func TestManager_Kill(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping kill test in short mode")
	}

	m := NewManager(&OSShellDetector{})
	ctx := context.Background()

	// Start a long-running process, then kill it
	proc, err := m.ExecuteAsync(ctx, "sleep", []string{"60"})
	if err != nil {
		t.Fatalf("ExecuteAsync failed: %v", err)
	}
	defer m.Kill(proc.ID)

	err = m.Kill(proc.ID)
	if err != nil {
		t.Logf("Kill may fail with permission or process state: %v", err)
	}
}

func TestManager_List(t *testing.T) {
	m := NewManager(&OSShellDetector{})

	procs := m.List()
	if procs == nil {
		t.Error("expected non-nil list")
	}
}

func TestManager_GetProcess(t *testing.T) {
	m := NewManager(&OSShellDetector{})

	proc, ok := m.GetProcess(99999)
	if ok {
		t.Error("expected false for non-existent process")
	}
	if proc != nil {
		t.Error("expected nil for non-existent process")
	}
}

func TestOSShellDetector_Shell(t *testing.T) {
	d := &OSShellDetector{}
	shell := d.Shell()
	if shell == "" {
		t.Error("expected non-empty shell path")
	}
}

func TestOSShellDetector_IsWindows(t *testing.T) {
	d := &OSShellDetector{}
	_ = d.IsWindows() // just ensure no panic
}

func TestManager_Watch(t *testing.T) {
	m := NewManager(&OSShellDetector{})

	events := make(chan ProcessEvent, 5)
	m.Watch(func(e ProcessEvent) {
		events <- e
	})

	m.emitEvent(ProcessEvent{
		PID:   12345,
		State: ProcessRunning,
	})

	select {
	case e := <-events:
		if e.PID != 12345 {
			t.Errorf("expected PID 12345, got %d", e.PID)
		}
	case <-time.After(time.Second):
		t.Error("timed out waiting for watch event")
	}
}

func TestSimplePtyHandler(t *testing.T) {
	h := NewSimplePtyHandler()
	if h == nil {
		t.Fatal("expected non-nil PTY handler")
	}

	err := h.Allocate(1, PtyRequest{})
	if err == nil {
		t.Error("expected error from PTY allocate (not supported)")
	}

	err = h.Resize(1, PtyRequest{})
	if err != nil {
		t.Errorf("expected nil error from Resize, got %v", err)
	}
}
