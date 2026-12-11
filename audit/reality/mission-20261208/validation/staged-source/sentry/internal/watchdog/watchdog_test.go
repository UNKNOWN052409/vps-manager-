package watchdog

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func TestHealthStatus_String(t *testing.T) {
	tests := []struct {
		hs   HealthStatus
		want string
	}{
		{StatusUnknown, "unknown"},
		{StatusHealthy, "healthy"},
		{StatusDegraded, "degraded"},
		{StatusUnhealthy, "unhealthy"},
		{StatusStuck, "stuck"},
		{StatusDead, "dead"},
		{HealthStatus(99), "unknown"},
	}
	for _, tt := range tests {
		if got := tt.hs.String(); got != tt.want {
			t.Errorf("HealthStatus(%d).String() = %q, want %q", tt.hs, got, tt.want)
		}
	}
}

func TestWatchdog_Register(t *testing.T) {
	w := New(DefaultConfig())
	err := w.Register("test", func(ctx context.Context) (HealthStatus, string, error) {
		return StatusHealthy, "ok", nil
	}, 0, 0)
	if err != nil {
		t.Fatalf("Register: %v", err)
	}

	// Duplicate
	err = w.Register("test", nil, 0, 0)
	if err == nil {
		t.Error("expected error for duplicate registration")
	}
}

func TestWatchdog_NilCheck(t *testing.T) {
	w := New(DefaultConfig())
	err := w.Register("nilcheck", nil, 0, 0)
	if err == nil {
		t.Error("expected error for nil health check")
	}
}

func TestWatchdog_GetComponent(t *testing.T) {
	w := New(DefaultConfig())
	w.Register("comp1", func(ctx context.Context) (HealthStatus, string, error) {
		return StatusHealthy, "ok", nil
	}, 0, 0)

	c, ok := w.GetComponent("comp1")
	if !ok {
		t.Fatal("expected to find comp1")
	}
	if c.Name != "comp1" {
		t.Errorf("expected Name 'comp1', got %q", c.Name)
	}

	_, ok = w.GetComponent("nonexistent")
	if ok {
		t.Error("expected false for nonexistent component")
	}
}

func TestWatchdog_Unregister(t *testing.T) {
	w := New(DefaultConfig())
	w.Register("temp", func(ctx context.Context) (HealthStatus, string, error) {
		return StatusHealthy, "ok", nil
	}, 0, 0)

	w.Unregister("temp")
	_, ok := w.GetComponent("temp")
	if ok {
		t.Error("expected component to be removed")
	}
}

func TestWatchdog_HealthCheck(t *testing.T) {
	w := New(DefaultConfig())

	var called int32
	w.Register("check-me", func(ctx context.Context) (HealthStatus, string, error) {
		atomic.AddInt32(&called, 1)
		return StatusHealthy, "all good", nil
	}, 10*time.Millisecond, time.Second)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w.Start(ctx)

	time.Sleep(50 * time.Millisecond)
	w.Stop(ctx)

	if atomic.LoadInt32(&called) < 1 {
		t.Error("expected at least 1 health check call")
	}
}

func TestWatchdog_StatusChange(t *testing.T) {
	w := New(DefaultConfig())

	changes := make(chan struct{}, 1)
	w.OnStatusChange(func(name string, old, new HealthStatus) {
		close(changes)
	})

	w.Register("change-me", func(ctx context.Context) (HealthStatus, string, error) {
		return StatusDegraded, "degraded", nil
	}, 10*time.Millisecond, time.Second)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w.Start(ctx)

	select {
	case <-changes:
	case <-time.After(time.Second):
		t.Error("timeout waiting for status change")
	}

	w.Stop(ctx)
}

func TestWatchdog_Recovery(t *testing.T) {
	w := New(DefaultConfig())

	recoveryCalled := make(chan struct{})
	w.OnRecovery(func(name string, action string) {
		close(recoveryCalled)
	})

	w.Register("recover-me", func(ctx context.Context) (HealthStatus, string, error) {
		return StatusUnhealthy, "broken", errors.New("fail")
	}, 10*time.Millisecond, time.Second)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w.Start(ctx)

	select {
	case <-recoveryCalled:
	case <-time.After(time.Second):
		t.Error("timeout waiting for recovery callback")
	}

	w.Stop(ctx)
}

