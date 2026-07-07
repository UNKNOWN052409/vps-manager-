package security

import (
	"testing"
)

func TestNewQuarantineController(t *testing.T) {
	q := NewQuarantineController(nil, nil)
	if q == nil { t.Fatal("expected non-nil") }
}

func TestThreatEvent(t *testing.T) {
	te := ThreatEvent{NodeID: "node-1", ThreatLevel: ThreatHigh, Description: "SSH brute force"}
	if te.NodeID != "node-1" { t.Errorf("NodeID = %q", te.NodeID) }
}

func TestThreatLevel(t *testing.T) {
	if ThreatNone != 0 { t.Errorf("ThreatNone = %d", ThreatNone) }
	if ThreatLow != 1 { t.Errorf("ThreatLow = %d", ThreatLow) }
	if ThreatHigh != 3 { t.Errorf("ThreatHigh = %d", ThreatHigh) }
}
