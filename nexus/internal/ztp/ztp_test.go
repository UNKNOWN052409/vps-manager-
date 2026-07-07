package ztp

import (
	"testing"
	"time"
)

func TestHealthScoreDefaults(t *testing.T) {
	h := &HealthScore{}
	if h.Overall != 0 {
		t.Fatalf("expected 0 overall, got %.1f", h.Overall)
	}
}

func TestDefaultRemediationPolicies(t *testing.T) {
	policies := DefaultRemediationPolicies()
	if len(policies) == 0 {
		t.Fatal("expected at least 1 remediation policy")
	}

	found := make(map[string]bool)
	for _, p := range policies {
		found[p.Name] = true
	}

	required := []string{"node-failure-restart", "high-cpu-migrate", "disk-full-cleanup", "anomaly-quarantine"}
	for _, r := range required {
		if !found[r] {
			t.Fatalf("missing required policy: %s", r)
		}
	}
}

func TestEventLifecycle(t *testing.T) {
	e := &Event{
		ID:          "evt-1",
		Type:        "heal",
		Action:      "restart",
		Description: "Restarted node-1 after CPU exhaustion",
		Status:      "completed",
		Severity:    "warning",
		NodeID:      "node-1",
		StartedAt:   time.Now(),
	}

	if e.ID != "evt-1" {
		t.Fatalf("expected evt-1, got %s", e.ID)
	}
	if e.Status != "completed" {
		t.Fatalf("expected completed, got %s", e.Status)
	}

	now := time.Now()
	e.CompletedAt = &now
	e.DurationMs = 1500

	if e.DurationMs != 1500 {
		t.Fatalf("expected 1500ms, got %d", e.DurationMs)
	}
}

func TestController_NewController(t *testing.T) {
	c := NewController()
	if c == nil {
		t.Fatal("expected controller to be non-nil")
	}
}

func TestController_GetHealth(t *testing.T) {
	c := NewController()
	h := c.GetHealth()
	if h == nil {
		t.Fatal("expected health to be non-nil")
	}
	if h.Overall < 0 || h.Overall > 100 {
		t.Fatalf("expected health 0-100, got %.1f", h.Overall)
	}
}

func TestController_UpdateHealth(t *testing.T) {
	c := NewController()
	c.UpdateHealth(95.0, 88.0, 90.0, 85.0, 94.0, 91.0)

	h := c.GetHealth()
	if h.Compute != 95.0 {
		t.Fatalf("expected compute 95.0, got %.1f", h.Compute)
	}
	if h.Network != 88.0 {
		t.Fatalf("expected network 88.0, got %.1f", h.Network)
	}
	if h.Overall <= 0 {
		t.Fatalf("expected positive overall, got %.1f", h.Overall)
	}
}

func TestController_GetPolicies(t *testing.T) {
	c := NewController()
	policies := c.GetPolicies()
	if len(policies) == 0 {
		t.Fatal("expected default policies")
	}
}

func TestController_SetPolicies(t *testing.T) {
	c := NewController()
	policies := []RemediationPolicy{
		{Name: "custom-restart", Enabled: true, Action: "restart", Trigger: "node_failure", Threshold: 90, Cooldown: "1m", AutoApprove: true},
		{Name: "custom-migrate", Enabled: false, Action: "migrate", Trigger: "high_cpu", Threshold: 80, Cooldown: "5m", AutoApprove: false},
	}
	c.SetPolicies(policies)

	got := c.GetPolicies()
	if len(got) != 2 {
		t.Fatalf("expected 2 policies, got %d", len(got))
	}
	if got[0].Name != "custom-restart" {
		t.Fatalf("expected custom-restart, got %s", got[0].Name)
	}
}

func TestController_EnablePolicy(t *testing.T) {
	c := NewController()
	if err := c.EnablePolicy("node-failure-restart", false); err != nil {
		t.Fatalf("EnablePolicy: %v", err)
	}
	policies := c.GetPolicies()
	for _, p := range policies {
		if p.Name == "node-failure-restart" && p.Enabled {
			t.Fatal("expected node-failure-restart to be disabled")
		}
	}
}

