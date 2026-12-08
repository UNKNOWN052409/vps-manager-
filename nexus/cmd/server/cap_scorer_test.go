package main

import (
	"math"
	"testing"
	"testing/quick"
	"time"

	"github.com/omega-vps/nexus/internal/capability"
)

func TestCapScorerAdapterScoreCapabilityFit(t *testing.T) {
	now := time.Now()
	graph := capability.NewGraph()
	admissionTestRegister(graph, admissionTestNode(now, "cell-a", 8000, 32<<30, 32<<30, 0, 0))
	admissionTestRegister(graph, admissionTestNode(now, "cell-b", 4000, 16<<30, 16<<30, 1, 8))
	adapter := &capScorerAdapter{graph: graph}

	// These arguments are spending/capacity caps, not requested RAM or GPU minima.
	for _, id := range []string{"cell-a", "cell-b"} {
		baseline := adapter.ScoreCapabilityFit(id, "test", 0, 0)
		if baseline <= 0 || math.IsNaN(baseline) || math.IsInf(baseline, 0) {
			t.Fatalf("fresh typed policy floors should score for %s: %v", id, baseline)
		}
		for _, maxima := range []struct {
			ram  float64
			gpus int
		}{
			{16, 0}, {32, 1}, {1e9, 1000}, {math.MaxFloat64, 0},
		} {
			if got := adapter.ScoreCapabilityFit(id, "test", maxima.ram, maxima.gpus); got != baseline {
				t.Fatalf("budget maxima changed admission/score for %s: %v != %v", id, got, baseline)
			}
		}
	}
	if got := adapter.ScoreCapabilityFit("cell-unknown", "test", 8, 1); got != 0 {
		t.Fatalf("unknown cell scored %v", got)
	}
	if got := (&capScorerAdapter{}).ScoreCapabilityFit("cell-a", "test", 0, 0); got != 0 {
		t.Fatalf("missing graph scored %v", got)
	}
}

func TestCapScorerAdapterBudgetCannotBypassPositivePolicyFloors(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		name                  string
		cpu, total, available int64
		missing               bool
	}{
		{"known-zero-cpu", 0, 32 << 30, 32 << 30, false},
		{"insufficient-cpu", 499, 32 << 30, 32 << 30, false},
		{"known-zero-memory", 4000, 32 << 30, 0, false},
		{"insufficient-headroom", 4000, 32 << 30, (1 << 29) - 1, false},
		{"missing-typed-capacity", 4000, 32 << 30, 32 << 30, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			node := admissionTestNode(now, "cell", tc.cpu, tc.total, tc.available, 1, 80)
			if tc.missing {
				node.Offering.Capacity = nil
			}
			graph := capability.NewGraph()
			admissionTestRegister(graph, node)
			if got := (&capScorerAdapter{graph: graph}).ScoreCapabilityFit("cell", "GPU", 1e6, 1); got != 0 {
				t.Fatalf("GPU budget or abundant other dimension rescued failed policy floor: %v", got)
			}
		})
	}
}

func TestCapScorerAdapterBudgetMaximaInvariantProperty(t *testing.T) {
	now := time.Now()
	graph := capability.NewGraph()
	admissionTestRegister(graph, admissionTestNode(now, "cell", 500, 1<<30, 1<<29, 0, 0))
	adapter := &capScorerAdapter{graph: graph}
	baseline := adapter.ScoreCapabilityFit("cell", "test", 0, 0)
	if baseline <= 0 {
		t.Fatal("boundary policy floors must be usable")
	}
	property := func(ram uint32, gpus uint16) bool {
		return adapter.ScoreCapabilityFit("cell", "test", float64(ram), int(gpus)) == baseline
	}
	if err := quick.Check(property, &quick.Config{MaxCount: 500}); err != nil {
		t.Fatal(err)
	}
}
