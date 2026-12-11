package ext

import (
	"context"
	"testing"
)

// TestCompileCheck ensures the ext package compiles.
func TestCompileCheck(t *testing.T) {
	r := NewRegistry()
	if r == nil {
		t.Fatal("expected non-nil registry")
	}
}

// testExtension is a minimal Extension implementation for testing.
type testExtension struct{}

func (e *testExtension) ID() string                          { return "test-ext" }
func (e *testExtension) Name() string                        { return "Test Extension" }
func (e *testExtension) Description() string                 { return "A test extension" }
func (e *testExtension) Init(ctx context.Context, host Host) error { return nil }
func (e *testExtension) Start(ctx context.Context) error     { return nil }
func (e *testExtension) Stop(ctx context.Context) error      { return nil }
func (e *testExtension) Status() Status                      { return StatusEnabled }

func TestRegistry_RegisterAndGet(t *testing.T) {
	r := NewRegistry()
	err := r.Register(&testExtension{})
	if err != nil {
		t.Fatalf("Register failed: %v", err)
	}

	ext, ok := r.Get("test-ext")
	if !ok {
		t.Fatal("expected to find extension")
	}
	if ext.Name() != "Test Extension" {
		t.Errorf("expected name 'Test Extension', got %q", ext.Name())
	}
}

func TestRegistry_List(t *testing.T) {
	r := NewRegistry()
	r.Register(&testExtension{})

	exts := r.List()
	if len(exts) != 1 {
		t.Errorf("expected 1 extension, got %d", len(exts))
	}
}

func TestRegistry_GetNonExistent(t *testing.T) {
	r := NewRegistry()
	_, ok := r.Get("nonexistent")
	if ok {
		t.Error("expected false for non-existent extension")
	}
}

func TestRegistry_Unregister(t *testing.T) {
	r := NewRegistry()
	r.Register(&testExtension{})
	err := r.Unregister("test-ext")
	if err != nil {
		t.Fatalf("Unregister failed: %v", err)
	}
	_, ok := r.Get("test-ext")
	if ok {
		t.Error("expected extension to be removed")
	}
}
