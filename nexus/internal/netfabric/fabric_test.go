package netfabric

import (
	"testing"
)

func TestNewFabric(t *testing.T) {
	f := NewFabric()
	if f == nil {
		t.Fatal("expected non-nil")
	}
}

func TestPathMetrics(t *testing.T) {
	pm := PathMetrics{FromNode: "cell-a", ToNode: "cell-b", RTTMs: 12.5, Bandwidth: 950}
	if pm.RTTMs != 12.5 {
		t.Errorf("RTTMs = %f", pm.RTTMs)
	}
}
