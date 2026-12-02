package authz

import (
	"context"
	"testing"
)

func TestNewChecker_DefaultPolicies(t *testing.T) {
	c := NewChecker()
	if c == nil {
		t.Fatal("expected non-nil checker")
	}
	if len(c.policies) == 0 {
		t.Error("expected default policies")
	}
}

func TestChecker_AuthorizeAdmin(t *testing.T) {
	c := NewChecker()

	req := &Request{
		PrincipalID: "admin",
		Action:      ActionExec,
		Resource:    Resource{Type: "exec", Path: "/bin/sh"},
	}

	result, err := c.Authorize(context.Background(), req)
	if err != nil {
		t.Fatalf("Authorize failed: %v", err)
	}
	if result.Decision != Allow {
		t.Errorf("expected Allow for admin, got %v: %s", result.Decision, result.Reason)
	}
}

func TestChecker_AuthorizeDenySystemPaths(t *testing.T) {
	c := NewChecker()

	req := &Request{
		PrincipalID: "user-1",
		Action:      ActionWriteFile,
		Resource:    Resource{Type: "file", Path: "/etc/shadow"},
	}

	result, err := c.Authorize(context.Background(), req)
	if err != nil {
		t.Fatalf("Authorize failed: %v", err)
	}
	if result.Decision != Deny {
		t.Errorf("expected Deny for system path write, got %v", result.Decision)
	}
}

func TestChecker_AuthorizeAllowRead(t *testing.T) {
	c := NewChecker()

	req := &Request{
		PrincipalID: "user-1",
		Action:      ActionReadFile,
		Resource:    Resource{Type: "file", Path: "/home/user/config.yaml"},
	}

	result, err := c.Authorize(context.Background(), req)
	if err != nil {
		t.Fatalf("Authorize failed: %v", err)
	}
	if result.Decision != Allow {
		t.Errorf("expected Allow for file read, got %v", result.Decision)
	}
}

func TestChecker_AddPolicy(t *testing.T) {
	c := NewChecker()

	p := &Policy{
		ID:         "custom-allow",
		Actions:    []Action{ActionShutdown},
		Principals: []string{"operator"},
		Resources:  []string{"*"},
		Effect:     Allow,
		Priority:   200,
	}

	if err := c.AddPolicy(p); err != nil {
		t.Fatalf("AddPolicy failed: %v", err)
	}

	req := &Request{
		PrincipalID: "operator",
		Action:      ActionShutdown,
		Resource:    Resource{Type: "system"},
	}

	result, err := c.Authorize(context.Background(), req)
	if err != nil {
		t.Fatalf("Authorize failed: %v", err)
	}
	if result.Decision != Allow {
		t.Errorf("expected Allow for operator shutdown, got %v", result.Decision)
	}
}

func TestChecker_AuthorizeBatch(t *testing.T) {
	c := NewChecker()

	reqs := []*Request{
		{PrincipalID: "admin", Action: ActionExec, Resource: Resource{Type: "exec"}},
		{PrincipalID: "user-1", Action: ActionWriteFile, Resource: Resource{Type: "file", Path: "/etc/shadow"}},
	}

	results, err := c.AuthorizeBatch(context.Background(), reqs)
	if err != nil {
		t.Fatalf("AuthorizeBatch failed: %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("expected 2 results, got %d", len(results))
	}
	if results[0].Decision != Allow {
		t.Errorf("expected Allow for admin, got %v", results[0].Decision)
	}
	if results[1].Decision != Deny {
		t.Errorf("expected Deny for system path, got %v", results[1].Decision)
	}
}

func TestWhitelist_IsAllowed(t *testing.T) {
	w := NewWhitelist([]string{"uptime", "df -h", "free -m"})

	if !w.IsAllowed("uptime") {
		t.Error("expected 'uptime' to be allowed")
	}
	if w.IsAllowed("rm -rf /") {
		t.Error("expected 'rm -rf /' to be denied")
	}
}

func TestWhitelist_Unrestricted(t *testing.T) {
	w := NewWhitelist([]string{"uptime"})
	w.SetUnrestricted(true)

	if !w.IsAllowed("anything") {
		t.Error("expected everything to be allowed when unrestricted")
	}
}

func TestWhitelist_NilCommands(t *testing.T) {
	w := NewWhitelist(nil)
	if !w.IsAllowed("anything") {
		t.Error("expected all commands allowed when whitelist is nil")
	}
}

func TestDefaultExecWhitelist(t *testing.T) {
	list := defaultExecWhitelist()
	if len(list) == 0 {
		t.Error("expected non-empty default whitelist")
	}
	found := false
	for _, cmd := range list {
		if cmd == "uptime" {
			found = true
			break
		}
	}
	if !found {
		t.Error("expected 'uptime' in default whitelist")
	}
}
