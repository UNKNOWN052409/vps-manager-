package runtime

import (
	"context"
	"fmt"
	"testing"
)

// TestCompileCheck ensures the runtime package compiles.
func TestCompileCheck(t *testing.T) {
	e := NewEngine("test-agent")
	if e == nil {
		t.Fatal("expected non-nil engine")
	}
}

func TestEngine_ID(t *testing.T) {
	e := NewEngine("test-agent-1")
	if e.ID() != "test-agent-1" {
		t.Errorf("expected ID 'test-agent-1', got %q", e.ID())
	}
}

func TestEngine_StartStop(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	e := NewEngine("test-agent-2")
	connected := false
	e.AddStarter(func(ctx context.Context) error {
		connected = true
		return nil
	})

	if err := e.Start(ctx); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	if !connected {
		t.Fatal("starter never ran — Start must execute registered starters")
	}
	if e.State() != StateRunning {
		t.Fatalf("state = %v, want running", e.State())
	}

	if err := e.Stop(ctx); err != nil {
		t.Fatalf("Stop failed: %v", err)
	}
	if e.State() != StateShutdown {
		t.Fatalf("state = %v, want shutdown", e.State())
	}
}

// TestEngine_StartRefusesIdleRuntime proves the anti-mock contract: an
// engine with no starters is refused — a state flip alone can never again
// pass for a boot.
func TestEngine_StartRefusesIdleRuntime(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	e := NewEngine("idle-agent")
	if err := e.Start(ctx); err == nil {
		t.Fatal("Start with zero starters must fail, not fake a boot")
	}
	if e.State() != StateFailed {
		t.Fatalf("state = %v, want failed", e.State())
	}
}

// TestEngine_StartFailingStarter proves the first failing starter aborts
// the boot and marks the runtime failed.
func TestEngine_StartFailingStarter(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	e := NewEngine("fail-agent")
	e.AddStarter(func(ctx context.Context) error { return nil })
	e.AddStarter(func(ctx context.Context) error { return fmt.Errorf("dial refused") })
	ran := false
	e.AddStarter(func(ctx context.Context) error {
		ran = true
		return nil
	})

	if err := e.Start(ctx); err == nil {
		t.Fatal("Start must fail when a starter fails")
	}
	if ran {
		t.Fatal("starters after the failing one must not run")
	}
	if e.State() != StateFailed {
		t.Fatalf("state = %v, want failed", e.State())
	}
}

func TestEngine_State(t *testing.T) {
	e := NewEngine("test-agent-3")
	state := e.State()
	_ = state // state is State enum, always has a value
}

func TestEngine_RegisterModule(t *testing.T) {
	e := NewEngine("test-agent-4")
	e.RegisterModule("test-module", "some-value")
	v := e.Module("test-module")
	if v == nil {
		t.Fatal("expected to find module")
	}
	if v.(string) != "some-value" {
		t.Errorf("expected 'some-value', got %v", v)
	}
}
