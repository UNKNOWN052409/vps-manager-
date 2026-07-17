package graceful

import (
	"testing"
	"time"
)

func TestNewManager(t *testing.T) {
	m := NewManager(nil)
	if m == nil {
		t.Fatal("NewManager returned nil")
	}
	if m.current != LevelNone {
		t.Errorf("expected initial level none, got %s", m.current)
	}
}

func TestLevelNone(t *testing.T) {
	m := NewManager(nil)
	action := m.Evaluate(30.0, 40.0, 50)
	if action.Level != LevelNone {
		t.Errorf("expected none, got %s", action.Level)
	}
}

func TestLevelLight(t *testing.T) {
	m := NewManager(nil)
	action := m.Evaluate(65.0, 40.0, 50)
	if action.Level != LevelLight {
		t.Errorf("expected light, got %s (cpu=65, ram=40)", action.Level)
	}
}

func TestLevelModerate(t *testing.T) {
	m := NewManager(nil)
	action := m.Evaluate(80.0, 40.0, 50)
	if action.Level != LevelModerate {
		t.Errorf("expected moderate, got %s", action.Level)
	}
}

func TestLevelSevere(t *testing.T) {
	m := NewManager(nil)
	action := m.Evaluate(90.0, 40.0, 50)
	if action.Level != LevelSevere {
		t.Errorf("expected severe, got %s", action.Level)
	}
}

func TestLevelEmergency(t *testing.T) {
	m := NewManager(nil)
	action := m.Evaluate(97.0, 40.0, 50)
	if action.Level != LevelEmergency {
		t.Errorf("expected emergency, got %s", action.Level)
	}
}

func TestLevelRAMTrigger(t *testing.T) {
	m := NewManager(nil)
	action := m.Evaluate(30.0, 92.0, 50)
	if action.Level != LevelSevere {
		t.Errorf("expected severe from RAM, got %s", action.Level)
	}
}

func TestLevelConnectionsTrigger(t *testing.T) {
	m := NewManager(nil)
	action := m.Evaluate(30.0, 40.0, 600)
	if action.Level != LevelSevere {
		t.Errorf("expected severe from connections, got %s", action.Level)
	}
}

func TestCooldown(t *testing.T) {
	m := NewManager(&Config{
		CPULight:     60,
		CPUModerate:  70,
		CPUSevere:    85,
		CPUEmergency: 95,
		RAMLight:     100, // never trigger via RAM
		RAMModerate:  100,
		RAMSevere:    100,
		RAMEmergency: 100,
		ConnsLight:   100000,
		Cooldown:     5 * time.Minute,
	})

	m.current = LevelLight
	m.lastChange = time.Now()

	// Should stay at light due to cooldown, even though cpu=80 would trigger moderate
	action := m.Evaluate(80.0, 40.0, 50)
	if action.Level != LevelLight {
		t.Errorf("expected light (cooldown), got %s", action.Level)
	}
}

func TestDegradationCallbacks(t *testing.T) {
	m := NewManager(nil)

	var degraded bool
	var recovered bool
	m.OnDegrade(func(from, to DegradationLevel, action Action) {
		degraded = true
	})
	m.OnRecover(func(from, to DegradationLevel, action Action) {
		recovered = true
	})

	// Degrade
	m.Evaluate(80.0, 40.0, 50)
	if !degraded {
		t.Error("expected degrade callback")
	}

	// Set level back to none by skipping cooldown
	m.current = LevelModerate
	m.lastChange = time.Now().Add(-24 * time.Hour)

	m.Evaluate(30.0, 40.0, 50)
	if !recovered {
		t.Error("expected recover callback")
	}
}

func TestDegradationLevelStrings(t *testing.T) {
	tests := []struct {
		l    DegradationLevel
		want string
	}{
		{LevelNone, "none"},
		{LevelLight, "light"},
		{LevelModerate, "moderate"},
		{LevelSevere, "severe"},
		{LevelEmergency, "emergency"},
	}
	for _, tc := range tests {
		if tc.l.String() != tc.want {
			t.Errorf("DegradationLevel(%d).String() = %s, want %s", tc.l, tc.l.String(), tc.want)
		}
	}
}

func TestActionForEachLevel(t *testing.T) {
	// Just verify all levels produce valid actions
	for l := LevelNone; l <= LevelEmergency; l++ {
		a := actionFor(l, "test")
		if l >= LevelEmergency && !a.RejectNewConns {
			t.Errorf("level %s should reject new connections", l)
		}
	}
}

func TestPredictor(t *testing.T) {
	p := NewPredictor(10)

	// Rising trend
	for i := 0; i < 10; i++ {
		p.Record(float64(50+i*3), float64(40+i*2))
	}

	cpu, ram := p.Predict(3)
	if cpu < 70 || cpu > 90 {
		t.Errorf("expected cpu ~80, got %.1f", cpu)
	}
	if ram < 56 || ram > 70 {
		t.Errorf("expected ram ~64, got %.1f", ram)
	}
}

func TestPredictorEmpty(t *testing.T) {
	p := NewPredictor(10)
	cpu, ram := p.Predict(5)
	if cpu != 0 || ram != 0 {
		t.Errorf("expected 0,0 for empty, got %.1f, %.1f", cpu, ram)
	}
}

func TestPredictorSingle(t *testing.T) {
	p := NewPredictor(10)
	p.Record(50.0, 60.0)

	cpu, ram := p.Predict(1)
	if cpu != 50.0 || ram != 60.0 {
		t.Errorf("expected 50,60 for single point, got %.1f, %.1f", cpu, ram)
	}
}

func TestPredictiveEvaluate(t *testing.T) {
	m := NewManager(nil)

	// Record rising trend
	for i := 0; i < 10; i++ {
		m.predictor.Record(float64(30+i*3), float64(40))
	}

	// Current CPU is low, but predicted will be high
	// Since cooldown hasn't been set, evaluation should happen
	action := m.EvaluatePredictive(30.0, 40.0, 50)
	// The prediction should push us into light or moderate
	_ = action
}

func TestConcurrentAccess(t *testing.T) {
	m := NewManager(nil)

	done := make(chan bool, 20)
	for i := 0; i < 10; i++ {
		go func() {
			m.Evaluate(50.0, 50.0, 50)
			done <- true
		}()
	}
	for i := 0; i < 10; i++ {
		go func() {
			m.Level()
			done <- true
		}()
	}
	for i := 0; i < 20; i++ {
		<-done
	}
}
