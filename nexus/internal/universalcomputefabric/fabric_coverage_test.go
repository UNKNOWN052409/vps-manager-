package universalcomputefabric

import (
	"context"
	"testing"

	"github.com/omega-vps/nexus/internal/fleet"
	"github.com/omega-vps/nexus/internal/hypervisor"
)

// ── Plan with "spread" strategy ──

func TestPlanSpreadStrategy(t *testing.T) {
	cp := NewCellPool()
	cp.AddOrUpdate("c1", "vps", "us-east", fleet.OfferingCPU, 2, 4, 50, 100, 0.5)
	cp.AddOrUpdate("c2", "vps", "us-east", fleet.OfferingCPU, 4, 8, 100, 200, 1.0)
	cp.AddOrUpdate("c3", "vps", "us-east", fleet.OfferingCPU, 8, 16, 200, 400, 2.0)

	pp := NewPlacementPlanner(cp)
	plan := pp.Plan("wl-1", "batch", &WorkloadRequirements{
		Replicas: 2,
		Strategy: "spread",
	})
	if len(plan.TargetCells) != 2 {
		t.Errorf("expected 2 target cells for spread, got %d", len(plan.TargetCells))
	}
}

// ── Plan with "pack" strategy ──

func TestPlanPackStrategy(t *testing.T) {
	cp := NewCellPool()
	cp.AddOrUpdate("c1", "vps", "us-east", fleet.OfferingCPU, 2, 4, 50, 100, 0.5)
	cp.AddOrUpdate("c2", "vps", "us-east", fleet.OfferingCPU, 8, 16, 200, 400, 2.0)

	pp := NewPlacementPlanner(cp)
	plan := pp.Plan("wl-2", "batch", &WorkloadRequirements{
		Replicas: 1,
		Strategy: "pack",
	})
	if len(plan.TargetCells) == 0 {
		t.Error("expected at least 1 target cell for pack")
	}
}

// ── Plan with "any" strategy (default) ──

func TestPlanAnyStrategy(t *testing.T) {
	cp := NewCellPool()
	cp.AddOrUpdate("c1", "vps", "us-east", fleet.OfferingCPU, 2, 4, 50, 100, 0.5)

	pp := NewPlacementPlanner(cp)
	plan := pp.Plan("wl-3", "batch", &WorkloadRequirements{
		Replicas: 1,
		Strategy: "any",
	})
	if len(plan.TargetCells) != 1 {
		t.Errorf("expected 1 target cell for any, got %d", len(plan.TargetCells))
	}
}

// ── Plan with constraints ──

func TestPlanWithConstraints(t *testing.T) {
	cp := NewCellPool()
	cp.AddOrUpdate("c1", "vps", "us-east", fleet.OfferingCPU, 2, 4, 50, 100, 0.5)
	cp.AddOrUpdate("c2", "edge", "eu-west", fleet.OfferingGPU, 8, 16, 200, 400, 2.0)

	pp := NewPlacementPlanner(cp)
	plan := pp.Plan("wl-4", "batch", &WorkloadRequirements{
		Replicas:    1,
		Strategy:    "single",
		Constraints: map[string]string{"provider": "edge"},
	})
	if len(plan.TargetCells) != 1 {
		t.Errorf("expected 1 target cell matching constraint, got %d", len(plan.TargetCells))
	}
}

// ── Plan with resources filter ──

func TestPlanWithResourceFilter(t *testing.T) {
	cp := NewCellPool()
	cp.AddOrUpdate("c1", "vps", "us-east", fleet.OfferingCPU, 2, 4, 50, 100, 0.5)
	cp.AddOrUpdate("c2", "vps", "us-east", fleet.OfferingCPU, 8, 16, 200, 400, 2.0)

	pp := NewPlacementPlanner(cp)
	plan := pp.Plan("wl-5", "batch", &WorkloadRequirements{
		MinCPUCores: 4,
		MinRAMGB:    8,
		MaxCPUUsage: 99,
		Replicas:    1,
		Strategy:    "single",
	})
	if len(plan.TargetCells) != 1 {
		t.Errorf("expected 1 cell meeting resource requirements, got %d", len(plan.TargetCells))
	}
	if plan.TargetCells[0] != "c2" {
		t.Errorf("expected c2 (8 cores), got %s", plan.TargetCells[0])
	}
}