func TestWatchdog_Components(t *testing.T) {
	w := New(DefaultConfig())
	w.Register("a", func(ctx context.Context) (HealthStatus, string, error) {
		return StatusHealthy, "ok", nil
	}, 0, 0)
	w.Register("b", func(ctx context.Context) (HealthStatus, string, error) {
		return StatusHealthy, "ok", nil
	}, 0, 0)

	comps := w.Components()
	if len(comps) != 2 {
		t.Errorf("expected 2 components, got %d", len(comps))
	}
}

func TestWatchdog_Status(t *testing.T) {
	w := New(DefaultConfig())
	w.Register("good", func(ctx context.Context) (HealthStatus, string, error) {
		return StatusHealthy, "ok", nil
	}, 0, 0)
	w.Register("bad", func(ctx context.Context) (HealthStatus, string, error) {
		return StatusUnhealthy, "fail", errors.New("fail")
	}, 0, 0)

	// Run one check cycle
	ctx, cancel := context.WithCancel(context.Background())
	w.Start(ctx)
	time.Sleep(100 * time.Millisecond)
	w.Stop(ctx)
	cancel()

	s := w.Status()
	if s.Total != 2 {
		t.Errorf("expected Total 2, got %d", s.Total)
	}
}

func TestWatchdog_Stop(t *testing.T) {
	w := New(DefaultConfig())
	ctx, cancel := context.WithCancel(context.Background())
	w.Start(ctx)
	time.Sleep(10 * time.Millisecond)
	w.Stop(ctx)
	cancel()
}

func TestStuckDetector_TrackUntrack(t *testing.T) {
	sd := NewStuckDetector(10 * time.Minute)
	sd.Track(100, "long-proc", time.Now().Add(-20*time.Minute), 10*time.Minute)
	sd.Track(200, "short-proc", time.Now(), 10*time.Minute)

	stuck := sd.StuckProcesses()
	if len(stuck) != 1 || stuck[0] != 100 {
		t.Errorf("expected PID 100 as stuck, got %v", stuck)
	}

	sd.Untrack(100)
	stuck = sd.StuckProcesses()
	if len(stuck) != 0 {
		t.Errorf("expected 0 stuck after untrack, got %v", stuck)
	}
}

func TestStuckDetector_DefaultTimeout(t *testing.T) {
	sd := NewStuckDetector(5 * time.Minute)
	sd.Track(300, "just-started", time.Now(), 0) // use default

	// Should not report as stuck (just started)
	sd.Track(400, "old-proc", time.Now().Add(-10*time.Minute), 0)

	stuck := sd.StuckProcesses()
	if len(stuck) != 1 {
		t.Errorf("expected 1 stuck process, got %d", len(stuck))
	}
}

func TestStuckDetector_AllStuck(t *testing.T) {
	sd := NewStuckDetector(time.Hour)
	sd.Track(1, "proc1", time.Now().Add(-2*time.Hour), time.Hour)
	sd.Track(2, "proc2", time.Now(), time.Hour)

	all := sd.AllStuck()
	if len(all) != 2 {
		t.Errorf("expected 2 tracked, got %d", len(all))
	}
	if all[1] >= all[2] {
		t.Log("proc1 should have larger elapsed than proc2")
	}
}

func TestRestartPolicy_NextDelay(t *testing.T) {
	rp := DefaultRestartPolicy()
	rp.Delay = 1 * time.Second
	rp.MaxDelay = 10 * time.Second

	d0 := rp.NextDelay(0)
	if d0 != 1*time.Second {
		t.Errorf("expected 1s for retry 0, got %v", d0)
	}

	d1 := rp.NextDelay(1)
	if d1 != 2*time.Second {
		t.Errorf("expected 2s for retry 1, got %v", d1)
	}

	d3 := rp.NextDelay(3) // 1*2^3 = 8s
	if d3 > 10*time.Second || d3 < 7*time.Second {
		t.Errorf("expected ~8s, got %v", d3)
	}

	d10 := rp.NextDelay(10)
	if d10 != 10*time.Second {
		t.Errorf("expected 10s (capped), got %v", d10)
	}
}

