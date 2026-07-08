package hybridstate

import (
	"testing"
)

func TestNewGCounter(t *testing.T) {
	g := NewGCounter()
	if g == nil {
		t.Fatal("expected non-nil")
	}
}

func TestNewPNCounter(t *testing.T) {
	p := NewPNCounter()
	if p == nil {
		t.Fatal("expected non-nil")
	}
}

func TestNewGSet(t *testing.T) {
	s := NewGSet()
	if s == nil {
		t.Fatal("expected non-nil")
	}
}
