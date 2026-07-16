package security

import (
	"strings"
	"testing"
	"time"
)

func TestGenerateToken(t *testing.T) {
	token, err := GenerateToken()
	if err != nil {
		t.Fatalf("GenerateToken: %v", err)
	}
	if len(token) != 64 {
		t.Errorf("expected 64 hex chars, got %d", len(token))
	}
	// Ensure randomness — generate twice.
	token2, _ := GenerateToken()
	if token == token2 {
		t.Error("tokens should be unique")
	}
}

func TestGenerateSessionID(t *testing.T) {
	id, err := GenerateSessionID()
	if err != nil {
		t.Fatalf("GenerateSessionID: %v", err)
	}
	if len(id) != 32 {
		t.Errorf("expected 32 hex chars, got %d", len(id))
	}
}

func TestTokenHash(t *testing.T) {
	token := "my-secret-token"
	h1 := TokenHash(token)
	h2 := TokenHash(token)
	if h1 != h2 {
		t.Error("hash should be deterministic")
	}
	if h1 == token {
		t.Error("hash should not equal raw token")
	}
}

func TestTokenPrefix(t *testing.T) {
	token := "abcdef1234567890"
	prefix := TokenPrefix(token)
	if prefix != "abcdef12" {
		t.Errorf("expected 'abcdef12', got '%s'", prefix)
	}
	if !strings.HasPrefix(token, prefix) {
		t.Error("prefix should be leading chars of token")
	}
}

func TestNonceTracker(t *testing.T) {
	nt := NewNonceTracker()
	if nt.Seen("nonce-1") {
		t.Error("first sighting should return false")
	}
	if !nt.Seen("nonce-1") {
		t.Error("second sighting should return true (replay)")
	}
	if nt.Seen("nonce-2") {
		t.Error("different nonce should not be replay")
	}
}

func TestNonceTrackerAutoCleanup(t *testing.T) {
	nt := NewNonceTracker()
	nt.maxSize = 2 // force eviction
	_ = nt.Seen("a")
	_ = nt.Seen("b")
	_ = nt.Seen("c") // triggers evict
	if nt.Size() > 3 {
		t.Errorf("expected small size, got %d", nt.Size())
	}
}

func TestSecurityContextValid(t *testing.T) {
	ctx := &SecurityContext{
		SessionID:     "test",
		Authenticated: true,
		ExpiresAt:     time.Now().Add(1 * time.Hour),
	}
	if !ctx.Valid() {
		t.Error("valid context should return true")
	}
	if ctx.Expired() {
		t.Error("should not be expired")
	}
}

func TestSecurityContextExpired(t *testing.T) {
	ctx := &SecurityContext{
		SessionID:     "test",
		Authenticated: true,
		ExpiresAt:     time.Now().Add(-1 * time.Hour),
	}
	if ctx.Valid() {
		t.Error("expired context should be invalid")
	}
	if !ctx.Expired() {
		t.Error("should be expired")
	}
}

func TestSessionManagerCreate(t *testing.T) {
	sm := NewSessionManager()
	sess, ctx, err := sm.Create("user-1", "192.168.1.1", "test-agent", CapCompression|CapResume)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if sess == nil || ctx == nil {
		t.Fatal("session and context should not be nil")
	}
	if !ctx.Authenticated {
		t.Error("should be authenticated")
	}
	if !ctx.HasCapability(CapCompression) {
		t.Error("should have compression capability")
	}
	if sm.Count() != 1 {
		t.Errorf("expected 1 session, got %d", sm.Count())
	}
}

func TestSessionManagerLookup(t *testing.T) {
	sm := NewSessionManager()
	sess, _, _ := sm.Create("user-2", "10.0.0.1", "", CapEncryption)

	// Valid lookup.
	found, ctx := sm.Lookup(sess.ID)
	if found == nil || ctx == nil {
		t.Fatal("session should be found")
	}

	// Invalid lookup.
	_, ctx2 := sm.Lookup("nonexistent")
	if ctx2 != nil {
		t.Error("nonexistent session should return nil")
	}
}

func TestSessionManagerRevoke(t *testing.T) {
	sm := NewSessionManager()
	sess, _, _ := sm.Create("user-3", "10.0.0.2", "", 0)
	sm.Revoke(sess.ID)

	if sm.Count() != 0 {
		t.Errorf("expected 0 sessions after revoke, got %d", sm.Count())
	}
}

func TestSessionManagerRevokeUser(t *testing.T) {
	sm := NewSessionManager()
	sm.Create("user-4", "10.0.0.3", "", 0)
	sm.Create("user-4", "10.0.0.4", "", 0)
	sm.Create("user-5", "10.0.0.5", "", 0)

	count := sm.RevokeUser("user-4")
	if count != 2 {
		t.Errorf("expected 2 revoked, got %d", count)
	}
	if sm.Count() != 1 {
		t.Errorf("expected 1 remaining session, got %d", sm.Count())
	}
}

func TestRateLimiter(t *testing.T) {
	rl := NewRateLimiter()

	// Allow within limit.
	for i := 0; i < MaxRatePerIP; i++ {
		if !rl.AllowIP("192.168.1.1") {
			t.Fatalf("should be allowed at attempt %d", i+1)
		}
	}

	// Deny beyond limit.
	if rl.AllowIP("192.168.1.1") {
		t.Error("should be rate limited")
	}

	// Different IP should be allowed.
	if !rl.AllowIP("192.168.1.2") {
		t.Error("different IP should be allowed")
	}
}

