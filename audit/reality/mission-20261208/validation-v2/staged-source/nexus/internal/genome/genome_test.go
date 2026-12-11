package genome

import (
	"testing"
	"time"
)

func TestNewGenome(t *testing.T) {
	g := NewGenome("wl-1", "train", "test-model")
	if g == nil {
		t.Fatal("NewGenome returned nil")
	}
	if g.WorkloadID != "wl-1" {
		t.Fatalf("expected workloadID wl-1, got %s", g.WorkloadID)
	}
	if g.SuccessRate != 1.0 {
		t.Fatalf("expected initial success rate 1.0, got %.2f", g.SuccessRate)
	}
	if g.ExecCount != 0 {
		t.Fatalf("expected 0 exec count, got %d", g.ExecCount)
	}
}

func TestGenome_ObserveExecution_Basic(t *testing.T) {
	g := NewGenome("wl-1", "train", "test-model")

	sig := ExecSignature{
		WorkloadID: "wl-1", CellID: "cell-1",
		DurationMs: 5000, CPUAvg: 50.0, CPUPeak: 80.0,
		RAMAvgMB: 1024, RAMPeakMB: 2048,
		GPUUsed: true, VRAMUsedMB: 4096,
		DiskReadMB: 50, DiskWriteMB: 30,
		NetworkInMB: 10, NetworkOutMB: 5,
		CostUSD: 0.50, StartupMs: 2000,
		CacheHitRate: 0.8, Timestamp: time.Now(),
	}

	g.ObserveExecution(sig)

	if g.ExecCount != 1 {
		t.Fatalf("expected 1 execution, got %d", g.ExecCount)
	}
	if g.CPUAvg != 50.0 {
		t.Fatalf("expected CPUAvg 50.0, got %.1f", g.CPUAvg)
	}
	if g.GPUPreferred != true {
		t.Fatal("expected GPUPreferred to be set")
	}
	if g.VRAMRequiredMB != 4096 {
		t.Fatalf("expected VRAMRequiredMB 4096, got %.0f", g.VRAMRequiredMB)
	}
	if g.AvgDurationMs != 5000 {
		t.Fatalf("expected AvgDurationMs 5000, got %d", g.AvgDurationMs)
	}
	if g.AvgCostUSD != 0.50 {
		t.Fatalf("expected AvgCostUSD 0.50, got %.2f", g.AvgCostUSD)
	}
	if g.BestCellID != "cell-1" {
		t.Fatalf("expected BestCellID cell-1, got %s", g.BestCellID)
	}
}

func TestGenome_ObserveExecution_EWMA(t *testing.T) {
	g := NewGenome("wl-1", "batch", "etl")

	g.ObserveExecution(ExecSignature{
		CPUAvg: 50.0, RAMAvgMB: 1024,
		CostUSD: 1.0, DurationMs: 10000,
		CellID: "c1", Timestamp: time.Now(),
	})

	g.ObserveExecution(ExecSignature{
		CPUAvg: 70.0, RAMAvgMB: 2048,
		CostUSD: 1.5, DurationMs: 8000,
		CellID: "c2", Timestamp: time.Now(),
	})

	// After 2 observations with alpha=0.3:
	// CPU = 0.3*70 + 0.7*50 = 21 + 35 = 56
	if g.CPUAvg < 50 || g.CPUAvg > 65 {
		t.Fatalf("expected CPUAvg ~56, got %.1f", g.CPUAvg)
	}
	// RAM = 0.3*2048 + 0.7*1024 = 614.4 + 716.8 = 1331.2
	if g.RAMAvgMB < 1200 || g.RAMAvgMB > 1400 {
		t.Fatalf("expected RAMAvgMB ~1331, got %.0f", g.RAMAvgMB)
	}
	if g.ExecCount != 2 {
		t.Fatalf("expected 2 executions, got %d", g.ExecCount)
	}
}

