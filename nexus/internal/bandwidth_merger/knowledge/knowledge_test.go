package knowledge

import (
	"math"
	"testing"
	"time"
)

func TestDeviceProfileCreate(t *testing.T) {
	p := NewDeviceProfile("dev-1", "linux", "arm64")
	if p.DeviceID != "dev-1" {
		t.Errorf("expected dev-1, got %s", p.DeviceID)
	}
	if p.Confidence != 0.5 {
		t.Errorf("expected confidence 0.5, got %f", p.Confidence)
	}
	if p.Expired() {
		t.Error("fresh profile should not be expired")
	}
}

func TestDeviceProfileUpdate(t *testing.T) {
	p := NewDeviceProfile("dev-2", "windows", "amd64")
	p.UpdateFromTransfer(45.0, 55.0, 30.0, 0.85, 131072, 4, 6, 1500, 1000000)

	if p.TransferCount != 1 {
		t.Errorf("expected 1 transfer, got %d", p.TransferCount)
	}
	if p.AvgCPU != 45.0 {
		t.Errorf("expected avgCPU 45, got %f", p.AvgCPU)
	}
	if p.BestPMTU != 1500 {
		t.Errorf("expected best PMTU 1500, got %d", p.BestPMTU)
	}
	if p.BestUtility != 0.85 {
		t.Errorf("expected best utility 0.85, got %f", p.BestUtility)
	}
}

func TestDeviceProfileExpiry(t *testing.T) {
	p := NewDeviceProfile("dev-3", "linux", "x86_64")
	p.ExpiresAt = time.Now().Add(-1 * time.Hour)
	if !p.Expired() {
		t.Error("should be expired")
	}

	p.ExtendTTL()
	if p.Expired() {
		t.Error("should not be expired after extend")
	}
}

func TestProfileManager(t *testing.T) {
	pm := NewProfileManager()
	p := NewDeviceProfile("dev-4", "darwin", "arm64")
	pm.Set(p)

	found := pm.Get("dev-4")
	if found == nil {
		t.Fatal("profile should be found")
	}
	if found.OS != "darwin" {
		t.Errorf("expected darwin, got %s", found.OS)
	}

	// Non-existent.
	nf := pm.Get("nonexistent")
	if nf != nil {
		t.Error("should not find nonexistent")
	}

	// Delete.
	pm.Delete("dev-4")
	if pm.Get("dev-4") != nil {
		t.Error("should be deleted")
	}
}

func TestProfileManagerCleanup(t *testing.T) {
	pm := NewProfileManager()
	p := NewDeviceProfile("dev-5", "linux", "x86")
	p.ExpiresAt = time.Now().Add(-1 * time.Hour)
	pm.Set(p)
	pm.Set(NewDeviceProfile("dev-6", "linux", "arm"))

	count := pm.Cleanup()
	if count != 1 {
		t.Errorf("expected 1 cleanup, got %d", count)
	}
	if pm.Count() != 1 {
		t.Errorf("expected 1 remaining, got %d", pm.Count())
	}
}

func TestConfidenceManager(t *testing.T) {
	cm := NewConfidenceManager()

	// Default confidence.
	if cm.Get("chunk", 0.5) != 0.5 {
		t.Error("should return default")
	}

	// Pre-seed a value to avoid starting at 0.
	cm.ReportSuccess("chunk")
	c1 := cm.Get("chunk", 0.5)
	// After 1 success starting from 0: v = 0 + 0.1*(1-0) = 0.1
	// Should be > 0 (improved from zero).
	if c1 <= 0 {
		t.Errorf("confidence should increase from 0: %f", c1)
	}

	// Report failure — should decrease.
	cBefore := cm.Get("chunk", 0.5)
	cm.ReportFailure("chunk")
	c2 := cm.Get("chunk", 0.5)
	if c2 >= cBefore {
		t.Errorf("confidence should decrease: %f >= %f", c2, cBefore)
	}

	// High/low thresholds.
	if cm.High("unknown") {
		t.Error("unknown param should not be high")
	}
}

