package auth

import (
	"context"
	"testing"
	"time"
)

func TestAuthenticator_NewAuthenticator(t *testing.T) {
	a := NewAuthenticator(nil, "test-issuer")
	if a == nil {
		t.Fatal("expected non-nil authenticator")
	}
	if string(a.issuer) != "test-issuer" {
		t.Errorf("expected issuer 'test-issuer', got %q", a.issuer)
	}
	if len(a.secret) != 32 {
		t.Errorf("expected 32-byte secret, got %d", len(a.secret))
	}
}

func TestAuthenticator_IssueAndValidateToken(t *testing.T) {
	a := NewAuthenticator([]byte("test-secret-32-bytes-long!"), "test-issuer")

	p := &Principal{
		ID:        "user-1",
		Kind:      TokenSession,
		Roles:     []string{"admin"},
		IssuedAt:  time.Now(),
		ExpiresAt: time.Now().Add(1 * time.Hour),
	}

	token, err := a.IssueToken(p)
	if err != nil {
		t.Fatalf("IssueToken failed: %v", err)
	}
	if token == "" {
		t.Fatal("expected non-empty token")
	}

	// Validate the token
	got, err := a.ValidateToken(token)
	if err != nil {
		t.Fatalf("ValidateToken failed: %v", err)
	}
	if got.ID != p.ID {
		t.Errorf("expected principal ID %q, got %q", p.ID, got.ID)
	}
	if len(got.Roles) != 1 || got.Roles[0] != "admin" {
		t.Errorf("expected roles [admin], got %v", got.Roles)
	}
}

func TestAuthenticator_ExpiredToken(t *testing.T) {
	a := NewAuthenticator([]byte("test-secret-32-bytes-long!"), "test-issuer")

	p := &Principal{
		ID:        "user-2",
		Kind:      TokenSession,
		IssuedAt:  time.Now().Add(-2 * time.Hour),
		ExpiresAt: time.Now().Add(-1 * time.Hour), // expired
	}

	token, err := a.IssueToken(p)
	if err != nil {
		t.Fatalf("IssueToken failed: %v", err)
	}

	_, err = a.ValidateToken(token)
	if err == nil {
		t.Error("expected error for expired token")
	}
}

func TestAuthenticator_InvalidToken(t *testing.T) {
	a := NewAuthenticator([]byte("test-secret-32-bytes-long!"), "test-issuer")

	// Tampered token
	_, err := a.ValidateToken("header.payload.invalidsignature")
	if err == nil {
		t.Error("expected error for invalid token")
	}

	// Empty token
	_, err = a.AuthenticateToken(context.Background(), "")
	if err == nil {
		t.Error("expected error for empty token")
	}
}

func TestAuthenticator_BearerToken(t *testing.T) {
	a := NewAuthenticator([]byte("test-secret-32-bytes-long!"), "test-issuer")
	store := NewMemoryCredentialStore()
	store.StoreSecret("", TokenSession, []byte("my-bearer-token"))
	a.RegisterCredentialStore(store)

	p, err := a.AuthenticateToken(context.Background(), "my-bearer-token")
	if err != nil {
		t.Fatalf("AuthenticateToken failed: %v", err)
	}
	if p.Kind != TokenSession {
		t.Errorf("expected TokenSession kind, got %v", p.Kind)
	}

	// Wrong bearer token
	_, err = a.AuthenticateToken(context.Background(), "wrong-token")
	if err == nil {
		t.Error("expected error for wrong bearer token")
	}
}

func TestMemoryCredentialStore_VerifySecret(t *testing.T) {
	s := NewMemoryCredentialStore()

	err := s.StoreSecret("user1", TokenSession, []byte("secret-value"))
	if err != nil {
		t.Fatalf("StoreSecret failed: %v", err)
	}

	if !s.VerifySecret("user1", TokenSession, []byte("secret-value")) {
		t.Error("expected VerifySecret to return true for correct secret")
	}

	if s.VerifySecret("user1", TokenSession, []byte("wrong-value")) {
		t.Error("expected VerifySecret to return false for wrong secret")
	}
}

func TestMemoryCredentialStore_Rotate(t *testing.T) {
	s := NewMemoryCredentialStore()
	s.StoreSecret("user1", TokenSession, []byte("old-secret"))

	newSecret, err := s.RotateSecret("user1", TokenSession)
	if err != nil {
		t.Fatalf("RotateSecret failed: %v", err)
	}
	if len(newSecret) == 0 {
		t.Error("expected non-empty rotated secret")
	}

	// Old secret should no longer verify
	if s.VerifySecret("user1", TokenSession, []byte("old-secret")) {
		t.Error("expected old secret to no longer verify after rotation")
	}

	// New secret should verify
	if !s.VerifySecret("user1", TokenSession, newSecret) {
		t.Error("expected new secret to verify after rotation")
	}
}
