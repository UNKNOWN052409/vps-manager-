package knowledge

import (
	"testing"
)

// ── ReportSuccess multiple calls ──

func TestReportSuccessMultipleCalls(t *testing.T) {
	cm := NewConfidenceManager()
	cm.ReportSuccess("p1")
	cm.ReportSuccess("p1")
	cm.ReportSuccess("p1")

	v := cm.Get("p1", 0.5)
	if v < 0.2 {
		t.Errorf("after 3 successes confidence should be >0.2, got %f", v)
	}
}

func TestReportSuccessFromHalf(t *testing.T) {
	cm := NewConfidenceManager()
	// Manually set some confidence via ReportFailure to lower it, then ReportSuccess
	cm.ReportFailure("p2")
	cm.ReportSuccess("p2")

	v := cm.Get("p2", 0.5)
	if v <= 0 {
		t.Errorf("confidence should be >0 after success, got %f", v)
	}
}

// ── Get default ──

func TestGetDefaultForMissing(t *testing.T) {
	cm := NewConfidenceManager()
	v := cm.Get("nonexistent", 0.42)
	if v != 0.42 {
		t.Errorf("expected default 0.42, got %f", v)
	}
}
