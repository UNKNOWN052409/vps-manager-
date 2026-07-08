package distributedfabric

import (
	"testing"
)

func TestNewRing(t *testing.T) {
	r := NewRing()
	if r == nil {
		t.Fatal("expected non-nil")
	}
}

func TestNewReplicaManager(t *testing.T) {
	r := NewRing()
	rm := NewReplicaManager(r)
	if rm == nil {
		t.Fatal("expected non-nil")
	}
}

func TestNewGC(t *testing.T) {
	gc := NewGC()
	if gc == nil {
		t.Fatal("expected non-nil")
	}
}

func TestRingNode(t *testing.T) {
	n := RingNode{ID: "node-1", Address: "10.0.0.1:8080"}
	if n.ID != "node-1" {
		t.Errorf("ID = %q", n.ID)
	}
}

func TestRingSlot(t *testing.T) {
	s := RingSlot{Hash: 42, Owner: "node-1"}
	if s.Hash != 42 {
		t.Errorf("Hash = %d", s.Hash)
	}
}
