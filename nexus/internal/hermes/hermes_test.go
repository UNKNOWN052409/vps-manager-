package hermes

import (
	"context"
	"strings"
	"testing"
)

func TestDefaultConfig(t *testing.T) {
	c := DefaultConfig()
	if c.Enabled() {
		t.Fatal("default config should be disabled")
	}
}

func TestNewAdapter_Disabled(t *testing.T) {
	a := New(DefaultConfig())
	if a.Status()["enabled"].(bool) {
		t.Fatal("expected disabled adapter")
	}
}

func TestAsk_NoPermission(t *testing.T) {
	a := New(Config{Provider: "openai", APIKey: "sk-test"})
	_, err := a.Ask(context.Background(), "hello", []string{"guest"})
	if err != ErrNoPermission {
		t.Fatalf("expected ErrNoPermission, got %v", err)
	}
}

func TestAsk_NotConfigured(t *testing.T) {
	a := New(DefaultConfig())
	_, err := a.Ask(context.Background(), "hello", []string{"admin"})
	if err != ErrNotConfigured {
		t.Fatalf("expected ErrNotConfigured, got %v", err)
	}
}

func TestCheckPermission(t *testing.T) {
	cases := []struct {
		role string
		ok   bool
	}{
		{"admin", true},
		{"hermes", true},
		{"guest", false},
		{"member", false},
	}
	for _, c := range cases {
		got := CheckPermission([]string{c.role})
		if got != c.ok {
			t.Fatalf("CheckPermission(%q) = %v, want %v", c.role, got, c.ok)
		}
	}
}

func TestCheckPermission_Multi(t *testing.T) {
	if !CheckPermission([]string{"guest", "admin", "member"}) {
		t.Fatal("admin should pass")
	}
	if CheckPermission(nil) {
		t.Fatal("nil should fail")
	}
	if CheckPermission([]string{}) {
		t.Fatal("empty should fail")
	}
}

func TestUpdateConfig(t *testing.T) {
	a := New(DefaultConfig())
	if a.config.Enabled() {
		t.Fatal("should start disabled")
	}
	a.UpdateConfig(Config{Provider: "ollama", APIKey: "local"})
	if !a.config.Enabled() {
		t.Fatal("should be enabled after update")
	}
}

func TestStatus_Disabled(t *testing.T) {
	a := New(DefaultConfig())
	s := a.Status()
	if s["status"].(string) != "not configured" {
		t.Fatalf("expected 'not configured', got %v", s["status"])
	}
}

func TestStatus_Enabled(t *testing.T) {
	a := New(Config{Provider: "openai", APIKey: "sk-test", Model: "gpt-4o"})
	s := a.Status()
	if !s["enabled"].(bool) {
		t.Fatal("expected enabled")
	}
	if s["provider"].(string) != "openai" {
		t.Fatalf("expected openai, got %v", s["provider"])
	}
}

func TestConfigEnabled(t *testing.T) {
	if DefaultConfig().Enabled() {
		t.Fatal("default not enabled")
	}
	if (Config{Provider: "openai", APIKey: ""}).Enabled() {
		t.Fatal("no key should not be enabled")
	}
	if (Config{Provider: "", APIKey: "sk-test"}).Enabled() {
		t.Fatal("no provider should not be enabled")
	}
	if !(Config{Provider: "openai", APIKey: "sk-test"}).Enabled() {
		t.Fatal("key + provider should be enabled")
	}
}

func TestUnsupportedProvider(t *testing.T) {
	a := New(Config{Provider: "invalid", APIKey: "key"})
	_, err := a.Ask(context.Background(), "hi", []string{"admin"})
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "unsupported provider") {
		t.Fatalf("expected 'unsupported provider', got %v", err)
	}
}
