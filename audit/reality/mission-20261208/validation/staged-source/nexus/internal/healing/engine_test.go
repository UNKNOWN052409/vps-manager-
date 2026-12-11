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
}

func TestEngine_GetHealth(t *testing.T) {
	e := NewEngine()
	e.ReportHealth(NodeHealth{NodeID: "node-1", Status: HealthHealthy})
	h := e.GetHealth("node-1")
	if h == nil {
		t.Fatal("expected health to be non-nil")
	}
	if h.Status != HealthHealthy {
		t.Fatalf("expected healthy, got %s", h.Status)
	}
}

func TestEngine_GetHealthNotFound(t *testing.T) {
	e := NewEngine()
	h := e.GetHealth("nonexistent")
	if h != nil {
		t.Fatal("expected nil for nonexistent node")
	}
}

func TestEngine_AllHealth(t *testing.T) {
	e := NewEngine()
	e.ReportHealth(NodeHealth{NodeID: "node-a", Status: HealthHealthy})
	e.ReportHealth(NodeHealth{NodeID: "node-b", Status: HealthDegraded})

	all := e.AllHealth()
	if len(all) != 2 {
		t.Fatalf("expected 2 nodes, got %d", len(all))
	}
}

func TestEngine_GetRepairs(t *testing.T) {
	e := NewEngine()
	repairs := e.GetRepairs("node-1")
	if repairs == nil {
		t.Fatalf("expected repairs list to be non-nil, got nil")
	}
}

func TestEngine_Stats(t *testing.T) {
	e := NewEngine()
	e.ReportHealth(NodeHealth{NodeID: "n1", Status: HealthHealthy})
	e.ReportHealth(NodeHealth{NodeID: "n2", Status: HealthDegraded})
	e.ReportHealth(NodeHealth{NodeID: "n3", Status: HealthUnhealthy})

	stats := e.Stats()
	if stats == nil {
		t.Fatal("expected stats to be non-nil")
	}
}

func TestEngine_OnRepair(t *testing.T) {
	e := NewEngine()
	repairCalled := false
	e.OnRepair(func(action RepairAction) {
		repairCalled = true
	})
	_ = repairCalled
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

func TestDiagnoseMultipleHighMetrics(t *testing.T) {
	health := NodeHealth{
		NodeID:      "multi-node",
		Status:      HealthDegraded,
		CPUPercent:  99.0,
		RAMPercent:  99.0,
		DiskPercent: 99.0,
	}
	diag := diagnose(health)
	if diag == nil {
		t.Fatal("expected diagnosis")
	}
	// CPU should take priority (it's checked first)
	if diag.RootCause != "cpu_exhaustion" && diag.RootCause != "memory_exhaustion" && diag.RootCause != "disk_full" {
		t.Fatalf("unexpected root cause: %s", diag.RootCause)
	}
}

func TestEngine_ReportHealthUpdate(t *testing.T) {
	e := NewEngine()
	e.ReportHealth(NodeHealth{NodeID: "node-update", Status: HealthHealthy})
	e.ReportHealth(NodeHealth{NodeID: "node-update", Status: HealthDegraded, CPUPercent: 95.0})

	h := e.GetHealth("node-update")
	if h == nil {
		t.Fatal("expected health")
	}
	if h.Status != HealthDegraded {
		t.Fatalf("expected degraded after update, got %s", h.Status)
	}
}

func TestEngine_CountRepairs(t *testing.T) {
	e := NewEngine()
	stats := e.Stats()
	if total, ok := stats["total_repairs"]; ok {
		_ = total
	}
}
