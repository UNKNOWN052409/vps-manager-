package thermal

import (
	"testing"
	"time"
)

// ── Additional coverage: Start/Stop, sample edge cases, updateDegradation ──

func TestThermalEngineStartStopMultiple(t *testing.T) {
	e := New()
	e.Start()
	time.Sleep(10 * time.Millisecond)
	e.Stop()
	e.Stop() // second stop should be safe
	// Verify no panic and engine is stopped (can restart)
	e.Start()
	e.Stop()
}

func TestThermalEngineSample(t *testing.T) {
	e := New()
	m := &cpuMonitorFixture{usage: 75.0, temp: 65.0}
	e.cpu = m
	metrics := e.sample()
	if metrics.CPUUsagePercent != 75.0 {
		t.Errorf("CPUUsage = %f", metrics.CPUUsagePercent)
	}
	if metrics.CPUTemperatureC != 65.0 {
		t.Errorf("Temp = %f", metrics.CPUTemperatureC)
	}
	if metrics.CPUFrequencyMHz != 2000.0 {
		t.Errorf("Freq = %f", metrics.CPUFrequencyMHz)
	}
}

func TestThermalEngineUpdateDegradationHeavy(t *testing.T) {
	e := New()
	e.cpu = &cpuMonitorFixture{usage: 95.0, temp: 80.0}
	for i := 0; i < 30; i++ {
		e.tick()
	}
	d := e.Degradation()
	t.Logf("Heavy load degradation: %s (emergency=%v, zone=%s)", d, e.EmergencyMode(), e.ThermalZone())
	_ = d
}

func TestThermalEngineUpdateDegradationLight(t *testing.T) {
	e := New()
	e.cpu = &cpuMonitorFixture{usage: 10.0, temp: 30.0}
	for i := 0; i < 10; i++ {
		e.tick()
	}
	d := e.Degradation()
	t.Logf("Light load degradation: %s", d)
}

func TestThermalEngineSessionSummary(t *testing.T) {
	e := New()
	e.cpu = &cpuMonitorFixture{usage: 40.0, temp: 45.0}
	for i := 0; i < 5; i++ {
		e.tick()
	}
	s := e.SessionSummary()
	if s == nil {
		t.Fatal("SessionSummary returned nil")
	}
	if _, ok := s["avg_cpu"]; !ok {
		t.Error("SessionSummary missing avg_cpu")
	}
	t.Logf("SessionSummary: %v", s)
}

func TestThermalEngineMinFunction(t *testing.T) {
	if v := min(10, 20, 30, 40, 50, 60, 70); v != 10 {
		t.Errorf("min = %f, want 10", v)
	}
	if v := min(100, 200, 300, 400, 500, 600, 10); v != 10 {
		t.Errorf("min = %f, want 10", v)
	}
}

func TestNullStorageSpeed(t *testing.T) {
	var n nullStorageMonitor
	if n.SpeedMBps() != 500.0 {
		t.Errorf("nullStorage SpeedMBps = %f, want 500.0", n.SpeedMBps())
	}
}

func TestThermalEngineRecoveryCycle(t *testing.T) {
	e := New()
	// Degrade
	e.cpu = &cpuMonitorFixture{usage: 95.0, temp: 80.0}
	for i := 0; i < 20; i++ {
		e.tick()
	}
	t.Logf("After stress: deg=%s zone=%s emergency=%v",
		e.Degradation(), e.ThermalZone(), e.EmergencyMode())

	// Recover
	e.cpu = &cpuMonitorFixture{usage: 10.0, temp: 30.0}
	for i := 0; i < 30; i++ {
		e.tick()
	}
	t.Logf("After recovery: deg=%s zone=%s emergency=%v",
		e.Degradation(), e.ThermalZone(), e.EmergencyMode())
}
