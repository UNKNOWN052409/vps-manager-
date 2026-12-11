package fabrickernel

import (
	"sort"
	"time"
)

// PolicyObjective names a global objective used by the Kernel arbiter.
type PolicyObjective string

const (
	ObjectiveSafety      PolicyObjective = "safety"
	ObjectiveReliability PolicyObjective = "reliability"
	ObjectivePerformance PolicyObjective = "performance"
	ObjectiveCost        PolicyObjective = "cost"
)

// ArbitrationMode controls whether approval-gated actions may win.
type ArbitrationMode string

const (
	ModeAuto      ArbitrationMode = "auto"
	ModeRecommend ArbitrationMode = "recommend"
)

// Proposal is an engine's suggested action.
type Proposal struct {
	ID               string                      `json:"id"`
	Engine           string                      `json:"engine"`
	Action           string                      `json:"action"`
	Scores           map[PolicyObjective]float64 `json:"scores"`
	Risk             float64                     `json:"risk"`
	RequiresApproval bool                        `json:"requires_approval"`
	Reason           string                      `json:"reason,omitempty"`
}

// ArbitrationRequest asks the Kernel to pick the safest/best action.
type ArbitrationRequest struct {
	Intent    string                      `json:"intent"`
	Mode      ArbitrationMode             `json:"mode"`
	Weights   map[PolicyObjective]float64 `json:"weights,omitempty"`
	Proposals []Proposal                  `json:"proposals"`
}

// ArbitrationDecision is the explainable policy output.
type ArbitrationDecision struct {
	Intent    string             `json:"intent"`
	Mode      ArbitrationMode    `json:"mode"`
	Winner    *Proposal          `json:"winner,omitempty"`
	Denied    []Proposal         `json:"denied,omitempty"`
	Scores    map[string]float64 `json:"scores"`
	Rationale []string           `json:"rationale"`
	CreatedAt time.Time          `json:"created_at"`
}

// PolicyArbiter resolves cross-engine tradeoffs deterministically.
type PolicyArbiter struct {
	DefaultWeights map[PolicyObjective]float64 `json:"default_weights"`
	SafetyVetoRisk float64                     `json:"safety_veto_risk"`
}

// NewPolicyArbiter returns Fabric's offline deterministic policy arbiter.
func NewPolicyArbiter() *PolicyArbiter {
	return &PolicyArbiter{
		DefaultWeights: map[PolicyObjective]float64{
			ObjectiveSafety:      0.45,
			ObjectiveReliability: 0.25,
			ObjectivePerformance: 0.20,
			ObjectiveCost:        0.10,
		},
		SafetyVetoRisk: 0.85,
	}
}

// Arbitrate picks a winner without network calls or opaque model decisions.
func (a *PolicyArbiter) Arbitrate(req ArbitrationRequest) ArbitrationDecision {
	if req.Mode == "" {
		req.Mode = ModeAuto
	}
	weights := a.weights(req.Weights)
	decision := ArbitrationDecision{Intent: req.Intent, Mode: req.Mode, Scores: map[string]float64{}, CreatedAt: time.Now()}
	if len(req.Proposals) == 0 {
		decision.Rationale = append(decision.Rationale, "no proposals supplied")
		return decision
	}

	var candidates []Proposal
	for _, p := range req.Proposals {
		if p.ID == "" {
			p.ID = p.Engine + ":" + p.Action
		}
		if p.Risk >= a.SafetyVetoRisk {
			decision.Denied = append(decision.Denied, p)
			decision.Rationale = append(decision.Rationale, p.ID+" denied by safety risk veto")
			continue
		}
		if req.Mode == ModeAuto && p.RequiresApproval {
			decision.Denied = append(decision.Denied, p)
			decision.Rationale = append(decision.Rationale, p.ID+" denied because approval is required in auto mode")
			continue
		}
		candidates = append(candidates, p)
	}
	if len(candidates) == 0 {
		decision.Rationale = append(decision.Rationale, "all proposals denied by policy")
		return decision
	}

	sort.SliceStable(candidates, func(i, j int) bool {
		ai := scoreProposal(candidates[i], weights)
		aj := scoreProposal(candidates[j], weights)
		if ai == aj {
			return candidates[i].ID < candidates[j].ID
		}
		return ai > aj
	})
	for _, p := range candidates {
		decision.Scores[p.ID] = scoreProposal(p, weights)
	}
	winner := candidates[0]
	decision.Winner = &winner
	decision.Rationale = append(decision.Rationale, winner.ID+" selected by weighted Fabric policy")
	return decision
}

func (a *PolicyArbiter) weights(override map[PolicyObjective]float64) map[PolicyObjective]float64 {
	out := make(map[PolicyObjective]float64, len(a.DefaultWeights))
	for k, v := range a.DefaultWeights {
		out[k] = v
	}
	for k, v := range override {
		if v > 0 {
			out[k] = v
		}
	}
	return normalizeWeights(out)
}

func normalizeWeights(weights map[PolicyObjective]float64) map[PolicyObjective]float64 {
	total := 0.0
	for _, v := range weights {
		if v > 0 {
			total += v
		}
	}
	if total == 0 {
		return weights
	}
	for k, v := range weights {
		if v <= 0 {
			weights[k] = 0
			continue
		}
		weights[k] = v / total
	}
	return weights
}

func scoreProposal(p Proposal, weights map[PolicyObjective]float64) float64 {
	score := 0.0
	for objective, weight := range weights {
		score += clampScore(p.Scores[objective]) * weight
	}
	return clampScore(score * (1 - clampScore(p.Risk)*0.35))
}

func clampScore(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}
