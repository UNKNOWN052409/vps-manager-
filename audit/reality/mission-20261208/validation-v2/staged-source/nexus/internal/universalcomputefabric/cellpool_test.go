package universalcomputefabric

import (
	"testing"
)

func TestNewCellPool(t *testing.T) {
	p := NewCellPool()
	if p == nil {
		t.Fatal("expected non-nil")
	}
}

func TestNewPlacementPlanner(t *testing.T) {
	p := NewCellPool()
	pp := NewPlacementPlanner(p)
	if pp == nil {
		t.Fatal("expected non-nil")
	}
}

func TestNewLifecycleManager(t *testing.T) {
	p := NewCellPool()
	lm := NewLifecycleManager(p, nil)
	if lm == nil {
		t.Fatal("expected non-nil")
	}
}

func TestPlacementPlan(t *testing.T) {
	pp := PlacementPlan{WorkloadID: "wl-1", TargetCells: []string{"cell-a"}}
	if pp.WorkloadID != "wl-1" {
		t.Errorf("WorkloadID = %q", pp.WorkloadID)
	}
}
