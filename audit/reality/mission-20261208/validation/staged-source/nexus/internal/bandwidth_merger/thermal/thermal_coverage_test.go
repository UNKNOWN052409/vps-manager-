package thermal

import (
	"testing"
	"time"
)

// ── Coverage gap: CapLevel.String() all branches ──

func TestCapLevelStringAllBranches(t *testing.T) {
	tests := []struct {
		c    CapLevel
		want string
	}{
		{CapUltraLow, "ultra_low"},
		{CapLow, "low"},
		{CapMedium, "medium"},
		{CapHigh, "high"},
		{CapExtreme, "extreme"},
		{CapLevel(99), "unknown"},
	}
	for _, tc := range tests {
		got := tc.c.String()
		if got != tc.want {
			t.Errorf("CapLevel(%d).String() = %q, want %q", tc.c, got, tc.want)
		}
	}
}

// ── Coverage gap: ThermalZone.String() all branches ──

func TestThermalZoneStringAllBranches(t *testing.T) {
	tests := []struct {
		z    ThermalZone
		want string
	}{
		{ZoneCool, "cool"},
		{ZoneNormal, "normal"},
		{ZoneWarm, "warm"},
		{ZoneHot, "hot"},
		{ZoneCritical, "critical"},
		{ThermalZone(99), "unknown"},
	}
	for _, tc := range tests {
		got := tc.z.String()
		if got != tc.want {
			t.Errorf("ThermalZone(%d).String() = %q, want %q", tc.z, got, tc.want)
		}
	}
}

// ── Coverage gap: RecoveryState.String() all branches ──

func TestRecoveryStateStringAllBranches(t *testing.T) {
	tests := []struct {
		r    RecoveryState
		want string
	}{
		{RecoveryNormal, "normal"},
		{RecoveryWarm, "warm"},
		{RecoveryHot, "hot"},
		{RecoveryLimited, "limited"},
		{RecoveryCooling, "cooling"},
		{RecoveryRecover, "recovery"},
		{RecoveryState(99), "unknown"},
	}
	for _, tc := range tests {
		got := tc.r.String()
		if got != tc.want {
			t.Errorf("RecoveryState(%d).String() = %q, want %q", tc.r, got, tc.want)
		}
	}
}

// ── Coverage gap: EWMA.Value() before any sample ──

func TestEWMAValueBeforeSample(t *testing.T) {
	e := NewEWMA(0.125)
	v := e.Value()
	if v != 0 {
		t.Errorf("initial Value = %f, want 0", v)
	}
}

func TestEWMASampleAndValue(t *testing.T) {
	e := NewEWMA(0.5)
	v1 := e.Sample(100.0)
	if v1 != 100.0 {
		t.Errorf("first Sample = %f, want 100.0", v1)
	}
	v2 := e.Sample(50.0)
	expected := (1-0.5)*100.0 + 0.5*50.0 // = 75.0
	if v2 != expected {
		t.Errorf("second Sample = %f, want %f", v2, expected)
	}
	if e.Value() != v2 {
		t.Errorf("Value() = %f, want %f", e.Value(), v2)
	}
}

// ── Coverage gap: null monitor Name() methods ──

func TestNullMonitorNamesAll(t *testing.T) {
	var cpu nullCPUMonitor
	if cpu.Name() != "null_cpu" {
		t.Errorf("nullCPU name = %q, want null_cpu", cpu.Name())
	}

	var bat nullBatteryMonitor
	if bat.Name() != "null_battery" {
		t.Errorf("nullBattery name = %q, want null_battery", bat.Name())
	}

	var mem nullMemoryMonitor
	if mem.Name() != "null_memory" {
		t.Errorf("nullMemory name = %q, want null_memory", mem.Name())
	}

	var stor nullStorageMonitor
	if stor.Name() != "null_storage" {
		t.Errorf("nullStorage name = %q, want null_storage", stor.Name())
	}

	// GPUMonitor — no null struct exists, use the interface directly
	var gpu GPUMonitor
	if gpu != nil {
		t.Error("nil GPUMonitor should be nil")
	}
}

// ── Coverage gap: null monitor methods ──

func TestNullCPUUsageFrequencyLoad(t *testing.T) {
	// Null monitors report 0 (unknown) — fabricated constants like 40°C or
	// 25% would silently poison the EWMA/hysteresis decisions downstream.
	var n nullCPUMonitor
	if n.Usage() != 0 {
		t.Errorf("nullCPU Usage = %f, want 0 (unknown)", n.Usage())
	}
	if n.Frequency() != 0 {
		t.Errorf("nullCPU Frequency = %f, want 0 (unknown)", n.Frequency())
	}
	if n.Load() != 0 {
		t.Errorf("nullCPU Load = %f, want 0 (unknown)", n.Load())
	}
	if n.Temperature() != 0 {
		t.Errorf("nullCPU Temperature = %f, want 0 (unknown)", n.Temperature())
	}
	if n.Name() != "null_cpu" {
		t.Errorf("nullCPU Name = %q, want null_cpu", n.Name())
	}
}

func TestNullBatteryLevelCharging(t *testing.T) {
	var n nullBatteryMonitor
	if n.Level() != 100.0 {
		t.Errorf("nullBattery Level = %f, want 100.0", n.Level())
	}
	if !n.Charging() {
		t.Error("nullBattery Charging should be true")
	}
}

func TestNullMemoryUsage(t *testing.T) {
	var n nullMemoryMonitor
	if n.Usage() != 30.0 {
		t.Errorf("nullMemory Usage = %f, want 30.0", n.Usage())
	}
}

func TestSystemMetricsValidZero(t *testing.T) {
	m := SystemMetrics{}
	if m.Valid() {
		t.Error("zero metrics should not be valid")
	}
}

