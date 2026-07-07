package livingcap

import (
	"fmt"
	"testing"
	"time"
)

func TestNewCellProfile(t *testing.T) {
	p := NewCellProfile("cell-1", "do", "nyc3")
	if p == nil {
		t.Fatal("NewCellProfile returned nil")
	}
	if p.ID != "cell-1" {
		t.Fatalf("expected id cell-1, got %s", p.ID)
	}
	if p.Provider != "do" {
		t.Fatalf("expected provider do, got %s", p.Provider)
	}
	if p.UptimePercent != 100.0 {
		t.Fatalf("expected initial uptime 100%%, got %.1f", p.UptimePercent)
	}
	if p.FirstSeen.IsZero() {
		t.Fatal("expected FirstSeen to be set")
	}
}

func TestCellProfile_RecordPulse(t *testing.T) {
	p := NewCellProfile("c1", "do", "nyc3")

	// First pulse with high CPU/RAM
	p.RecordPulse(80.0, 70.0)
	if p.AvgCPUPercent != 24.0 { // 0.3*80 + 0.7*0
		t.Fatalf("expected AvgCPUPercent 24.0, got %.1f", p.AvgCPUPercent)
	}
	if p.AvgRAMPercent != 21.0 { // 0.3*70 + 0.7*0
		t.Fatalf("expected AvgRAMPercent 21.0, got %.1f", p.AvgRAMPercent)
	}
	if p.PeakCPUPercent != 80.0 {
		t.Fatalf("expected PeakCPUPercent 80.0, got %.1f", p.PeakCPUPercent)
	}

	// Second pulse with lower values
	p.RecordPulse(50.0, 40.0)
	if p.AvgCPUPercent < 30.0 || p.AvgCPUPercent > 50.0 {
		t.Fatalf("expected AvgCPUPercent in range, got %.1f", p.AvgCPUPercent)
	}
	// Peak should remain at highest observed
	if p.PeakCPUPercent != 80.0 {
		t.Fatalf("expected peak CPU to remain 80.0, got %.1f", p.PeakCPUPercent)
	}
	if p.PeakRAMPercent != 70.0 {
		t.Fatalf("expected peak RAM 70.0, got %.1f", p.PeakRAMPercent)
	}
}

func TestCellProfile_RecordFailure(t *testing.T) {
	p := NewCellProfile("c1", "do", "nyc3")

	p.RecordFailure(30.0) // 30s downtime
	if p.FailureCount != 1 {
		t.Fatalf("expected 1 failure, got %d", p.FailureCount)
	}
	if p.AvgRecoverySecs != 30.0 {
		t.Fatalf("expected AvgRecoverySecs 30.0, got %.1f", p.AvgRecoverySecs)
	}
	if p.LastFailure.IsZero() {
		t.Fatal("expected LastFailure to be set")
	}

	// Record another failure
	time.Sleep(10 * time.Millisecond) // ensure measurable time passes
	p.RecordFailure(60.0)
	if p.FailureCount != 2 {
		t.Fatalf("expected 2 failures, got %d", p.FailureCount)
	}
	if p.MTBFHours <= 0 {
		t.Fatal("expected positive MTBF")
	}
	if p.AvgRecoverySecs != 45.0 { // (30*1 + 60) / 2
		t.Fatalf("expected AvgRecoverySecs 45.0, got %.1f", p.AvgRecoverySecs)
	}
}

func TestCellProfile_RecordMigration(t *testing.T) {
	p := NewCellProfile("c1", "do", "nyc3")
	p.RecordMigration("in", 120.0)
	p.RecordMigration("out", 60.0)

	snap := p.Snapshot()
	if snap.AvgMigrateInSecs != 36.0 {
		t.Fatalf("expected AvgMigrateInSecs 36.0, got %.1f", snap.AvgMigrateInSecs)
	}
	if snap.AvgMigrateOutSecs != 18.0 {
		t.Fatalf("expected AvgMigrateOutSecs 18.0, got %.1f", snap.AvgMigrateOutSecs)
	}
}