func TestGenome_ObserveExecution_Failure(t *testing.T) {
	g := NewGenome("wl-1", "serve", "api")

	sig := ExecSignature{
		CellID: "c1", Failed: true,
		FailureReason: "OOM",
		DurationMs:    1000, Timestamp: time.Now(),
	}
	g.ObserveExecution(sig)

	if g.FailCount != 1 {
		t.Fatalf("expected 1 failure, got %d", g.FailCount)
	}
	if g.SuccessRate != 0.0 {
		t.Fatalf("expected 0%% success rate, got %.1f%%", g.SuccessRate*100)
	}
	if g.FailureSignatures["OOM"] != 1 {
		t.Fatalf("expected 1 OOM failure, got %d", g.FailureSignatures["OOM"])
	}
	if g.CellAffinity["c1"] != 0.0 {
		t.Fatalf("expected cell affinity 0.0 for failed cell, got %.1f", g.CellAffinity["c1"])
	}

	// Add a success
	sig2 := ExecSignature{
		CellID: "c2", DurationMs: 500, CostUSD: 0.1,
		Timestamp: time.Now(),
	}
	g.ObserveExecution(sig2)

	if g.FailCount != 1 {
		t.Fatalf("expected 1 failure still, got %d", g.FailCount)
	}
	if g.ExecCount != 2 {
		t.Fatalf("expected 2 executions, got %d", g.ExecCount)
	}
	if g.SuccessRate != 0.5 {
		t.Fatalf("expected 50%% success rate, got %.1f%%", g.SuccessRate*100)
	}
}

func TestGenome_ObserveExecution_BurstDetection(t *testing.T) {
	g := NewGenome("wl-1", "train", "bursty-model")

	// Single execution with peak >> average should set CPUBurst
	sig := ExecSignature{
		CPUAvg: 10.0, CPUPeak: 80.0,
		CellID: "c1", Timestamp: time.Now(),
	}
	g.ObserveExecution(sig)

	if !g.CPUBurst {
		t.Fatal("expected CPUBurst to be true (peak > 3x avg)")
	}
}

func TestGenome_ObserveExecution_IODetection(t *testing.T) {
	g := NewGenome("wl-1", "batch", "data-crunch")

	sig := ExecSignature{
		DiskReadMB: 200, DiskWriteMB: 150,
		NetworkInMB: 5, NetworkOutMB: 3,
		CellID: "c1", Timestamp: time.Now(),
	}
	g.ObserveExecution(sig)

	if !g.IODisk {
		t.Fatal("expected IODisk to be true (disk IO > 100MB)")
	}

	sig2 := ExecSignature{
		NetworkInMB: 500, NetworkOutMB: 300,
		CellID: "c2", Timestamp: time.Now(),
	}
	g.ObserveExecution(sig2)

	if !g.IONetwork {
		t.Fatal("expected IONetwork to be true (network IO > 100MB)")
	}
}

func TestGenome_ObserveExecution_CacheHitRate(t *testing.T) {
	g := NewGenome("wl-1", "serve", "api")

	sig := ExecSignature{CacheHitRate: 0.9, CellID: "c1", Timestamp: time.Now()}
	g.ObserveExecution(sig)

	if g.CacheHitRateAvg != 0.9 {
		t.Fatalf("expected CacheHitRateAvg 0.9, got %.2f", g.CacheHitRateAvg)
	}

	sig2 := ExecSignature{CacheHitRate: 0.7, CellID: "c1", Timestamp: time.Now()}
	g.ObserveExecution(sig2)

	if g.CacheHitRateAvg < 0.75 || g.CacheHitRateAvg > 0.88 {
		t.Fatalf("expected CacheHitRateAvg ~0.84, got %.2f", g.CacheHitRateAvg)
	}
}

func TestGenome_ObserveExecution_BestCellTracking(t *testing.T) {
	g := NewGenome("wl-1", "serve", "api")

	// First execution on cell-1 (slower)
	g.ObserveExecution(ExecSignature{
		CellID: "cell-1", DurationMs: 10000,
		Timestamp: time.Now(),
	})
	if g.BestCellID != "cell-1" {
		t.Fatalf("expected BestCellID cell-1, got %s", g.BestCellID)
	}

	// Second execution on cell-2 (faster) - should become best
	g.ObserveExecution(ExecSignature{
		CellID: "cell-2", DurationMs: 2000,
		Timestamp: time.Now(),
	})
	if g.BestCellID != "cell-2" {
		t.Fatalf("expected BestCellID cell-2, got %s", g.BestCellID)
	}

	// Third execution on cell-3 (failed) - should NOT become best
	g.ObserveExecution(ExecSignature{
		CellID: "cell-3", DurationMs: 5000,
		Failed: true, FailureReason: "timeout",
		Timestamp: time.Now(),
	})
	if g.BestCellID == "cell-3" {
		t.Fatal("failed cell should not become best cell")
	}
}

