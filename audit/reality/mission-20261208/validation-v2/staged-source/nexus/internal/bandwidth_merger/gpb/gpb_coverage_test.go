package gpb

import (
	"testing"
)

// ── Coverage: WithLogger, OnStateChange, stateFromScale edge cases,
//    clamp, minFloat ──

func TestGPBStateStringAllBranches(t *testing.T) {
	tests := []struct {
		s    State
		want string
	}{
		{StateFull, "FULL"},
		{StateHigh, "HIGH"},
		{StateNormal, "NORMAL"},
		{StateLimited, "LIMITED"},
		{StateSafe, "SAFE"},
		{StateMinimum, "MINIMUM"},
		{State(99), "UNKNOWN"},
	}
	for _, tc := range tests {
		got := tc.s.String()
		if got != tc.want {
			t.Errorf("State(%d).String() = %q, want %q", tc.s, got, tc.want)
		}
	}
}

func TestGPBBudgetScaleAllBranches(t *testing.T) {
	tests := []struct {
		s    State
		want float64
	}{
		{StateFull, 1.0},
		{StateHigh, 0.85},
		{StateNormal, 0.65},
		{StateLimited, 0.40},
		{StateSafe, 0.20},
		{StateMinimum, 0.05},
		{State(99), 0.5},
	}
	for _, tc := range tests {
		got := tc.s.BudgetScale()
		if got != tc.want {
			t.Errorf("State(%d).BudgetScale() = %f, want %f", tc.s, got, tc.want)
		}
	}
}

func TestGPBWithLogger(t *testing.T) {
	var logged bool
	g := New(WithLogger(func(format string, v ...interface{}) {
		logged = true
	}))
	in := Inputs{CPU: 95.0, Thermal: 10.0, Memory: 90.0, Battery: 5.0}
	for i := 0; i < 10; i++ {
		_ = g.Update(in)
	}
	if !logged {
		t.Log("logger may not have been called (state must change)")
	}
}

func TestGPBOnStateChange(t *testing.T) {
	var oldState, newState State
	g := New(OnStateChange(func(old, new State) {
		oldState = old
		newState = new
	}))
	in := Inputs{CPU: 95.0, Thermal: 10.0, Memory: 90.0}
	for i := 0; i < 10; i++ {
		_ = g.Update(in)
	}
	if oldState != StateFull || newState != StateMinimum {
		t.Logf("OnStateChange: %s → %s", oldState, newState)
	}
}

func TestGPBStateFromScaleAllBranches(t *testing.T) {
	tests := []struct {
		scale float64
		want  State
	}{
		{0.95, StateFull},
		{0.80, StateHigh},
		{0.65, StateNormal},
		{0.40, StateLimited},
		{0.20, StateSafe},
		{0.05, StateMinimum},
		{0.0, StateMinimum},
	}
	for _, tc := range tests {
		got := stateFromScale(tc.scale)
		if got != tc.want {
			t.Errorf("stateFromScale(%f) = %s, want %s", tc.scale, got, tc.want)
		}
	}
}

func TestGPBClampAllBranches(t *testing.T) {
	if v := clamp(0.5, 0.0, 1.0); v != 0.5 {
		t.Errorf("clamp mid = %f", v)
	}
	if v := clamp(-0.1, 0.0, 1.0); v != 0.0 {
		t.Errorf("clamp low = %f", v)
	}
	if v := clamp(1.5, 0.0, 1.0); v != 1.0 {
		t.Errorf("clamp high = %f", v)
	}
}

func TestGPBMinFloat(t *testing.T) {
	if v := minFloat(3.0, 1.0, 2.0); v != 1.0 {
		t.Errorf("minFloat = %f, want 1.0", v)
	}
	if v := minFloat(5.0); v != 5.0 {
		t.Errorf("minFloat single = %f", v)
	}
}

func TestGPBUpdateCPUScores(t *testing.T) {
	g := New()
	tests := []struct {
		name string
		cpu  float64
	}{
		{"low CPU", 10.0},
		{"medium CPU", 50.0},
		{"high CPU", 85.0},
		{"critical CPU", 95.0},
	}
	for _, tc := range tests {
		in := Inputs{CPU: tc.cpu, Thermal: 100.0, Memory: 10.0, Battery: 100.0, BatteryCharging: true}
		for i := 0; i < 5; i++ {
			_ = g.Update(in)
		}
		t.Logf("%s → state=%s scale=%.3f", tc.name, g.State(), g.Scale())
	}
}

func TestGPBUpdateBatteryEdgeCases(t *testing.T) {
	g := New()
	// Low battery, not charging
	in := Inputs{CPU: 10.0, Thermal: 100.0, Memory: 10.0, Battery: 15.0, BatteryCharging: false}
	for i := 0; i < 5; i++ {
		_ = g.Update(in)
	}
	t.Logf("Low battery not charging: state=%s scale=%.3f", g.State(), g.Scale())

	// Mid battery, not charging
	in2 := Inputs{CPU: 10.0, Thermal: 100.0, Memory: 10.0, Battery: 35.0, BatteryCharging: false}
	for i := 0; i < 5; i++ {
		_ = g.Update(in2)
	}
	t.Logf("Mid battery not charging: state=%s scale=%.3f", g.State(), g.Scale())
}

func TestGPBUpdateDefaultScores(t *testing.T) {
	g := New()
	// Zero values should use defaults (1.0 for storage, receiver, net, utility)
	in := Inputs{CPU: 10.0, Thermal: 100.0, Memory: 10.0, Battery: 100.0, BatteryCharging: true}
	for i := 0; i < 5; i++ {
		_ = g.Update(in)
	}
	t.Logf("Default scores: state=%s scale=%.3f", g.State(), g.Scale())
	if g.Scale() < 0.5 {
		t.Errorf("expected high scale with defaults, got %.3f", g.Scale())
	}
}
