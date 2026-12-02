package thermal

import (
	"testing"
	"time"
)

func TestEngineStartStop(t *testing.T) {
	e := New()
	e.Start()
	time.Sleep(50 * time.Millisecond)
	e.Stop()
}

func TestEngineDoubleStart(t *testing.T) {
	e := New()
	e.Start()
	e.Start()
	time.Sleep(50 * time.Millisecond)
	e.Stop()
}

func TestEngineStopWithoutStart(t *testing.T) {
	e := New()
	e.Stop()
}

func TestEngineRestart(t *testing.T) {
	e := New()
	e.Start()
	time.Sleep(30 * time.Millisecond)
	e.Stop()
	e.Start()
	time.Sleep(50 * time.Millisecond)
	e.Stop()
}

func TestEngineSampleNoMonitors(t *testing.T) {
	e := New()
	m := e.sample()
	if m.Timestamp.IsZero() {
		t.Fatal("expected non-zero timestamp")
	}
}

func TestEngineSetMonitors(t *testing.T) {
	e := New()
	e.SetCPUMonitor(nil)
	e.SetGPUMonitor(nil)
	e.SetBatteryMonitor(nil)
	e.SetMemoryMonitor(nil)
	e.SetStorageMonitor(nil)
}

func TestSystemMetricsValid(t *testing.T) {
	m := SystemMetrics{
		CPUUsagePercent: 50.0,
		CPUFrequencyMHz: 2400,
		Timestamp:       time.Now(),
	}
	if !m.Valid() {
		t.Fatal("expected valid metrics")
	}
}

func TestSystemMetricsInvalid(t *testing.T) {
	m := SystemMetrics{}
	if m.Valid() {
		t.Fatal("expected invalid metrics")
	}
}

func TestCapLevelStrings(t *testing.T) {
	levels := []struct {
		level CapLevel
		want  string
	}{
		{CapUltraLow, "ultra_low"},
		{CapLow, "low"},
		{CapMedium, "medium"},
		{CapHigh, "high"},
		{CapExtreme, "extreme"},
		{CapLevel(99), "unknown"},
	}
	for _, l := range levels {
		if l.level.String() != l.want {
			t.Fatalf("expected '%s', got '%s'", l.want, l.level.String())
		}
	}
}

func TestDegradationLevelStrings(t *testing.T) {
	levels := []struct {
		level DegradationLevel
		want  string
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
	for _, l := range levels {
		if l.level.String() != l.want {
			t.Fatalf("expected '%s', got '%s'", l.want, l.level.String())
		}
	}
}

func TestThermalZoneStrings(t *testing.T) {
	zones := []struct {
		zone ThermalZone
		want string
	}{
		{ZoneCool, "cool"},
		{ZoneNormal, "normal"},
		{ZoneWarm, "warm"},
		{ZoneHot, "hot"},
		{ZoneCritical, "critical"},
		{ThermalZone(99), "unknown"},
	}
	for _, z := range zones {
		if z.zone.String() != z.want {
			t.Fatalf("expected '%s', got '%s'", z.want, z.zone.String())
		}
	}
}

func TestHysteresis(t *testing.T) {
	h := NewHysteresis(10.0, 3.0, 2)
	// minSamples=2 means every 2 consecutive same-direction samples return true
	// First 2 below threshold-gap trigger direction=-1
	h.Sample(5.0) // direction=-1, stability=1, false
	h.Sample(4.0) // direction=-1, stability=2 ≥ 2, true, reset
	// Now 3 above threshold+gap to get 2 consecutive triggers
	h.Sample(14.0) // direction=1, stability=1, false
	h.Sample(14.0) // direction=1, stability=2 ≥ 2, true, reset
	h.Sample(14.0) // direction=1, stability=1, false
	if !h.Sample(14.0) { // direction=1, stability=2 ≥ 2, true
		t.Fatal("expected true after 4 samples above threshold+gap")
	}
}

func TestEWMA(t *testing.T) {
	ewma := NewEWMA(0.5)
	ewma.Sample(50.0)
	if ewma.Value() <= 0 {
		t.Fatalf("expected positive EWMA value, got %f", ewma.Value())
	}
}

func TestDeviceProfileDefaults(t *testing.T) {
	p := NewDeviceProfile()
	if p.DeviceModel != "" {
		t.Fatal("expected empty DeviceModel")
	}
	if p.CPUCores != 0 {
		t.Fatal("expected 0 CPUCores")
	}
}
