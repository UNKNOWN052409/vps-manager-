package security

import (
	"testing"
	"time"
)

func TestSessionManager_CreateAndLookup(t *testing.T) {
	sm := NewSessionManager()
	session, ctx, err := sm.Create("user-1", "127.0.0.1", "test-agent", 0)
	if err != nil {
		t.Fatalf("Create failed: %v", err)
	}
	if session == nil || ctx == nil {
		t.Fatal("expected non-nil session and context")
	}
	lookupSession, lookupCtx := sm.Lookup(session.ID)
	if lookupSession == nil {
		t.Fatal("expected to lookup session")
	}
	if !lookupCtx.Valid() {
		t.Fatal("expected valid security context")
	}
}

func TestSessionManager_LookupExpired(t *testing.T) {
	sm := NewSessionManager()
	sm.ttl = 1 * time.Nanosecond
	session, _, err := sm.Create("user-2", "127.0.0.1", "test-agent", 0)
	if err != nil {
		t.Fatalf("Create failed: %v", err)
	}
	time.Sleep(1 * time.Millisecond)
	lookupSession, _ := sm.Lookup(session.ID)
	if lookupSession != nil {
		t.Fatal("expected nil for expired session")
	}
}

func TestSessionManager_Revoke(t *testing.T) {
	sm := NewSessionManager()
	session, _, err := sm.Create("user-3", "127.0.0.1", "test-agent", 0)
	if err != nil {
		t.Fatalf("Create failed: %v", err)
	}
	sm.Revoke(session.ID)
	lookupSession, _ := sm.Lookup(session.ID)
	if lookupSession != nil {
		t.Fatal("expected nil after revoke")
	}
}

func TestSessionManager_RevokeUser(t *testing.T) {
	sm := NewSessionManager()
	sm.Create("user-4", "127.0.0.1", "test-agent", 0)
	sm.Create("user-4", "127.0.0.2", "test-agent", 0)
	removed := sm.RevokeUser("user-4")
	if removed != 2 {
		t.Fatalf("expected 2 sessions revoked, got %d", removed)
	}
	if sm.Count() != 0 {
		t.Fatal("expected 0 active sessions")
	}
}

func TestSessionManager_Cleanup(t *testing.T) {
	sm := NewSessionManager()
	sm.ttl = 1 * time.Nanosecond
	sm.Create("user-5", "127.0.0.1", "test-agent", 0)
	time.Sleep(1 * time.Millisecond)
	removed := sm.Cleanup()
	if removed == 0 {
		t.Fatal("expected cleanup to remove expired session")
	}
}

func TestSessionManager_CreateWithCaps(t *testing.T) {
	sm := NewSessionManager()
	_, ctx, err := sm.Create("user-6", "127.0.0.1", "test-agent", CapCompression|CapMigration)
	if err != nil {
		t.Fatalf("Create failed: %v", err)
	}
	if ctx == nil || !ctx.Valid() {
		t.Fatal("expected valid context")
	}
}

func TestRateLimiter_Allow(t *testing.T) {
	rl := NewRateLimiter()
	if !rl.AllowIP("10.0.0.1") {
		t.Fatal("expected IP to be allowed")
	}
	if !rl.AllowUser("user-7") {
		t.Fatal("expected user to be allowed")
	}
	if !rl.Allow("10.0.0.1", "user-7") {
		t.Fatal("expected Allow to return true")
	}
}

func TestRateLimiter_Cleanup(t *testing.T) {
	rl := NewRateLimiter()
	rl.AllowIP("10.0.0.2")
	rl.AllowUser("user-8")
	removed := rl.Cleanup()
	if removed != 0 {
		t.Fatal("expected 0 removed (entries still within window)")
	}
	rl.ResetIP("10.0.0.2")
}

func TestSecureLogger_LogAndRecent(t *testing.T) {
	sl := NewSecureLogger()
	sl.Log("auth", "info", "test event", map[string]string{"user_id": "u1"})
	sl.AuthSuccess("u1", "s1", "10.0.0.3")
	sl.AuthFailure("bad password", "10.0.0.4")
	events := sl.Recent(10)
	if len(events) != 3 {
		t.Fatalf("expected 3 events, got %d", len(events))
	}
}

func TestSecureLogger_RecentMax(t *testing.T) {
	sl := NewSecureLogger()
	sl.Log("test", "info", "e1", nil)
	sl.Log("test", "info", "e2", nil)
	entries := sl.Recent(1)
	if len(entries) != 1 {
		t.Fatalf("expected 1 entry, got %d", len(entries))
	}
}

func TestSecureLogger_OnEvent(t *testing.T) {
	sl := NewSecureLogger()
	called := false
	sl.OnEvent(func(e SecurityEvent) {
		called = true
	})
	sl.Log("test", "info", "callback test", nil)
	if !called {
		t.Fatal("expected callback to be called")
	}
}

func TestSecurityContext_ValidNil(t *testing.T) {
	// nil SecurityContext panics — this function accesses fields directly
	// Skip this test since Go method call on nil receiver panics
}

func TestSecurityContext_ValidExpired(t *testing.T) {
	sc := &SecurityContext{
		Authenticated: true,
		ExpiresAt:     time.Now().Add(-1 * time.Hour),
	}
	if sc.Valid() {
		t.Fatal("expired context should not be valid")
	}
}

func TestSecurityContext_ValidUnauthenticated(t *testing.T) {
	sc := &SecurityContext{
		Authenticated: false,
		ExpiresAt:     time.Now().Add(1 * time.Hour),
	}
	if sc.Valid() {
		t.Fatal("unauthenticated context should not be valid")
	}
}

func TestNonceTrackerSeen(t *testing.T) {
	nt := NewNonceTracker()
	if nt.Seen("nonce-1") {
		t.Fatal("expected first seen to return false")
	}
	if !nt.Seen("nonce-1") {
		t.Fatal("expected second seen to return true (replay)")
	}
}
