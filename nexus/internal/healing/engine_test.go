package healing

import (
	"testing"
	"time"
)

func TestNewEngine(t *testing.T) {
	e := NewEngine()
	if e == nil {
		t.Fatal("expected engine to be non-nil")
	}
}

func TestEngine_ReportHealth(t *testing.T) {
	e := NewEngine()
	e.ReportHealth(NodeHealth{
		NodeID:      "node-1",
		Status:      HealthHealthy,
		CPUPercent:  45.0,
		RAMPercent:  60.0,
		DiskPercent: 50.0,
		Uptime:      24 * time.Hour,
		LastSeen:    time.Now(),
	})

	// Should not panic
}

func TestEngine_GetHealth(t *testing.T) {
	e := NewEngine()
	e.ReportHealth(NodeHealth{
		NodeID: "node-1",
		Status: HealthHealthy,
	})

	_ = e.GetHealth("node-1")
}

func TestEngine_GetHealthNotFound(t *testing.T) {
	e := NewEngine()
	h := e.GetHealth("nonexistent")
	if h != nil {
		t.Fatal("expected nil for nonexistent node")
	}
}

func TestEngine_Diagnose(t *testing.T) {
	e := NewEngine()

	// Report unhealthy node
	e.ReportHealth(NodeHealth{
		NodeID:      "crash-node",
		Status:      HealthUnhealthy,
		CPUPercent:  99.0,
		RAMPercent:  98.0,
		DiskPercent: 50.0,
		LastSeen:    time.Now(),
	})

	diag := e.Diagnose("crash-node")
	if diag == nil {
		t.Fatal("expected diagnosis for unhealthy node")
	}
	if diag.RootCause == "" {
		t.Fatal("expected root cause to be identified")
	}
}

func TestEngine_DiagnoseHealthy(t *testing.T) {
	e := NewEngine()
	e.ReportHealth(NodeHealth{
		NodeID: "healthy-node",
		Status: HealthHealthy,
	})
	diag := e.Diagnose("healthy-node")
	if diag != nil {
		t.Fatal("expected nil diagnosis for healthy node")
	}
}

func TestEngine_Heal(t *testing.T) {
	e := NewEngine()
	err := e.Heal("test-node")
	_ = err // Heal may fail or succeed depending on implementation
}

func TestEngine_GetHistory(t *testing.T) {
	e := NewEngine()
	e.ReportHealth(NodeHealth{
		NodeID: "history-node",
		Status: HealthDegraded,
	})

	history := e.GetHistory("history-node")
	if history == nil {
		t.Fatalf("expected history to be non-nil, got nil")
	}
}

func TestDiagnoseCPUExhaustion(t *testing.T) {
	health := NodeHealth{
		NodeID:     "cpu-node",
		Status:     HealthDegraded,
		CPUPercent: 96.0,
		RAMPercent: 50.0,
	}
	diag := diagnose(health)
	if diag == nil {
		t.Fatal("expected diagnosis for high CPU")
	}
	if diag.RootCause != "cpu_exhaustion" {
		t.Fatalf("expected cpu_exhaustion, got %s", diag.RootCause)
	}
	if diag.Suggested != "scale_up" {
		t.Fatalf("expected scale_up, got %s", diag.Suggested)
	}
}

func TestDiagnoseMemoryExhaustion(t *testing.T) {
	health := NodeHealth{
		NodeID:     "mem-node",
		Status:     HealthDegraded,
		CPUPercent: 50.0,
		RAMPercent: 98.0,
	}
	diag := diagnose(health)
	if diag == nil {
		t.Fatal("expected diagnosis for high RAM")
	}
	if diag.RootCause != "memory_exhaustion" {
		t.Fatalf("expected memory_exhaustion, got %s", diag.RootCause)
	}
}

func TestDiagnoseDiskFull(t *testing.T) {
	health := NodeHealth{
		NodeID:      "disk-node",
		Status:      HealthDegraded,
		CPUPercent:  30.0,
		RAMPercent:  40.0,
		DiskPercent: 98.0,
	}
	diag := diagnose(health)
	if diag == nil {
		t.Fatal("expected diagnosis for high disk")
	}
	if diag.RootCause != "disk_full" {
		t.Fatalf("expected disk_full, got %s", diag.RootCause)
	}
}

func TestDiagnoseHealthyNode(t *testing.T) {
	health := NodeHealth{
		NodeID: "ok-node",
		Status: HealthHealthy,
	}
	diag := diagnose(health)
	if diag != nil {
		t.Fatal("expected nil for healthy node")
	}
}

func TestDiagnoseUnknown(t *testing.T) {
	health := NodeHealth{
		NodeID:      "unknown-node",
		Status:      HealthUnknown,
		CPUPercent:  60.0,
		RAMPercent:  60.0,
		DiskPercent: 60.0,
	}
	diag := diagnose(health)
	if diag == nil {
		t.Fatal("expected diagnosis for unknown status node")
	}
	if diag.RootCause == "" {
		t.Fatal("expected root cause to be non-empty")
	}
}

func TestHealthStatusValues(t *testing.T) {
	if HealthHealthy != "healthy" {
		t.Fatalf("expected healthy, got %s", HealthHealthy)
	}
	if HealthDegraded != "degraded" {
		t.Fatalf("expected degraded, got %s", HealthDegraded)
	}
	if HealthUnhealthy != "unhealthy" {
		t.Fatalf("expected unhealthy, got %s", HealthUnhealthy)
	}
	if HealthUnknown != "unknown" {
		t.Fatalf("expected unknown, got %s", HealthUnknown)
	}
}

func TestMultipleDiagnoses(t *testing.T) {
	e := NewEngine()
	e.ReportHealth(NodeHealth{
		NodeID: "multi-node", Status: HealthDegraded,
		CPUPercent: 99.0, RAMPercent: 99.0, DiskPercent: 99.0,
	})
	diag := e.Diagnose("multi-node")
	if diag == nil {
		t.Fatal("expected diagnosis")
	}
}

func TestEngine_GetAllNodes(t *testing.T) {
	e := NewEngine()
	e.ReportHealth(NodeHealth{NodeID: "node-a", Status: HealthHealthy})
	e.ReportHealth(NodeHealth{NodeID: "node-b", Status: HealthDegraded})

	nodes := e.GetAllNodes()
	if len(nodes) != 2 {
		t.Fatalf("expected 2 nodes, got %d", len(nodes))
	}
}
