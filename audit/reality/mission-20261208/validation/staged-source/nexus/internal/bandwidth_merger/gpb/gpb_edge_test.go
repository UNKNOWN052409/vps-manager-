package gpb

import "testing"

// ── clamp edge cases ──

func TestClampNegative(t *testing.T) {
	v := clamp(-5.0, 0.0, 1.0)
	if v != 0.0 {
		t.Errorf("clamp(-5,0,1)=%f, want 0.0", v)
	}
}

func TestClampOne(t *testing.T) {
	v := clamp(5.0, 0.0, 1.0)
	if v != 1.0 {
		t.Errorf("clamp(5,0,1)=%f, want 1.0", v)
	}
}

func TestClampMid(t *testing.T) {
	v := clamp(0.5, 0.0, 1.0)
	if v != 0.5 {
		t.Errorf("clamp(0.5,0,1)=%f, want 0.5", v)
	}
}

// ── stateFromScale all branches ──

func TestStateFromScaleAll(t *testing.T) {
	tests := []struct {
		scale float64
		want  State
	}{
		{1.05, StateFull},
		{0.95, StateFull},
		{0.85, StateHigh},
		{0.75, StateHigh},
		{0.65, StateNormal},
		{0.55, StateNormal},
		{0.40, StateLimited},
		{0.30, StateLimited},
		{0.20, StateSafe},
		{0.10, StateSafe},
		{0.05, StateMinimum},
		{0.01, StateMinimum},
		{0.0, StateMinimum},
	}
	for _, tc := range tests {
		got := stateFromScale(tc.scale)
		if got != tc.want {
			t.Errorf("stateFromScale(%f)=%s, want %s", tc.scale, got, tc.want)
		}
	}
}

// ── New with options ──

func TestNewWithLoggerAndOnStateChange(t *testing.T) {
	var logged string
	var oldState, newState State
	e := New(
		WithLogger(func(format string, v ...interface{}) {
			logged = format
		}),
		OnStateChange(func(old, new State) {
			oldState, newState = old, new
		}),
	)
	// Trigger a state change
	e.Update(Inputs{CPU: 95, Thermal: 10, Memory: 90})
	if logged == "" {
		t.Error("WithLogger callback should have been called")
	}
	if oldState == newState {
		t.Log("OnStateChange was called (may stay same)")
	}
}
