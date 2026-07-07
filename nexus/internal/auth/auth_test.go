package auth

import (
	"testing"
	"time"
)

func TestNewAuthenticator(t *testing.T) {
	a, err := NewAuthenticator(":memory:", "test-issuer")
	if err != nil { t.Fatalf("NewAuthenticator: %v", err) }
	if a == nil { t.Fatal("expected non-nil") }
}

func TestGenerateTOTP(t *testing.T) {
	// Use the authenticator's SetupTOTP to get a valid secret
	a, _ := NewAuthenticator(":memory:", "test")
	secret, _, err := a.SetupTOTP("admin")
	if err != nil { t.Fatalf("SetupTOTP: %v", err) }
	code, err := GenerateTOTP(secret, time.Now())
	if err != nil { t.Fatalf("GenerateTOTP: %v", err) }
	if code == "" { t.Error("expected non-empty code") }
}

func TestCreateInvite(t *testing.T) {
	a, _ := NewAuthenticator(":memory:", "test")
	inv, err := a.CreateInvite("admin", "test-invite", time.Hour)
	if err != nil { t.Fatalf("CreateInvite: %v", err) }
	if inv == nil { t.Fatal("expected non-nil invite") }
	if inv.Token == "" { t.Error("expected non-empty token") }
}

func TestDefaultRolePolicies(t *testing.T) {
	p := DefaultRolePolicies()
	if p == nil { t.Fatal("expected non-nil") }
}

func TestDefaultSlotLimits(t *testing.T) {
	l := DefaultSlotLimits()
	if l == nil { t.Fatal("expected non-nil") }
}

func TestNewPermissionSet(t *testing.T) {
	ps := NewPermissionSet(true)
	if ps == nil { t.Fatal("expected non-nil") }
}

func TestNewCommandEnforcer(t *testing.T) {
	ce := NewCommandEnforcer()
	if ce == nil { t.Fatal("expected non-nil") }
}
