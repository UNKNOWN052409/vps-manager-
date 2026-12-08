package evolution

import (
	"context"
	"fmt"
	"testing"

	"github.com/omega-vps/nexus/internal/cognitive"
	"github.com/omega-vps/nexus/internal/digitaltwin"
)

// cogReliabilityApplier adapts cognitive.Scheduler to PolicyApplier.
type cogReliabilityApplier struct {
	s *cognitive.Scheduler
}

func (a cogReliabilityApplier) Apply(parameter string, value float64) (float64, error) {
	if parameter != ParamReliabilityWeight {
		return 0, fmt.Errorf("unsupported parameter: %s", parameter)
	}
	if a.s == nil {
		return 0, fmt.Errorf("nil scheduler")
	}
	prev := a.s.ReliabilityWeight()
	a.s.SetReliabilityWeight(value)
	return prev, nil
}

func (a cogReliabilityApplier) Get(parameter string) (float64, bool) {
	if parameter != ParamReliabilityWeight || a.s == nil {
		return 0, false
	}
	return a.s.ReliabilityWeight(), true
}

func equalCells(a, b string) []cognitive.CellView {
	mk := func(id string, uptime float64) cognitive.CellView {
		return cognitive.CellView{
			ID:             id,
			Provider:       "test",
			Region:         "local",
			CPUAvailable:   0.80,
			RAMAvailableGB: 16,
			CostPerHour:    0.20,
			UptimePct:      uptime,
			WorkloadScore:  0.80,
		}
	}
	return []cognitive.CellView{mk(a, 99.0), mk(b, 70.0)}
}

func TestPolicyApplier_ApplyMutatesScheduler(t *testing.T) {
	sched := cognitive.NewScheduler()
	before := sched.ReliabilityWeight()
	app := cogReliabilityApplier{s: sched}
	prev, err := app.Apply(ParamReliabilityWeight, 0.40)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if prev != before {
		t.Fatalf("prev=%.3f want %.3f", prev, before)
	}
	got := sched.ReliabilityWeight()
	if got < 0.39 || got > 0.41 {
		t.Fatalf("reliability_weight=%.4f want ~0.40", got)
	}
	// After explicit set, weights sum to the new total (no automatic renormalization).
	// The test just verifies the set took effect.
	w := sched.SnapshotWeights()
	if w["reliability_weight"] < 0.39 || w["reliability_weight"] > 0.41 {
		t.Fatalf("reliability_weight in snapshot=%.4f want ~0.40", w["reliability_weight"])
	}
}

func TestEvolvePolicies_AppliesAllowlistedParam(t *testing.T) {
	sched := cognitive.NewScheduler()
	before := sched.ReliabilityWeight()
	e := New("test-apply", seedTwin(), newKernelBridge())
	e.registerDefaultGenomes()
	e.SetMinObservations(1)
	e.SetPolicyApplier(cogReliabilityApplier{s: sched})

	for i := 0; i < 20; i++ {
		e.ObserveMetric("execution_cognition", "latency_ms", float64(50+i*10), nil)
	}
	e.TickPolicies(context.Background())

	applied := e.LastApplied()
	if len(applied) == 0 {
		t.Fatal("expected runtime apply ledger entry")
	}
	if applied[0].Parameter != ParamReliabilityWeight {
		t.Fatalf("param=%s", applied[0].Parameter)
	}
	after := sched.ReliabilityWeight()
	if after <= before {
		t.Fatalf("weight did not increase: before=%.4f after=%.4f", before, after)
	}
	st := e.Status()
	if st["applied_runtime"].(int64) < 1 {
		t.Fatalf("applied_runtime=%v", st["applied_runtime"])
	}
}

func TestEvolvePolicies_NoApplierStillAdvisory(t *testing.T) {
	sched := cognitive.NewScheduler()
	before := sched.ReliabilityWeight()
	e := New("test-advisory", seedTwin(), newKernelBridge())
	e.registerDefaultGenomes()
	e.SetMinObservations(1)
	for i := 0; i < 20; i++ {
		e.ObserveMetric("execution_cognition", "latency_ms", float64(50+i*10), nil)
	}
	e.TickPolicies(context.Background())
	if len(e.LastApplied()) != 0 {
		t.Fatal("advisory mode must not write apply ledger")
	}
	if sched.ReliabilityWeight() != before {
		t.Fatalf("scheduler mutated without applier: %.4f", sched.ReliabilityWeight())
	}
	if e.policyVersion < 1 {
		t.Fatalf("policyVersion=%d want >=1 (advisory proposal)", e.policyVersion)
	}
	st := e.Status()
	if st["skipped_no_applier"].(int64) < 1 {
		t.Fatalf("skipped_no_applier=%v", st["skipped_no_applier"])
	}
}

