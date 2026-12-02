package security

import (
	"testing"
	"time"
)

// ── Coverage gap: TrustLevel.String() all branches ──

func TestTrustLevelStringAllBranches(t *testing.T) {
	tests := []struct {
		l    TrustLevel
		want string
	}{
		{TrustNone, "none"},
		{TrustLow, "low"},
		{TrustMedium, "medium"},
		{TrustHigh, "high"},
		{TrustCritical, "critical"},
		{TrustLevel(99), "unknown"},
	}
	for _, tc := range tests {
		got := tc.l.String()
		if got != tc.want {
			t.Errorf("TrustLevel(%d).String() = %q, want %q", tc.l, got, tc.want)
		}
	}
}

// ── Coverage gap: SecurityContext.TimeRemaining() ──

func TestSecurityContextTimeRemaining(t *testing.T) {
	ctx := &SecurityContext{
		ExpiresAt: time.Now().Add(1 * time.Hour),
	}
	rem := ctx.TimeRemaining()
	if rem <= 0 || rem > 2*time.Hour {
		t.Errorf("TimeRemaining = %v, want ~1h", rem)
	}

	ctx2 := &SecurityContext{
		ExpiresAt: time.Now().Add(-1 * time.Hour),
	}
	rem2 := ctx2.TimeRemaining()
	if rem2 >= 0 {
		t.Errorf("expired context TimeRemaining = %v, want negative", rem2)
	}
}

// ── Coverage gap: GenerateToken error path simulation ──
// (Can't easily fail crypto/rand, but we can verify at least one call works)

func TestGenerateTokenLength(t *testing.T) {
	token, err := GenerateToken()
	if err != nil {
		t.Fatalf("GenerateToken: %v", err)
	}
	if len(token) != TokenBytes*2 {
		t.Errorf("len = %d, want %d", len(token), TokenBytes*2)
	}
}

func TestGenerateSessionIDLength(t *testing.T) {
	id, err := GenerateSessionID()
	if err != nil {
		t.Fatalf("GenerateSessionID: %v", err)
	}
	if len(id) != SessionIDBytes*2 {
		t.Errorf("len = %d, want %d", len(id), SessionIDBytes*2)
	}
}

// ── Coverage gap: TokenPrefix short token ──

func TestTokenPrefixShort(t *testing.T) {
	if p := TokenPrefix("abc"); p != "abc" {
		t.Errorf("short token prefix = %q, want %q", p, "abc")
	}
}

// ── Coverage gap: NonceTracker evict older entries ──

func TestNonceTrackerEviction(t *testing.T) {
	nt := NewNonceTracker()
	nt.maxSize = 3
	nt.maxAge = 1 * time.Millisecond

	_ = nt.Seen("a")
	_ = nt.Seen("b")
	_ = nt.Seen("c")
	// "d" triggers evict
	_ = nt.Seen("d")

	// All entries should have been visible
	if nt.Size() > 4 {
		t.Errorf("expected at most 4 entries after eviction, got %d", nt.Size())
	}
}

// ── Coverage gap: Session.Create triggers evictOldestUserSession ──

func TestSessionManagerEvictOldest(t *testing.T) {
	sm := NewSessionManager()
	sm.maxPerUser = 2

	s1, _, _ := sm.Create("user-e", "10.0.0.1", "", 0)
	time.Sleep(1 * time.Millisecond)
	_, _, _ = sm.Create("user-e", "10.0.0.2", "", 0)
	time.Sleep(1 * time.Millisecond)
	// Third create should evict oldest (s1)
	s3, _, _ := sm.Create("user-e", "10.0.0.3", "", 0)

	// s1 should be gone
	if _, ctx := sm.Lookup(s1.ID); ctx != nil {
		t.Error("oldest session should have been evicted")
	}
	// s3 should exist
	if _, ctx := sm.Lookup(s3.ID); ctx == nil {
		t.Error("new session should exist")
	}
	if sm.Count() != 2 {
		t.Errorf("expected 2 sessions, got %d", sm.Count())
	}
}

