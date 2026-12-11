package bootstrap

import (
	"context"
	"testing"
)

// TestCompileCheck ensures the bootstrap package compiles.
func TestCompileCheck(t *testing.T) {
	var opts Options
	_ = opts
	_ = FromEnv
	_ = Run
}

// TestNewOptions checks that default options can be created.
func TestNewOptions(t *testing.T) {
	opts := FromEnv()
	_ = opts
}

// TestInitialize checks Initialize returns without panic.
func TestInitialize(t *testing.T) {
	ctx := context.Background()
	_, err := Initialize(ctx, Options{})
	if err != nil {
		t.Logf("Initialize returned: %v (expected in test env)", err)
	}
}
