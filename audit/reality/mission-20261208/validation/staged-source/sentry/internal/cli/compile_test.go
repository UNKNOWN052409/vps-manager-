package cli

import "testing"

// TestCompileCheck ensures the cli package compiles and has basic types.
func TestCompileCheck(t *testing.T) {
	r := NewRegistry()
	if r == nil {
		t.Fatal("expected non-nil registry")
	}
}
