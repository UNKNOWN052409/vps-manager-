package evolution

import (
	"context"
	"fmt"
	"log"
	"math"
	"time"
)

// evolvePoliciesRuntime is the LOOP 9 policy path: propose reliability_weight,
// twin-gate, optional runtime apply, ledger for validate/rollback.
func (e *Engine) evolvePoliciesRuntime(ctx context.Context) {
	_ = ctx
	e.mu.RLock()
	rate := e.evolutionRate
	minObs := e.minObservations
	applier := e.applier
	pending := e.pendingValidate != nil
	e.mu.RUnlock()

	if pending {
		return
	}

	curRel := 0.25
	if applier != nil {
		if v, ok := applier.Get(ParamReliabilityWeight); ok {
			curRel = v
		}
	}

	var bestTrend float64
	var bestMetric string
	var bestKind GenomeKind
	var found bool
	var degrading bool

	for kind, genomes := range e.genomes.All() {
		if kind != GenomeExecution && kind != GenomeBandwidth && kind != GenomeStability {
			continue
		}
		for _, g := range genomes {
			snap := g.Snapshot()
			if snap.ObservationCount < minObs {
				continue
			}
			for _, ms := range snap.TopMetrics {
				badUp := ms.Metric == "latency_ms" || ms.Metric == "error_rate" ||
					ms.Metric == "crash_rate" || ms.Metric == "failure_rate" ||
					ms.Metric == "placement_failures" || ms.Metric == "congestion"
				if ms.Metric == "success" || ms.Metric == "success_rate" {
					if ms.TrendDesc == "decreasing" && ms.Trend < -0.1 {
						if !found || math.Abs(ms.Trend) > math.Abs(bestTrend) {
							bestTrend = ms.Trend
							bestMetric = ms.Metric
							bestKind = kind
							found = true
							degrading = true
						}
					}
					continue
				}
				if !badUp {
					continue
				}
				if ms.TrendDesc == "increasing" && ms.Trend > 0.1 {
					if !found || ms.Trend > bestTrend {
						bestTrend = ms.Trend
						bestMetric = ms.Metric
						bestKind = kind
						found = true
						degrading = true
					}
				} else if ms.TrendDesc == "decreasing" && ms.Trend < -0.1 {
					if !found || math.Abs(ms.Trend) > math.Abs(bestTrend) {
						bestTrend = ms.Trend
						bestMetric = ms.Metric
						bestKind = kind
						found = true
						degrading = false
					}
				}
			}
		}
	}

	if !found {
		return
	}

	var newRel float64
	var reason string
	if degrading {
		newRel = curRel + rate*0.15
		reason = fmt.Sprintf("automatic: %s/%s degrading (trend=%.4f), raise reliability_weight", bestKind, bestMetric, bestTrend)
	} else {
		newRel = curRel - rate*0.08
		reason = fmt.Sprintf("automatic: %s/%s improving (trend=%.4f), ease reliability_weight", bestKind, bestMetric, bestTrend)
	}
	if newRel < 0.05 {
		newRel = 0.05
	}
	if newRel > 0.50 {
		newRel = 0.50
	}
	if math.Abs(newRel-curRel) < 0.005 {
		return
	}

	change := PolicyChange{
		Kind:       bestKind,
		Policy:     "placement_policy",
		Parameter:  ParamReliabilityWeight,
		OldValue:   curRel,
		NewValue:   newRel,
		Confidence: 1.0 - math.Min(1.0, math.Abs(bestTrend)),
		Reason:     reason,
		Simulated:  e.twin != nil,
	}

	e.mu.Lock()
	e.proposedCount++
	e.mu.Unlock()

	twinScore := 0.0
	if e.twin != nil {
		feasible, score, _, err := e.twin.SimulateChange("policy_evolution", map[string]interface{}{
			"policy":    change.Policy,
			"parameter": change.Parameter,
			"old_value": change.OldValue,
			"new_value": change.NewValue,
		})
		twinScore = score
		if err != nil || !feasible {
			e.mu.Lock()
			e.skippedTwin++
			e.mu.Unlock()
			log.Printf("[Evolution] Skipping policy change %s: twin blocked (feasible=%v err=%v)", change.Parameter, feasible, err)
			if e.kernel != nil {
				e.kernel.PublishEvent("policy.proposed", e.id, map[string]interface{}{
					"parameter": change.Parameter,
					"old_value": change.OldValue,
					"new_value": change.NewValue,
					"reason":    change.Reason,
					"applied":   false,
					"skipped":   "twin",
				})
			}
			return
		}
	}

	if applier == nil {
		e.mu.Lock()
		e.skippedNoApplier++
		e.policyVersion++
		pv := e.policyVersion
		e.mu.Unlock()
		log.Printf("[Evolution] Policy proposed (advisory, no applier) #%d: %s -> %.3f (was %.3f) reason=%s",
			pv, change.Parameter, change.NewValue, change.OldValue, change.Reason)
		if e.kernel != nil {
			e.kernel.PublishEvent("policy.evolved", e.id, map[string]interface{}{
				"policy_version": pv,
				"parameter":      change.Parameter,
				"old_value":      change.OldValue,
				"new_value":      change.NewValue,
				"reason":         change.Reason,
				"applied":        false,
				"skipped":        "no_applier",
			})
		}
		return
	}

	prev, err := applier.Apply(change.Parameter, change.NewValue)
	if err != nil {
		log.Printf("[Evolution] Policy apply failed %s: %v", change.Parameter, err)
		if e.kernel != nil {
			e.kernel.PublishEvent("policy.apply_failed", e.id, map[string]interface{}{
				"parameter": change.Parameter,
				"error":     err.Error(),
			})
		}
		return
	}

	baseline := e.computePlacementScore()
	now := time.Now()
	rec := AppliedPolicy{
		Parameter: change.Parameter,
		OldValue:  prev,
		NewValue:  change.NewValue,
		AppliedAt: now,
		TwinScore: twinScore,
		Reason:    change.Reason,
	}

	e.mu.Lock()
	e.policyVersion++
	e.appliedRuntime++
	e.applied = append(e.applied, rec)
	if e.maxAppliedHistory > 0 && len(e.applied) > e.maxAppliedHistory {
		e.applied = e.applied[len(e.applied)-e.maxAppliedHistory:]
	}
	e.pendingValidate = &pendingValidation{
		Parameter:     change.Parameter,
		OldValue:      prev,
		NewValue:      change.NewValue,
		BaselineScore: baseline,
		AppliedAt:     now,
		Reason:        change.Reason,
	}
	e.obsSinceApply = 0
	e.baselineScore = baseline
	e.haveBaseline = true
	pv := e.policyVersion
	e.mu.Unlock()

	log.Printf("[Evolution] Policy applied_runtime #%d: %s -> %.3f (was %.3f) reason=%s baseline=%.4f",
		pv, change.Parameter, change.NewValue, prev, change.Reason, baseline)

	if e.kernel != nil {
		e.kernel.PublishEvent("policy.evolved", e.id, map[string]interface{}{
			"policy_version": pv,
			"parameter":      change.Parameter,
			"old_value":      prev,
			"new_value":      change.NewValue,
			"reason":         change.Reason,
			"applied":        true,
			"twin_score":     twinScore,
			"baseline_score": baseline,
		})
	}
}