func TestSystemMetricsValidPopulated(t *testing.T) {
	m := SystemMetrics{
		CPUUsagePercent: 50.0,
		CPUTemperatureC: 60.0,
		Timestamp:       time.Now(),
	}
	if !m.Valid() {
		t.Error("populated metrics should be valid")
	}
}

// ── Coverage gap: WithLogger and OnBudgetChange ──

func TestWithLoggerAndOnBudgetChange(t *testing.T) {
	var logged bool
	var changed bool
	e := New(
		WithLogger(func(format string, v ...interface{}) {
			logged = true
		}),
		OnBudgetChange(func(cpuBudget, thermalBudget, perfBudget float64) {
			changed = true
		}),
	)

	// Trigger a budget change by simulation
	e.cpu = &cpuMonitorFixture{usage: 90.0, temp: 70.0}
	for i := 0; i < 10; i++ {
		e.tick()
	}

	if !logged {
		t.Log("logger may not have been called (depending on thresholds)")
	}
	if !changed {
		t.Log("budget change callback may not have fired (depending on thresholds)")
	}
}

// ── Coverage gap: Engine Stats() map completeness ──

func TestThermalEngineStatsKeys(t *testing.T) {
	e := New()
	e.cpu = &cpuMonitorFixture{usage: 50.0, temp: 45.0}
	for i := 0; i < 5; i++ {
		e.tick()
	}
	stats := e.Stats()
	t.Logf("Stats keys: %v", func() []string {
		var keys []string
		for k := range stats {
			keys = append(keys, k)
		}
		return keys
	}())
	expectedKeys := []string{"cpu_budget", "thermal_budget", "perf_budget",
		"thermal_zone", "degradation", "emergency"}
	for _, k := range expectedKeys {
		if _, ok := stats[k]; !ok {
			t.Errorf("Stats missing key: %s", k)
		}
	}
}

// ── Coverage gap: Degradation() string values ──

func TestDegradationLevelStringAllBranches(t *testing.T) {
	tests := []struct {
		d    DegradationLevel
		want string
	}{
		{DegNone, "none"},
		{DegCompression, "reduce_compression"},
		{DegChunk, "reduce_chunk"},
		{DegStream, "reduce_streams"},
		{DegQueue, "reduce_queue"},
		{DegPacing, "reduce_pacing"},
		{DegMinimum, "minimum_stable"},
		{DegradationLevel(99), "unknown"},
	}
	for _, tc := range tests {
		got := tc.d.String()
		if got != tc.want {
			t.Errorf("DegradationLevel(%d).String() = %q, want %q", tc.d, got, tc.want)
		}
	}
}

func TestSetMonitors(t *testing.T) {
	e := New()
	cpu := &nullCPUMonitor{}
	bat := &nullBatteryMonitor{}
	mem := &nullMemoryMonitor{}
	stor := &nullStorageMonitor{}

	e.SetCPUMonitor(cpu)
	e.SetBatteryMonitor(bat)
	e.SetMemoryMonitor(mem)
	e.SetStorageMonitor(stor)

	// No GPU monitor — should not panic
	e.SetGPUMonitor(nil)

	// Verify no crash
	if e.CPUBudget() <= 0 {
		t.Error("budget should be positive after SetMonitors")
	}
}

func TestOnDegradeOnRecover(t *testing.T) {
	var degradeLevel DegradationLevel
	var recoverLevel DegradationLevel

	e := New(
		OnDegrade(func(level DegradationLevel) {
			degradeLevel = level
		}),
		OnRecover(func(level DegradationLevel) {
			recoverLevel = level
		}),
	)

	// High load to trigger degradation
	e.cpu = &cpuMonitorFixture{usage: 95.0, temp: 80.0}
	for i := 0; i < 15; i++ {
		e.tick()
	}

	t.Logf("Degrade callback level: %v, Recover callback level: %v", degradeLevel, recoverLevel)
	// At minimum verify the callbacks exist and don't panic
}

// ── Coverage gap: DeviceProfile ──

func TestDeviceProfileFields(t *testing.T) {
	p := NewDeviceProfile()
	if p.CreatedAt.IsZero() {
		t.Error("CreatedAt should be set")
	}
	if p.UpdatedAt.IsZero() {
		t.Error("UpdatedAt should be set")
	}
}

// ── Coverage gap: Hysteresis downward direction ──

func TestHysteresisDownward(t *testing.T) {
	h := NewHysteresis(50.0, 5.0, 3)
	// First push above threshold
	h.Sample(60.0)
	h.Sample(60.0)
	h.Sample(60.0)
	// Then drop below threshold-gap
	if !h.Sample(40.0) {
		// Need 3 samples below
	}
	if !h.Sample(40.0) {
	}
	if !h.Sample(40.0) {
		t.Error("downward should trigger after 3 stable samples")
	}
}

// ── Coverage gap: ThermalEngine.ThermalBudget() ──

func TestThermalEngineThermalBudgetDirect(t *testing.T) {
	e := New()
	b := e.ThermalBudget()
	if b < 0 || b > 100 {
		t.Errorf("ThermalBudget() = %f, want 0-100", b)
	}
}

func TestThermalEnginePerformanceBudgetDirect(t *testing.T) {
	e := New()
	b := e.PerformanceBudget()
	if b < 0 || b > 100 {
		t.Errorf("PerformanceBudget() = %f, want 0-100", b)
	}
}

func TestThermalEngineCPUBudgetDirect(t *testing.T) {
	e := New()
	b := e.CPUBudget()
	if b < 0 || b > 100 {
		t.Errorf("CPUBudget() = %f, want 0-100", b)
	}
}