func TestGenome_Recommend(t *testing.T) {
	g := NewGenome("wl-1", "train", "gpu-model")
	g.GPURequired = true
	g.VRAMRequiredMB = 16384
	g.BestCellID = "gpu-node"

	cellID, requiresGPU, vram := g.Recommend()
	if cellID != "gpu-node" {
		t.Fatalf("expected gpu-node, got %s", cellID)
	}
	if !requiresGPU {
		t.Fatal("expected requiresGPU true")
	}
	if vram != 16384 {
		t.Fatalf("expected VRAM 16384, got %.0f", vram)
	}
}

func TestGenome_Profile(t *testing.T) {
	g := NewGenome("wl-1", "train", "test")
	g.ObserveExecution(ExecSignature{
		CPUAvg: 50, CPUPeak: 80,
		RAMAvgMB: 1024, CellID: "c1",
		CostUSD: 0.5, DurationMs: 5000,
		Timestamp: time.Now(),
	})

	profile := g.Profile()
	if profile["workload_id"] != "wl-1" {
		t.Fatalf("expected workload_id wl-1, got %v", profile["workload_id"])
	}
	if profile["exec_count"] != 1 {
		t.Fatalf("expected exec_count 1, got %v", profile["exec_count"])
	}
}

func TestNewRegistry(t *testing.T) {
	r := NewRegistry()
	if r == nil {
		t.Fatal("NewRegistry returned nil")
	}
	if len(r.genomes) != 0 {
		t.Fatalf("expected empty registry, got %d genomes", len(r.genomes))
	}
}

func TestRegistry_GetOrCreate(t *testing.T) {
	r := NewRegistry()

	g := r.GetOrCreate("wl-1", "train", "test")
	if g == nil {
		t.Fatal("GetOrCreate returned nil")
	}
	if g.WorkloadID != "wl-1" {
		t.Fatalf("expected wl-1, got %s", g.WorkloadID)
	}

	// Second call should return same genome
	g2 := r.GetOrCreate("wl-1", "train", "test")
	if g != g2 {
		t.Fatal("expected same genome pointer on second GetOrCreate")
	}
}

func TestRegistry_Get(t *testing.T) {
	r := NewRegistry()
	r.GetOrCreate("wl-1", "train", "test")

	g := r.Get("wl-1")
	if g == nil {
		t.Fatal("Get returned nil for existing genome")
	}

	g2 := r.Get("nonexistent")
	if g2 != nil {
		t.Fatal("expected nil for nonexistent genome")
	}
}

func TestRegistry_All(t *testing.T) {
	r := NewRegistry()
	r.GetOrCreate("wl-1", "train", "a")
	r.GetOrCreate("wl-2", "serve", "b")

	all := r.All()
	if len(all) != 2 {
		t.Fatalf("expected 2 genomes, got %d", len(all))
	}
}

func TestRegistry_Stats(t *testing.T) {
	r := NewRegistry()
	stats := r.Stats()
	if stats["total_genomes"] != 0 {
		t.Fatalf("expected 0 genomes, got %v", stats["total_genomes"])
	}

	g := r.GetOrCreate("wl-1", "train", "a")
	g.ObserveExecution(ExecSignature{
		CellID: "c1", CostUSD: 0.5, Timestamp: time.Now(),
	})
	g.ObserveExecution(ExecSignature{
		CellID: "c2", Failed: true, FailureReason: "crash",
		Timestamp: time.Now(),
	})

	stats = r.Stats()
	if stats["total_genomes"] != 1 {
		t.Fatalf("expected 1 genome, got %v", stats["total_genomes"])
	}
	if stats["total_executions"] != 2 {
		t.Fatalf("expected 2 executions, got %v", stats["total_executions"])
	}
	if stats["total_failures"] != 1 {
		t.Fatalf("expected 1 failure, got %v", stats["total_failures"])
	}
}

func TestMin(t *testing.T) {
	if min(3, 5) != 3 {
		t.Fatal("min(3,5) should be 3")
	}
	if min(5, 3) != 3 {
		t.Fatal("min(5,3) should be 3")
	}
	if min(3, 3) != 3 {
		t.Fatal("min(3,3) should be 3")
	}
}

func TestGenome_ConcurrentAccess(t *testing.T) {
	g := NewGenome("wl-1", "train", "test")
	done := make(chan bool)

	go func() {
		for i := 0; i < 100; i++ {
			g.ObserveExecution(ExecSignature{
				CellID: "c1", CPUAvg: float64(i),
				RAMAvgMB: 1024, Timestamp: time.Now(),
			})
		}
		done <- true
	}()
	go func() {
		for i := 0; i < 100; i++ {
			g.Recommend()
			g.Profile()
		}
		done <- true
	}()

	<-done
	<-done
}
