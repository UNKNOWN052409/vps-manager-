package main

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/omega-vps/nexus/internal/capability"
	"github.com/omega-vps/nexus/internal/execintelligence"
	"github.com/omega-vps/nexus/internal/fleet"
)

// These are admission policy floors, not inferred workload demand or reservations.
const (
	plannerMinCPUCores        = 0.5
	plannerMinAvailableRAMGiB = 0.5
)

type plannerAdmissionPolicy struct {
	requirements capability.WorkloadRequirements
	requiresGPU  bool
	minVRAMGB    float64
}

// Budget maxima cannot establish minima. GPU demand comes only from this request.
func newPlannerAdmissionPolicy(goal string, requiresGPU bool, minVRAMGB float64) (plannerAdmissionPolicy, error) {
	if math.IsNaN(minVRAMGB) || math.IsInf(minVRAMGB, 0) || minVRAMGB < 0 {
		return plannerAdmissionPolicy{}, fmt.Errorf("invalid requested minimum VRAM")
	}
	policy := plannerAdmissionPolicy{
		requirements: capability.WorkloadRequirements{
			Label: goal,
			Requirements: []capability.Requirement{
				{Capability: capability.CapCPUCores, MinValue: plannerMinCPUCores, IdealValue: 4, Weight: 0.5},
				{Capability: capability.CapRAMGB, MinValue: plannerMinAvailableRAMGiB, IdealValue: 4, Weight: 0.5},
			},
		},
		requiresGPU: requiresGPU || minVRAMGB > 0,
		minVRAMGB:   minVRAMGB,
	}
	if policy.requiresGPU {
		policy.requirements.Requirements = append(policy.requirements.Requirements, capability.Requirement{
			Capability: capability.CapGPUCount, MinValue: 1, IdealValue: 1,
		})
	}
	if minVRAMGB > 0 {
		policy.requirements.Requirements = append(policy.requirements.Requirements, capability.Requirement{
			Capability: capability.CapVRAMGB, MinValue: minVRAMGB, IdealValue: minVRAMGB,
		})
	}
	return policy, nil
}

func (p plannerAdmissionPolicy) eligibleCells(graph *capability.Graph, now time.Time) map[string]bool {
	eligible := make(map[string]bool)
	if graph == nil {
		return eligible
	}
	for _, candidate := range graph.FindCandidatesAt(p.requirements, now) {
		eligible[candidate.NodeID] = true
	}
	return eligible
}

// checkNode rechecks the current fleet snapshot; graph scores cannot rescue an
// absent/expired typed bound, a known zero below a positive floor, or a dead node.
func (p plannerAdmissionPolicy) checkNode(node *fleet.Node, now time.Time) error {
	if node == nil || node.Status != fleet.StatusAlive || !capability.ObservationFresh(node.LastSeen, now) {
		return fmt.Errorf("selected cell is absent, inactive, or expired")
	}
	if err := capability.CheckResourceRequirements(node.Offering.Capacity, plannerMinCPUCores, plannerMinAvailableRAMGiB, now); err != nil {
		return fmt.Errorf("selected cell policy floors: %w", err)
	}
	if p.requiresGPU {
		offering := node.Offering
		if (offering.Type != fleet.OfferingGPU && offering.Type != fleet.OfferingFull) || offering.GPUs < 1 {
			return fmt.Errorf("selected cell lacks the requested GPU")
		}
		if math.IsNaN(offering.VRAMGB) || math.IsInf(offering.VRAMGB, 0) || offering.VRAMGB < p.minVRAMGB {
			return fmt.Errorf("selected cell VRAM is invalid or insufficient")
		}
	}
	return nil
}

func plannerSelectedCell(plan *execintelligence.Plan, planErr error) (string, error) {
	if planErr != nil {
		return "", fmt.Errorf("planning failed; execution not dispatched: %w", planErr)
	}
	if plan == nil {
		return "", fmt.Errorf("planning returned no plan; execution not dispatched")
	}
	id := strings.TrimSpace(plan.SelectedCellID)
	if id == "" || strings.EqualFold(id, "auto") || id != plan.SelectedCellID {
		return "", fmt.Errorf("planning did not select a concrete cell; execution not dispatched")
	}
	return id, nil
}

// dispatchAdmittedPlan has no fleet enumeration or fallback. A rejected admission
// returns no node IDs and cannot invoke the dispatcher. Accepted IDs identify the
// one current snapshot checked here, not an atomic capacity reservation.
func dispatchAdmittedPlan(plan *execintelligence.Plan, planErr error, request execintelligence.Request, graph *capability.Graph, getNode func(string) *fleet.Node, now time.Time, dispatch func([]string) (string, error)) (string, []string, error) {
	id, err := plannerSelectedCell(plan, planErr)
	if err != nil {
		return "", nil, err
	}
	if plan.WorkloadID != request.WorkloadID {
		return "", nil, fmt.Errorf("plan belongs to another workload; execution not dispatched")
	}
	policy, err := newPlannerAdmissionPolicy(request.WorkloadType, request.RequiresGPU, request.MinVRAMGB)
	if err != nil {
		return "", nil, err
	}
	if !policy.eligibleCells(graph, now)[id] {
		return "", nil, fmt.Errorf("selected cell no longer satisfies request admission")
	}
	if getNode == nil || dispatch == nil {
		return "", nil, fmt.Errorf("admission or dispatch dependency unavailable")
	}
	node := getNode(id)
	if node == nil || node.ID != id {
		return "", nil, fmt.Errorf("selected cell snapshot missing or mismatched")
	}
	if err := policy.checkNode(node, now); err != nil {
		return "", nil, err
	}
	nodeIDs := []string{id}
	output, err := dispatch(nodeIDs)
	return output, nodeIDs, err
}
