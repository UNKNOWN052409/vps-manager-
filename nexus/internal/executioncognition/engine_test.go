package executioncognition

import (
	"testing"
)

func TestNew(t *testing.T) {
	e := New(nil, nil)
	if e == nil {
		t.Fatal("expected non-nil engine")
	}
}

func TestNewExecutionGenome(t *testing.T) {
	g := NewExecutionGenome()
	if g == nil {
		t.Fatal("expected non-nil")
	}
}

func TestExecutionNode(t *testing.T) {
	n := ExecutionNode{ID: "exec-1"}
	if n.ID != "exec-1" {
		t.Errorf("ID = %q", n.ID)
	}
}