// computePlacementScore returns a simple higher-is-better health score from genomes.
func (e *Engine) computePlacementScore() float64 {
	var latSum, latN, sucSum, sucN float64
	for kind, genomes := range e.genomes.All() {
		if kind != GenomeExecution && kind != GenomeBandwidth && kind != GenomeStability {
			continue
		}
		for _, g := range genomes {
			snap := g.Snapshot()
			for _, ms := range snap.TopMetrics {
				switch ms.Metric {
				case "latency_ms":
					latSum += ms.Mean
					latN++
				case "success", "success_rate":
					sucSum += ms.Mean
					sucN++
				case "error_rate", "crash_rate", "failure_rate":
					sucSum += math.Max(0, 1.0-ms.Mean)
					sucN++
				}
			}
		}
	}
	score := 0.5
	if sucN > 0 {
		avg := sucSum / sucN
		if avg > 1.0 {
			avg = avg / 100.0
		}
		score = 0.3 + 0.7*math.Max(0, math.Min(1, avg))
	}
	if latN > 0 {
		avgLat := latSum / latN
		latFactor := 1.0 - math.Min(1.0, avgLat/500.0)
		score = score*0.6 + latFactor*0.4
	}
	return score
}

// validateAppliedPolicies checks the last runtime apply after enough observations.
func (e *Engine) validateAppliedPolicies() {
	e.mu.RLock()
	pending := e.pendingValidate
	window := e.validateWindow
	eps := e.scoreEpsilon
	obs := e.obsSinceApply
	applier := e.applier
	e.mu.RUnlock()

	if pending == nil || applier == nil {
		return
	}
	if obs < int64(window) {
		return
	}

	current := e.computePlacementScore()
	baseline := pending.BaselineScore
	worsened := false
	if baseline > 0 {
		worsened = current < baseline*(1.0-eps)
	} else {
		worsened = current+eps < baseline
	}

	if !worsened {
		e.mu.Lock()
		e.pendingValidate = nil
		e.mu.Unlock()
		log.Printf("[Evolution] Policy validate OK: %s=%.3f score %.4f >= baseline %.4f",
			pending.Parameter, pending.NewValue, current, baseline)
		if e.kernel != nil {
			e.kernel.PublishEvent("policy.validated", e.id, map[string]interface{}{
				"parameter":      pending.Parameter,
				"value":          pending.NewValue,
				"score":          current,
				"baseline_score": baseline,
				"rolled_back":    false,
			})
		}
		return
	}

	_, err := applier.Apply(pending.Parameter, pending.OldValue)
	if err != nil {
		log.Printf("[Evolution] Policy rollback failed %s: %v", pending.Parameter, err)
		return
	}

	e.mu.Lock()
	e.rolledBackCount++
	for i := len(e.applied) - 1; i >= 0; i-- {
		if e.applied[i].Parameter == pending.Parameter &&
			e.applied[i].NewValue == pending.NewValue &&
			!e.applied[i].RolledBack {
			e.applied[i].RolledBack = true
			break
		}
	}
	e.pendingValidate = nil
	rb := e.rolledBackCount
	e.mu.Unlock()

	log.Printf("[Evolution] Policy rolled_back #%d: %s %.3f -> %.3f (score %.4f < baseline %.4f)",
		rb, pending.Parameter, pending.NewValue, pending.OldValue, current, baseline)

	if e.kernel != nil {
		e.kernel.PublishEvent("policy.rolled_back", e.id, map[string]interface{}{
			"parameter":      pending.Parameter,
			"from_value":     pending.NewValue,
			"to_value":       pending.OldValue,
			"score":          current,
			"baseline_score": baseline,
			"reason":         pending.Reason,
		})
	}
}
