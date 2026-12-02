package lifecycle

import (
	"testing"
)

func TestNewManager_NilArgs(t *testing.T) {
	m := NewManager(nil, nil, nil)
	if m == nil {
		t.Fatal("expected non-nil")
	}
}

func TestNodeLifecycle(t *testing.T) {
	nl := NodeLifecycle{NodeID: "node-1"}
	if nl.NodeID != "node-1" {
		t.Errorf("NodeID = %q", nl.NodeID)
	}
}
