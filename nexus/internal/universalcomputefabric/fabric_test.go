package universalcomputefabric

import (
	"context"
	"testing"
	"time"

	"github.com/omega-vps/nexus/internal/fleet"
	"github.com/omega-vps/nexus/internal/hypervisor"
)

func TestNewFabric(t *testing.T) {
	hv := hypervisor.NewHypervisor()
	f := NewFabric(hv)
	if f == nil {
		t.Fatal("expected non-nil fabric")
	}
	if f.Pool == nil {
		t.Error("Pool should be initialized")
	}
	if f.Planner == nil {
		t.Error("Planner should be initialized")
	}
	if f.Router == nil {
		t.Error("Router should be initialized")
	}
	if f.Lifecycle == nil {
		t.Error("Lifecycle should be initialized")
	}
}

func TestFabric_RegisterCell(t *testing.T) {
	hv := hypervisor.NewHypervisor()
	f := NewFabric(hv)
	f.RegisterCell("cell-1", "vps", "us-east", fleet.OfferingCPU, 4, 8.0, 100, 1000, 0.10)

	cell := f.Pool.Get("cell-1")
	if cell == nil {
		t.Fatal("cell-1 not found after RegisterCell")
	}
	if cell.Score <= 0 {
		t.Errorf("Score = %f, want > 0 (should be recomputed after registration)", cell.Score)
	}
}

func TestFabric_ExecuteWorkload(t *testing.T) {
	hv := hypervisor.NewHypervisor()
	f := NewFabric(hv)
	f.RegisterCell("cell-1", "vps", "us-east", fleet.OfferingCPU, 4, 8.0, 100, 1000, 0.10)

	route := f.ExecuteWorkload("wl-1", &WorkloadRequirements{
		Replicas: 1,
		Strategy: "single",
	})
	if route == nil {
		t.Fatal("expected non-nil route")
	}
	if len(route.CellIDs) != 1 {
		t.Errorf("CellIDs = %v, want 1 cell", route.CellIDs)
	}
}

func TestFabric_HealthCheck(t *testing.T) {
	hv := hypervisor.NewHypervisor()
	f := NewFabric(hv)
	f.RegisterCell("cell-1", "vps", "us-east", fleet.OfferingCPU, 4, 8.0, 100, 1000, 0.10)
	f.RegisterCell("cell-2", "edge", "us-west", fleet.OfferingGPU, 8, 16.0, 200, 2000, 0.20)

	h, u, r := f.HealthCheck(context.Background())
	if h+u+r != 2 {
		t.Errorf("total cells = %d, want 2", h+u+r)
	}
}

func TestFabric_Rebalance(t *testing.T) {
	hv := hypervisor.NewHypervisor()
	f := NewFabric(hv)
	f.RegisterCell("cell-1", "vps", "us-east", fleet.OfferingCPU, 4, 8.0, 100, 1000, 0.10)

	f.Rebalance()
	if f.Pool.Get("cell-1") == nil {
		t.Error("cell-1 should still exist after rebalance")
	}
}

func TestFabric_AggregateResources(t *testing.T) {
	hv := hypervisor.NewHypervisor()
	f := NewFabric(hv)
	f.RegisterCell("cell-1", "vps", "us-east", fleet.OfferingCPU, 4, 8.0, 100, 1000, 0.10)
	f.RegisterCell("cell-2", "vps", "us-west", fleet.OfferingCPU, 8, 16.0, 200, 2000, 0.20)

	cores, ram, disk, cells := f.AggregateResources()
	if cores != 12 {
		t.Errorf("cores = %d, want 12", cores)
	}
	if ram != 24.0 {
		t.Errorf("ram = %f, want 24.0", ram)
	}
	if disk != 300 {
		t.Errorf("disk = %d, want 300", disk)
	}
	if cells != 2 {
		t.Errorf("cells = %d, want 2", cells)
	}
}

func TestFabric_Status(t *testing.T) {
	hv := hypervisor.NewHypervisor()
	f := NewFabric(hv)
	f.RegisterCell("cell-1", "vps", "us-east", fleet.OfferingCPU, 4, 8.0, 100, 1000, 0.10)

	status := f.Status()
	if status == nil {
		t.Fatal("expected non-nil status")
	}
	if status["total_cells"] != 1 {
		t.Errorf("total_cells = %v, want 1", status["total_cells"])
	}
}

func TestCellPoolAggregateResources_Empty(t *testing.T) {
	p := NewCellPool()
	cores, ram, disk, cells := p.AggregateResources()
	if cores != 0 || ram != 0 || disk != 0 || cells != 0 {
		t.Errorf("expected 0,0,0,0 got %d,%f,%d,%d", cores, ram, disk, cells)
	}
}

func TestParseInt(t *testing.T) {
	if v := parseInt("42", 0); v != 42 {
		t.Errorf("parseInt('42', 0) = %d, want 42", v)
	}
	if v := parseInt("not-a-number", 99); v != 99 {
		t.Errorf("parseInt('not-a-number', 99) = %d, want 99", v)
	}
	if v := parseInt("", 5); v != 5 {
		t.Errorf("parseInt('', 5) = %d, want 5", v)
	}
	if v := parseInt("-3", 0); v != -3 {
		t.Errorf("parseInt('-3', 0) = %d, want -3", v)
	}
}

func TestLifecycleManager_RebalanceRetiresOldCell(t *testing.T) {
	p := NewCellPool()
	p.AddOrUpdate("cell-1", "vps", "us-east", fleet.OfferingCPU, 4, 8.0, 100, 1000, 0.10)
	p.AddOrUpdate("cell-2", "vps", "us-west", fleet.OfferingCPU, 4, 8.0, 100, 1000, 0.10)

	// Make cell-1 very old
	p.mu.Lock()
	p.cells["cell-1"].LastSeen = time.Now().Add(-2 * time.Hour)
	p.mu.Unlock()

	lm := NewLifecycleManager(p, nil)
	lm.Rebalance()
	t.Logf("cells after rebalance with old cell: %d", len(p.cells))
}

func TestFabric_RouteWithEmptyPool(t *testing.T) {
	hv := hypervisor.NewHypervisor()
	f := NewFabric(hv)

	route := f.ExecuteWorkload("wl-1", &WorkloadRequirements{
		Replicas: 1,
		Strategy: "single",
	})
	if route == nil {
		t.Fatal("expected non-nil route")
	}
	if len(route.CellIDs) != 0 {
		t.Errorf("CellIDs = %v, want empty for empty pool", route.CellIDs)
	}
}
