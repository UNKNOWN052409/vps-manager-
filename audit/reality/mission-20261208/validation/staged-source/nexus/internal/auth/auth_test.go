package auth

import (
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestNewAuthenticator(t *testing.T) {
	a, err := NewAuthenticator(":memory:", "test-issuer")
	if err != nil {
		t.Fatalf("NewAuthenticator: %v", err)
	}
	if a == nil {
		t.Fatal("expected non-nil")
	}
}

func TestGenerateTOTP(t *testing.T) {
	// Use the authenticator's SetupTOTP to get a valid secret
	a, _ := NewAuthenticator(":memory:", "test")
	secret, _, err := a.SetupTOTP("admin")
	if err != nil {
		t.Fatalf("SetupTOTP: %v", err)
	}
	code, err := GenerateTOTP(secret, time.Now())
	if err != nil {
		t.Fatalf("GenerateTOTP: %v", err)
	}
	if code == "" {
		t.Error("expected non-empty code")
	}
}

func TestCreateInvite(t *testing.T) {
	a, _ := NewAuthenticator(":memory:", "test")
	inv, err := a.CreateInvite("admin", "test-invite", time.Hour)
	if err != nil {
		t.Fatalf("CreateInvite: %v", err)
	}
	if inv == nil {
		t.Fatal("expected non-nil invite")
	}
	if inv.Token == "" {
		t.Error("expected non-empty token")
	}
}

func TestDefaultRolePolicies(t *testing.T) {
	p := DefaultRolePolicies()
	if p == nil {
		t.Fatal("expected non-nil")
	}
}

func TestDefaultSlotLimits(t *testing.T) {
	l := DefaultSlotLimits()
	if l == nil {
		t.Fatal("expected non-nil")
	}
}

func TestInviteSlotLimitsAreScopedPerInvite(t *testing.T) {
	a, err := NewAuthenticator(filepath.Join(t.TempDir(), "auth.db"), "test")
	if err != nil {
		t.Fatalf("NewAuthenticator: %v", err)
	}
	defer a.db.Close()
	mgr, err := NewSlotManager(a.db)
	if err != nil {
		t.Fatalf("NewSlotManager: %v", err)
	}
	invA, err := mgr.CreateInviteWithSlots("admin", "a", time.Hour, 0, map[ResourceType]int{ResourceFree: 1})
	if err != nil {
		t.Fatalf("CreateInviteWithSlots A: %v", err)
	}
	invB, err := mgr.CreateInviteWithSlots("admin", "b", time.Hour, 0, map[ResourceType]int{ResourceFree: 2})
	if err != nil {
		t.Fatalf("CreateInviteWithSlots B: %v", err)
	}
	if err := mgr.RedeemSlot(invA.Token, "cell-a1", "render", ResourceFree); err != nil {
		t.Fatalf("redeem A first: %v", err)
	}
	if err := mgr.RedeemSlot(invA.Token, "cell-a2", "oracle", ResourceFree); err == nil {
		t.Fatalf("expected invite A free slot limit to be exhausted")
	}
	if err := mgr.RedeemSlot(invB.Token, "cell-b1", "render", ResourceFree); err != nil {
		t.Fatalf("redeem B first should not be affected by A usage: %v", err)
	}
	if err := mgr.RedeemSlot(invB.Token, "cell-b2", "oracle", ResourceFree); err != nil {
		t.Fatalf("redeem B second: %v", err)
	}
}

func TestInviteSlotConcurrentRedemptionHonorsLimit(t *testing.T) {
	a, err := NewAuthenticator(filepath.Join(t.TempDir(), "auth.db"), "test")
	if err != nil {
		t.Fatalf("NewAuthenticator: %v", err)
	}
	defer a.db.Close()
	mgr, err := NewSlotManager(a.db)
	if err != nil {
		t.Fatalf("NewSlotManager: %v", err)
	}
	inv, err := mgr.CreateInviteWithSlots("admin", "race", time.Hour, 0, map[ResourceType]int{ResourceFree: 1})
	if err != nil {
		t.Fatalf("CreateInviteWithSlots: %v", err)
	}

	var successes int32
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		i := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := mgr.RedeemSlot(inv.Token, fmt.Sprintf("race-cell-%02d", i), "provider", ResourceFree); err == nil {
				atomic.AddInt32(&successes, 1)
			}
		}()
	}
	wg.Wait()
	if successes != 1 {
		t.Fatalf("successful redemptions = %d, want 1", successes)
	}
	usage := mgr.GetSlotUsage()
	if len(usage) != 1 {
		t.Fatalf("usage rows = %d, want 1", len(usage))
	}
}

