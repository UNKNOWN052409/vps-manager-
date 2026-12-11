package planner

import (
	"context"
	"math"
	"testing"
	"testing/quick"

	"github.com/omega-vps/nexus/internal/intent"
)

func TestPlannerHardZeroCannotUseFallbackOrOtherWeights(t *testing.T) {
	for _, invalid := range []float64{0, -1, math.NaN(), math.Inf(1), math.Inf(-1), 1.01} {
		cfg := DefaultConfig()
		cfg.ScoreWeights = ScoreWeights{CostEfficiency: 1}
		cfg.AllowFallbackToAnyCell = true
		p, err := NewWithConfig(cfg, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		p.SetCapabilityScorer(&testCapScorer{scores: map[string]float64{"n": invalid}})
		got, err := p.Plan(context.Background(), []CellInfo{{ID: "n", CostPerHour: .001}}, &intent.Intent{ID: "hard"}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if got.Status != "rejected" || !got.HardEligibilityFailure || got.ExecutionPlan != nil || len(got.EligibleCellIDs) != 0 {
			t.Fatalf("invalid capability was rescued: %+v", got)
		}
		if len(got.Candidates) != 1 || got.Candidates[0].Eligible || got.Candidates[0].Accepted || got.Candidates[0].FinalScore != 0 {
			t.Fatalf("ineligible diagnostics wrong: %+v", got.Candidates)
		}
	}
}

func TestPlannerEligiblePoolIndependentOfDisplayLimit(t *testing.T) {
	cfg := DefaultConfig()
	cfg.MaxCandidates = 1
	p, err := NewWithConfig(cfg, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	p.SetCapabilityScorer(&testCapScorer{scores: map[string]float64{"bad": 0, "good": .5, "other": .4}})
	got, err := p.Plan(context.Background(), []CellInfo{{ID: "bad"}, {ID: "good"}, {ID: "other"}}, &intent.Intent{ID: "pool"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "solved" || got.HardEligibilityFailure || len(got.EligibleCellIDs) != 2 || len(got.Candidates) != 1 {
		t.Fatalf("pool/display contract wrong: %+v", got)
	}
	for _, id := range got.EligibleCellIDs {
		if id == "bad" {
			t.Fatal("hard ineligible node in fallback pool")
		}
	}
	for _, step := range got.ExecutionPlan.Steps {
		if step.CellID == "bad" || step.CellID == "" {
			t.Fatalf("invalid assignment: %+v", step)
		}
	}
}

func TestPlannerRejectsNonfiniteWeights(t *testing.T) {
	for _, value := range []float64{math.NaN(), math.Inf(1), math.Inf(-1), -1} {
		if (ScoreWeights{CapabilityFit: value, CostEfficiency: 1}).Validate() == nil {
			t.Fatal("invalid weight accepted")
		}
	}
}

func TestPlannerHardEligibilityDominatesRankingProperty(t *testing.T) {
	property := func(cost, reliabilityWeight uint8) bool {
		cfg := DefaultConfig()
		weight := float64(reliabilityWeight) / 255
		cfg.ScoreWeights = ScoreWeights{CostEfficiency: 1 - weight, Reliability: weight}
		p, err := NewWithConfig(cfg, nil, nil)
		if err != nil {
			return false
		}
		p.SetCapabilityScorer(&testCapScorer{scores: map[string]float64{"n": 0}})
		got, err := p.Plan(context.Background(), []CellInfo{{ID: "n", CostPerHour: float64(cost) / 255}}, &intent.Intent{ID: "property"}, nil)
		return err == nil && got.Status == "rejected" && got.ExecutionPlan == nil && got.HardEligibilityFailure
	}
	if err := quick.Check(property, &quick.Config{MaxCount: 300}); err != nil {
		t.Fatal(err)
	}
}
