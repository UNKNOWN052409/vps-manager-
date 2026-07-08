package controller

import (
	"testing"
)

func TestNewReconciler(t *testing.T) {
	r := NewReconciler(nil, nil, nil)
	if r == nil {
		t.Fatal("expected non-nil reconciler")
	}
}

func TestNewAutoScaler(t *testing.T) {
	a := NewAutoScaler(nil, nil)
	if a == nil {
		t.Fatal("expected non-nil autoscaler")
	}
}

func TestNewDataMigrator(t *testing.T) {
	m := NewDataMigrator(nil, nil)
	if m == nil {
		t.Fatal("expected non-nil data migrator")
	}
}

func TestMigration(t *testing.T) {
	m := Migration{ID: "mig-1", SourceNode: "cell-a", DestNode: "cell-b"}
	if m.ID != "mig-1" {
		t.Errorf("ID = %q", m.ID)
	}
}

func TestRetentionPolicy(t *testing.T) {
	rp := RetentionPolicy{NodeID: "node-1"}
	if rp.NodeID != "node-1" {
		t.Errorf("NodeID = %q", rp.NodeID)
	}
}
