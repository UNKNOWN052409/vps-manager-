package lifecycle

import (
	"context"
	"sync"
	"testing"
	"time"
)

func TestNewManager(t *testing.T) {
	m := NewManager()
	if m.Current() != StateUninitialized {
		t.Errorf("expected uninitialized, got %s", m.Current())
	}
}

func TestValidTransition(t *testing.T) {
	m := NewManager()
	if err := m.Transition(StateInitializing, "startup"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if m.Current() != StateInitializing {
		t.Errorf("expected initializing, got %s", m.Current())
	}
}

func TestInvalidTransition(t *testing.T) {
	m := NewManager()
	// Can't jump from uninitialized to running
	err := m.Transition(StateRunning, "skip")
	if err == nil {
		t.Fatal("expected error for invalid transition")
	}
}

func TestFullLifecycle(t *testing.T) {
	m := NewManager()
	steps := []struct {
		to     State
		expect bool
	}{
		{StateInitializing, true},
		{StateConnecting, true},
		{StateAuthenticating, true},
		{StateRunning, true},
		{StateDraining, true},
		{StateShutdown, true},
	}

	for _, step := range steps {
		err := m.Transition(step.to, "test")
		if step.expect && err != nil {
			t.Errorf("transition to %s failed: %v", step.to, err)
		}
		if !step.expect && err == nil {
			t.Errorf("transition to %s should have failed", step.to)
		}
	}
}

func TestFailedTransition(t *testing.T) {
	m := NewManager()
	m.Transition(StateInitializing, "startup")
	err := m.Transition(StateFailed, "crash")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if m.Current() != StateFailed {
		t.Errorf("expected failed, got %s", m.Current())
	}

	// From failed, can only go to uninitialized
	err = m.Transition(StateRunning, "impossible")
	if err == nil {
		t.Error("expected error: failed -> running is invalid")
	}

	// Reset
	if err := m.Transition(StateUninitialized, "reset"); err != nil {
		t.Errorf("failed -> uninitialized should work: %v", err)
	}
	if m.Current() != StateUninitialized {
		t.Errorf("expected uninitialized after reset, got %s", m.Current())
	}
}

func TestListener(t *testing.T) {
	m := NewManager()
	var mu sync.Mutex
	gotTransition := false
	var gotFrom, gotTo State

	m.OnStateChange(&listenerFunc{
		fn: func(t Transition) {
			mu.Lock()
			gotTransition = true
			gotFrom = t.From
			gotTo = t.To
			mu.Unlock()
		},
	})

	m.Transition(StateInitializing, "startup")

	mu.Lock()
	if !gotTransition {
		mu.Unlock()
		t.Fatal("listener should have been called")
	}
	mu.Unlock()

	if gotFrom != StateUninitialized {
		t.Errorf("expected from=uninitialized, got %s", gotFrom)
	}
	if gotTo != StateInitializing {
		t.Errorf("expected to=initializing, got %s", gotTo)
	}
}

func TestWaitForRunning(t *testing.T) {
	m := NewManager()

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	// Should timeout since we haven't reached running
	err := m.WaitForRunning(ctx)
	if err == nil {
		t.Error("expected timeout error")
	}

	// Now go to running
	go func() {
		m.Transition(StateInitializing, "start")
		m.Transition(StateConnecting, "connect")
		m.Transition(StateAuthenticating, "auth")
		m.Transition(StateRunning, "run")
	}()

	ctx2, cancel2 := context.WithTimeout(context.Background(), time.Second)
	defer cancel2()
	if err := m.WaitForRunning(ctx2); err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
}

func TestWaitForShutdown(t *testing.T) {
	m := NewManager()

	go func() {
		m.Transition(StateInitializing, "start")
		m.Transition(StateConnecting, "connect")
		m.Transition(StateAuthenticating, "auth")
		m.Transition(StateRunning, "run")
		m.Transition(StateDraining, "drain")
		m.Transition(StateShutdown, "shutdown")
	}()

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := m.WaitForShutdown(ctx); err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
}

func TestReset(t *testing.T) {
	m := NewManager()
	m.Transition(StateInitializing, "start")
	m.Transition(StateFailed, "crash")

	m.Reset()
	if m.Current() != StateUninitialized {
		t.Errorf("expected uninitialized after reset, got %s", m.Current())
	}
	if m.IsRunning() {
		t.Error("should not be running after reset")
	}
}

// listenerFunc adapts a function to the Listener interface.
type listenerFunc struct {
	fn func(Transition)
}

func (l *listenerFunc) OnTransition(t Transition) {
	l.fn(t)
}
