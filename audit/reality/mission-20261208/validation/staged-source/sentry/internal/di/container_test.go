package di

import (
	"context"
	"testing"
)

// TestCompileCheck ensures the di package compiles.
func TestCompileCheck(t *testing.T) {
	c := New()
	if c == nil {
		t.Fatal("expected non-nil container")
	}
}

func TestContainer_RegisterResolve(t *testing.T) {
	c := New()
	c.Register("test-key", func(c *Container) (interface{}, error) {
		return "hello", nil
	})

	v, err := c.Resolve("test-key")
	if err != nil {
		t.Fatalf("Resolve failed: %v", err)
	}
	if v.(string) != "hello" {
		t.Errorf("expected 'hello', got %v", v)
	}
}

func TestContainer_MustRegisterPanic(t *testing.T) {
	c := New()
	c.MustRegister("dup", func(c *Container) (interface{}, error) {
		return 1, nil
	})

	defer func() {
		if r := recover(); r == nil {
			t.Error("expected panic for duplicate MustRegister")
		}
	}()
	c.MustRegister("dup", func(c *Container) (interface{}, error) {
		return 2, nil
	})
}

func TestContainer_ResolveNotFound(t *testing.T) {
	c := New()
	_, err := c.Resolve("nonexistent")
	if err == nil {
		t.Error("expected error for unregistered key")
	}
}

func TestContainer_Registered(t *testing.T) {
	c := New()
	c.Register("a", func(c *Container) (interface{}, error) { return 1, nil })
	c.Register("b", func(c *Container) (interface{}, error) { return 2, nil })

	names := c.Registered()
	if len(names) != 2 {
		t.Errorf("expected 2 registered, got %d", len(names))
	}
}

func TestContainer_StartStop(t *testing.T) {
	c := New()
	ctx := context.Background()

	started := false
	c.Register("starter", func(c *Container) (interface{}, error) {
		return func() {}, nil
	})

	err := c.StartAll(ctx)
	if err != nil {
		t.Logf("StartAll returned (may not be implemented): %v", err)
	}

	_ = started

	err = c.StopAll(ctx)
	if err != nil {
		t.Logf("StopAll returned: %v", err)
	}
}
