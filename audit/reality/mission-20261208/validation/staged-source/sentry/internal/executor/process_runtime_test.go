package executor

import (
	"testing"
	"time"
)

func TestRestartPolicy_ShouldRestart_Never(t *testing.T) {
	rs := DefaultRestartStrategy()
	rs.Policy = RestartPolicyNever
	if rs.ShouldRestart(0, 0) {
		t.Error("expected false for Never policy")
	}
	if rs.ShouldRestart(1, 0) {
		t.Error("expected false for Never policy with error")
	}
}

func TestRestartPolicy_ShouldRestart_Always(t *testing.T) {
	rs := DefaultRestartStrategy()
	rs.Policy = RestartPolicyAlways
	rs.MaxRetries = 3

	if !rs.ShouldRestart(0, 0) {
		t.Error("expected true for Always with exit=0 and retry=0")
	}
	if !rs.ShouldRestart(1, 1) {
		t.Error("expected true for Always with exit=1 and retry=1")
	}
	if rs.ShouldRestart(0, 3) {
		t.Error("expected false for Always with retry >= MaxRetries")
	}
}

func TestRestartPolicy_ShouldRestart_OnFailure(t *testing.T) {
	rs := DefaultRestartStrategy()
	rs.Policy = RestartPolicyOnFailure
	rs.MaxRetries = 3

	if rs.ShouldRestart(0, 0) {
		t.Error("expected false for OnFailure with exit=0")
	}
	if !rs.ShouldRestart(1, 0) {
		t.Error("expected true for OnFailure with exit=1")
	}
	if rs.ShouldRestart(1, 3) {
		t.Error("expected false for OnFailure with retry >= MaxRetries")
	}
}

func TestRestartPolicy_ShouldRestart_ExponentialBackoff(t *testing.T) {
	rs := DefaultRestartStrategy()
	rs.Policy = RestartPolicyExponentialBackoff
	rs.MaxRetries = 5

	if !rs.ShouldRestart(0, 0) {
		t.Error("expected true for ExponentialBackoff with exit=0")
	}
	if !rs.ShouldRestart(1, 4) {
		t.Error("expected true for ExponentialBackoff with retry < MaxRetries")
	}
	if rs.ShouldRestart(1, 5) {
		t.Error("expected false for ExponentialBackoff with retry >= MaxRetries")
	}
}

func TestRestartStrategy_NextDelay(t *testing.T) {
	rs := DefaultRestartStrategy()
	rs.Policy = RestartPolicyExponentialBackoff
	rs.Delay = 1 * time.Second
	rs.MaxDelay = 10 * time.Second
	rs.BackoffMult = 2.0

	// Retry 0: 1s * 2^0 = 1s
	d := rs.NextDelay(0)
	if d < 1*time.Second || d > 2*time.Second {
		t.Errorf("expected ~1s, got %v", d)
	}

	// Retry 1: 1s * 2^1 = 2s
	d = rs.NextDelay(1)
	if d < 2*time.Second || d > 3*time.Second {
		t.Errorf("expected ~2s, got %v", d)
	}

	// Retry 3: 1s * 2^3 = 8s (should be clamped to MaxDelay 10s)
	d = rs.NextDelay(3)
	if d > 10*time.Second || d < 5*time.Second {
		t.Errorf("expected ~8s (<=10s), got %v", d)
	}

	// Retry 5: 1s * 2^5 = 32s but capped at 10s
	d = rs.NextDelay(5)
	if d != 10*time.Second {
		t.Errorf("expected 10s (capped), got %v", d)
	}
}

func TestRestartStrategy_NextDelay_NonBackoff(t *testing.T) {
	rs := DefaultRestartStrategy()
	rs.Policy = RestartPolicyAlways
	rs.Delay = 5 * time.Second

	d := rs.NextDelay(10)
	if d != 5*time.Second {
		t.Errorf("expected 5s for non-backoff policy, got %v", d)
	}
}

func TestRestartPolicyFromString(t *testing.T) {
	tests := []struct {
		input string
		want  RestartPolicy
		ok    bool
	}{
		{"never", RestartPolicyNever, true},
		{"onfailure", RestartPolicyOnFailure, true},
		{"always", RestartPolicyAlways, true},
		{"exponentialbackoff", RestartPolicyExponentialBackoff, true},
		{"expbackoff", RestartPolicyExponentialBackoff, true},
		{"unknown", RestartPolicyNever, false},
	}
	for _, tt := range tests {
		got, err := RestartPolicyFromString(tt.input)
		if tt.ok && err != nil {
			t.Errorf("RestartPolicyFromString(%q): unexpected error: %v", tt.input, err)
		}
		if !tt.ok && err == nil {
			t.Errorf("RestartPolicyFromString(%q): expected error", tt.input)
		}
		if tt.ok && got != tt.want {
			t.Errorf("RestartPolicyFromString(%q): got %v, want %v", tt.input, got, tt.want)
		}
	}
}