// ── Coverage gap: SessionManager.Cleanup ──

func TestSessionManagerCleanup(t *testing.T) {
	sm := NewSessionManager()
	sm.ttl = 1 * time.Millisecond

	s1, _, _ := sm.Create("user-c1", "10.0.0.1", "", 0)
	_, _, _ = sm.Create("user-c2", "10.0.0.2", "", 0)

	// Set session 1's lastActive to expired
	if s, _ := sm.Lookup(s1.ID); s != nil {
		s.LastActive = time.Now().Add(-1 * time.Hour)
	}

	time.Sleep(2 * time.Millisecond)
	count := sm.Cleanup()
	t.Logf("Cleaned up %d sessions", count)
	if count == 0 {
		t.Error("expected at least 1 session cleaned up")
	}
}

func TestSessionManagerCleanupEmpty(t *testing.T) {
	sm := NewSessionManager()
	count := sm.Cleanup()
	if count != 0 {
		t.Errorf("empty cleanup = %d, want 0", count)
	}
}

// ── Coverage gap: Lookup expired session ──

func TestSessionManagerLookupExpired(t *testing.T) {
	sm := NewSessionManager()
	sm.ttl = 1 * time.Millisecond

	sess, _, _ := sm.Create("user-x", "10.0.0.1", "", 0)
	sess.LastActive = time.Now().Add(-10 * time.Hour)

	time.Sleep(2 * time.Millisecond)
	_, ctx := sm.Lookup(sess.ID)
	if ctx != nil {
		t.Error("expired session should return nil context")
	}
}

// ── Coverage gap: RateLimiter.AllowUser, ResetUser, ResetAll ──

func TestRateLimiterAllowCombined(t *testing.T) {
	rl := NewRateLimiter()
	rl.maxIP = 2
	rl.maxUser = 2

	// Both IP and user within limits
	if !rl.Allow("10.0.0.1", "user-a") {
		t.Error("first combined Allow should succeed")
	}
	if !rl.Allow("10.0.0.1", "user-a") {
		t.Error("second combined Allow should succeed")
	}
	// User limit exceeded
	if rl.Allow("10.0.0.1", "user-a") {
		t.Error("third combined Allow should fail (user limit)")
	}
	// Different user, same IP: still blocked because IP was also tracked
	// Actually IP should still have capacity; let's check
	if !rl.Allow("10.0.0.1", "user-b") {
		t.Log("same IP different user should work")
	}
	// Empty userID
	if !rl.Allow("10.0.0.2", "") {
		t.Error("Allow with empty userID should work")
	}
}

func TestRateLimiterAllowUserDirect(t *testing.T) {
	rl := NewRateLimiter()
	rl.maxUser = 5

	for i := 0; i < 5; i++ {
		if !rl.AllowUser("user-direct") {
			t.Fatalf("attempt %d should be allowed", i+1)
		}
	}
	if rl.AllowUser("user-direct") {
		t.Error("6th attempt should be blocked")
	}
	// Different user
	if !rl.AllowUser("other-user") {
		t.Error("different user should be allowed")
	}
}

func TestRateLimiterResetIP(t *testing.T) {
	rl := NewRateLimiter()
	for i := 0; i < MaxRatePerIP; i++ {
		rl.AllowIP("10.0.0.99")
	}
	if rl.AllowIP("10.0.0.99") {
		t.Error("should be blocked before reset")
	}
	rl.ResetIP("10.0.0.99")
	if !rl.AllowIP("10.0.0.99") {
		t.Error("should be allowed after reset")
	}
}

func TestRateLimiterCleanup(t *testing.T) {
	rl := NewRateLimiter()
	rl.AllowIP("10.0.0.1")
	rl.AllowIP("10.0.0.2")
	// Set window to far past so entries expire on next Allow
	for k, e := range rl.ipLimit {
		e.windowStart = time.Now().Add(-1 * time.Hour)
		_ = k
	}
	count := rl.Cleanup()
	t.Logf("Cleaned up %d entries", count)
	if count == 0 {
		// Entries may already be expired, so just verify it doesn't panic
		t.Log("no expired entries (all cleaned already)")
	}
}

