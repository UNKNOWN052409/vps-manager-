package metrics

import (
	"testing"
)

func TestNewExporter(t *testing.T) {
	e := NewExporter()
	if e == nil {
		t.Fatal("expected non-nil")
	}
}

func TestUpdateSnapshot(t *testing.T) {
	s := UpdateSnapshot{NodesTotal: 10, NodesAlive: 8}
	if s.NodesTotal != 10 {
		t.Errorf("NodesTotal = %d", s.NodesTotal)
	}
}
