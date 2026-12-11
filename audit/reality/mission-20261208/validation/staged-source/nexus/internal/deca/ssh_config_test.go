package deca

import (
	"testing"
)

func TestSSHConfigFields(t *testing.T) {
	cfg := SSHConfig{
		Host:    "test.example.com",
		Port:    2222,
		User:    "testuser",
		KeyPath: "/path/to/key",
		KeyData: "test-key-data",
	}
	if cfg.Host != "test.example.com" {
		t.Errorf("Host = %q, want %q", cfg.Host, "test.example.com")
	}
	if cfg.Port != 2222 {
		t.Errorf("Port = %d, want 2222", cfg.Port)
	}
	if cfg.User != "testuser" {
		t.Errorf("User = %q, want %q", cfg.User, "testuser")
	}
	if cfg.KeyPath != "/path/to/key" {
		t.Errorf("KeyPath = %q, want %q", cfg.KeyPath, "/path/to/key")
	}
}

func TestSSHConfigDefaults(t *testing.T) {
	cfg := SSHConfig{Host: "example.com", User: "root"}
	if cfg.Port != 0 {
		t.Errorf("expected default Port 0, got %d", cfg.Port)
	}
}

func TestSSHConfigEmpty(t *testing.T) {
	var cfg SSHConfig
	if cfg.Host != "" {
		t.Errorf("expected empty Host")
	}
	if cfg.User != "" {
		t.Errorf("expected empty User")
	}
}
