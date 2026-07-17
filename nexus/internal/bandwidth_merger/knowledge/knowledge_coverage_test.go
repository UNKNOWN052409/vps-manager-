package knowledge

import (
	"testing"
	"time"
)

// ── Coverage: CPUClass.String(), Get (nil + expired), Set (eviction),
//    evictOldest, ReportSuccess, ReportFailure, Reset, TrendDirection.String(),
//    TrendEngine.Add, TrendEngine.Reset ──

func TestCPUClassStringAllBranches(t *testing.T) {
	tests := []struct {
		c    CPUClass
		want string
	}{
		{CPULow, "low"},
		{CPUMedium, "medium"},
		{CPUHigh, "high"},
		{CPUExtreme, "extreme"},
		{CPUClass(99), "unknown"},
	}
	for _, tc := range tests {
		got := tc.c.String()
		if got != tc.want {
			t.Errorf("CPUClass(%d).String() = %q, want %q", tc.c, got, tc.want)
		}
	}
}

func TestProfileManagerGetNil(t *testing.T) {
	pm := NewProfileManager()
	p := pm.Get("nonexistent")
	if p != nil {
		t.Error("Get nonexistent should return nil")
	}
}

func TestProfileManagerGetExpired(t *testing.T) {
	pm := NewProfileManager()
	profile := NewDeviceProfile("exp-device", "linux", "amd64")
	profile.ExpiresAt = time.Now().Add(-1 * time.Hour)
	pm.Set(profile)

	p := pm.Get("exp-device")
	if p != nil {
		t.Error("Get expired profile should return nil")
	}
}

func TestProfileManagerSetEviction(t *testing.T) {
	pm := NewProfileManager()
	pm.maxSize = 2

	p1 := NewDeviceProfile("d1", "linux", "amd64")
	time.Sleep(1 * time.Millisecond)
	p2 := NewDeviceProfile("d2", "linux", "amd64")
	time.Sleep(1 * time.Millisecond)
	pm.Set(p1)
	pm.Set(p2)

	p3 := NewDeviceProfile("d3", "linux", "amd64")
	p3.CreatedAt = time.Now().Add(-1 * time.Hour)
	p3.UpdatedAt = time.Now().Add(-1 * time.Hour)
	pm.Set(p3)

	if pm.Count() != 2 {
		t.Errorf("expected 2 profiles after eviction, got %d", pm.Count())
	}
}

func TestProfileManagerDelete(t *testing.T) {
	pm := NewProfileManager()
	p := NewDeviceProfile("del-device", "linux", "amd64")
	pm.Set(p)
	pm.Delete("del-device")
	if pm.Get("del-device") != nil {
		t.Error("Delete should remove profile")
	}
}

func TestConfidenceManagerSuccess(t *testing.T) {
	cm := NewConfidenceManager()
	cm.ReportSuccess("param-a")
	v := cm.Get("param-a", 0.5)
	if v <= 0.0 {
		t.Errorf("expected confidence > 0 after success, got %f", v)
	}
	for i := 0; i < 40; i++ {
		cm.ReportSuccess("param-a")
	}
	v = cm.Get("param-a", 0.5)
	if v < 0.95 {
		t.Errorf("expected high confidence after many successes, got %f", v)
	}
}

func TestConfidenceManagerFailure(t *testing.T) {
	cm := NewConfidenceManager()
	cm.ReportFailure("param-b")
	v := cm.Get("param-b", 0.5)
	if v >= 0.5 {
		t.Errorf("expected confidence < 0.5 after failure, got %f", v)
	}
	for i := 0; i < 100; i++ {
		cm.ReportFailure("param-b")
	}
	v = cm.Get("param-b", 0.5)
	if v < 0.01 {
		t.Errorf("confidence should floor at 0.01, got %f", v)
	}
}

func TestConfidenceManagerHighLow(t *testing.T) {
	cm := NewConfidenceManager()
	if cm.High("unknown") {
		t.Error("default confidence 0.5 should not be high")
	}
	if cm.Low("unknown") {
		t.Error("default confidence 0.5 should not be low")
	}
}

