package plugin

import (
	"context"
	"testing"
)

// TestCompileCheck ensures the plugin package compiles.
func TestCompileCheck(t *testing.T) {
	l := NewLoader()
	if l == nil {
		t.Fatal("expected non-nil loader")
	}
}

func TestLoader_LoadNotExist(t *testing.T) {
	l := NewLoader()
	ctx := context.Background()
	_, err := l.Load(ctx, "/nonexistent/plugin.so")
	if err == nil {
		t.Error("expected error loading non-existent plugin")
	}
}

func TestLoader_List(t *testing.T) {
	l := NewLoader()
	plugins := l.List()
	if plugins == nil {
		t.Fatal("expected non-nil (empty) list")
	}
	if len(plugins) != 0 {
		t.Errorf("expected empty list, got %d", len(plugins))
	}
}
