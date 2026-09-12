package platform

import "testing"

// TestCompileCheck ensures the platform package compiles.
func TestCompileCheck(t *testing.T) {
	info := DetectDistro()
	if info == nil {
		t.Error("expected non-nil distro info")
	}
}
