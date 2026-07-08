package policy

import (
	"testing"
)

func TestNewEngine(t *testing.T) {
	e := NewEngine()
	if e == nil {
		t.Fatal("expected non-nil")
	}
}

func TestPolicy(t *testing.T) {
	p := Policy{ID: "policy-1", Effect: "allow", Severity: "high"}
	if p.ID != "policy-1" {
		t.Errorf("ID = %q", p.ID)
	}
}
