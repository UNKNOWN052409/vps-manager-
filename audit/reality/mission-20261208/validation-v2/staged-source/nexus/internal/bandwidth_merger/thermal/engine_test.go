package thermal

import (
	"testing"
	"time"
)

func TestThermalEngineNew(t *testing.T) {
	e := New()
	if e == nil {
		t.Fatal("New() returned nil")
	}
	if e.cpuBudget != 100 || e.thermalBudget != 100 || e.performanceBudget != 100 {
		t.Error("initial budgets should be 100")
	}
}

func TestThermalEngineBudgetCPUWarning(t *testing.T) {
	e := New()
	m := &cpuMonitorFixture{usage: 55.0, temp: 40.0}
	e.cpu = m
	for i := 0; i < 10; i++ {
		e.tick()
	}
	budget := e.CPUBudget()
	t.Logf("CPU budget at 55%% usage: %.0f%%", budget)
	if budget > 90 {
		t.Errorf("CPU budget should decrease at 55%% usage, got %.0f%%", budget)
	}
}

func TestThermalEngineBudgetCPUCritical(t *testing.T) {
	e := New()
	m := &cpuMonitorFixture{usage: 85.0, temp: 50.0}
	e.cpu = m
	for i := 0; i < 10; i++ {
		e.tick()
	}
	budget := e.PerformanceBudget()
	t.Logf("Performance budget at 85%% CPU: %.0f%% (emergency=%v)", budget, e.EmergencyMode())
	if budget > 20 {
		t.Errorf("85%% CPU budget should be low, got %.0f%%", budget)
	}
}

func TestThermalEngineThermalZoneHot(t *testing.T) {
	e := New()
	m := &cpuMonitorFixture{usage: 20.0, temp: 70.0}
	e.cpu = m
	for i := 0; i < 10; i++ {
		e.tick()
	}
	zone := e.ThermalZone()
	t.Logf("70°C → zone=%s, budget=%.0f%%", zone, e.ThermalBudget())
	if zone == ZoneCool {
		t.Error("70°C should escalate past cool zone")
	}
}

func TestThermalEngineThermalZoneCritical(t *testing.T) {
	e := New()
	m := &cpuMonitorFixture{usage: 20.0, temp: 80.0}
	e.cpu = m
	for i := 0; i < 10; i++ {
		e.tick()
	}
	zone := e.ThermalZone()
	budget := e.ThermalBudget()
	t.Logf("80°C → zone=%s, budget=%.0f%%", zone, budget)
	_ = zone
	_ = budget
}

func TestThermalEngineProgressiveDegradation(t *testing.T) {
	e := New()
	e.cpu = &cpuMonitorFixture{usage: 90.0, temp: 70.0}
	for i := 0; i < 5; i++ {
		e.tick()
		time.Sleep(1 * time.Millisecond)
	}
	t.Logf("Degradation level: %s", e.Degradation())
}

func TestThermalEngineSessionLearn(t *testing.T) {
	e := New()
	m := &cpuMonitorFixture{usage: 50.0, temp: 45.0}
	e.cpu = m
	for i := 0; i < 10; i++ {
		e.tick()
	}
	m.setUsage(80.0)
	for i := 0; i < 5; i++ {
		e.tick()
	}
	summary := e.SessionSummary()
	t.Logf("Session: avg_cpu=%.1f%%, peak_cpu=%.1f%%, avg_temp=%.1f°C, samples=%.0f",
		summary["avg_cpu"], summary["peak_cpu"], summary["avg_temp"], summary["samples"])
	if summary["samples"] < 10 {
		t.Errorf("expected many samples, got %.0f", summary["samples"])
	}
}

func TestThermalEngineStartStop(t *testing.T) {
	e := New()
	e.Start()
	time.Sleep(50 * time.Millisecond)
	e.Stop()
	// Should not panic.
}

func TestThermalEngineHysteresis(t *testing.T) {
	h := NewHysteresis(45.0, 3.0, 3)
	if h.Sample(30.0) {
		t.Error("30°C should not trigger")
	}
	for i := 0; i < 2; i++ {
		if h.Sample(50.0) {
			t.Fatal("premature trigger")
		}
	}
	if !h.Sample(50.0) {
		t.Error("should trigger after 3 stable samples")
	}
}

func TestThermalEngineNullMonitorFallback(t *testing.T) {
	e := New()
	for i := 0; i < 5; i++ {
		e.tick()
	}
	if e.CPUBudget() <= 0 {
		t.Errorf("null monitor should give neutral budget, got %.0f%%", e.CPUBudget())
	}
}

func TestThermalEngineStatsOutput(t *testing.T) {
	e := New()
	e.cpu = &cpuMonitorFixture{usage: 40.0, temp: 45.0}
	for i := 0; i < 5; i++ {
		e.tick()
	}
	stats := e.Stats()
	if stats == nil {
		t.Fatal("Stats() returned nil")
	}
	if _, ok := stats["cpu_budget"]; !ok {
		t.Error("Stats missing cpu_budget")
	}
	t.Logf("Stats: %v", stats)
}

// ── Test CPU Monitor ──

type cpuMonitorFixture struct {
	usage float64
	freq  float64
	load  float64
	temp  float64
}

func (m *cpuMonitorFixture) Usage() float64      { return m.usage }
func (m *cpuMonitorFixture) Frequency() float64   { return 2000.0 }
func (m *cpuMonitorFixture) Load() float64        { return 1.0 }
func (m *cpuMonitorFixture) Temperature() float64 { return m.temp }
func (m *cpuMonitorFixture) Name() string         { return "test_cpu" }
func (m *cpuMonitorFixture) setUsage(v float64)   { m.usage = v }
