package security

import (
	"testing"
	"time"
)

// ── SessionManager Cleanup removes expired sessions ──

func TestCleanupRemovesExpired(t *testing.T) {
	sm := NewSessionManager()
	sm.ttl = -1 * time.Second // sessions expire immediately
	_, _, err := sm.Create("user1", "10.0.0.1", "test-agent", 0)
	if err != nil {
		t.Fatalf("Create failed: %v", err)
	}
	sm.Cleanup()
	if sm.Count() != 0 {
		t.Errorf("expected 0 sessions after cleanup, got %d", sm.Count())
	}
}

// ── RateLimiter Cleanup stale entries ──

func TestRateLimiterCleanupStale(t *testing.T) {
	rl := NewRateLimiter()
	// Add entries with old timestamps directly (internal fields)
	rl.ipLimit["10.0.0.1"] = &rateEntry{count: 1, windowStart: time.Now().Add(-10 * time.Minute)}
	rl.userLimit["user1"] = &rateEntry{count: 1, windowStart: time.Now().Add(-10 * time.Minute)}
	cnt := rl.Cleanup()
	if cnt != 2 {
		t.Errorf("expected 2 cleaned entries, got %d", cnt)
	}
}

// ── HandshakeGate TryAcquire fails when at max capacity ──

func TestHandshakeGateTryAcquireFullEdge(t *testing.T) {
	hg := NewHandshakeGate()
	// Already tested basic TryAcquire, test edge: same IP twice
	if !hg.TryAcquire("10.0.0.1") {
		t.Fatal("first acquire should succeed")
	}
	if hg.TryAcquire("10.0.0.1") {
		t.Error("second acquire for same IP should fail")
	}
}

// ── NonceTracker evict stale entries ──

func TestNonceTrackerEvictStale(t *testing.T) {
	nt := NewNonceTracker()
	nt.Seen("nonce1")
	// evict with fresh entry — entry should remain (maxAge=5min)
	nt.evict()
	// After evict with fresh entry, size should be 1
	if nt.Size() != 1 {
		t.Errorf("expected 1 nonce after evict with fresh entry, got %d", nt.Size())
	}
}
