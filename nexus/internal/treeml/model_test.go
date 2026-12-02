package treeml

import (
	"testing"
)

func TestNewModel(t *testing.T) {
	m := NewModel("classification", 0.5)
	if m == nil {
		t.Fatal("expected non-nil")
	}
}

func TestNewIsolationForest(t *testing.T) {
	f := NewIsolationForest(100, 256)
	if f == nil {
		t.Fatal("expected non-nil")
	}
}

func TestNewChangePointDetector(t *testing.T) {
	d := NewChangePointDetector(0.5, 0.1)
	if d == nil {
		t.Fatal("expected non-nil")
	}
}

func TestNode(t *testing.T) {
	n := &Node{Feature: 0, Threshold: 0.5, IsLeaf: true}
	if !n.IsLeaf {
		t.Error("expected leaf")
	}
}

func TestTree(t *testing.T) {
	tree := &Tree{Root: &Node{IsLeaf: true}, Depth: 1}
	if tree.Depth != 1 {
		t.Errorf("Depth = %d", tree.Depth)
	}
}