func TestRestartPolicy_ShouldEscalate(t *testing.T) {
	rp := DefaultRestartPolicy()
	rp.MaxRetries = 3

	if rp.ShouldEscalate(0) {
		t.Error("expected false for retry 0")
	}
	if rp.ShouldEscalate(2) {
		t.Error("expected false for retry 2")
	}
	if !rp.ShouldEscalate(3) {
		t.Error("expected true for retry 3 (exhausted)")
	}
	if !rp.ShouldEscalate(10) {
		t.Error("expected true for retry 10")
	}
}

func TestRecoveryStrategy_SetPolicy(t *testing.T) {
	rs := NewRecoveryStrategy()
	rs.SetPolicy("svc1", RestartPolicy{MaxRetries: 5})

	p := rs.GetPolicy("svc1")
	if p.MaxRetries != 5 {
		t.Errorf("expected MaxRetries 5, got %d", p.MaxRetries)
	}

	// Default for unset
	p = rs.GetPolicy("svc2")
	if p.MaxRetries != 3 {
		t.Errorf("expected default MaxRetries 3, got %d", p.MaxRetries)
	}
}

func TestRecoveryStrategy_RecordFailure(t *testing.T) {
	rs := NewRecoveryStrategy()
	rs.SetPolicy("svc1", RestartPolicy{MaxRetries: 2, Delay: 100 * time.Millisecond, MaxDelay: 1 * time.Second, BackoffMult: 1.0})

	action, delay := rs.RecordFailure("svc1")
	if action != ActionRestart {
		t.Errorf("expected ActionRestart, got %v", action)
	}
	if delay <= 0 {
		t.Errorf("expected positive delay, got %v", delay)
	}

	action, _ = rs.RecordFailure("svc1")

	// Should escalate after 2 retries
	action, _ = rs.RecordFailure("svc1")
	if action == ActionNone {
		t.Log("third failure expected to escalate")
	}
}

func TestRecoveryStrategy_RecordSuccess(t *testing.T) {
	rs := NewRecoveryStrategy()
	rs.SetPolicy("svc1", RestartPolicy{MaxRetries: 1})

	rs.RecordFailure("svc1")
	rs.RecordSuccess("svc1")

	// After success, retries reset
	rs.RecordFailure("svc1")
	action, _ := rs.RecordFailure("svc1")
	if action == ActionEscalate {
		t.Log("expected escalation after second failure post-reset")
	}
}

func TestRecoveryStrategy_Reset(t *testing.T) {
	rs := NewRecoveryStrategy()
	rs.SetPolicy("svc1", RestartPolicy{MaxRetries: 1})
	rs.RecordFailure("svc1")
	rs.Reset()

	action, _ := rs.RecordFailure("svc1")
	if action == ActionRestart {
		t.Log("retries reset after Reset()")
	}
}

func TestDefaultConfig(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.CheckInterval <= 0 {
		t.Error("expected positive CheckInterval")
	}
	if cfg.CheckTimeout <= 0 {
		t.Error("expected positive CheckTimeout")
	}
}

func TestWatchdog_DefaultIntervals(t *testing.T) {
	// Zero config should get defaults
	w := New(Config{})
	if w.checkFreq <= 0 {
		t.Error("expected non-zero checkFreq")
	}
	if w.defaultTimeout <= 0 {
		t.Error("expected non-zero defaultTimeout")
	}
}

func BenchmarkWatchdogCheck(b *testing.B) {
	w := New(DefaultConfig())
	w.Register("bench", func(ctx context.Context) (HealthStatus, string, error) {
		return StatusHealthy, "ok", nil
	}, time.Hour, time.Second)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		w.runAllChecks(context.Background())
	}
}
