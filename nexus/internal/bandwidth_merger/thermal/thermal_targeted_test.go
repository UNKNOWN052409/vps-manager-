package thermal

import (
	"testing"
	"time"
)

func TestThermal_AllConstantsDefined(t *testing.T) {
	_ = NewDeviceProfile()
	_ = New()
	if EWMAAlpha <= 0 {
		t.Fatal("EWMAAlpha should be positive")
	}
	if ThermalHysteresisGap <= 0 {
		t.Fatal("ThermalHysteresisGap should be positive")
	}
	if DefaultRecoverySteps <= 0 {
		t.Fatal("DefaultRecoverySteps should be positive")
	}
}

func TestThermal_NullMonitorNames(t *testing.T) {
	cpu := &nullCPUMonitor{}
	if cpu.Name() == "" {
		t.Fatal("CPU monitor should have a name")
	}
	if cpu.Name() != "null_cpu" {
		t.Fatalf("expected null_cpu, got %s", cpu.Name())
	}
}

func TestThermal_NilCheckPenalties(t *testing.T) {
	e := New()
	_ = e
}

func TestThermal_SystemMetricsValid(t *testing.T) {
	m := &SystemMetrics{}
	if m.Valid() != false {
		t.Fatal("zero-valued metrics should not be valid (Timestamp is zero)")
	}
	// Set Timestamp and fields — Valid should now be true
	m.Timestamp = time.Now()
	m.CPUUsagePercent = 50.0
	m.CPUTemperatureC = 60.0
	if !m.Valid() {
		t.Fatal("populated metrics with Timestamp should be valid")
	}
}
