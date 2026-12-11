package datalocality

import (
	"testing"
)

func TestNewPlanner(t *testing.T) {
	p := NewPlanner()
	if p == nil {
		t.Fatal("expected non-nil")
	}
}

func TestDataLocation(t *testing.T) {
	dl := DataLocation{CellID: "cell-a", DatasetID: "ds-1"}
	if dl.CellID != "cell-a" {
		t.Errorf("CellID = %q", dl.CellID)
	}
}

func TestMovementCost(t *testing.T) {
	mc := MovementCost{FromCell: "cell-a", ToCell: "cell-b", EstimatedCost: 50.5}
	if mc.FromCell != "cell-a" {
		t.Errorf("FromCell = %q", mc.FromCell)
	}
}