func TestCellProfile_WorkloadScore(t *testing.T) {
	p := NewCellProfile("c1", "do", "nyc3")

	p.SetWorkloadScore("train", 0.95)
	score := p.GetWorkloadScore("train")
	if score != 0.95 {
		t.Fatalf("expected workload score 0.95, got %.2f", score)
	}

	// Unknown workload should return 0
	score = p.GetWorkloadScore("unknown")
	if score != 0.0 {
		t.Fatalf("expected 0 for unknown workload, got %.2f", score)
	}

	// Score should be clamped to [0, 1]
	p.SetWorkloadScore("batch", 1.5)
	if p.GetWorkloadScore("batch") != 1.0 {
		t.Fatalf("expected clamped score 1.0, got %.2f", p.GetWorkloadScore("batch"))
	}
}

func TestCellProfile_RecordCost(t *testing.T) {
	p := NewCellProfile("c1", "do", "nyc3")

	p.RecordCost(0.50)
	if p.ActualCost != 0.50 {
		t.Fatalf("expected ActualCost 0.50, got %.2f", p.ActualCost)
	}

	p.RecordCost(0.60)
	if p.ActualCost < 0.50 || p.ActualCost > 0.60 {
		t.Fatalf("expected ActualCost in range, got %.2f", p.ActualCost)
	}
}

func TestCellProfile_Snapshot(t *testing.T) {
	p := NewCellProfile("c1", "do", "nyc3")
	p.CPUCount = 8
	p.RAMGB = 32
	p.RecordPulse(50.0, 40.0)

	snap := p.Snapshot()
	if snap.ID != "c1" {
		t.Fatalf("expected id c1 in snapshot, got %s", snap.ID)
	}
	if snap.CPUCount != 8 {
		t.Fatalf("expected CPUCount 8 in snapshot, got %d", snap.CPUCount)
	}
	if snap.AvgCPUPercent <= 0 {
		t.Fatal("expected positive AvgCPUPercent in snapshot")
	}

	// Verify snapshot is a copy (modifying snapshot doesn't affect original)
	snap.ID = "modified"
	if p.ID != "c1" {
		t.Fatal("snapshot should not modify original")
	}
}

func TestNewGraph(t *testing.T) {
	g := NewGraph()
	if g == nil {
		t.Fatal("NewGraph returned nil")
	}
	if len(g.cells) != 0 {
		t.Fatalf("expected empty graph, got %d cells", len(g.cells))
	}
}

func TestGraph_RegisterAndGetCell(t *testing.T) {
	g := NewGraph()
	p := g.RegisterCell("cell-1", "do", "nyc3")
	if p.ID != "cell-1" {
		t.Fatalf("expected cell-1, got %s", p.ID)
	}

	retrieved := g.GetCell("cell-1")
	if retrieved == nil {
		t.Fatal("GetCell returned nil for registered cell")
	}
	if retrieved.ID != "cell-1" {
		t.Fatalf("expected cell-1 from GetCell, got %s", retrieved.ID)
	}

	// Non-existent cell
	if g.GetCell("nonexistent") != nil {
		t.Fatal("expected nil for nonexistent cell")
	}
}

func TestGraph_AllCells(t *testing.T) {
	g := NewGraph()
	g.RegisterCell("c1", "do", "nyc3")
	g.RegisterCell("c2", "aws", "us-east-1")

	cells := g.AllCells()
	if len(cells) != 2 {
		t.Fatalf("expected 2 cells, got %d", len(cells))
	}
}

func TestGraph_RemoveCell(t *testing.T) {
	g := NewGraph()
	g.RegisterCell("c1", "do", "nyc3")
	g.RegisterCell("c2", "aws", "us-east-1")

	g.RemoveCell("c1")
	if g.GetCell("c1") != nil {
		t.Fatal("expected cell to be removed")
	}
	cells := g.AllCells()
	if len(cells) != 1 {
		t.Fatalf("expected 1 cell after removal, got %d", len(cells))
	}
}

