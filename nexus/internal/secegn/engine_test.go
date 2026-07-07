package secegn

import (
	"testing"
	"time"
)

func TestNewTrustStore(t *testing.T) {
	ts := NewTrustStore()
	if ts == nil {
		t.Fatal("NewTrustStore returned nil")
	}
}

func TestTrustStore_GetScore_Default(t *testing.T) {
	ts := NewTrustStore()
	score := ts.GetScore("unknown-entity")
	if score != 0.9 {
		t.Fatalf("expected default trust 0.9, got %.2f", score)
	}
}

func TestTrustStore_RecordEvent(t *testing.T) {
	ts := NewTrustStore()
	event := SecurityEvent{
		Type:       EventLoginFailure,
		NodeID:     "node-1",
		Severity:   3,
		Detail:     "SSH brute force",
		TrustDelta: -0.1,
		Timestamp:  time.Now(),
	}
	ts.RecordEvent("node-1", event)

	score := ts.GetScore("node-1")
	if score >= 0.9 {
		t.Fatalf("expected trust < 0.9 after event, got %.2f", score)
	}
	if score < 0.75 || score > 0.85 {
		t.Fatalf("expected trust ~0.8 after -0.1, got %.2f", score)
	}
}

func TestTrustStore_RecordEvent_Severe(t *testing.T) {
	ts := NewTrustStore()
	ts.RecordEvent("node-1", SecurityEvent{
		Type: EventPrivilegeEscalation, Severity: 5, TrustDelta: -0.5,
	})
	ts.RecordEvent("node-1", SecurityEvent{
		Type: EventPrivilegeEscalation, Severity: 5, TrustDelta: -0.5,
	})
	score := ts.GetScore("node-1")
	if score > 0 {
		t.Fatalf("expected trust <= 0 after two -0.5 events, got %.2f", score)
	}
}

func TestTrustStore_IsQuarantined(t *testing.T) {
	ts := NewTrustStore()
	if ts.IsQuarantined("clean-node", 0.5) {
		t.Fatal("clean node should not be quarantined")
	}
	ts.RecordEvent("bad-node", SecurityEvent{
		Type: EventPrivilegeEscalation, Severity: 5, TrustDelta: -0.5,
	})
	if !ts.IsQuarantined("bad-node", 0.5) {
		t.Fatal("bad node should be quarantined (trust < 0.5)")
	}
}

func TestTrustStore_GetHistory(t *testing.T) {
	ts := NewTrustStore()
	ts.RecordEvent("node-1", SecurityEvent{Type: EventLoginFailure, Detail: "first"})
	ts.RecordEvent("node-1", SecurityEvent{Type: EventSuspiciousTraffic, Detail: "second"})
	ts.RecordEvent("node-1", SecurityEvent{Type: EventPortScan, Detail: "third"})

	history := ts.GetHistory("node-1", 2)
	if len(history) != 2 {
		t.Fatalf("expected 2 history entries, got %d", len(history))
	}
	// Events are returned chronologically: oldest first
	if history[0].Detail != "second" {
		t.Fatalf("expected chrono order 'second', got %s", history[0].Detail)
	}
	if history[1].Detail != "third" {
		t.Fatalf("expected most recent 'third', got %s", history[1].Detail)
	}
}

func TestTrustStore_GetHistory_Nonexistent(t *testing.T) {
	ts := NewTrustStore()
	history := ts.GetHistory("unknown", 5)
	if len(history) != 0 {
		t.Fatalf("expected 0 history for unknown entity, got %d", len(history))
	}
}

func TestNewSecurityEngine(t *testing.T) {
	e := NewEngine()
	if e == nil {
		t.Fatal("NewEngine returned nil")
	}
	if e.trust == nil {
		t.Fatal("expected non-nil trust store")
	}
}

func TestEngine_ReportEvent(t *testing.T) {
	e := NewEngine()
	e.ReportEvent(SecurityEvent{
		Type: EventLoginFailure, NodeID: "node-1",
		Severity: 3, Detail: "failed login", TrustDelta: -0.1,
	})
	score := e.GetTrustScore("node-1")
	if score >= 0.9 {
		t.Fatalf("expected trust < 0.9 after event, got %.2f", score)
	}
}

func TestEngine_ObserveBehavior(t *testing.T) {
	e := NewEngine()
	// Observe a normal command — should not trigger any anomaly
	e.ObserveBehavior("node-1", "ls", "10.0.0.1")
	score := e.GetTrustScore("node-1")
	if score != 0.9 {
		t.Fatalf("expected default trust 0.9 for normal command, got %.2f", score)
	}
}

func TestEngine_ObserveBehavior_RecordsBaseline(t *testing.T) {
	e := NewEngine()
	for i := 0; i < 5; i++ {
		e.ObserveBehavior("node-1", "ls", "10.0.0.1")
	}
	// Trust should remain unchanged — normal observed commands don't trigger anomalies
	// (anomaly detection would only fire for genuinely rare commands that pass
	//  the IsAnomalous threshold after being observed)
	score := e.GetTrustScore("node-1")
	if score != 0.9 {
		t.Fatalf("expected trust 0.9 after normal observations, got %.2f", score)
	}
}

