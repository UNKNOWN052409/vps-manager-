package security

import (
	"testing"
	"time"
)

// ── Additional coverage: Config.Validate, GenerateToken error (smoke),
//    evict (internal), TryAcquire edge cases ──

func TestSecurityContextValidUnauthenticated(t *testing.T) {
	ctx := &SecurityContext{
		Authenticated: false,
		ExpiresAt:     time.Now().Add(1 * time.Hour),
	}
	if ctx.Valid() {
		t.Error("unauthenticated context should not be valid")
	}
}

func TestConfigValidate(t *testing.T) {
	cfg := DefaultConfig()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("default config Validate: %v", err)
	}

	// Bad TTL
	cfg.SessionTTL = -1
	if err := cfg.Validate(); err == nil {
		t.Error("negative SessionTTL should error")
	}
	cfg.SessionTTL = DefaultSessionTTL

	// No allowed versions
	cfg.AllowedVersions = nil
	if err := cfg.Validate(); err == nil {
		t.Error("empty AllowedVersions should error")
	}
	cfg.AllowedVersions = []int{1}
}

func TestRateLimiterAllowWithUserAndIP(t *testing.T) {
	rl := NewRateLimiter()
	rl.maxIP = 3
	rl.maxUser = 3

	if !rl.Allow("10.0.0.1", "user-1") {
		t.Error("first Allow should succeed")
	}
	if !rl.Allow("10.0.0.1", "user-1") {
		t.Error("second Allow should succeed")
	}
	if !rl.Allow("10.0.0.1", "user-1") {
		t.Error("third Allow should succeed")
	}
	// Fourth should fail (user limit hit)
	if rl.Allow("10.0.0.1", "user-1") {
		t.Error("fourth Allow should fail (user limit hit)")
	}
}

func TestRateLimiterAllowWithoutUser(t *testing.T) {
	rl := NewRateLimiter()
	rl.maxIP = 2

	if !rl.Allow("10.0.0.1", "") {
		t.Error("Allow without user should succeed")
	}
	if !rl.Allow("10.0.0.1", "") {
		t.Error("second Allow without user should succeed")
	}
	if rl.Allow("10.0.0.1", "") {
		t.Error("third Allow without user should fail")
	}
}

func TestHandshakeGateAcquireAndRelease(t *testing.T) {
	hg := NewHandshakeGate()
	if !hg.TryAcquire("10.0.0.1") {
		t.Fatal("first acquire")
	}
	hg.Release("10.0.0.1")
	if !hg.TryAcquire("10.0.0.1") {
		t.Error("acquire after release should succeed")
	}
	hg.Release("10.0.0.1")
	if hg.Pending() != 0 {
		t.Errorf("pending = %d, want 0", hg.Pending())
	}
}

func TestHandshakeGateReleaseUnacquired(t *testing.T) {
	hg := NewHandshakeGate()
	hg.Release("10.0.0.99")
	hg.Release("10.0.0.99") // double release — should not panic
	// Verify gate still functional after double release
	if hg.Pending() != 0 {
		t.Errorf("expected 0 pending, got %d", hg.Pending())
	}
	if !hg.TryAcquire("10.0.0.1") {
		t.Error("expected TryAcquire to succeed after double release")
	}
	if hg.Pending() != 1 {
		t.Errorf("expected 1 pending after Acquire, got %d", hg.Pending())
	}
}

func TestSecureLoggerOnEventCalled(t *testing.T) {
	sl := NewSecureLogger()
	called := false
	sl.OnEvent(func(e SecurityEvent) {
		called = true
	})
	sl.AuthSuccess("u", "s", "ip")
	if !called {
		t.Error("OnEvent callback was not called")
	}
}

func TestSecureLoggerLogWithNilFields(t *testing.T) {
	sl := NewSecureLogger()
	sl.Log("custom", "info", "nil field test", nil)
	e := sl.Recent(1)
	if len(e) != 1 {
		t.Fatalf("expected 1 event, got %d", len(e))
	}
	if e[0].Type != "custom" {
		t.Errorf("type = %q, want custom", e[0].Type)
	}
}

func TestSessionManagerCreateWithConfig(t *testing.T) {
	sm := NewSessionManager()
	sm.maxPerUser = 1
	s1, _, err := sm.Create("user-cfg", "10.0.0.1", "", CapCompression)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	_ = s1
	s2, _, err := sm.Create("user-cfg", "10.0.0.2", "", CapCompression)
	if err != nil {
		t.Fatalf("second Create: %v", err)
	}
	_ = s2
	if sm.Count() != 1 {
		t.Errorf("expected 1 session after eviction, got %d", sm.Count())
	}
}
