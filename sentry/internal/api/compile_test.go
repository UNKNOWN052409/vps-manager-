package api

import "testing"

// TestCompileCheck ensures the api package compiles and has basic types.
func TestCompileCheck(t *testing.T) {
	g := NewGateway()
	if g == nil {
		t.Fatal("expected non-nil gateway")
	}
}