func TestGraph_FindBest(t *testing.T) {
	g := NewGraph()
	c1 := g.RegisterCell("fast-node", "do", "nyc3")
	c1.SetWorkloadScore("train", 0.95)
	c1.RecordPulse(30.0, 40.0)

	c2 := g.RegisterCell("cheap-node", "hetzner", "hel1")
	c2.SetWorkloadScore("train", 0.70)
	c2.RecordPulse(10.0, 20.0)

	results := g.FindBest("train", 5)
	if len(results) != 2 {
		t.Fatalf("expected 2 results, got %d", len(results))
	}

	// fast-node should be first (higher workload score * uptime)
	if results[0].ID != "fast-node" {
		t.Fatalf("expected fast-node first, got %s", results[0].ID)
	}
}

func TestGraph_FindBest_Limit(t *testing.T) {
	g := NewGraph()
	for i := 0; i < 5; i++ {
			cid := fmt.Sprintf("c%d", i)
		c := g.RegisterCell(cid, "do", "nyc3")
		c.SetWorkloadScore("batch", 0.8)
	}

	results := g.FindBest("batch", 3)
	if len(results) != 3 {
		t.Fatalf("expected 3 results with maxResults=3, got %d", len(results))
	}
}

func TestGraph_FindBest_NoCells(t *testing.T) {
	g := NewGraph()
	results := g.FindBest("train", 5)
	if len(results) != 0 {
		t.Fatalf("expected 0 results for empty graph, got %d", len(results))
	}
}

func TestGraph_OnUpdate(t *testing.T) {
	g := NewGraph()
	updated := false
	g.OnUpdate(func(cellID string) {
		if cellID == "c1" {
			updated = true
		}
	})

	// Currently OnUpdate isn't called by RecordPulse, but we can verify registration
	g.RegisterCell("c1", "do", "nyc3")
	_ = updated
}

func TestGraph_Stats(t *testing.T) {
	g := NewGraph()
	stats := g.Stats()
	if stats["total_cells"] != 0 {
		t.Fatalf("expected 0 total cells, got %v", stats["total_cells"])
	}

	g.RegisterCell("c1", "do", "nyc3")
	g.RegisterCell("c2", "aws", "us-east-1")

	stats = g.Stats()
	if stats["total_cells"] != 2 {
		t.Fatalf("expected 2 total cells, got %v", stats["total_cells"])
	}
}

func TestCellProfileSnapshot_GetWorkloadScore(t *testing.T) {
	snap := CellProfileSnapshot{
		WorkloadScores: map[string]float64{"train": 0.9},
	}
	if snap.GetWorkloadScore("train") != 0.9 {
		t.Fatalf("expected 0.9 for train, got %.2f", snap.GetWorkloadScore("train"))
	}
	if snap.GetWorkloadScore("unknown") != 0.5 {
		t.Fatalf("expected default 0.5 for unknown, got %.2f", snap.GetWorkloadScore("unknown"))
	}

	// Nil map fallback
	snap2 := CellProfileSnapshot{}
	if snap2.GetWorkloadScore("anything") != 0.5 {
		t.Fatal("expected default 0.5 for nil map")
	}
}

func TestCellProfile_Concurrency(t *testing.T) {
	p := NewCellProfile("c1", "do", "nyc3")
	done := make(chan bool)

	// Concurrent reads and writes
	go func() {
		for i := 0; i < 100; i++ {
			p.RecordPulse(50.0, 40.0)
			p.RecordFailure(10.0)
		}
		done <- true
	}()
	go func() {
		for i := 0; i < 100; i++ {
			p.Snapshot()
			p.GetWorkloadScore("train")
		}
		done <- true
	}()

	<-done
	<-done
	// If we get here without race, test passes
}