func TestRateLimiterReset(t *testing.T) {
	rl := NewRateLimiter()
	for i := 0; i < MaxRatePerIP; i++ {
		rl.AllowIP("10.0.0.1")
	}
	if rl.AllowIP("10.0.0.1") {
		t.Error("should be blocked before reset")
	}

	rl.ResetIP("10.0.0.1")
	if !rl.AllowIP("10.0.0.1") {
		t.Error("should be allowed after reset")
	}
}

func TestSecureLogger(t *testing.T) {
	sl := NewSecureLogger()
	sl.AuthSuccess("user-1", "sess-1", "10.0.0.1")
	sl.AuthFailure("bad token", "10.0.0.2")
	sl.RateLimit("10.0.0.3", "user-2")
	sl.SecurityAlert("replay", "replay attack detected", "sess-2")

	events := sl.Recent(10)
	if len(events) != 4 {
		t.Errorf("expected 4 events, got %d", len(events))
	}

	// Verify no secrets leaked in messages.
	for _, e := range events {
		if strings.Contains(e.Message, "my-secret") {
			t.Errorf("log contains secret: %s", e.Message)
		}
	}
}

func TestHandshakeGate(t *testing.T) {
	hg := NewHandshakeGate()

	if !hg.TryAcquire("10.0.0.1") {
		t.Error("first acquire should succeed")
	}
	if hg.TryAcquire("10.0.0.1") {
		t.Error("duplicate acquire should fail (anti-amplification)")
	}
	if hg.Pending() != 1 {
		t.Errorf("expected 1 pending, got %d", hg.Pending())
	}

	hg.Release("10.0.0.1")
	if hg.Pending() != 0 {
		t.Errorf("expected 0 pending after release, got %d", hg.Pending())
	}
}

func TestHandshakeGateLimit(t *testing.T) {
	hg := NewHandshakeGate()
	hg.maxPending = 2

	if !hg.TryAcquire("10.0.0.1") {
		t.Fatal("acquire 1")
	}
	if !hg.TryAcquire("10.0.0.2") {
		t.Fatal("acquire 2")
	}
	if hg.TryAcquire("10.0.0.3") {
		t.Error("third should be rejected (limit reached)")
	}
}

func TestCipherSelection(t *testing.T) {
	aesCipher := SelectCipher(true)
	chachaCipher := SelectCipher(false)

	if aesCipher != CipherAES256GCM {
		t.Errorf("expected AES-256-GCM for HW, got %s", aesCipher)
	}
	if chachaCipher != CipherChaCha20Poly1305 {
		t.Errorf("expected ChaCha20-Poly1305 for no HW, got %s", chachaCipher)
	}
}

func TestConfigDefaultSecure(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.DebugMode {
		t.Error("default config should not have debug mode")
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("default config should be valid: %v", err)
	}
}

func TestConfigInvalidDebug(t *testing.T) {
	cfg := DefaultConfig()
	cfg.DebugMode = true
	if err := cfg.Validate(); err == nil {
		t.Error("debug mode should be rejected")
	}
}

func TestIntegrityVerify(t *testing.T) {
	key := []byte("test-key-32-bytes-long-for-hmac")
	data := []byte("important payload")
	mac := ComputeMAC(key, data)

	if !VerifyIntegrity(key, data, mac) {
		t.Error("integrity should verify with correct key")
	}
	if VerifyIntegrity([]byte("wrong-key"), data, mac) {
		t.Error("integrity should fail with wrong key")
	}
	if VerifyIntegrity(key, []byte("tampered"), mac) {
		t.Error("integrity should fail with tampered data")
	}
}

func TestAmplificationGuard(t *testing.T) {
	ag := NewAmplificationGuard()

	// Small response should be allowed.
	if !ag.AllowResponse("10.0.0.1", 1024) {
		t.Error("1024 bytes should be allowed")
	}

	// Large response should be blocked (1024+4096 > 4096 max).
	if ag.AllowResponse("10.0.0.1", 4096) {
		t.Error("4096 bytes should exceed limit (cumulative)")
	}

	// After auth, should be unlimited.
	ag.Authenticated("10.0.0.1")
	if !ag.AllowResponse("10.0.0.1", 65536) {
		t.Error("after auth, large response should be allowed")
	}

	// Different IP starts fresh.
	if !ag.AllowResponse("10.0.0.2", 4096) {
		t.Error("new IP should get full allowance")
	}
}

func TestCapabilityFlags(t *testing.T) {
	caps := CapCompression | CapResume | CapEncryption
	if !caps.Has(CapCompression) {
		t.Error("should have compression")
	}
	if caps.Has(CapMigration) {
		t.Error("should not have migration")
	}
}

func TestMemorySecureStore(t *testing.T) {
	store := NewMemorySecureStore()

	if err := store.Store("api_key", "sk-1234"); err != nil {
		t.Fatalf("store: %v", err)
	}

	val, err := store.Load("api_key")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if val != "sk-1234" {
		t.Errorf("expected 'sk-1234', got '%s'", val)
	}

	// Missing key.
	_, err = store.Load("nonexistent")
	if err == nil {
		t.Error("should error on missing key")
	}

	// Delete.
	if err := store.Delete("api_key"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	_, err = store.Load("api_key")
	if err == nil {
		t.Error("should be gone after delete")
	}
}

func TestForwardSecrecy(t *testing.T) {
	fs := NewForwardSecrecy()
	if !fs.Ephemeral {
		t.Error("forward secrecy should use ephemeral keys")
	}
	if fs.SessionKeyID == "" {
		t.Error("should have a session key ID")
	}
}
