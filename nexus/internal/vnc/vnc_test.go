package vnc

import (
	"testing"
)

func TestNewProxy_NilDeps(t *testing.T) {
	p := NewProxy(nil, nil)
	if p == nil {
		t.Fatal("expected non-nil vnc proxy")
	}
}

func TestPermissionChecker(t *testing.T) {
	checker := func(userLabel, deviceID, permission string) bool {
		return userLabel == "admin"
	}
	if !checker("admin", "device-1", "view") {
		t.Error("expected admin to have permission")
	}
	if checker("guest", "device-1", "view") {
		t.Error("expected guest to NOT have permission")
	}
}
