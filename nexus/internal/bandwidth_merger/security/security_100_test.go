package security

import (
	"sync"
	"testing"
	"time"
)

// ── SessionManager.Create — maxPerUser eviction ──

func TestCreateEvictsOldestWhenMaxPerUserReached(t *testing.T) {
	sm := NewSessionManager()
	sm.maxPerUser = 2

	// Create 2 sessions for same user (hits limit).
	sess1, _, err := sm.Create("user-evict", "10.0.0.1", "agent-a", CapCompression|CapMigration)
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = sm.Create("user-evict", "10.0.0.2", "agent-b", CapCompression|CapMigration)
	if err != nil {
		t.Fatal(err)
	}

	// Manually age sess1 so it's older.
	sm.mu.Lock()
	if s, ok := sm.sessions[sess1.ID]; ok {
		s.LastActive = time.Now().Add(-10 * time.Minute)
	}
	sm.mu.Unlock()

	// 3rd Create for same user should evict oldest (sess1).
	sess3, _, err := sm.Create("user-evict", "10.0.0.3", "agent-c", CapCompression|CapMigration)
	if err != nil {
		t.Fatal(err)
	}

	// sess1 should be gone.
	sm.mu.Lock()
	_, exists := sm.sessions[sess1.ID]
	sm.mu.Unlock()
	if exists {
		t.Error("oldest session should have been evicted")
	}

	// sess3 should exist.
	sm.mu.Lock()
	_, exists = sm.sessions[sess3.ID]
	sm.mu.Unlock()
	if !exists {
		t.Error("new session should exist")
	}
}

func TestCreateWithCapabilities(t *testing.T) {
	sm := NewSessionManager()
	_, ctx, err := sm.Create("user-caps", "10.0.0.1", "agent", CapCompression|CapMigration|CapResume)
	if err != nil {
		t.Fatal(err)
	}
	if ctx == nil {
		t.Fatal("context should not be nil")
	}
	if !ctx.HasCapability(CapCompression) {
		t.Error("should have Compression capability")
	}
	if !ctx.HasCapability(CapMigration) {
		t.Error("should have Migration capability")
	}
	if ctx.HasCapability(CapEncryption) {
		t.Error("should NOT have Encryption capability")
	}
}

// ── RateLimiter.Allow — dual block ──

func TestRateLimiterAllowDualBlock(t *testing.T) {
	rl := NewRateLimiter()
	rl.maxIP = 2
	rl.maxUser = 3

	// First IP+User: should allow.
	if !rl.Allow("10.0.0.1", "user-a") {
		t.Error("first request should be allowed")
	}
	if !rl.Allow("10.0.0.1", "user-a") {
		t.Error("second request should be allowed")
	}

	// Now IP should be blocked (2/2 used), but user still has capacity.
	if rl.Allow("10.0.0.1", "user-b") {
		t.Error("IP should be rate limited even with different user")
	}

	// Different IP, same user: should still work.
	if !rl.Allow("10.0.0.2", "user-a") {
		t.Error("different IP, same user should be allowed (user rate not hit)")
	}
}

func TestRateLimiterAllowUserOnly(t *testing.T) {
	rl := NewRateLimiter()
	rl.maxIP = 100
	rl.maxUser = 1

	if !rl.Allow("10.0.0.1", "user-rate") {
		t.Error("first request should be allowed")
	}
	if rl.Allow("10.0.0.2", "user-rate") {
		t.Error("user should be rate limited after hitting user max")
	}
}

func TestRateLimiterAllowIPOnly(t *testing.T) {
	rl := NewRateLimiter()
	rl.maxIP = 1

	if !rl.AllowIP("10.0.0.99") {
		t.Error("first IP check should be allowed")
	}
	if rl.AllowIP("10.0.0.99") {
		t.Error("second IP check should be blocked")
	}
}

func TestRateLimiterAllowUser(t *testing.T) {
	rl := NewRateLimiter()
	rl.maxUser = 1

	if !rl.AllowUser("test-user") {
		t.Error("first user check should be allowed")
	}
	if rl.AllowUser("test-user") {
		t.Error("second user check should be blocked")
	}
}

// ── SecureLogger.Log with callback ──

