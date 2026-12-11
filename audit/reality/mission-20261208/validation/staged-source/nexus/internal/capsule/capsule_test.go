package capsule

import (
	"testing"
)

func TestNewRegistry(t *testing.T) {
	r := NewRegistry()
	if r == nil {
		t.Fatal("expected non-nil")
	}
}

func TestNewCapsule(t *testing.T) {
	m := Manifest{Command: []string{"echo", "hello"}}
	c := NewCapsule("test", m)
	if c == nil {
		t.Fatal("expected non-nil")
	}
	if c.Label != "test" {
		t.Errorf("Label = %q", c.Label)
	}
}

func TestNewRestartWatcher(t *testing.T) {
	r := NewRegistry()
	w := NewRestartWatcher(r, func(id string) error { return nil })
	if w == nil {
		t.Fatal("expected non-nil")
	}
}

func TestState(t *testing.T) {
	if StateCreated != "created" {
		t.Errorf("StateCreated = %q", StateCreated)
	}
	if StateRunning != "running" {
		t.Errorf("StateRunning = %q", StateRunning)
	}
	if StateFailed != "failed" {
		t.Errorf("StateFailed = %q", StateFailed)
	}
}
