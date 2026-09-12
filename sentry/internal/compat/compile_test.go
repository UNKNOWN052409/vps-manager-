package compat

import "testing"

// TestCompileCheck ensures the compat package compiles.
func TestCompileCheck(t *testing.T) {
	l := NewLayer()
	if l == nil {
		t.Fatal("expected non-nil layer")
	}
}
