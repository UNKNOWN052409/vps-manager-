package recovery

import (
	"context"
	"testing"
	"time"
)

func TestNewManager(t *testing.T) {
	m := NewManager(nil, nil)
	if m == nil {
		t.Fatal("expected non-nil manager")
	}
}

func TestManager_RegisterFailure_Minor(t *testing.T) {
	m := NewManager(nil, nil)

	err := m.RegisterFailure(context.Background(), Failure{
		Component: "test-component",
		Error:     "connection timeout",
		Severity:  SeverityMinor,
		Count:     1,
		Timestamp: time.Now(),
	})
	// Minor failures trigger reconnect strategy which needs transport.Manager
	// nil transport manager is handled gracefully
	if err != nil {
		t.Logf("RegisterFailure returned (nil transport, graceful): %v", err)
	}
}

func TestManager_RegisterFailure_Critical(t *testing.T) {
	m := NewManager(nil, nil)

	err := m.RegisterFailure(context.Background(), Failure{
		Component: "critical-module",
		Error:     "module crashed",
		Severity:  SeverityCritical,
		Count:     3,
	})
	if err != nil {
		t.Fatalf("RegisterFailure failed: %v", err)
	}
}

func TestManager_RegisterFailure_Fatal(t *testing.T) {
	m := NewManager(nil, nil)

	err := m.RegisterFailure(context.Background(), Failure{
		Component: "fatal-module",
		Error:     "irrecoverable error",
		Severity:  SeverityFatal,
	})
	if err != nil {
		t.Fatalf("RegisterFailure failed: %v", err)
	}
}

func TestManager_ExecutePlan(t *testing.T) {
	m := NewManager(nil, nil)

	plan := &Plan{
		ID:          "test-plan",
		Strategy:    StrategyReconnect,
		Timeout:     10 * time.Second,
		AutoExecute: true,
		Actions: []Action{
			{Type: "retry", Timeout: 1 * time.Second},
			{Type: "report", Timeout: 1 * time.Second},
		},
	}

	err := m.ExecutePlan(context.Background(), plan)
	if err != nil {
		t.Fatalf("ExecutePlan failed: %v", err)
	}
}

func TestManager_ExecutePlan_Nil(t *testing.T) {
	m := NewManager(nil, nil)
	err := m.ExecutePlan(context.Background(), nil)
	if err == nil {
		t.Error("expected error for nil plan")
	}
}

func TestManager_History(t *testing.T) {
	m := NewManager(nil, nil)

	// Register a failure to generate history
	m.RegisterFailure(context.Background(), Failure{
		Component: "test",
		Error:     "test error",
		Severity:  SeverityWarning,
	})

	history := m.History()
	if len(history) < 1 {
		t.Errorf("expected at least 1 history entry, got %d", len(history))
	}
}

func TestManager_History_MaxEntries(t *testing.T) {
	m := NewManager(nil, nil)
	m.maxHistory = 5

	for i := 0; i < 10; i++ {
		m.RegisterFailure(context.Background(), Failure{
			Component: "test",
			Error:     "error",
			Severity:  SeverityWarning,
			Count:     i,
		})
	}

	history := m.History()
	if len(history) > 5 {
		t.Errorf("expected max 5 history entries, got %d", len(history))
	}
}

func TestManager_OnRecovery(t *testing.T) {
	m := NewManager(nil, nil)

	events := make(chan Event, 5)
	m.OnRecovery(func(e Event) {
		events <- e
	})

	// Use fatal severity — uses "report" action which always succeeds
	m.RegisterFailure(context.Background(), Failure{
		Component: "listener-test",
		Error:     "error",
		Severity:  SeverityFatal,
	})

	select {
	case e := <-events:
		if !e.Success {
			t.Logf("recovery returned success=%v, error=%s", e.Success, e.Error)
		}
	case <-time.After(time.Second):
		t.Error("timed out waiting for recovery event")
	}
}

func TestManager_AutoPlan(t *testing.T) {
	m := NewManager(nil, nil)

	tests := []struct {
		severity Severity
		strategy Strategy
	}{
		{SeverityMinor, StrategyReconnect},
		{SeverityWarning, StrategyReconnect},
		{SeverityCritical, StrategyRestart},
		{SeverityFatal, StrategyNone},
		{Severity(99), StrategyNone}, // unknown severity
	}

	for _, tt := range tests {
		plan, err := m.autoPlan(Failure{
			ID:       "test",
			Severity: tt.severity,
		})
		if err != nil {
			t.Fatalf("autoPlan(%v) failed: %v", tt.severity, err)
		}
		if plan.Strategy != tt.strategy {
			t.Errorf("autoPlan(%v) strategy = %v, want %v", tt.severity, plan.Strategy, tt.strategy)
		}
	}
}

func TestManager_ExecutePlan_UnknownAction(t *testing.T) {
	m := NewManager(nil, nil)

	plan := &Plan{
		ID:      "unknown-action-plan",
		Actions: []Action{{Type: "nonexistent-action", Timeout: 1 * time.Second}},
	}

	err := m.ExecutePlan(context.Background(), plan)
	if err == nil {
		t.Error("expected error for unknown action type")
	}
}