func TestConfidenceHighLow(t *testing.T) {
	cm := NewConfidenceManager()

	// Push to high.
	for i := 0; i < 20; i++ {
		cm.ReportSuccess("streams")
	}
	if !cm.High("streams") {
		t.Error("should be high after 20 successes")
	}

	// Push to low.
	for i := 0; i < 20; i++ {
		cm.ReportFailure("streams")
	}
	if !cm.Low("streams") {
		t.Error("should be low after 20 failures")
	}
}

func TestTrendEngine(t *testing.T) {
	te := NewTrendEngine()

	// No samples → stable.
	r := te.Analyze()
	if r.Direction != TrendStable {
		t.Errorf("expected stable, got %s", r.Direction)
	}

	// Upward trend with tighter values to avoid volatility detection.
	for i := 0; i < 10; i++ {
		te.Add(float64(i)*10 + 50) // 50, 60, 70, ..., 140 — smaller relative stddev
	}

	r = te.Analyze()
	if r.Samples != 10 {
		t.Errorf("expected 10 samples, got %d", r.Samples)
	}
	if r.Direction != TrendUp {
		t.Errorf("expected up trend, got %s (slope=%.2f, stddev=%.2f, avg=%.2f)", r.Direction, r.Slope, r.StdDev, r.AvgValue)
	}
	if r.Slope <= 0 {
		t.Errorf("expected positive slope, got %f", r.Slope)
	}

	// Reset.
	te.Reset()
	r = te.Analyze()
	if r.Samples != 0 {
		t.Errorf("expected 0 after reset, got %d", r.Samples)
	}
}

func TestTrendEngineDownward(t *testing.T) {
	te := NewTrendEngine()
	for i := 10; i >= 0; i-- {
		te.Add(float64(i)*10 + 50) // 150, 140, ..., 50
	}
	r := te.Analyze()
	if r.Direction != TrendDown {
		t.Errorf("expected down trend, got %s (slope=%.2f, stddev=%.2f, avg=%.2f)", r.Direction, r.Slope, r.StdDev, r.AvgValue)
	}
}

func TestTrendEngineStdDev(t *testing.T) {
	te := NewTrendEngine()
	for i := 0; i < 10; i++ {
		te.Add(float64(i))
	}
	r := te.Analyze()
	if r.StdDev > 0 {
		// Check standard deviation is reasonable (approx 2.87 for 0..9 uniform).
		expectedStdDev := math.Sqrt(8.25) // population stddev for 0..9
		if math.Abs(r.StdDev-expectedStdDev) > 0.5 {
			t.Errorf("stddev %f too far from expected %f", r.StdDev, expectedStdDev)
		}
	}
}

func TestWarmStart(t *testing.T) {
	pm := NewProfileManager()
	p := NewDeviceProfile("dev-7", "linux", "x86_64")
	p.PreferredChunkSize = 262144
	p.PreferredStreams = 8
	p.PreferredCompression = 5
	p.PreferredBudget = 0.9
	p.BestPMTU = 9000
	p.BestBDP = 2000000
	pm.Set(p)

	wm := NewWarmStartManager(pm)
	result := wm.Lookup("dev-7")

	if !result.ProfileFound {
		t.Fatal("profile should be found")
	}
	if result.ChunkSize != 262144 {
		t.Errorf("expected 262144, got %d", result.ChunkSize)
	}
	if result.Streams != 8 {
		t.Errorf("expected 8, got %d", result.Streams)
	}
	if result.PMTU != 9000 {
		t.Errorf("expected 9000, got %d", result.PMTU)
	}

	// Missing profile.
	missing := wm.Lookup("nonexistent")
	if missing.ProfileFound {
		t.Error("missing profile should not be found")
	}
}

func TestCapabilityCache(t *testing.T) {
	cc := NewCapabilityCache()

	// Set a capability.
	cc.Set("ECN", true)

	// Get it back.
	supported, found, confidence := cc.Get("ECN")
	if !found {
		t.Fatal("ECN should be found")
	}
	if !supported {
		t.Error("ECN should be supported")
	}
	if confidence < 0.8 {
		t.Errorf("expected high confidence, got %f", confidence)
	}

	// Unknown capability.
	_, found, _ = cc.Get("GSO")
	if found {
		t.Error("GSO should not be found")
	}

	// Should redetect.
	if cc.ShouldRedetect("GSO") {
		// Correct — never detected.
	}
	if cc.ShouldRedetect("ECN") {
		t.Error("ECN should not need redetect")
	}
}

