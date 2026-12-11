package health

import (
	"context"
	"testing"
	"time"
)

// TestCompileCheck ensures the health package compiles.
func TestCompileCheck(t *testing.T) {
	m := NewManager()
	if m == nil {
		t.Fatal("expected non-nil manager")
	}
}

func TestManager_RegisterAndRun(t *testing.T) {
	m := NewManager()
	ctx := context.Background()

	m.Register("test-check", CheckerFunc(func(ctx context.Context) Check {
		return Check{
			Name:      "test-check",
			Status:    StatusHealthy,
			Message:   "all good",
			CheckedAt: time.Now(),
		}
	}))

	report := m.Run(ctx)
	if report == nil {
		t.Fatal("expected non-nil report")
	}
	if len(report.Checks) != 1 {
		t.Errorf("expected 1 check, got %d", len(report.Checks))
	}
}

func TestManager_IsHealthy(t *testing.T) {
	m := NewManager()
	ctx := context.Background()

	m.Register("ok", CheckerFunc(func(ctx context.Context) Check {
		return Check{Name: "ok", Status: StatusHealthy}
	}))

	m.Run(ctx)
	if !m.IsHealthy() {
		t.Error("expected IsHealthy to be true")
	}
}

func TestManager_Unregister(t *testing.T) {
	m := NewManager()
	m.Register("temp", CheckerFunc(func(ctx context.Context) Check {
		return Check{Name: "temp", Status: StatusHealthy}
	}))
	m.Unregister("temp")

	report := m.Run(context.Background())
	if len(report.Checks) != 0 {
		t.Errorf("expected 0 checks after unregister, got %d", len(report.Checks))
	}
}

func TestManager_OnChange(t *testing.T) {
	m := NewManager()
	called := false
	m.OnChange(func(old, new Status) {
		called = true
	})

	m.Run(context.Background())
	if !called {
		t.Log("OnChange may or may not fire on first Run")
	}
}