func TestEvolvePolicies_TwinBlocksNoApply(t *testing.T) {
	sched := cognitive.NewScheduler()
	before := sched.ReliabilityWeight()
	twin := seedTwin()
	twin.SimulateChange("placement", map[string]interface{}{
		"workload_id": "wl-overload-1",
		"node_id":     "node-1",
		"cpu_req":     20.0,
		"ram_req":     96000,
		"cpu_cores":   16,
		"ram_mb":      64000,
		"disk_mb":     100000,
	})
	twin.SimulateChange("placement", map[string]interface{}{
		"workload_id": "wl-overload-2",
		"node_id":     "node-2",
		"cpu_req":     48.0,
		"ram_req":     256000,
		"cpu_cores":   32,
		"ram_mb":      128000,
		"disk_mb":     200000,
	})
	// Verify overload was detected by the twin
	if !twin.OverloadDetected() {
		t.Fatal("twin should have detected overload from placement simulations")
	}
	// Rejected placements are hypothetical and must leave live utilization healthy.
	if feasible, _, issues, err := twin.SimulateChange("policy_evolution", nil); err != nil || !feasible {
		t.Fatalf("placement simulations changed live utilization: feasible=%t issues=%v err=%v", feasible, issues, err)
	}
	// The policy gate uses measured load, so mirror an actually overloaded node.
	twin.UpdateNodeFromReal(digitaltwin.TwinNode{
		ID:       "node-1",
		CPUCores: 16,
		RAMMB:    64000,
		DiskMB:   1000000,
		CPULoad:  0.9,
		RAMUsed:  0.9,
	})
	e := New("test-twin-block", twin, newKernelBridge())
	e.registerDefaultGenomes()
	e.SetMinObservations(1)
	e.SetPolicyApplier(cogReliabilityApplier{s: sched})
	for i := 0; i < 20; i++ {
		e.ObserveMetric("execution_cognition", "latency_ms", float64(50+i*10), nil)
	}
	e.TickPolicies(context.Background())
	if len(e.LastApplied()) != 0 {
		t.Fatal("twin block must not apply")
	}
	if sched.ReliabilityWeight() != before {
		t.Fatalf("weight changed under twin block: %.4f", sched.ReliabilityWeight())
	}
	if st := e.Status(); st["skipped_twin"].(int64) != 1 {
		t.Fatalf("skipped_twin=%v want 1", st["skipped_twin"])
	}
}

func TestRollback_WhenScoreWorsens(t *testing.T) {
	sched := cognitive.NewScheduler()
	before := sched.ReliabilityWeight()
	e := New("test-rollback", seedTwin(), newKernelBridge())
	e.registerDefaultGenomes()
	e.SetMinObservations(1)
	e.SetValidateWindow(5)
	e.SetScoreEpsilon(0.01)
	e.SetPolicyApplier(cogReliabilityApplier{s: sched})

	for i := 0; i < 15; i++ {
		e.ObserveMetric("execution_cognition", "latency_ms", float64(20+i), nil)
	}
	e.TickPolicies(context.Background())
	if len(e.LastApplied()) == 0 {
		t.Fatal("expected apply before rollback test")
	}
	middle := sched.ReliabilityWeight()
	if middle <= before {
		t.Fatalf("expected raise before rollback, before=%.4f mid=%.4f", before, middle)
	}

	for i := 0; i < 12; i++ {
		e.ObserveMetric("execution_cognition", "latency_ms", float64(400+i*20), nil)
	}
	e.validateAppliedPolicies()

	after := sched.ReliabilityWeight()
	if after > before+0.02 {
		t.Fatalf("expected rollback near %.4f, got %.4f (mid was %.4f)", before, after, middle)
	}
	st := e.Status()
	if st["rolled_back_count"].(int64) < 1 {
		t.Fatalf("rolled_back_count=%v", st["rolled_back_count"])
	}
	ledger := e.LastApplied()
	if !ledger[len(ledger)-1].RolledBack {
		t.Fatal("ledger entry not marked RolledBack")
	}
}

func TestClosedLoop_EvolutionChangesNextPlan(t *testing.T) {
	sched := cognitive.NewScheduler()
	cells := equalCells("cell-hi", "cell-lo")
	c := cognitive.Constraints{MaxCostUSD: 10.0, WorkloadType: "run"}

	plans1 := sched.Plan("wl-evo-1", c, cells)
	if len(plans1) < 2 {
		t.Fatalf("plans=%d", len(plans1))
	}
	gap1 := plans1[0].Score - plans1[1].Score

	e := New("test-closed-loop", seedTwin(), newKernelBridge())
	e.registerDefaultGenomes()
	e.SetMinObservations(1)
	e.SetPolicyApplier(cogReliabilityApplier{s: sched})
	for i := 0; i < 20; i++ {
		e.ObserveMetric("execution_cognition", "latency_ms", float64(50+i*12), nil)
	}
	e.TickPolicies(context.Background())
	if len(e.LastApplied()) == 0 {
		t.Fatal("expected evolution apply")
	}
	if sched.ReliabilityWeight() <= 0.25 {
		t.Fatalf("expected raised reliability weight, got %.4f", sched.ReliabilityWeight())
	}

	plans2 := sched.Plan("wl-evo-2", c, cells)
	if len(plans2) < 2 {
		t.Fatalf("plans2=%d", len(plans2))
	}
	if plans2[0].CellID != "cell-hi" {
		t.Fatalf("expected cell-hi first after evolution, got %s", plans2[0].CellID)
	}
	gap2 := plans2[0].Score - plans2[1].Score
	if gap2 <= gap1 {
		t.Fatalf("expected larger score gap after raising reliability weight: before=%.4f after=%.4f", gap1, gap2)
	}
}
