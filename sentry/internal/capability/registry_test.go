package capability

import (
	"testing"
	"time"
)

func TestNewRegistry(t *testing.T) {
	r := NewRegistry()
	if r == nil {
		t.Fatal("expected non-nil registry")
	}
}

func TestRegistry_IssueAndValidate(t *testing.T) {
	r := NewRegistry()

	token, err := r.Issue("user-1", []string{"exec:bash", "read:file"}, 1*time.Hour)
	if err != nil {
		t.Fatalf("Issue failed: %v", err)
	}
	if token.ID == "" {
		t.Fatal("expected non-empty token ID")
	}
	if len(token.Actions) != 2 {
		t.Errorf("expected 2 actions, got %d", len(token.Actions))
	}

	// Validate the token
	got, err := r.Validate(token.ID)
	if err != nil {
		t.Fatalf("Validate failed: %v", err)
	}
	if got.ID != token.ID {
		t.Errorf("expected token ID %q, got %q", token.ID, got.ID)
	}
	if got.PrincipalID != "user-1" {
		t.Errorf("expected principal 'user-1', got %q", got.PrincipalID)
	}
}

func TestRegistry_ExpiredToken(t *testing.T) {
	r := NewRegistry()

	token, err := r.Issue("user-1", []string{"exec:bash"}, 0)
	if err != nil {
		t.Fatalf("Issue failed: %v", err)
	}

	// Manually expire the token
	token.ExpiresAt = time.Now().Add(-1 * time.Hour)
	r.mu.Lock()
	r.tokens[token.ID] = token
	r.mu.Unlock()

	_, err = r.Validate(token.ID)
	if err == nil {
		t.Error("expected error for expired token")
	}
}

func TestRegistry_Revoke(t *testing.T) {
	r := NewRegistry()

	token, err := r.Issue("user-1", []string{"exec:bash"}, 1*time.Hour)
	if err != nil {
		t.Fatalf("Issue failed: %v", err)
	}

	err = r.Revoke(token.ID)
	if err != nil {
		t.Fatalf("Revoke failed: %v", err)
	}

	// Should not find revoked token
	_, err = r.Validate(token.ID)
	if err == nil {
		t.Error("expected error for revoked token")
	}

	// Revoke non-existent token
	err = r.Revoke("nonexistent")
	if err == nil {
		t.Error("expected error for revoking non-existent token")
	}
}

func TestRegistry_Resolve(t *testing.T) {
	r := NewRegistry()

	r.Issue("user-1", []string{"exec:bash"}, 1*time.Hour)
	r.Issue("user-1", []string{"read:file"}, 1*time.Hour)
	r.Issue("user-2", []string{"admin:*"}, 1*time.Hour)

	actions, err := r.Resolve("user-1")
	if err != nil {
		t.Fatalf("Resolve failed: %v", err)
	}
	if len(actions) != 2 {
		t.Errorf("expected 2 actions for user-1, got %d", len(actions))
	}

	actions2, err := r.Resolve("user-2")
	if err != nil {
		t.Fatalf("Resolve failed: %v", err)
	}
	if len(actions2) != 1 {
		t.Errorf("expected 1 action for user-2, got %d", len(actions2))
	}
}

func TestRegistry_Check(t *testing.T) {
	r := NewRegistry()

	r.Issue("user-1", []string{"exec:bash", "read:file"}, 1*time.Hour)

	if !r.Check("user-1", "exec:bash") {
		t.Error("expected Check to return true for 'exec:bash'")
	}
	if !r.Check("user-1", "read:file") {
		t.Error("expected Check to return true for 'read:file'")
	}
	if r.Check("user-1", "delete:file") {
		t.Error("expected Check to return false for 'delete:file'")
	}
	if r.Check("user-2", "exec:bash") {
		t.Error("expected Check to return false for user without token")
	}
}

func TestCapability_Match(t *testing.T) {
	tests := []struct {
		pattern string
		input   string
		want    bool
	}{
		{"*:*", "exec:bash", true},
		{"exec:*", "exec:bash", true},
		{"*:bash", "exec:bash", true},
		{"exec:bash", "exec:bash", true},
		{"exec:bash", "read:file", false},
		{"exec:*", "read:file", false},
		{"*:zsh", "exec:bash", false},
	}

	for _, tt := range tests {
		c := Capability(tt.pattern)
		got := c.Match(Capability(tt.input))
		if got != tt.want {
			t.Errorf("Capability(%q).Match(%q) = %v, want %v", tt.pattern, tt.input, got, tt.want)
		}
	}
}
