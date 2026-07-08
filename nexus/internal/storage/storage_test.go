package storage

import (
	"testing"
)

func TestNewConnectorManager(t *testing.T) {
	m := NewConnectorManager()
	if m == nil {
		t.Fatal("expected non-nil")
	}
}

func TestNewStorageController(t *testing.T) {
	s := NewStorageController(nil)
	if s == nil {
		t.Fatal("expected non-nil")
	}
}

func TestConnectorState(t *testing.T) {
	cs := ConnectorState{NodeID: "node-1", Status: "mounted"}
	if cs.NodeID != "node-1" {
		t.Errorf("NodeID = %q", cs.NodeID)
	}
}

func TestMountConfig(t *testing.T) {
	mc := MountConfig{}
	if mc.Mounts == nil {
		t.Log("Mounts is nil by default")
	}
}
