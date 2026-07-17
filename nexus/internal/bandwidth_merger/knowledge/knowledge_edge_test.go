package knowledge

import (
	"testing"
	"time"
)

// ── ConfidenceManager ReportSuccess from zero ──

func TestReportSuccessFromZeroEdge(t *testing.T) {
	cm := NewConfidenceManager()
	cm.ReportSuccess("edge-param")

	v := cm.Get("edge-param", 0.5)
	if v <= 0.05 || v >= 0.2 {
		t.Errorf("ReportSuccess from zero should give ~0.1, got %f", v)
	}
}

// ── FailureDatabase Record with eviction ──

func TestFailureDatabaseRecordEvict(t *testing.T) {
	fd := NewFailureDatabase()
	// Fill to capacity + 1 → triggers eviction
	for i := 0; i < MaxFailureRecords+2; i++ {
		fd.Record("type", "detail")
	}
	// Should not panic — at least one eviction happened
	t.Logf("Eviction handled OK")
}

// ── FailureDatabase Record with confidence check ──

func TestFailureDatabaseRecordAndCheck(t *testing.T) {
	fd := NewFailureDatabase()
	fd.Record("timeout", "stream-1")
	fd.Record("timeout", "stream-1")
	if !fd.HasFailure("timeout", time.Minute) {
		t.Error("should have failure within 1m")
	}
	cnt := fd.FailureCount("timeout", "stream-1")
	if cnt < 2 {
		t.Errorf("expected count >=2, got %d", cnt)
	}
}