// ── matchesConstraints with tag: prefix ──

func TestMatchesConstraintsTagPrefixUnique(t *testing.T) {
	cp := NewCellPool()
	cp.AddOrUpdate("cell-gpu-01", "vps", "us-east", fleet.OfferingGPU, 8, 16, 200, 400, 2.0)

	cell := cp.Get("cell-gpu-01")
	if cell == nil {
		t.Fatal("cell should exist")
	}

	// tag: constraint should match cell ID containing the tag
	if !matchesConstraints(cell, map[string]string{"tag:gpu": ""}) {
		t.Error("tag:gpu should match cell-gpu-01")
	}
}

// ── matchesConstraints with unknown key ──

func TestMatchesConstraintsUnknownKeyUnique(t *testing.T) {
	cp := NewCellPool()
	cp.AddOrUpdate("c1", "vps", "us-east", fleet.OfferingCPU, 2, 4, 50, 100, 0.5)

	cell := cp.Get("c1")
	if cell == nil {
		t.Fatal("cell should exist")
	}

	// Unknown key with non-tag prefix — should match (default case falls through)
	// The function only rejects known constraint keys
	if !matchesConstraints(cell, map[string]string{"unknown": "value"}) {
		t.Error("unknown key should match (no rejection for unknown keys)")
	}
}

// ── matchesConstraints with min_cores ──

func TestMatchesConstraintsMinCores(t *testing.T) {
	cp := NewCellPool()
	cp.AddOrUpdate("c1", "vps", "us-east", fleet.OfferingCPU, 2, 4, 50, 100, 0.5)
	cp.AddOrUpdate("c2", "vps", "us-east", fleet.OfferingCPU, 8, 16, 200, 400, 2.0)

	cell2 := cp.Get("c2")
	if cell2 == nil {
		t.Fatal("cell should exist")
	}

	if !matchesConstraints(cell2, map[string]string{"min_cores": "4"}) {
		t.Error("c2 with 8 cores should satisfy min_cores=4")
	}
	if matchesConstraints(cell2, map[string]string{"min_cores": "16"}) {
		t.Error("c2 with 8 cores should not satisfy min_cores=16")
	}
}

// ── parseInt remaining branches ──

func TestParseIntPlusSign(t *testing.T) {
	if got := parseInt("+42", 0); got != 42 {
		t.Errorf("parseInt('+42') = %d, want 42", got)
	}
}

// ── HealthCheck with mixed cells ──

func TestHealthCheckMixedStates(t *testing.T) {
	cp := NewCellPool()
	cp.AddOrUpdate("c1", "vps", "us-east", fleet.OfferingCPU, 2, 4, 50, 100, 0.5)
	cp.AddOrUpdate("c2", "vps", "us-east", fleet.OfferingCPU, 4, 8, 100, 200, 1.0)

	hv := hypervisor.NewHypervisor()
	lm := NewLifecycleManager(cp, hv)

	ctx := context.Background()
	healthy, unhealthy, retired := lm.HealthCheck(ctx)
	total := healthy + unhealthy + retired
	if total != 2 {
		t.Errorf("expected 2 total cells from HealthCheck, got %d (%d healthy, %d unhealthy, %d retired)",
			total, healthy, unhealthy, retired)
	}
}

// ── List with aliveOnly ──

func TestListAliveOnlyWithDeadCell(t *testing.T) {
	cp := NewCellPool()
	cp.AddOrUpdate("c1", "vps", "us-east", fleet.OfferingCPU, 2, 4, 50, 100, 0.5)
	cp.AddOrUpdate("c2", "vps", "us-east", fleet.OfferingCPU, 4, 8, 100, 200, 1.0)

	cp.mu.Lock()
	cp.cells["c2"].Status = fleet.StatusCrashed
	cp.mu.Unlock()

	result := cp.List("", "", "", true)
	if len(result) != 1 {
		t.Errorf("List(aliveOnly=true) should return 1 alive cell, got %d", len(result))
	}
}
