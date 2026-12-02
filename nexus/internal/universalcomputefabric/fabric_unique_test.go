package universalcomputefabric

import (
	"context"
	"testing"
	"time"

	"github.com/omega-vps/nexus/internal/fleet"
)

// ── pruneOldest with LastSeen ordering ──

func TestPruneOldestByTimestamp(t *testing.T) {
	cp := NewCellPool()
	cp.maxPoolSize = 3

	cp.AddOrUpdate("cell-1", "vps", "us-east", fleet.OfferingCPU, 2, 4, 50, 100, 0.5)
	cp.AddOrUpdate("cell-2", "vps", "us-east", fleet.OfferingCPU, 4, 8, 100, 200, 1.0)
	cp.AddOrUpdate("cell-3", "vps", "us-east", fleet.OfferingCPU, 8, 16, 200, 400, 2.0)

	// Manually set LastSeen so cell-1 is oldest.
	cp.mu.Lock()
	cp.cells["cell-1"].LastSeen = time.Now().Add(-10 * time.Minute)
	cp.cells["cell-2"].LastSeen = time.Now().Add(-5 * time.Minute)
	cp.cells["cell-3"].LastSeen = time.Now().Add(-1 * time.Minute)
	cp.mu.Unlock()

	// Add 4th cell → triggers pruneOldest, removes cell-1 (oldest).
	cp.AddOrUpdate("cell-4", "edge", "eu-west", fleet.OfferingGPU, 16, 32, 500, 1000, 5.0)

	if cp.Get("cell-1") != nil {
		t.Error("cell-1 should have been pruned (oldest LastSeen)")
	}
	if cp.Get("cell-4") == nil {
		t.Error("cell-4 should have been added")
	}
	if len(cp.cells) > 3 {
		t.Errorf("pool size should be 3 after prune, got %d", len(cp.cells))
	}
}

// ── HealthCheck with crashed cell ──

func TestHealthCheckCrashedCell(t *testing.T) {
	cp := NewCellPool()
	cp.AddOrUpdate("cell-1", "vps", "us-east", fleet.OfferingCPU, 2, 4, 50, 100, 0.5)
	cp.AddOrUpdate("cell-2", "vps", "us-east", fleet.OfferingCPU, 4, 8, 100, 200, 1.0)

	// Mark cell-2 as crashed.
	cp.mu.Lock()
	cp.cells["cell-2"].Status = fleet.StatusCrashed
	cp.mu.Unlock()

	s := cp.Stats()
	if s == nil {
		t.Fatal("Stats returned nil")
	}
	if s["total_cells"] != 2 {
		t.Errorf("expected 2 total cells, got %v", s["total_cells"])
	}
	if s["alive_cells"] != 1 {
		t.Errorf("expected 1 alive cell, got %v", s["alive_cells"])
	}
}

// ── AddOrUpdate with multiple providers ──

func TestAddOrUpdateMultipleProviders(t *testing.T) {
	cp := NewCellPool()
	cp.AddOrUpdate("c1", "vps", "us-east", fleet.OfferingCPU, 2, 4, 50, 100, 0.5)
	cp.AddOrUpdate("c2", "vps", "us-east", fleet.OfferingCPU, 4, 8, 100, 200, 1.0)
	cp.AddOrUpdate("c3", "edge", "eu-west", fleet.OfferingGPU, 8, 16, 200, 400, 2.0)

	if cp.Get("c1") == nil || cp.Get("c2") == nil || cp.Get("c3") == nil {
		t.Error("all cells should exist after AddOrUpdate")
	}
}

func TestAddOrUpdateExistingCell(t *testing.T) {
	cp := NewCellPool()
	cp.AddOrUpdate("c1", "vps", "us-east", fleet.OfferingCPU, 2, 4, 50, 100, 0.5)
	cp.AddOrUpdate("c1", "vps", "us-west", fleet.OfferingCPU, 4, 8, 100, 200, 1.0)

	cell := cp.Get("c1")
	if cell == nil {
		t.Fatal("cell should exist")
	}
	if cell.Region != "us-west" {
		t.Errorf("updated region should be us-west, got %s", cell.Region)
	}
}

// ── Remove ──

func TestRemoveCell(t *testing.T) {
	cp := NewCellPool()
	cp.AddOrUpdate("c1", "vps", "us-east", fleet.OfferingCPU, 2, 4, 50, 100, 0.5)
	cp.Remove("c1")

	if cp.Get("c1") != nil {
		t.Error("cell should be removed")
	}
}

func TestRemoveNonexistentCell(t *testing.T) {
	cp := NewCellPool()
	cp.Remove("nonexistent") // Should not panic
}

// ── parseInt with default value ──

func TestParseIntWithDefault(t *testing.T) {
	tests := []struct {
		input      string
		defaultVal int
		want       int
	}{
		{"42", 0, 42},
		{"-1", 0, -1},
		{"0", 10, 0},
		{"abc", 5, 5},
		{"", 99, 99},
	}
	for _, tt := range tests {
		got := parseInt(tt.input, tt.defaultVal)
		if got != tt.want {
			t.Errorf("parseInt(%q, %d) = %d, want %d", tt.input, tt.defaultVal, got, tt.want)
		}
	}
}

// ── Stats ──

func TestStatsEmptyPool(t *testing.T) {
	cp := NewCellPool()
	s := cp.Stats()
	if s == nil {
		t.Fatal("Stats returned nil")
	}
	if s["total_cells"] == nil {
		t.Error("Stats should include total_cells key")
	}
}

func TestStatsAfterAdd(t *testing.T) {
	cp := NewCellPool()
	cp.AddOrUpdate("c1", "vps", "us-east", fleet.OfferingCPU, 2, 4, 50, 100, 0.5)
	s := cp.Stats()
	if s == nil {
		t.Fatal("Stats returned nil")
	}
}

// ── List with provider filter ──

func TestListByProvider(t *testing.T) {
	cp := NewCellPool()
	cp.AddOrUpdate("c1", "vps", "us-east", fleet.OfferingCPU, 2, 4, 50, 100, 0.5)
	cp.AddOrUpdate("c2", "edge", "eu-west", fleet.OfferingGPU, 8, 16, 200, 400, 2.0)

	result := cp.List("vps", "", "", false)
	if len(result) != 1 {
		t.Errorf("expected 1 vps cell, got %d", len(result))
	}
}

// ── Context unused import ──

var _ context.Context
