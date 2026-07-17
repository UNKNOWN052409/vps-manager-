package supervisor

import (
	"sync/atomic"
	"testing"
	"time"
)

func TestNewSupervisor(t *testing.T) {
	s := NewSupervisor(nil)
	if s == nil {
		t.Fatal("NewSupervisor returned nil")
	}
	if s.cfg.MaxRestarts != 3 {
		t.Errorf("expected default MaxRestarts 3, got %d", s.cfg.MaxRestarts)
	}
}

func TestRegisterProcess(t *testing.T) {
	s := NewSupervisor(nil)
	s.Register(&ProcessInfo{
		Name:    "nginx",
		Command: "/usr/sbin/nginx",
	})

	if len(s.procs) != 1 {
		t.Errorf("expected 1 process, got %d", len(s.procs))
	}

	info := s.Status("nginx")
	if info == nil {
		t.Fatal("expected nginx process info")
	}
	if info.Status != StatusStopped {
		t.Errorf("expected stopped, got %s", info.Status)
	}
}

func TestStartAndStop(t *testing.T) {
	s := NewSupervisor(nil)

	// Override process control for testing
	var started atomic.Int32
	var stopped atomic.Int32
	s.StartProcessFn = func(cmd string, args ...string) (int, error) {
		started.Add(1)
		return 42, nil
	}
	s.StopProcessFn = func(pid int) error {
		stopped.Add(1)
		return nil
	}
	s.IsAliveFn = func(pid int) bool {
		return true
	}

	s.Register(&ProcessInfo{Name: "test-web", Command: "/bin/web", Args: []string{"-port=8080"}})

	if err := s.Start("test-web"); err != nil {
		t.Fatalf("Start: %v", err)
	}

	if started.Load() != 1 {
		t.Errorf("expected 1 start, got %d", started.Load())
	}

	info := s.Status("test-web")
	if info.Status != StatusRunning {
		t.Errorf("expected running, got %s", info.Status)
	}
	if info.PID != 42 {
		t.Errorf("expected PID 42, got %d", info.PID)
	}

	if err := s.Stop("test-web"); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if stopped.Load() != 1 {
		t.Errorf("expected 1 stop, got %d", stopped.Load())
	}
}

func TestCrashDetection(t *testing.T) {
	s := NewSupervisor(nil)
	s.cfg.HealthCheckInterval = 10 * time.Millisecond
	s.cfg.RestartDelay = 10 * time.Millisecond

	var startCount int32
	s.StartProcessFn = func(cmd string, args ...string) (int, error) {
		atomic.AddInt32(&startCount, 1)
		return 42, nil
	}
	s.StopProcessFn = func(pid int) error { return nil }

	// Simulate crash: return false once, then true
	var checked bool
	s.IsAliveFn = func(pid int) bool {
		if !checked {
			checked = true
			return false // first check: crash detected
		}
		return true
	}

	s.Register(&ProcessInfo{Name: "crasher", Command: "/bin/crasher"})
	s.Start("crasher")

	restarts := s.CheckAlive()
	if restarts != 1 {
		t.Errorf("expected 1 restart, got %d", restarts)
	}
}

func TestCrashLoopDetection(t *testing.T) {
	s := NewSupervisor(nil)
	s.cfg.MaxRestarts = 3
	s.cfg.RestartWindow = 60 * time.Minute // wide window so all restarts count
	s.cfg.RestartDelay = 1 * time.Millisecond

	var startCount int32
	s.StartProcessFn = func(cmd string, args ...string) (int, error) {
		atomic.AddInt32(&startCount, 1)
		return 100 + int(startCount), nil
	}
	s.StopProcessFn = func(pid int) error { return nil }
	s.IsAliveFn = func(pid int) bool { return false } // always dead

	s.Register(&ProcessInfo{Name: "loop", Command: "/bin/loop"})
	s.Start("loop")

	// Restart 3 times
	for i := 0; i < 4; i++ {
		s.CheckAlive()
	}

	info := s.Status("loop")
	if info.Status != StatusCrashing {
		t.Errorf("expected crashing status after loop, got %s", info.Status)
	}
}

func TestListProcesses(t *testing.T) {
	s := NewSupervisor(nil)
	s.Register(&ProcessInfo{Name: "web", Command: "/bin/web"})
	s.Register(&ProcessInfo{Name: "api", Command: "/bin/api"})

	list := s.List()
	if len(list) != 2 {
		t.Errorf("expected 2 processes, got %d", len(list))
	}
}

func TestUnknownProcess(t *testing.T) {
	s := NewSupervisor(nil)
	if err := s.Start("nonexistent"); err == nil {
		t.Error("expected error for unknown process")
	}
	if err := s.Stop("nonexistent"); err == nil {
		t.Error("expected error for unknown process")
	}
}

func TestCrashCallbacks(t *testing.T) {
	s := NewSupervisor(nil)
	s.cfg.RestartDelay = 1 * time.Millisecond

	var crashName string
	var restartName string
	s.OnCrash(func(name string) { crashName = name })
	s.OnRestart(func(name string) { restartName = name })
	s.StartProcessFn = func(cmd string, args ...string) (int, error) { return 99, nil }
	s.StopProcessFn = func(pid int) error { return nil }
	s.IsAliveFn = func(pid int) bool { return false }

	s.Register(&ProcessInfo{Name: "callback-test", Command: "/bin/test"})
	s.Start("callback-test")
	s.CheckAlive()

	if crashName != "callback-test" {
		t.Errorf("expected crash callback for callback-test, got %s", crashName)
	}
	if restartName != "callback-test" {
		t.Errorf("expected restart callback for callback-test, got %s", restartName)
	}
}