func TestController_EnablePolicyNotFound(t *testing.T) {
	c := NewController()
	if err := c.EnablePolicy("nonexistent", false); err == nil {
		t.Fatal("expected error for nonexistent policy")
	}
}

func TestController_GetEvents(t *testing.T) {
	c := NewController()
	events := c.GetEvents(10)
	if events == nil {
		t.Fatal("expected events to be non-nil")
	}
	if len(events) != 0 {
		t.Fatalf("expected 0 events, got %d", len(events))
	}
}

func TestController_Stats(t *testing.T) {
	c := NewController()
	stats := c.Stats()
	if stats == nil {
		t.Fatal("expected stats to be non-nil")
	}
	if total, ok := stats["policies_total"].(int); ok && total == 0 {
		t.Fatal("expected policies_total > 0")
	}
}

func TestController_Callbacks(t *testing.T) {
	c := NewController()

	restarted := false
	c.OnRestart(func(nodeID string) error {
		restarted = true
		return nil
	})

	migrated := false
	c.OnMigrate(func(workloadID, fromNode, toNode string) error {
		migrated = true
		return nil
	})

	quarantined := false
	c.OnQuarantine(func(nodeID string) error {
		quarantined = true
		return nil
	})

	if restarted || migrated || quarantined {
		t.Fatal("callbacks should not fire before runTick")
	}
}

func TestController_EnablePolicyCase(t *testing.T) {
	c := NewController()
	// Try a policy by partial match (should fail)
	if err := c.EnablePolicy("NODE-FAILURE", false); err == nil {
		t.Fatal("expected error for case-mismatch partial name")
	}
}

func TestController_EventTypes(t *testing.T) {
	eventTypes := []string{"heal", "scale", "secure", "optimize", "update", "backup"}
	for _, et := range eventTypes {
		e := &Event{ID: "e", Type: et}
		if e.Type != et {
			t.Fatalf("expected type %s", et)
		}
	}
}

func TestController_EventSeverities(t *testing.T) {
	severities := []string{"info", "warning", "critical"}
	for _, s := range severities {
		e := &Event{ID: "e", Severity: s, Status: "initiated"}
		if e.Severity != s {
			t.Fatalf("expected severity %s", s)
		}
	}
}

func TestController_RunTick(t *testing.T) {
	c := NewController()
	c.runTick() // should not panic
}

func TestController_RunTickWithCallbacks(t *testing.T) {
	c := NewController()
	c.OnRestart(func(nodeID string) error { return nil })
	c.OnMigrate(func(workloadID, fromNode, toNode string) error { return nil })
	c.OnQuarantine(func(nodeID string) error { return nil })
	c.runTick() // should not panic with callbacks set
}

func TestController_UpdateHealthBounds(t *testing.T) {
	c := NewController()
	// Test negative values don't cause issues
	c.UpdateHealth(-10, -10, -10, -10, -10, -10)
	h := c.GetHealth()
	if h.Compute < 0 {
		t.Fatal("compute should not be negative")
	}

	// Test very large values
	c.UpdateHealth(999, 999, 999, 999, 999, 999)
	h = c.GetHealth()
	if h.Overall > 100 {
		t.Fatalf("overall should be capped at 100, got %.1f", h.Overall)
	}
}

func TestController_StartStop(t *testing.T) {
	c := NewController()
	c.Start()
	// Verify it started
	stats := c.Stats()
	if running, ok := stats["loop_running"].(bool); ok && !running {
		t.Fatal("expected loop to be running after Start()")
	}
}

func TestController_MultipleGetEvents(t *testing.T) {
	c := NewController()
	e1 := c.GetEvents(5)
	e2 := c.GetEvents(5)
	if len(e1) != len(e2) {
		t.Fatalf("expected same events length: %d vs %d", len(e1), len(e2))
	}
}
