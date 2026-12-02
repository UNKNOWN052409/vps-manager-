package knowledge

import (
	"testing"
	"time"
)

func TestProfileManager_SetAndGet(t *testing.T) {
	pm := NewProfileManager()
	p := NewDeviceProfile("d1", "linux", "amd64")
	pm.Set(p)
	got := pm.Get("d1")
	if got == nil {
		t.Fatal("expected non-nil profile")
	}
}

func TestProfileManager_GetExpired(t *testing.T) {
	pm := NewProfileManager()
	p := NewDeviceProfile("d2", "linux", "amd64")
	p.ExpiresAt = time.Now().Add(-1 * time.Hour)
	pm.Set(p)
	got := pm.Get("d2")
	if got != nil {
		t.Fatal("expected nil for expired profile")
	}
}

func TestProfileManager_GetNonexistent(t *testing.T) {
	pm := NewProfileManager()
	got := pm.Get("nonexistent")
	if got != nil {
		t.Fatal("expected nil")
	}
}

func TestProfileManager_Cleanup(t *testing.T) {
	pm := NewProfileManager()
	p := NewDeviceProfile("d3", "linux", "amd64")
	p.ExpiresAt = time.Now().Add(-1 * time.Hour)
	pm.Set(p)
	removed := pm.Cleanup()
	if removed == 0 {
		t.Fatal("expected cleanup to remove expired profile")
	}
}

func TestProfileManager_Count(t *testing.T) {
	pm := NewProfileManager()
	pm.Set(NewDeviceProfile("a", "linux", "amd64"))
	pm.Set(NewDeviceProfile("b", "linux", "amd64"))
	if pm.Count() != 2 {
		t.Fatalf("expected count 2, got %d", pm.Count())
	}
}

func TestFailureDatabase_RecordAndHas(t *testing.T) {
	fd := NewFailureDatabase()
	fd.Record("timeout", "conn1")
	if !fd.HasFailure("timeout", 1*time.Hour) {
		t.Fatal("expected HasFailure true")
	}
}

func TestFailureDatabase_CleanupTTL(t *testing.T) {
	fd := NewFailureDatabase()
	fd.Record("old", "old-conn")
	for _, rec := range fd.failures {
		rec.LastSeen = time.Now().Add(-2 * time.Hour)
	}
	removed := fd.Cleanup(1 * time.Hour)
	if removed == 0 {
		t.Fatal("expected cleanup to remove old records")
	}
}

func TestFailureDatabase_ZeroMaxAge(t *testing.T) {
	fd := NewFailureDatabase()
	fd.Record("test", "conn")
	removed := fd.Cleanup(0)
	if removed == 0 {
		t.Fatal("expected cleanup with 0 maxAge to remove records")
	}
}

func TestFailureDatabase_FailureCount(t *testing.T) {
	fd := NewFailureDatabase()
	fd.Record("timeout", "conn1")
	fd.Record("timeout", "conn1")
	count := fd.FailureCount("timeout", "conn1")
	if count != 2 {
		t.Fatalf("expected 2, got %d", count)
	}
	count = fd.FailureCount("unknown", "x")
	if count != 0 {
		t.Fatalf("expected 0 for unknown, got %d", count)
	}
}

func TestRollbackMemory_RollbackNil(t *testing.T) {
	rm := NewRollbackMemory()
	if rm.Rollback() != nil {
		t.Fatal("expected nil before save")
	}
}

func TestRollbackMemory_SaveAndRollback(t *testing.T) {
	rm := NewRollbackMemory()
	rm.Save(65536, 4, 3, 0.9)
	if !rm.HasState() {
		t.Fatal("expected HasState true")
	}
	state := rm.Rollback()
	if state.ChunkSize != 65536 {
		t.Fatalf("expected 65536, got %d", state.ChunkSize)
	}
	rm.Clear()
	if rm.HasState() {
		t.Fatal("expected HasState false after Clear")
	}
}

func TestTrendEngine_EmptyAnalyze(t *testing.T) {
	te := NewTrendEngine()
	r := te.Analyze()
	if r.Samples != 0 || r.Direction != TrendStable {
		t.Fatal("empty trend should be stable with 0 samples")
	}
}

func TestTrendEngine_AddAndAnalyze(t *testing.T) {
	te := NewTrendEngine()
	te.Add(50.0)
	r := te.Analyze()
	if r.Samples != 1 {
		t.Fatalf("expected 1 sample, got %d", r.Samples)
	}
}

func TestTrendEngine_AddExceedsMaxSize(t *testing.T) {
	te := NewTrendEngine()
	te.maxSize = 3
	for i := 0; i < 10; i++ {
		te.Add(float64(i))
	}
	if len(te.samples) != te.maxSize {
		t.Fatalf("expected %d samples, got %d", te.maxSize, len(te.samples))
	}
}
