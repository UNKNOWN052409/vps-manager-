package thermal

import (
	"testing"
)

// ── Engine Start/Stop ──

func TestNewEngine(t *testing.T) {
	e := New()
	if e == nil {
		t.Fatal("New() returned nil")
	}
}

func TestStartWithoutMonitor(t *testing.T) {
	e := New()
	e.Start()
	if e == nil {
		t.Fatal("New() returned nil")
	}
	// Engine should be running after Start() even without monitors
	// (no direct Running() accessor, verify by calling Stop without panic)
	e.Stop()
}

func TestEngineSecondStart(t *testing.T) {
	e := New()
	e.Start()
	e.Start() // second start should be safe
	e.Stop()
}

func TestStopBeforeStart(t *testing.T) {
	e := New()
	e.Stop() // stop before start - safe
}

func TestEngineSecondStop(t *testing.T) {
	e := New()
	e.Start()
	e.Stop()
	e.Stop() // second stop - safe
}

// ── Tick with monitors ──

func TestTickWithCPUMonitor(t *testing.T) {
	e := New()
	e.SetCPUMonitor(&cpuMonitorFixture{usage: 50.0, temp: 60.0})
	e.Start()
	e.tick()
	e.Stop()
}

// ── Budget ──

func TestDefaultCPUBudget(t *testing.T) {
	e := New()
	if e.CPUBudget() != 100 {
		t.Errorf("default CPU budget should be 100, got %.0f", e.CPUBudget())
	}
}

func TestDefaultPerformanceBudget(t *testing.T) {
	e := New()
	if e.PerformanceBudget() != 100 {
		t.Errorf("default performance budget should be 100, got %.0f", e.PerformanceBudget())
	}
}

func TestDefaultThermalBudget(t *testing.T) {
	e := New()
	if e.ThermalBudget() != 100 {
		t.Errorf("default thermal budget should be 100, got %.0f", e.ThermalBudget())
	}
}

// ── Degradation ──

func TestDefaultDegradationLevel(t *testing.T) {
	e := New()
	if e.Degradation() != DegNone {
		t.Errorf("default degradation should be DegNone, got %v", e.Degradation())
	}
}

// ── Hysteresis ──
// (Already tested in thermal_final_test.go - don't duplicate)

// ── EWMA ──
// (Already tested in thermal_final_test.go - don't duplicate)

// ── DeviceProfile ──

func TestNewDeviceProfile(t *testing.T) {
	dp := NewDeviceProfile()
	if dp == nil {
		t.Fatal("NewDeviceProfile returned nil")
	}
}

// ── Zone Strings ──
// (Already tested in thermal_final_test.go - don't duplicate)

// ── Engine.Stats ──

func TestEngineStats(t *testing.T) {
	e := New()
	s := e.Stats()
	if s == nil {
		t.Fatal("Stats returned nil")
	}
	if s["degradation"] != "none" {
		t.Errorf("expected degradation=none, got %v", s["degradation"])
	}
}

func TestStatsAfterStart(t *testing.T) {
	e := New()
	e.Start()
	e.tick()
	s := e.Stats()
	if s == nil {
		t.Fatal("Stats returned nil")
	}
	e.Stop()
}

// ── EmergencyMode ──

func TestEmergencyModeDefault(t *testing.T) {
	e := New()
	if e.EmergencyMode() {
		t.Error("new engine should not be in emergency mode")
	}
}

// ── updateDegradation ──

func TestUpdateDegradationDefault(t *testing.T) {
	e := New()
	// With normal metrics, degradation should stay none.
	e.updateDegradation()
	if e.Degradation() != DegNone {
		t.Errorf("expected DegNone, got %v", e.Degradation())
	}
}

