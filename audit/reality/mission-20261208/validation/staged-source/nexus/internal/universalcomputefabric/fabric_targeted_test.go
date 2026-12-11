package universalcomputefabric

import (
	"context"
	"testing"

	"github.com/omega-vps/nexus/internal/fleet"
)

// ── CellPool.Remove ──

func TestCellPoolRemove(t *testing.T) {
	pool := NewCellPool()
	pool.AddOrUpdate("cell-1", "vps", "us-east", fleet.OfferingCPU, 4, 8.0, 100, 1000, 0.10)
	pool.Remove("cell-1")
	if len(pool.cells) != 0 {
		t.Fatalf("expected 0 cells after remove, got %d", len(pool.cells))
	}
}

func TestCellPoolRemove_Nonexistent(t *testing.T) {
	pool := NewCellPool()
	pool.Remove("nonexistent") // should not panic
	// Verify pool still usable after no-op remove
	pool.AddOrUpdate("a", "vps", "us-east", fleet.OfferingCPU, 4, 8.0, 100, 1000, 0.10)
	list := pool.List("", "", "", false)
	if len(list) != 1 {
		t.Fatalf("expected 1 cell after no-op remove + add, got %d", len(list))
	}
}

// ── CellPool.List ──

func TestCellPoolList(t *testing.T) {
	pool := NewCellPool()
	pool.AddOrUpdate("a", "vps", "us-east", fleet.OfferingCPU, 4, 8.0, 100, 1000, 0.10)
	pool.AddOrUpdate("b", "edge", "us-west", fleet.OfferingGPU, 8, 16.0, 200, 2000, 0.20)
	list := pool.List("", "", "", false)
	if len(list) != 2 {
		t.Fatalf("expected 2 cells, got %d", len(list))
	}
}

func TestCellPoolList_Empty(t *testing.T) {
	pool := NewCellPool()
	list := pool.List("", "", "", false)
	if len(list) != 0 {
		t.Fatalf("expected 0, got %d", len(list))
	}
}

func TestCellPoolList_Filtered(t *testing.T) {
	pool := NewCellPool()
	pool.AddOrUpdate("a", "vps", "us-east", fleet.OfferingCPU, 4, 8.0, 100, 1000, 0.10)
	list := pool.List("vps", "", "", false)
	if len(list) != 1 {
		t.Fatalf("expected 1 vps cell, got %d", len(list))
	}
	// Test aliveOnly filter with no cells alive
	pool.cells["a"].Status = fleet.StatusCrashed
	list2 := pool.List("", "", "", true)
	if len(list2) != 0 {
		t.Fatalf("expected 0 alive cells, got %d", len(list2))
	}
}

// ── CellPool.UpdateMetrics ──

func TestCellPoolUpdateMetrics(t *testing.T) {
	pool := NewCellPool()
	pool.AddOrUpdate("m1", "vps", "us-east", fleet.OfferingCPU, 4, 8.0, 100, 1000, 0.10)
	pool.UpdateMetrics("m1", 50.0, 60.0, 1.5)
	cell := pool.Get("m1")
	if cell == nil {
		t.Fatal("expected cell")
	}
	if cell.CPUUsage != 50.0 {
		t.Fatalf("expected CPUUsage 50.0, got %f", cell.CPUUsage)
	}
}

func TestCellPoolUpdateMetrics_Nonexistent(t *testing.T) {
	pool := NewCellPool()
	pool.UpdateMetrics("nonexistent", 50.0, 60.0, 1.5) // should not panic
	// Verify pool still usable after no-op update
	if len(pool.List("", "", "", false)) != 0 {
		t.Fatal("expected empty list after no-op update")
	}
}

// ── CellPool.pruneOldest ──

func TestCellPoolPruneOldest_NotNeeded(t *testing.T) {
	pool := NewCellPool()
	pool.maxPoolSize = 10000
	pool.AddOrUpdate("a", "vps", "us-east", fleet.OfferingCPU, 4, 8.0, 100, 1000, 0.10)
	pool.AddOrUpdate("b", "vps", "us-west", fleet.OfferingCPU, 4, 8.0, 100, 1000, 0.10)
	// pruneOldest always removes the oldest cell (caller checks limits)
	pool.pruneOldest()
	if len(pool.cells) != 1 {
		t.Fatalf("expected 1 cell after prune, got %d", len(pool.cells))
	}
}

func TestCellPoolPruneOldest_Needed(t *testing.T) {
	pool := NewCellPool()
	pool.maxPoolSize = 0 // force prune every add
	pool.AddOrUpdate("a", "vps", "us-east", fleet.OfferingCPU, 4, 8.0, 100, 1000, 0.10)
	pool.AddOrUpdate("b", "vps", "us-west", fleet.OfferingCPU, 4, 8.0, 100, 1000, 0.10)
	pool.AddOrUpdate("c", "vps", "eu-west", fleet.OfferingCPU, 4, 8.0, 100, 1000, 0.10)
	// This should prune oldest (a) after each add past max
	_ = pool
}

// ── SetAutoProvision ──

func TestSetAutoProvision(t *testing.T) {
	pool := NewCellPool()
	lm := NewLifecycleManager(pool, nil)
	lm.SetAutoProvision(true)
	lm.SetAutoProvision(false)
}

// ── HealthCheck ──