func TestInviteSameCompanyLimitIsScopedPerInvite(t *testing.T) {
	a, err := NewAuthenticator(filepath.Join(t.TempDir(), "auth.db"), "test")
	if err != nil {
		t.Fatalf("NewAuthenticator: %v", err)
	}
	defer a.db.Close()
	mgr, err := NewSlotManager(a.db)
	if err != nil {
		t.Fatalf("NewSlotManager: %v", err)
	}
	invA, err := mgr.CreateInviteWithSlots("admin", "a", time.Hour, 0, map[ResourceType]int{ResourceFree: 3})
	if err != nil {
		t.Fatalf("CreateInviteWithSlots A: %v", err)
	}
	invB, err := mgr.CreateInviteWithSlots("admin", "b", time.Hour, 0, map[ResourceType]int{ResourceFree: 3})
	if err != nil {
		t.Fatalf("CreateInviteWithSlots B: %v", err)
	}
	if err := mgr.RedeemSlot(invA.Token, "cell-a1", "render", ResourceFree); err != nil {
		t.Fatalf("redeem A1: %v", err)
	}
	if err := mgr.RedeemSlot(invA.Token, "cell-a2", "render", ResourceFree); err != nil {
		t.Fatalf("redeem A2: %v", err)
	}
	if err := mgr.RedeemSlot(invA.Token, "cell-a3", "render", ResourceFree); err == nil {
		t.Fatalf("expected A same-company limit")
	}
	if err := mgr.RedeemSlot(invB.Token, "cell-b1", "render", ResourceFree); err != nil {
		t.Fatalf("redeem B1 should not be affected by A company usage: %v", err)
	}
}

func TestNewPermissionSet(t *testing.T) {
	ps := NewPermissionSet(true)
	if ps == nil {
		t.Fatal("expected non-nil")
	}
}

func TestNewCommandEnforcer(t *testing.T) {
	ce := NewCommandEnforcer()
	if ce == nil {
		t.Fatal("expected non-nil")
	}
}

func TestPersistentCommandEnforcerReloadsPolicies(t *testing.T) {
	a, err := NewAuthenticator(filepath.Join(t.TempDir(), "auth.db"), "test")
	if err != nil {
		t.Fatalf("NewAuthenticator: %v", err)
	}
	defer a.db.Close()
	ce, err := NewPersistentCommandEnforcer(a.db)
	if err != nil {
		t.Fatalf("NewPersistentCommandEnforcer: %v", err)
	}
	ce.SetRolePolicy(&CommandPolicy{Role: RoleGuest, Allowed: []string{"uptime"}, Denied: []string{"rm *"}})
	ce.SetCellAllowlist("cell-1", &CellAllowlist{Allowed: []string{"uptime"}, Denied: []string{"shutdown"}})

	reloaded, err := NewPersistentCommandEnforcer(a.db)
	if err != nil {
		t.Fatalf("reload enforcer: %v", err)
	}
	if err := reloaded.AuthorizeCommand(RoleGuest, "cell-1", "uptime"); err != nil {
		t.Fatalf("persisted policies should allow uptime: %v", err)
	}
	if err := reloaded.AuthorizeCommand(RoleGuest, "cell-1", "cat /etc/hosts"); err == nil {
		t.Fatalf("persisted guest policy should reject cat after reload")
	}
	if err := reloaded.AuthorizeCommand(RoleGuest, "cell-1", "shutdown"); err == nil {
		t.Fatalf("persisted cell deny should reject shutdown after reload")
	}
}

func TestGuestCommandPolicyAllowsDocumentedReadOnlyCommands(t *testing.T) {
	ce := NewCommandEnforcer()
	if err := ce.AuthorizeCommand(RoleGuest, "cell-1", "ls -la"); err != nil {
		t.Fatalf("guest ls should be allowed: %v", err)
	}
	if err := ce.AuthorizeCommand(RoleGuest, "cell-1", "whoami"); err != nil {
		t.Fatalf("guest whoami should be allowed: %v", err)
	}
}

func TestGuestCommandPolicyBlocksCommandsOutsideAllowlist(t *testing.T) {
	ce := NewCommandEnforcer()
	if err := ce.AuthorizeCommand(RoleGuest, "cell-1", "python script.py"); err == nil {
		t.Fatalf("guest python should be denied")
	}
	if err := ce.AuthorizeCommand(RoleGuest, "cell-1", "rm -rf /"); err == nil {
		t.Fatalf("guest destructive command should be denied")
	}
}