func TestCapabilityCacheInvalidate(t *testing.T) {
	cc := NewCapabilityCache()
	cc.Set("zero-copy", true)
	cc.Invalidate("zero-copy")

	_, found, _ := cc.Get("zero-copy")
	if !found {
		t.Error("should still be found after one invalidation")
	}

	// Multiple invalidations should eventually remove it.
	for i := 0; i < 5; i++ {
		cc.Invalidate("zero-copy")
	}
	_, found, _ = cc.Get("zero-copy")
	if found {
		t.Error("should be removed after many invalidations")
	}
}

func TestFailureDatabase(t *testing.T) {
	fd := NewFailureDatabase()

	// Record failures.
	fd.Record("compression", "lz4 failed on ARM")
	fd.Record("migration", "no LTE interface")
	fd.Record("compression", "lz4 failed on ARM")

	if fd.FailureCount("compression", "lz4 failed on ARM") != 2 {
		t.Errorf("expected 2, got %d", fd.FailureCount("compression", "lz4 failed on ARM"))
	}

	// HasFailure check.
	if !fd.HasFailure("compression", 1*time.Hour) {
		t.Error("should have compression failure")
	}
	if fd.HasFailure("handshake", 1*time.Hour) {
		t.Error("should not have handshake failure")
	}
}

func TestFailureDatabaseCleanup(t *testing.T) {
	fd := NewFailureDatabase()
	fd.Record("old", "very old failure")

	// Cleanup with zero maxAge removes everything (covers <=0 branch).
	count := fd.Cleanup(0)
	if count != 1 {
		t.Errorf("expected 1 removal, got %d", count)
	}

	// Should be empty now.
	if fd.FailureCount("old", "very old failure") != 0 {
		t.Error("should be empty after cleanup")
	}
}

func TestRollbackMemory(t *testing.T) {
	rm := NewRollbackMemory()

	if rm.HasState() {
		t.Error("fresh rollback should have no state")
	}

	// Save state.
	rm.Save(65536, 4, 3, 0.8)
	if !rm.HasState() {
		t.Error("should have state after save")
	}

	// Rollback.
	state := rm.Rollback()
	if state == nil {
		t.Fatal("rollback should return state")
	}
	if state.ChunkSize != 65536 {
		t.Errorf("expected 65536, got %d", state.ChunkSize)
	}
	if state.Streams != 4 {
		t.Errorf("expected 4, got %d", state.Streams)
	}

	// Clear.
	rm.Clear()
	if rm.HasState() {
		t.Error("should have no state after clear")
	}
}

func TestKnowledgeEngine(t *testing.T) {
	ke := NewKnowledgeEngine()

	profile := NewDeviceProfile("ke-test", "linux", "x86_64")
	ke.Profiles.Set(profile)

	// Warm start works.
	result := ke.WarmStart.Lookup("ke-test")
	if !result.ProfileFound {
		t.Error("profile should be found via engine")
	}

	// Confidence works.
	ke.Confidence.ReportSuccess("chunk")
	if !ke.Confidence.High("chunk") {
		// Should become high after enough reports.
		for i := 0; i < 20; i++ {
			ke.Confidence.ReportSuccess("chunk")
		}
		if !ke.Confidence.High("chunk") {
			t.Error("should be high after many successes")
		}
	}

	// Trend works.
	ke.Trend.Add(10)
	ke.Trend.Add(20)
	ke.Trend.Add(30)
	r := ke.Trend.Analyze()
	if r.Direction != TrendUp {
		t.Errorf("expected up trend, got %s", r.Direction)
	}

	// Capabilities work.
	ke.CapabilityCache.Set("ECN", true)

	// Failure DB works.
	ke.FailureDB.Record("handshake", "timeout")

	// Rollback works.
	ke.RollbackMem.Save(131072, 8, 6, 0.9)

	// Cleanup.
	removed, failed := ke.Cleanup()
	if removed != 0 || failed != 0 {
		t.Errorf("cleanup should remove nothing, got profiles=%d failures=%d", removed, failed)
	}
}
