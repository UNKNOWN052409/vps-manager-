package knowledge

import (
	"testing"
)

// ── ConfidenceManager.ReportSuccess from zero state ──

func TestReportSuccessFromZero(t *testing.T) {
	cm := NewConfidenceManager()
	cm.ReportSuccess("new-param")

	v := cm.Get("new-param", 0.5)
	if v <= 0.05 || v >= 0.2 {
		t.Errorf("ReportSuccess from zero should give ~0.1, got %f", v)
	}
}

func TestReportSuccessMultiple(t *testing.T) {
	cm := NewConfidenceManager()
	cm.ReportSuccess("p")
	cm.ReportSuccess("p")
	cm.ReportSuccess("p")

	v := cm.Get("p", 0.5)
	if v < 0.2 {
		t.Errorf("After 3 successes, confidence should be >0.2, got %f", v)
	}
}

// ── FailureDatabase.evictOldest with multiple distinct keys ──

func TestEvictOldestMultiKeyMap(t *testing.T) {
	fd := NewFailureDatabase()
	// Add MaxFailureRecords entries with distinct keys.
	for i := 0; i < MaxFailureRecords-1; i++ {
		fd.Record("type", string(rune('a'+i%26)))
	}
	// One more to fill to the limit.
	fd.Record("type-last", "detail-last")

	// One more to trigger eviction.
	fd.Record("type-trigger", "detail-trigger")

	// Should have auto-evicted — count should be <= MaxFailureRecords.
	fd.mu.Lock()
	count := len(fd.failures)
	fd.mu.Unlock()

	if count > MaxFailureRecords {
		t.Errorf("evictOldest should keep <=%d records, got %d", MaxFailureRecords, count)
	}
}

func TestEvictOldestWithEmptyMap(t *testing.T) {
	fd := NewFailureDatabase()
	// Should not panic.
	fd.evictOldest()
}

func TestEvictOldestSingleEntry(t *testing.T) {
	fd := NewFailureDatabase()
	fd.Record("type", "detail-single")
	fd.evictOldest()

	fd.mu.Lock()
	count := len(fd.failures)
	fd.mu.Unlock()

	if count != 0 {
		t.Errorf("evictOldest with 1 entry should remove it, got %d", count)
	}
}

// ── minInt / maxInt ──

func TestMinInt(t *testing.T) {
	tests := []struct {
		a, b, want int
	}{
		{1, 2, 1},
		{5, 3, 3},
		{-1, 1, -1},
		{0, 0, 0},
		{100, 100, 100},
	}
	for _, tt := range tests {
		got := minInt(tt.a, tt.b)
		if got != tt.want {
			t.Errorf("minInt(%d,%d) = %d, want %d", tt.a, tt.b, got, tt.want)
		}
	}
}

func TestMaxInt(t *testing.T) {
	tests := []struct {
		a, b, want int
	}{
		{1, 2, 2},
		{5, 3, 5},
		{-1, 1, 1},
		{0, 0, 0},
		{100, 100, 100},
	}
	for _, tt := range tests {
		got := maxInt(tt.a, tt.b)
		if got != tt.want {
			t.Errorf("maxInt(%d,%d) = %d, want %d", tt.a, tt.b, got, tt.want)
		}
	}
}

func TestMinIntNegative(t *testing.T) {
	if got := minInt(-5, -10); got != -10 {
		t.Errorf("minInt(-5,-10) = %d, want -10", got)
	}
}

func TestMaxIntNegative(t *testing.T) {
	if got := maxInt(-5, -10); got != -5 {
		t.Errorf("maxInt(-5,-10) = %d, want -5", got)
	}
}
