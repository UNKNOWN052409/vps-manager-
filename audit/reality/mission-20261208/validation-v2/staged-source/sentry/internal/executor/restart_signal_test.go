//go:build !windows

package executor

import (
	"context"
	"testing"
	"time"
)

// TestProcessRuntime_RealRestart verifies that a process with
// RestartPolicyAlways is actually relaunched after exit — the new run must
// execute again (exit history grows on the relaunched PID) rather than just
// logging "restart ready".
func TestProcessRuntime_RealRestart(t *testing.T) {
	pr := NewProcessRuntime(nil)
	defer pr.StopZombieReaper()

	meta := &ProcessMeta{
		Command: "/bin/sh",
		Args:    []string{"-c", "exit 0"},
		Restart: RestartStrategy{
			Policy:     RestartPolicyAlways,
			MaxRetries: 2,
			Delay:      50 * time.Millisecond,
		},
	}
	managedPID, osPID, err := pr.ExecuteWithMeta(context.Background(), "/bin/sh", []string{"-c", "exit 0"}, meta)
	if err != nil {
		t.Fatalf("ExecuteWithMeta: %v", err)
	}
	if osPID <= 0 {
		t.Fatalf("expected a real OS pid, got %d", osPID)
	}
	if meta.Command != "/bin/sh" {
		t.Fatalf("launch spec not recorded in meta: %q", meta.Command)
	}

	// Reap on a short interval so the restart is scheduled promptly.
	pr.StartZombieReaper(50 * time.Millisecond)

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		m, ok := pr.GetMeta(managedPID)
		if ok && m.RetryCount >= 1 && len(m.ExitHistory) >= 2 {
			// The relaunched process ran again and exited — real restart.
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	m, _ := pr.GetMeta(managedPID)
	t.Fatalf("restart did not happen: retry_count=%d exit_history=%d meta=%+v",
		m.RetryCount, len(m.ExitHistory), m)
}

// TestManager_SignalRealTermination proves Signal(pid, "SIGTERM") terminates
// a long-running process instead of always sending SIGKILL semantics — a
// graceful handler has time to run.
func TestManager_SignalRealTermination(t *testing.T) {
	m := NewManager(&OSShellDetector{})
	ctx := context.Background()

	// Trap SIGTERM in the child and write a marker before exiting — proves
	// the process received SIGTERM specifically, not SIGKILL. The polling
	// loop gives the shell a chance to run its trap between iterations
	// (a single long `sleep` would defer the trap until it completes).
	proc, err := m.ExecuteAsync(ctx, "/bin/sh",
		[]string{"-c", "trap 'echo caught; exit 0' TERM; echo started; while :; do sleep 0.1; done"})
	if err != nil {
		t.Fatalf("ExecuteAsync: %v", err)
	}

	// Wait for the shell to install its trap and print "started".
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if out, _ := m.GetOutput(proc.ID); len(out) > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	if err := m.Signal(proc.PID, "SIGTERM"); err != nil {
		t.Fatalf("Signal(SIGTERM): %v", err)
	}

	// The child should exit gracefully (exit 0 via trap), not with a kill
	// signal exit code (-1 / 137 style).
	exitCode := -100
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if p, ok := m.GetProcess(proc.ID); ok && p.State == ProcessExited {
			exitCode = p.ExitCode
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if exitCode == -100 {
		t.Fatal("process did not exit after SIGTERM")
	}
	if exitCode != 0 {
		t.Fatalf("process exited with code %d; graceful SIGTERM handling expected 0", exitCode)
	}
	out, _ := m.GetOutput(proc.ID)
	if len(out) == 0 || !contains(string(out), "caught") {
		t.Fatalf("trap marker missing from captured output: %q", out)
	}
}

// TestManager_UnknownSignal verifies an unknown signal name is rejected
// instead of silently degrading to SIGKILL.
func TestManager_UnknownSignal(t *testing.T) {
	m := NewManager(&OSShellDetector{})
	proc, err := m.ExecuteAsync(context.Background(), "/bin/sh", []string{"-c", "sleep 5"})
	if err != nil {
		t.Fatalf("ExecuteAsync: %v", err)
	}
	if err := m.Signal(proc.PID, "NOT-A-SIGNAL"); err == nil {
		t.Fatal("expected error for unknown signal name")
	}
}

func contains(haystack, needle string) bool {
	return len(haystack) >= len(needle) && (haystack == needle || indexOf(haystack, needle) >= 0)
}

func indexOf(h, n string) int {
	for i := 0; i+len(n) <= len(h); i++ {
		if h[i:i+len(n)] == n {
			return i
		}
	}
	return -1
}