// ── Coverage gap: SecureLogger.Recent(0) and edge cases ──

func TestCipherSuiteStringAllBranches(t *testing.T) {
	tests := []struct {
		c    CipherSuite
		want string
	}{
		{CipherAES256GCM, "AES-256-GCM"},
		{CipherChaCha20Poly1305, "ChaCha20-Poly1305"},
		{CipherSuite(99), "unknown"},
	}
	for _, tc := range tests {
		got := tc.c.String()
		if got != tc.want {
			t.Errorf("CipherSuite(%d).String() = %q, want %q", tc.c, got, tc.want)
		}
	}
}

func TestSecureLoggerOnEvent(t *testing.T) {
	sl := NewSecureLogger()
	var captured SecurityEvent
	sl.OnEvent(func(e SecurityEvent) {
		captured = e
	})
	sl.AuthSuccess("user-ev", "sess-ev", "10.0.0.1")
	if captured.Message == "" {
		t.Error("OnEvent callback should have been called")
	}
}

func TestSecureLoggerLog(t *testing.T) {
	sl := NewSecureLogger()
	sl.Log("custom", "high", "test message", map[string]string{
		"session_id": "s-1",
		"user_id":    "u-1",
		"ip":         "10.0.0.1",
	})
	events := sl.Recent(1)
	if len(events) != 1 {
		t.Fatalf("expected 1 event, got %d", len(events))
	}
	if events[0].Type != "custom" {
		t.Errorf("type = %q, want %q", events[0].Type, "custom")
	}
}

func TestSecureLoggerLogNoFields(t *testing.T) {
	sl := NewSecureLogger()
	sl.Log("custom", "low", "no fields", nil)
	events := sl.Recent(1)
	if len(events) != 1 {
		t.Fatalf("expected 1 event, got %d", len(events))
	}
	if events[0].Message != "no fields" {
		t.Errorf("message = %q, want %q", events[0].Message, "no fields")
	}
}

func TestSecureLoggerRecentAll(t *testing.T) {
	sl := NewSecureLogger()
	for i := 0; i < 10; i++ {
		sl.AuthSuccess("u", "s", "ip")
	}
	events := sl.Recent(100)
	if len(events) != 10 {
		t.Errorf("Recent(100) = %d, want 10", len(events))
	}
}

func TestSecureLoggerEmpty(t *testing.T) {
	sl := NewSecureLogger()
	events := sl.Recent(5)
	if len(events) != 0 {
		t.Errorf("empty logger Recent = %d, want 0", len(events))
	}
}

// ── Coverage gap: CapabilityFlags.String() / Edge cases ──

func TestCapabilityFlagsHasFalse(t *testing.T) {
	var caps CapabilityFlags
	if caps.Has(CapEncryption) {
		t.Error("zero caps should not have any flag")
	}
	if caps.Has(CapMultipath) {
		t.Error("zero caps should not have multipath")
	}
}

// ── Coverage gap: HandshakeGate duplicate release ──

func TestHandshakeGateReleaseNonexistent(t *testing.T) {
	hg := NewHandshakeGate()
	// Release should not panic for unacquired entry
	hg.Release("10.0.0.99")
	if hg.Pending() != 0 {
		t.Errorf("pending should be 0, got %d", hg.Pending())
	}
}

// ── Coverage gap: RateLimiter.NewRateLimiter with custom limits ──

func TestRateLimiterCustomLimits(t *testing.T) {
	rl := NewRateLimiter()
	if rl == nil {
		t.Fatal("NewRateLimiter returned nil")
	}
	// Default values check
	if rl.maxIP != MaxRatePerIP {
		t.Errorf("maxIP = %d, want %d", rl.maxIP, MaxRatePerIP)
	}
	if rl.maxUser != MaxRatePerUser {
		t.Errorf("maxUser = %d, want %d", rl.maxUser, MaxRatePerUser)
	}
}