func TestProcessGroup_Basic(t *testing.T) {
	g := NewProcessGroup(1, "test-group")
	if g.Name != "test-group" {
		t.Errorf("expected Name 'test-group', got %q", g.Name)
	}
	if g.Size() != 0 {
		t.Errorf("expected size 0, got %d", g.Size())
	}
	if len(g.PIDs()) != 0 {
		t.Errorf("expected 0 PIDs, got %d", len(g.PIDs()))
	}

	g.Add(100)
	g.Add(200)

	if g.Size() != 2 {
		t.Errorf("expected size 2, got %d", g.Size())
	}
	pids := g.PIDs()
	if len(pids) != 2 {
		t.Errorf("expected 2 PIDs, got %d", len(pids))
	}

	g.Remove(100)
	if g.Size() != 1 {
		t.Errorf("expected size 1 after remove, got %d", g.Size())
	}
}

func TestProcessGroup_Concurrent(t *testing.T) {
	g := NewProcessGroup(2, "concurrent-group")
	done := make(chan struct{})
	go func() {
		for i := 0; i < 100; i++ {
			g.Add(i)
		}
		close(done)
	}()
	for i := 0; i < 100; i++ {
		g.Size()
		g.PIDs()
	}
	<-done
	if g.Size() != 100 {
		t.Errorf("expected 100, got %d", g.Size())
	}
}

func TestNewProcessRuntime(t *testing.T) {
	pr := NewProcessRuntime(nil)
	if pr == nil {
		t.Fatal("expected non-nil ProcessRuntime")
	}
	// Delegation methods should not panic
	_ = pr.List()
	_, ok := pr.GetProcess(0)
	if ok {
		t.Error("expected GetProcess(0) to return false")
	}
}

func TestProcessRuntime_CreateGroup(t *testing.T) {
	pr := NewProcessRuntime(nil)
	g := pr.CreateGroup("workers")
	if g == nil {
		t.Fatal("expected non-nil group")
	}
	if g.ID != 1 {
		t.Errorf("expected ID 1, got %d", g.ID)
	}
	if g.Name != "workers" {
		t.Errorf("expected Name 'workers', got %q", g.Name)
	}

	g2, ok := pr.GetGroup(1)
	if !ok {
		t.Fatal("expected to find group 1")
	}
	if g2.Name != "workers" {
		t.Errorf("expected Name 'workers', got %q", g2.Name)
	}

	groups := pr.ListGroups()
	if len(groups) != 1 {
		t.Errorf("expected 1 group, got %d", len(groups))
	}

	pr.DeleteGroup(1)
	_, ok = pr.GetGroup(1)
	if ok {
		t.Error("expected group 1 to be deleted")
	}
}

func TestProcessRuntime_GetMeta(t *testing.T) {
	pr := NewProcessRuntime(nil)
	_, ok := pr.GetMeta(42)
	if ok {
		t.Error("expected false for unknown PID")
	}

	meta := &ProcessMeta{Owner: "test", Labels: map[string]string{"env": "prod"}}
	pr.SetMeta(42, meta)
	m, ok := pr.GetMeta(42)
	if !ok {
		t.Fatal("expected meta for PID 42")
	}
	if m.Owner != "test" {
		t.Errorf("expected Owner 'test', got %q", m.Owner)
	}
	if m.Labels["env"] != "prod" {
		t.Errorf("expected label env=prod, got %q", m.Labels["env"])
	}
}

func TestProcessRuntime_MultipleGroups(t *testing.T) {
	pr := NewProcessRuntime(nil)
	g1 := pr.CreateGroup("alpha")
	g2 := pr.CreateGroup("beta")
	g3 := pr.CreateGroup("gamma")

	if g1.ID != 1 || g2.ID != 2 || g3.ID != 3 {
		t.Errorf("unexpected group IDs: %d %d %d", g1.ID, g2.ID, g3.ID)
	}

	groups := pr.ListGroups()
	if len(groups) != 3 {
		t.Errorf("expected 3 groups, got %d", len(groups))
	}
}

func TestProcessRuntime_Stop(t *testing.T) {
	pr := NewProcessRuntime(nil)
	_ = pr.CreateGroup("test")
	err := pr.Stop(t.Context())
	if err != nil {
		t.Errorf("unexpected error from Stop: %v", err)
	}
}

func TestProcessRuntime_ZombieReaper(t *testing.T) {
	pr := NewProcessRuntime(nil)
	// Just verify it doesn't panic
	pr.StartZombieReaper(100 * time.Millisecond)
	// Give it a tick
	time.Sleep(250 * time.Millisecond)
	pr.StopZombieReaper()
}

func BenchmarkRestartPolicy(b *testing.B) {
	rs := DefaultRestartStrategy()
	rs.Policy = RestartPolicyExponentialBackoff
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rs.ShouldRestart(1, i%5)
	}
}

func BenchmarkProcessGroup_AddRemove(b *testing.B) {
	g := NewProcessGroup(1, "bench")
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		g.Add(i)
		g.Remove(i)
	}
}