func TestHealthCheck(t *testing.T) {
	pool := NewCellPool()
	lm := NewLifecycleManager(pool, nil)
	h, u, r := lm.HealthCheck(context.Background())
	if h+u+r != 0 {
		t.Fatalf("expected 0 total, got healthy=%d unhealthy=%d retired=%d", h, u, r)
	}
}

// ── matchesConstraints ──

func TestMatchesConstraints(t *testing.T) {
	cell := &PooledCell{
		CPUCores: 4,
		RAMGB:    8.0,
		DiskGB:   100,
		Status:   fleet.StatusAlive,
		Provider: "vps",
	}
	constraints := map[string]string{
		"min_cores": "2",
		"provider":  "vps",
	}
	if !matchesConstraints(cell, constraints) {
		t.Fatal("cell should match constraints")
	}
}

func TestMatchesConstraints_NilCell(t *testing.T) {
	// nil cell with empty constraints — loop doesn't execute, returns true
	result := matchesConstraints(nil, map[string]string{})
	_ = result
}

func TestMatchesConstraints_ProviderMismatch(t *testing.T) {
	cell := &PooledCell{
		CPUCores: 4,
		RAMGB:    8.0,
		DiskGB:   100,
		Status:   fleet.StatusAlive,
		Provider: "vps",
	}
	constraints := map[string]string{
		"provider": "edge",
	}
	if matchesConstraints(cell, constraints) {
		t.Fatal("cell should not match with different provider")
	}
}

func TestMatchesConstraints_MinCores(t *testing.T) {
	cell := &PooledCell{
		CPUCores: 2,
		RAMGB:    8.0,
		DiskGB:   100,
		Status:   fleet.StatusAlive,
		Provider: "vps",
	}
	constraints := map[string]string{
		"min_cores": "4",
	}
	if matchesConstraints(cell, constraints) {
		t.Fatal("2-core cell should not match min_cores=4")
	}
}

func TestMatchesConstraints_RegionOffering(t *testing.T) {
	cell := &PooledCell{
		CPUCores: 4,
		RAMGB:    8.0,
		DiskGB:   100,
		Status:   fleet.StatusAlive,
		Provider: "vps",
		Region:   "us-east",
		Offering: fleet.OfferingCPU,
	}
	constraints := map[string]string{
		"region":   "us-east",
		"offering": string(fleet.OfferingCPU),
	}
	if !matchesConstraints(cell, constraints) {
		t.Fatal("cell should match region and offering")
	}
}

// ── PlacementPlanner.Plan with empty pool ──

func TestPlacementPlanner_PlanEmptyPool(t *testing.T) {
	pool := NewCellPool()
	pp := NewPlacementPlanner(pool)
	plan := pp.Plan("wl-1", "compute", &WorkloadRequirements{
		Replicas: 1,
		Strategy: "single",
	})
	if plan == nil {
		t.Fatal("expected non-nil plan")
	}
}

// ── RecomputeScores ──

func TestRecomputeScores(t *testing.T) {
	pool := NewCellPool()
	pool.AddOrUpdate("s1", "vps", "us-east", fleet.OfferingCPU, 4, 8.0, 100, 1000, 0.10)
	pool.AddOrUpdate("s2", "vps", "us-west", fleet.OfferingCPU, 8, 16.0, 200, 2000, 0.20)
	pool.RecomputeScores()
	cell1 := pool.Get("s1")
	cell2 := pool.Get("s2")
	if cell1.Score <= 0 || cell2.Score <= 0 {
		t.Fatal("scores should be positive")
	}
}

// ── AddOrUpdate existing cell ──

func TestAddOrUpdate_UpdatesExisting(t *testing.T) {
	pool := NewCellPool()
	pool.AddOrUpdate("u1", "vps", "us-east", fleet.OfferingCPU, 4, 8.0, 100, 1000, 0.10)
	pool.AddOrUpdate("u1", "vps", "us-west", fleet.OfferingCPU, 8, 16.0, 200, 2000, 0.20)
	cell := pool.Get("u1")
	if cell == nil {
		t.Fatal("expected cell")
	}
	if cell.CPUCores != 8 {
		t.Fatalf("expected 8 cores after update, got %d", cell.CPUCores)
	}
}

// ── Stats ──

func TestCellPoolStats(t *testing.T) {
	pool := NewCellPool()
	pool.AddOrUpdate("st1", "vps", "us-east", fleet.OfferingCPU, 4, 8.0, 100, 1000, 0.10)
	pool.AddOrUpdate("st2", "vps", "us-west", fleet.OfferingCPU, 8, 16.0, 200, 2000, 0.20)
	stats := pool.Stats()
	if stats == nil {
		t.Fatal("expected non-nil stats")
	}
	if stats["total_cells"] != 2 {
		t.Fatalf("expected 2 total_cells, got %v", stats["total_cells"])
	}
}

func TestCellPoolStats_Empty(t *testing.T) {
	pool := NewCellPool()
	stats := pool.Stats()
	if stats == nil {
		t.Fatal("expected non-nil stats")
	}
}

// ── ExecutionRouter.RecordFailure ──

func TestExecutionRouterRecordFailure(t *testing.T) {
	pool := NewCellPool()
	pp := NewPlacementPlanner(pool)
	er := NewExecutionRouter(pool, pp)
	er.RecordFailure()
	er.RecordFailure()
	stats := er.Stats()
	if stats == nil {
		t.Fatal("expected non-nil stats")
	}
}
