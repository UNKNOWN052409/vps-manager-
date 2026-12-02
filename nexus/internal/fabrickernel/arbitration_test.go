package fabrickernel

import "testing"

func TestPolicyArbiterSelectsWeightedWinner(t *testing.T) {
	a := NewPolicyArbiter()
	decision := a.Arbitrate(ArbitrationRequest{
		Intent: "place workload",
		Mode:   ModeAuto,
		Proposals: []Proposal{
			{ID: "fast", Engine: "execution", Action: "run-fast", Risk: 0.10, Scores: map[PolicyObjective]float64{ObjectiveSafety: 0.7, ObjectiveReliability: 0.7, ObjectivePerformance: 1.0, ObjectiveCost: 0.5}},
			{ID: "safe", Engine: "execution", Action: "run-safe", Risk: 0.02, Scores: map[PolicyObjective]float64{ObjectiveSafety: 1.0, ObjectiveReliability: 0.9, ObjectivePerformance: 0.6, ObjectiveCost: 0.7}},
		},
	})
	if decision.Winner == nil || decision.Winner.ID != "safe" {
		t.Fatalf("expected safe winner, got %+v", decision.Winner)
	}
	if len(decision.Scores) != 2 {
		t.Fatalf("scores=%+v", decision.Scores)
	}
}

func TestPolicyArbiterVetoesUnsafeProposal(t *testing.T) {
	a := NewPolicyArbiter()
	decision := a.Arbitrate(ArbitrationRequest{Proposals: []Proposal{
		{ID: "danger", Risk: 0.95, Scores: map[PolicyObjective]float64{ObjectivePerformance: 1}},
		{ID: "ok", Risk: 0.1, Scores: map[PolicyObjective]float64{ObjectiveSafety: 0.9}},
	}})
	if decision.Winner == nil || decision.Winner.ID != "ok" {
		t.Fatalf("expected ok winner, got %+v", decision.Winner)
	}
	if len(decision.Denied) != 1 || decision.Denied[0].ID != "danger" {
		t.Fatalf("expected danger denied, got %+v", decision.Denied)
	}
}

func TestPolicyArbiterRequiresApprovalInAutoMode(t *testing.T) {
	a := NewPolicyArbiter()
	decision := a.Arbitrate(ArbitrationRequest{Mode: ModeAuto, Proposals: []Proposal{
		{ID: "needs-human", RequiresApproval: true, Scores: map[PolicyObjective]float64{ObjectiveSafety: 1}},
	}})
	if decision.Winner != nil {
		t.Fatalf("approval-gated proposal should not win auto mode")
	}
	if len(decision.Denied) != 1 {
		t.Fatalf("expected denied proposal")
	}
}

func TestPolicyArbiterAllowsApprovalInRecommendMode(t *testing.T) {
	a := NewPolicyArbiter()
	decision := a.Arbitrate(ArbitrationRequest{Mode: ModeRecommend, Proposals: []Proposal{
		{ID: "needs-human", RequiresApproval: true, Scores: map[PolicyObjective]float64{ObjectiveSafety: 1}},
	}})
	if decision.Winner == nil || decision.Winner.ID != "needs-human" {
		t.Fatalf("recommend mode should surface approval-gated winner")
	}
}
