package universalcomputefabric

import (
	"context"
	"testing"

	"github.com/omega-vps/nexus/internal/fleet"
)

func TestListAliveOnly(t *testing.T) {
	pool := NewCellPool()
	pool.AddOrUpdate("a", "vps", "us-east", fleet.OfferingCPU, 4, 8.0, 100, 1000, 0.10)
	pool.cells["a"].Status = fleet.StatusCrashed
	list := pool.List("", "", "", true)
	if len(list) != 0 {
		t.Fatalf("expected 0 alive cells, got %d", len(list))
	}
}

func TestPruneOldestUnderLimit(t *testing.T) {
	pool := NewCellPool()
	pool.maxPoolSize = 100
	pool.AddOrUpdate("a", "vps", "us-east", fleet.OfferingCPU, 4, 8.0, 100, 1000, 0.10)
	// pruneOldest always removes the oldest cell (caller checks limits)
	pool.pruneOldest()
	if len(pool.cells) != 0 {
		t.Fatalf("expected 0 cells after prune, got %d", len(pool.cells))
	}
}

func TestPruneOldestEmptyPool(t *testing.T) {
	pool := NewCellPool()
	pool.pruneOldest() // should not panic
}

func TestPlanWithPoolCells(t *testing.T) {
	pool := NewCellPool()
	pool.AddOrUpdate("r1", "vps", "us-east", fleet.OfferingCPU, 4, 8.0, 100, 1000, 0.10)
	pool.AddOrUpdate("r2", "vps", "us-west", fleet.OfferingCPU, 8, 16.0, 200, 2000, 0.20)
	pp := NewPlacementPlanner(pool)
	plan := pp.Plan("wl-test", "compute", &WorkloadRequirements{
		Replicas: 2,
		Strategy: "single",
	})
	if plan == nil {
		t.Fatal("expected non-nil plan")
	}
}

func TestHealthCheckWithCells(t *testing.T) {
	pool := NewCellPool()
	pool.AddOrUpdate("h1", "vps", "us-east", fleet.OfferingCPU, 4, 8.0, 100, 1000, 0.10)
	pool.AddOrUpdate("h2", "vps", "us-west", fleet.OfferingCPU, 4, 8.0, 100, 1000, 0.10)
	lm := NewLifecycleManager(pool, nil)
	healthy, unhealthy, retired := lm.HealthCheck(context.Background())
	if healthy+unhealthy+retired <= 0 {
		t.Fatal("expected some cell counts")
	}
}

func TestMatchesConstraintsTagPrefix(t *testing.T) {
	cell := &PooledCell{
		ID:       "node-abc",
		CPUCores: 4,
		RAMGB:    8.0,
		DiskGB:   100,
		Status:   fleet.StatusAlive,
	}
	// Tag matching by ID substring
	if !matchesConstraints(cell, map[string]string{"tag:abc": ""}) {
		t.Fatal("cell ID should match tag:abc")
	}
	if matchesConstraints(cell, map[string]string{"tag:xyz": ""}) {
		t.Fatal("cell ID should not match tag:xyz")
	}
}

func TestMatchesConstraintsUnknownKey(t *testing.T) {
	cell := &PooledCell{
		CPUCores: 4,
		RAMGB:    8.0,
		DiskGB:   100,
		Status:   fleet.StatusAlive,
	}
	// Unknown keys are silently ignored
	if !matchesConstraints(cell, map[string]string{"unknown_key": "value"}) {
		t.Fatal("unknown constraint keys should be ignored")
	}
}

func TestMatchesConstraintsEmptyCell(t *testing.T) {
	cell := &PooledCell{
		CPUCores: 0,
		RAMGB:    0,
		DiskGB:   0,
		Status:   fleet.StatusAlive,
	}
	if matchesConstraints(cell, map[string]string{"min_cores": "4"}) {
		t.Fatal("0-core cell should not match min_cores=4")
	}
}

func TestParseIntValues(t *testing.T) {
	if parseInt("", 42) != 42 {
		t.Fatal("expected default for empty string")
	}
	if parseInt("123", 42) != 123 {
		t.Fatal("expected 123")
	}
	if parseInt("notanumber", 42) != 42 {
		t.Fatal("expected default for non-numeric string")
	}
}

func TestCellPoolGet_Nil(t *testing.T) {
	pool := NewCellPool()
	if pool.Get("nonexistent") != nil {
		t.Fatal("expected nil for nonexistent cell")
	}
}

func TestCellPoolListOfferingFilter(t *testing.T) {
	pool := NewCellPool()
	pool.AddOrUpdate("a", "vps", "us-east", fleet.OfferingCPU, 4, 8.0, 100, 1000, 0.10)
	pool.AddOrUpdate("b", "vps", "us-west", fleet.OfferingGPU, 8, 16.0, 200, 2000, 0.20)
	list := pool.List("", "", string(fleet.OfferingGPU), false)
	if len(list) != 1 {
		t.Fatalf("expected 1 GPU cell, got %d", len(list))
	}
}