func TestSecureLoggerCallback(t *testing.T) {
	sl := NewSecureLogger()

	var cbMu sync.Mutex
	gotEvent := false
	var cbType string

	sl.OnEvent(func(e SecurityEvent) {
		cbMu.Lock()
		gotEvent = true
		cbType = e.Type
		cbMu.Unlock()
	})

	sl.Log("test-event", "high", "testing callback", nil)

	cbMu.Lock()
	if !gotEvent {
		t.Error("callback should have been called")
	}
	if cbType != "test-event" {
		t.Errorf("expected 'test-event', got '%s'", cbType)
	}
	cbMu.Unlock()
}

func TestSecureLoggerAuthSuccess(t *testing.T) {
	sl := NewSecureLogger()
	sl.AuthSuccess("user-id", "sess-id", "10.0.0.1")
	recent := sl.Recent(10)
	if len(recent) != 1 {
		t.Fatalf("expected 1 event, got %d", len(recent))
	}
	if recent[0].Type != "auth" {
		t.Errorf("expected auth, got %s", recent[0].Type)
	}
}

func TestSecureLoggerAuthFailure(t *testing.T) {
	sl := NewSecureLogger()
	sl.AuthFailure("bad password", "10.0.0.1")
	recent := sl.Recent(10)
	if len(recent) != 1 {
		t.Fatalf("expected 1 event, got %d", len(recent))
	}
	if recent[0].Type != "auth" {
		t.Errorf("expected auth, got %s", recent[0].Type)
	}
}

func TestSecureLoggerRateLimit(t *testing.T) {
	sl := NewSecureLogger()
	sl.RateLimit("10.0.0.1", "user-id")
	recent := sl.Recent(10)
	if len(recent) == 0 {
		t.Fatal("expected at least 1 event")
	}
	if recent[0].Type != "ratelimit" {
		t.Errorf("expected ratelimit, got %s", recent[0].Type)
	}
}

func TestSecureLoggerOnEventChain(t *testing.T) {
	sl := NewSecureLogger()
	called := false
	sl.OnEvent(func(e SecurityEvent) {
		called = true
	})
	sl.AuthSuccess("u", "s", "ip")
	if !called {
		t.Error("callback should have been invoked")
	}
}

// ── NonceTracker.evict when maxSize reached ──

func TestNonceTrackerEvictMaxSize(t *testing.T) {
	nt := NewNonceTracker()
	nt.maxSize = 5

	// Insert 5 nonces.
	for i := 0; i < 5; i++ {
		if nt.Seen(string(rune('a'+i))) {
			t.Error("first sight should not report replay")
		}
	}

	// 6th should trigger eviction.
	if nt.Seen("f") {
		t.Error("first sight of 'f' should not report replay")
	}

	// Old entries may have been evicted.
	nt.Seen("a")
}

func TestNonceTrackerSeenReplay(t *testing.T) {
	nt := NewNonceTracker()
	if nt.Seen("nonce-1") {
		t.Error("first sight should not be replay")
	}
	if !nt.Seen("nonce-1") {
		t.Error("second sight should be detected as replay")
	}
}

func TestNonceTrackerEmptyNonce(t *testing.T) {
	nt := NewNonceTracker()
	// Empty nonce should not be tracked.
	if nt.Seen("") {
		t.Error("empty nonce should not be replay")
	}
}

// ── HandshakeGate.TryAcquire ──

func TestHandshakeGateTryAcquire(t *testing.T) {
	hg := NewHandshakeGate()
	if !hg.TryAcquire("10.0.0.1") {
		t.Error("first acquire should succeed")
	}
}

// ── SecurityContext.Valid ──

func TestSecurityContextUnauthenticated(t *testing.T) {
	now := time.Now()
	ctx := &SecurityContext{
		Authenticated: false,
		CreatedAt:     now,
		ExpiresAt:     now.Add(1 * time.Hour),
	}
	if ctx.Valid() {
		t.Error("unauthenticated context should report Valid()=false")
	}
}

func TestSecurityContextHasCaps(t *testing.T) {
	now := time.Now()
	ctx := &SecurityContext{
		Authenticated:     true,
		CreatedAt:         now,
		ExpiresAt:         now.Add(1 * time.Hour),
		EnabledCaps:       CapCompression | CapMigration,
	}
	if !ctx.HasCapability(CapCompression) {
		t.Error("should have Compression capability")
	}
	if ctx.HasCapability(CapEncryption) {
		t.Error("should NOT have Encryption capability")
	}
}
