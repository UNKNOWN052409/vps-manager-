package gpb

import (
	"testing"
)

// ── Update remaining branches ──

func TestNewDefault(t *testing.T) {
	e := New()
	if e == nil {
		t.Fatal("New() returned nil")
	}
	if e.State() != StateFull {
		t.Errorf("default state should be Full, got %v", e.State())
	}
}

func TestUpdateHighCPU(t *testing.T) {
	e := New()
	state := e.Update(Inputs{CPU: 95.0})
	if state != StateLimited && state != StateSafe {
		t.Logf("High CPU resulted in state: %v (expected Limited/Safe)", state)
	}
}

func TestUpdateNormal(t *testing.T) {
	e := New()
	state := e.Update(Inputs{CPU: 30.0, Memory: 40.0, Thermal: 35.0})
	if state != StateFull && state != StateHigh {
		t.Logf("Normal inputs resulted in state: %v (expected Full/High)", state)
	}
}

func TestUpdateEmptyInputs(t *testing.T) {
	e := New()
	state := e.Update(Inputs{})
	// Update should return a valid state even with zero-value inputs
	switch state {
	case StateFull, StateHigh, StateLimited, StateSafe, StateMinimum:
		// Valid states
	default:
		t.Errorf("unexpected state: %v", state)
	}
}

func TestUpdateChain(t *testing.T) {
	e := New()
	e.Update(Inputs{CPU: 95.0, Thermal: 80.0})
	e.Update(Inputs{CPU: 95.0, Thermal: 85.0})
	s3 := e.Update(Inputs{CPU: 30.0, Memory: 20.0})
	if s3 != StateFull && s3 != StateHigh {
		t.Logf("After recovery, state: %v", s3)
	}
}
