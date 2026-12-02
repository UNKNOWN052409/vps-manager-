package security

import (
	"testing"
)

// ── SessionManager.Create evicts oldest per-user ──

func TestCreateEvictsOldestPerUser(t *testing.T) {
	sm := NewSessionManager()
	_, _, _ = sm.Create("u1", "ip1", "agent1", 0)
	_, _, _ = sm.Create("u1", "ip2", "agent2", 0)
	// Third should trigger eviction
	_, _, err := sm.Create("u1", "ip3", "agent3", 0)
	if err != nil {
		t.Fatalf("Create failed: %v", err)
	}
}

// ── Cleanup ──

func TestSessionManagerCleanupPath(t *testing.T) {
	sm := NewSessionManager()
	// No expired sessions — should not crash
	n := sm.Cleanup()
	if n != 0 {
		t.Errorf("expected 0 cleanup with no sessions, got %d", n)
	}

	_, _, _ = sm.Create("u2", "ip", "agent", 0)
	n = sm.Cleanup()
	if n != 0 {
		t.Errorf("expected 0 cleanup with fresh sessions, got %d", n)
	}
}

// ── SecureLogger.Log with nil fields ──

func TestSecureLoggerLogNilFields(t *testing.T) {
	sl := NewSecureLogger()
	sl.Log("test", "info", "nil fields", nil)
	recent := sl.Recent(10)
	if len(recent) != 1 {
		t.Errorf("expected 1 recent entry, got %d", len(recent))
	}
}

// ── HandshakeGate TryAcquire ──

func TestHandshakeGateTryAcquireFull(t *testing.T) {
	g := NewHandshakeGate()
	// Fill up
	for i := 0; i < MaxPendingHandshakes; i++ {
		if !g.TryAcquire("10.0.0.1") {
			break
		}
	}
	// Should be full now
	if g.TryAcquire("10.0.0.1") {
		t.Error("should be full after MaxPendingHandshakes")
	}
}
