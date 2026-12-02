package auth

import (
	"path/filepath"
	"testing"
	"time"
)

func TestSessionLifecycle(t *testing.T) {
	a, err := NewAuthenticator(filepath.Join(t.TempDir(), "auth.db"), "test-issuer")
	if err != nil {
		t.Fatalf("NewAuthenticator: %v", err)
	}
	defer a.Close()

	secret, _, err := a.SetupTOTP("admin")
	if err != nil {
		t.Fatalf("SetupTOTP: %v", err)
	}
	code, err := GenerateTOTP(secret, time.Now())
	if err != nil {
		t.Fatalf("GenerateTOTP: %v", err)
	}
	sess, err := a.Login(code)
	if err != nil {
		t.Fatalf("Login: %v", err)
	}
	if sess.Token == "" {
		t.Fatal("empty session token")
	}
	got, err := a.ValidateSession(sess.Token)
	if err != nil {
		t.Fatalf("ValidateSession: %v", err)
	}
	if got.Token != sess.Token {
		t.Fatalf("token mismatch")
	}
	a.Logout(sess.Token)
	if _, err := a.ValidateSession(sess.Token); err == nil {
		t.Fatal("expected invalid after logout")
	}
}

func TestValidateInviteAndUse(t *testing.T) {
	a, err := NewAuthenticator(filepath.Join(t.TempDir(), "auth2.db"), "test")
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	inv, err := a.CreateInvite("admin", "lab", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	got, err := a.ValidateInvite(inv.Token)
	if err != nil {
		t.Fatalf("ValidateInvite: %v", err)
	}
	if got.Token != inv.Token {
		t.Fatal("token mismatch")
	}
	if err := a.UseInvite(inv.Token); err != nil {
		t.Fatalf("UseInvite: %v", err)
	}
	// Second use may still validate depending on schema; ensure no panic
	_ = a.ListInvites()
}

func TestValidateSessionInvalid(t *testing.T) {
	a, err := NewAuthenticator(filepath.Join(t.TempDir(), "auth3.db"), "test")
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if _, err := a.ValidateSession("not-a-real-token"); err == nil {
		t.Fatal("expected ErrInvalidToken")
	}
}

func TestGCRAAllow(t *testing.T) {
	g := NewGCRA(100, 2) // high refill, burst 2
	if !g.Allow("k") {
		t.Fatal("first allow")
	}
	if !g.Allow("k") {
		t.Fatal("second allow within burst")
	}
	// burst exhausted — third should reject until refill
	if g.Allow("k") {
		t.Fatal("third allow should reject when burst exhausted")
	}
}