func TestConfidenceManagerReset(t *testing.T) {
	cm := NewConfidenceManager()
	cm.ReportSuccess("r-param")
	cm.Reset()
	if v := cm.Get("r-param", 0.5); v != 0.5 {
		t.Errorf("after reset, Get should return default, got %f", v)
	}
}

func TestTrendDirectionStringAllBranches(t *testing.T) {
	tests := []struct {
		d    TrendDirection
		want string
	}{
		{TrendUp, "up"},
		{TrendDown, "down"},
		{TrendVolatile, "volatile"},
		{TrendDirection(0), "stable"},
	}
	for _, tc := range tests {
		got := tc.d.String()
		if got != tc.want {
			t.Errorf("TrendDirection(%d).String() = %q, want %q", tc.d, got, tc.want)
		}
	}
}

func TestTrendEngineAddAndReset(t *testing.T) {
	te := NewTrendEngine()
	te.Add(10.0)
	te.Add(20.0)
	te.Add(30.0)

	result := te.Analyze()
	if result.Samples != 3 {
		t.Errorf("expected 3 samples, got %d", result.Samples)
	}
	if result.AvgValue != 20.0 {
		t.Errorf("avg = %f, want 20.0", result.AvgValue)
	}

	te.Reset()
	result = te.Analyze()
	if result.Samples != 0 {
		t.Errorf("expected 0 after reset, got %d", result.Samples)
	}
}

func TestTrendEngineUpDownVolatile(t *testing.T) {
	te := NewTrendEngine()
	for i := 0; i < 10; i++ {
		te.Add(float64(i) * 10)
	}
	r := te.Analyze()
	t.Logf("Up trend: dir=%s slope=%.2f", r.Direction, r.Slope)

	te2 := NewTrendEngine()
	te2.Add(100.0)
	te2.Add(0.0)
	te2.Add(100.0)
	te2.Add(0.0)
	r2 := te2.Analyze()
	t.Logf("Volatile trend: dir=%s stddev=%.2f", r2.Direction, r2.StdDev)
}

func TestDeviceProfileExpired(t *testing.T) {
	p := NewDeviceProfile("d", "linux", "amd64")
	if p.Expired() {
		t.Error("new profile should not be expired")
	}
	p.ExpiresAt = time.Now().Add(-1 * time.Hour)
	if !p.Expired() {
		t.Error("profile with past expiry should be expired")
	}
}

func TestDeviceProfileExtendTTL(t *testing.T) {
	p := NewDeviceProfile("d-ext", "linux", "amd64")
	// ExpiresAt should be TTL from creation
	if p.ExpiresAt.Before(time.Now()) {
		t.Error("new profile expiry should be in future")
	}
	p.ExtendTTL()
	if p.ExpiresAt.Before(time.Now()) {
		t.Error("extended profile expiry should be in future")
	}
}

func TestDeviceProfileUpdateFromTransfer(t *testing.T) {
	p := NewDeviceProfile("d-upd", "linux", "amd64")
	p.UpdateFromTransfer(50.0, 60.0, 40.0, 0.8, 131072, 4, 6, 1500, 100000)

	if p.TransferCount != 1 {
		t.Errorf("TransferCount = %d, want 1", p.TransferCount)
	}
	if p.AvgCPU != 50.0 {
		t.Errorf("AvgCPU = %f, want 50.0", p.AvgCPU)
	}
	if p.BestPMTU != 1500 {
		t.Errorf("BestPMTU = %d, want 1500", p.BestPMTU)
	}
	if p.BestBDP != 100000 {
		t.Errorf("BestBDP = %d, want 100000", p.BestBDP)
	}
	if p.PreferredChunkSize != 131072 {
		t.Errorf("PreferredChunkSize = %d, want 131072", p.PreferredChunkSize)
	}
}

func TestDeviceProfileDefaults(t *testing.T) {
	p := NewDeviceProfile("d-def", "darwin", "arm64")
	if p.DeviceID != "d-def" {
		t.Errorf("DeviceID = %q", p.DeviceID)
	}
	if p.PreferredBudget != 0.8 {
		t.Errorf("PreferredBudget = %f", p.PreferredBudget)
	}
	if p.Confidence != 0.5 {
		t.Errorf("Confidence = %f", p.Confidence)
	}
}
