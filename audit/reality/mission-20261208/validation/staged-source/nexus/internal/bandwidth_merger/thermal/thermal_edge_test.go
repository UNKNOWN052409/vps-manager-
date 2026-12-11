package thermal

import "testing"

// ── updateBudgets — test internal budget updates ──

func TestUpdateBudgetsAllLevels(t *testing.T) {
	e := New()
	testMetrics := []SystemMetrics{
		{CPUTemperatureC: 30, CPUUsagePercent: 10, MemoryUsagePercent: 20, BatteryLevelPct: 80},
		{CPUTemperatureC: 60, CPUUsagePercent: 50, MemoryUsagePercent: 50, BatteryLevelPct: 50},
		{CPUTemperatureC: 90, CPUUsagePercent: 80, MemoryUsagePercent: 80, BatteryLevelPct: 20},
		{CPUTemperatureC: 120, CPUUsagePercent: 95, MemoryUsagePercent: 95, BatteryLevelPct: 5},
	}
	for i, m := range testMetrics {
		e.updateBudgets(m)
		t.Logf("step %d: zone=%s deg=%s budget=%.2f", i, e.thermalZone, e.degradation, e.cpuBudget)
	}
}

// ── updateDegradation all levels ──

func TestUpdateDegradationAllLevels(t *testing.T) {
	e := New()
	m := SystemMetrics{CPUTemperatureC: 30, CPUUsagePercent: 10}
	for i := 0; i < 10; i++ {
		e.updateBudgets(m)
		degBefore := e.degradation
		e.updateDegradation()
		t.Logf("cycle %d: deg=%s→%s budget=%.2f", i, degBefore, e.degradation, e.cpuBudget)
	}
}