func TestEngine_AnomalousCommandViaReportEvent(t *testing.T) {
	e := NewEngine()
	// Report an anomalous command event directly (as the real pipeline would
	// when Baseline.IsAnomalous returns true at a lower level)
	e.ReportEvent(SecurityEvent{
		Type: EventAnomalousCommand, NodeID: "node-1",
		Severity: 4, Detail: "sudo rm -rf /",
		TrustDelta: -0.1,
	})
	score := e.GetTrustScore("node-1")
	if score >= 0.9 {
		t.Fatalf("expected trust to decrease after anomalous command event, got %.2f", score)
	}
}

func TestBaseline_IsAnomalous(t *testing.T) {
	b := NewBaseline("node-1")
	// Train with normal commands
	for i := 0; i < 12; i++ {
		b.Observe("ls", "10.0.0.1")
	}
	// A truly unseen command should be detected as anomalous (count==0, totalEvents > 10)
	// We test Baseline directly since Engine.ObserveBehavior observes before checking
	anomalous, score := b.IsAnomalous("sudo rm -rf /", "10.0.0.99")
	if !anomalous {
		t.Fatalf("expected anomalous detection for unseen command, got score=%.2f", score)
	}
	if score < 0.6 {
		t.Fatalf("expected anomaly score > 0.6, got %.2f", score)
	}
}

func TestBaseline_IsAnomalous_InsufficientData(t *testing.T) {
	b := NewBaseline("node-1")
	b.Observe("ls", "10.0.0.1")
	anomalous, _ := b.IsAnomalous("sudo rm -rf /", "10.0.0.99")
	if anomalous {
		t.Fatal("expected no anomaly detection with insufficient data")
	}
}

func TestEngine_GetSecurityHistory(t *testing.T) {
	e := NewEngine()
	e.ReportEvent(SecurityEvent{Type: EventPortScan, NodeID: "node-1", Severity: 2})
	e.ReportEvent(SecurityEvent{Type: EventLoginFailure, NodeID: "node-1", Severity: 4})

	history := e.GetSecurityHistory("node-1", 1)
	if len(history) != 1 {
		t.Fatalf("expected 1 recent event, got %d", len(history))
	}
	if history[0].Type != EventLoginFailure {
		t.Fatalf("expected most recent to be login_failure, got %s", history[0].Type)
	}
}

func TestEngine_IsQuarantined(t *testing.T) {
	e := NewEngine()
	if e.IsQuarantined("clean") {
		t.Fatal("clean node should not be quarantined")
	}
	quarantined := false
	e.OnQuarantine(func(entityID string) {
		quarantined = true
	})
	for i := 0; i < 5; i++ {
		e.ReportEvent(SecurityEvent{
			Type: EventPrivilegeEscalation, NodeID: "bad",
			Severity: 5, TrustDelta: -0.3,
		})
	}
	if !e.IsQuarantined("bad") {
		t.Fatal("bad node should be quarantined")
	}
	if !quarantined {
		t.Fatal("quarantine callback should have been triggered")
	}
}

func TestEngine_OnAlert(t *testing.T) {
	e := NewEngine()
	alertFired := false
	e.OnAlert(func(event SecurityEvent) {
		alertFired = true
	})
	e.ReportEvent(SecurityEvent{
		Type: EventPrivilegeEscalation, NodeID: "node-1",
		Severity: 5, TrustDelta: -0.3,
	})
	if !alertFired {
		t.Fatal("alert callback should fire for severity 5+ events")
	}
}

func TestEngine_Stats(t *testing.T) {
	e := NewEngine()
	e.ReportEvent(SecurityEvent{Type: EventLoginFailure, NodeID: "node-1", Severity: 3})
	e.ReportEvent(SecurityEvent{Type: EventPortScan, NodeID: "node-2", Severity: 2})
	e.ReportEvent(SecurityEvent{Type: EventAnomalousCommand, NodeID: "node-2", Severity: 4})
	stats := e.Stats()
	if stats["trusted_entities"] != 2 {
		t.Fatalf("expected 2 trusted entities, got %v", stats["trusted_entities"])
	}
}

func TestBaseline(t *testing.T) {
	b := NewBaseline("node-1")
	if b == nil {
		t.Fatal("NewBaseline returned nil")
	}
	b.Observe("ls -la", "10.0.0.1")
	anomalous, score := b.IsAnomalous("ls -la", "10.0.0.1")
	if anomalous {
		t.Fatalf("observed command should not be anomalous (score=%.2f)", score)
	}
	_, _ = b.IsAnomalous("sudo rm -rf /", "10.0.0.1")
}

func TestEventTypeConstants(t *testing.T) {
	if EventLoginFailure != "login_failure" {
		t.Fatalf("expected login_failure, got %s", EventLoginFailure)
	}
}
