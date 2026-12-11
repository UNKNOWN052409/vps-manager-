package config

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestNewManager(t *testing.T) {
	m := NewManager()
	if m == nil {
		t.Fatal("NewManager returned nil")
	}
	if m.Profile() != "default" {
		t.Errorf("expected default profile, got %s", m.Profile())
	}
}

func TestGetSet(t *testing.T) {
	m := NewManager()
	m.Set("test_key", "test_value")
	if v := m.Get("test_key"); v != "test_value" {
		t.Errorf("expected test_value, got %s", v)
	}
}

func TestGetWithDefault(t *testing.T) {
	m := NewManager()
	if v := m.GetWithDefault("nonexistent", "fallback"); v != "fallback" {
		t.Errorf("expected fallback, got %s", v)
	}
	m.Set("existent", "value")
	if v := m.GetWithDefault("existent", "fallback"); v != "value" {
		t.Errorf("expected value, got %s", v)
	}
}

func TestGetInt(t *testing.T) {
	m := NewManager()
	m.Set("port", "9090")
	if v := m.GetInt("port"); v != 9090 {
		t.Errorf("expected 9090, got %d", v)
	}
	if v := m.GetInt("missing"); v != 0 {
		t.Errorf("expected 0 for missing, got %d", v)
	}
	m.Set("bad", "notanumber")
	if v := m.GetInt("bad"); v != 0 {
		t.Errorf("expected 0 for bad int, got %d", v)
	}
}

func TestGetBool(t *testing.T) {
	m := NewManager()
	m.Set("flag", "true")
	if !m.GetBool("flag") {
		t.Error("expected true")
	}
	m.Set("flag", "1")
	if !m.GetBool("flag") {
		t.Error("expected true for 1")
	}
	m.Set("flag", "false")
	if m.GetBool("flag") {
		t.Error("expected false")
	}
}

func TestGetDuration(t *testing.T) {
	m := NewManager()
	m.Set("timeout", "30s")
	if v := m.GetDuration("timeout"); v != 30*time.Second {
		t.Errorf("expected 30s, got %v", v)
	}
	if v := m.GetDuration("missing"); v != 0 {
		t.Errorf("expected 0 for missing, got %v", v)
	}
}

func TestProfile(t *testing.T) {
	m := NewManager()
	m.SetProfile("production")
	if m.Profile() != "production" {
		t.Errorf("expected production, got %s", m.Profile())
	}
}

func TestEnvSource(t *testing.T) {
	os.Setenv("SENTRY_NODE_ID", "test-node-42")
	os.Setenv("SENTRY_GROUP", "test-group")
	defer func() {
		os.Unsetenv("SENTRY_NODE_ID")
		os.Unsetenv("SENTRY_GROUP")
	}()

	m := NewManager()
	m.Reload(context.Background())

	if v := m.Get("node_id"); v != "test-node-42" {
		t.Errorf("expected test-node-42, got %s", v)
	}
	if v := m.Get("node_group"); v != "test-group" {
		t.Errorf("expected test-group, got %s", v)
	}
}

func TestFileSource(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	cfgContent := `{"node_id": "file-node", "proxy_port": "8080"}`
	if err := os.WriteFile(cfgPath, []byte(cfgContent), 0644); err != nil {
		t.Fatal(err)
	}

	m := NewManager()
	m.RegisterSource(NewFileSource(cfgPath, 50))
	m.Reload(context.Background())

	if v := m.Get("node_id"); v != "file-node" {
		t.Errorf("expected file-node, got %s", v)
	}
	if v := m.GetInt("proxy_port"); v != 8080 {
		t.Errorf("expected 8080, got %d", v)
	}
}

func TestEnvOverridesFile(t *testing.T) {
	os.Setenv("SENTRY_NODE_ID", "env-node")
	defer os.Unsetenv("SENTRY_NODE_ID")

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(cfgPath, []byte(`{"node_id": "file-node"}`), 0644); err != nil {
		t.Fatal(err)
	}

	m := NewManager()
	m.RegisterSource(NewFileSource(cfgPath, 50))
	m.Reload(context.Background())

	// Env source has priority 100, file has 50, so env wins
	if v := m.Get("node_id"); v != "env-node" {
		t.Errorf("expected env-node (higher priority), got %s", v)
	}
}

func TestSnapshot(t *testing.T) {
	m := NewManager()
	m.Set("a", "1")
	m.Set("b", "2")
	snap := m.Snapshot()
	if snap["a"] != "1" || snap["b"] != "2" {
		t.Errorf("unexpected snapshot: %v", snap)
	}
	// Ensure snapshot is a copy
	m.Set("a", "changed")
	if snap["a"] != "1" {
		t.Error("snapshot should not change after mutation")
	}
}

func TestReloadCallback(t *testing.T) {
	m := NewManager()
	called := false
	m.OnChange(func(old, new map[string]string) {
		called = true
	})
	// Set env var that will be picked up by env source
	os.Setenv("SENTRY_NODE_ID", "test-reload")
	defer os.Unsetenv("SENTRY_NODE_ID")
	m.Reload(context.Background())
	if !called {
		t.Error("expected OnChange callback to be called after Reload with changes")
	}
}

func TestOnChangeDetectsChanges(t *testing.T) {
	os.Setenv("SENTRY_NODE_ID", "original")
	defer os.Unsetenv("SENTRY_NODE_ID")

	m := NewManager()
	m.Reload(context.Background())

	var changedOld, changedNew map[string]string
	m.OnChange(func(old, new map[string]string) {
		changedOld = old
		changedNew = new
	})

	os.Setenv("SENTRY_NODE_ID", "updated")
	defer os.Unsetenv("SENTRY_NODE_ID")

	m.Reload(context.Background())

	if changedNew == nil {
		t.Fatal("expected OnChange to fire with changes")
	}
	if v := changedNew["node_id"]; v != "updated" {
		t.Errorf("expected updated, got %s", v)
	}
	if v := changedOld["node_id"]; v != "original" {
		t.Errorf("expected original, got %s", v)
	}
}
