package traceui

import (
	"testing"
)

func TestNewStore(t *testing.T) {
	s := NewStore()
	if s == nil {
		t.Fatal("expected non-nil")
	}
}

func TestNewTraceBuilder(t *testing.T) {
	b := NewTraceBuilder("intent-1", "test-label", "test-goal")
	if b == nil {
		t.Fatal("expected non-nil")
	}
}

func TestTrace(t *testing.T) {
	tr := Trace{IntentID: "intent-1", Label: "test", Goal: "test-goal", Status: "completed"}
	if tr.IntentID != "intent-1" {
		t.Errorf("IntentID = %q", tr.IntentID)
	}
}

func TestDecision(t *testing.T) {
	d := Decision{Step: "placement", Description: "choose cell", Chosen: "cell-a", Score: 0.95}
	if d.Step != "placement" {
		t.Errorf("Step = %q", d.Step)
	}
	if d.Score != 0.95 {
		t.Errorf("Score = %f", d.Score)
	}
}

func TestCandidate(t *testing.T) {
	c := Candidate{CellID: "cell-a", Score: 85.5, CostUSD: 0.25}
	if c.Score != 85.5 {
		t.Errorf("Score = %f", c.Score)
	}
}
