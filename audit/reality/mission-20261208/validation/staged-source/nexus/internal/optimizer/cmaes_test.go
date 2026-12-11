package optimizer

import (
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestCMAESConvergesOnQuadratic verifies CMA-ES finds the minimum of
// a simple quadratic: f(x,y) = (x-3)² + (y+2)² + 1.0 → minimum 1.0 at (3,-2)
func TestCMAESConvergesOnQuadratic(t *testing.T) {
	n := 2
	bounds := [][2]float64{{-10, 10}, {-10, 10}}
	cmaes := NewCMAES(n, bounds, &CMAESConfig{PopSize: 10, Mu: 5, SigmaInit: 1.0, MaxGen: 100})

	for gen := 0; gen < 100; gen++ {
		pop := cmaes.Sample()
		fvals := make([]float64, len(pop))
		for i, p := range pop {
			x, y := p[0], p[1]
			fvals[i] = -(math.Pow(x-3, 2) + math.Pow(y+2, 2) + 1.0) // maximize negative of quadratic
		}
		cmaes.Tell(fvals)
	}

	best := cmaes.GetBest()
	// Distance from (3,-2) should be < 2.0 units
	dx := best[0] - 3
	dy := best[1] - (-2)
	distSq := dx*dx + dy*dy
	if distSq > 4.0 {
		t.Fatalf("CMA-ES did not converge: best=(%.4f, %.4f) dist²=%.4f > 4.0, gen=%d evals=%d", best[0], best[1], distSq, cmaes.Gen, cmaes.Evals)
	}
	t.Logf("CMA-ES converged: best=(%.4f, %.4f) dist²=%.4f gen=%d evals=%d", best[0], best[1], distSq, cmaes.Gen, cmaes.Evals)
}

// TestCMAESRestart confirms InitFrom resets state correctly.
func TestCMAESRestartFromParams(t *testing.T) {
	n := 3
	bounds := [][2]float64{{0, 10}, {0, 10}, {0, 10}}
	cmaes := NewCMAES(n, bounds, nil)
	initial := []float64{5, 5, 5}
	cmaes.InitFrom(initial)

	pop := cmaes.Sample()
	if cmaes.Gen != 1 {
		t.Fatalf("gen should be 1 after sample, got %d", cmaes.Gen)
	}
	_ = pop

	snap := cmaes.Snapshot()
	if snap.Dimension != 3 {
		t.Fatalf("dimension=%d", snap.Dimension)
	}
}

// TestNelderMead verifies simplex optimization finds a minimum.
func TestNelderMeadConverges(t *testing.T) {
	f := func(x []float64) float64 {
		return math.Pow(x[0]-7, 2) + math.Pow(x[1]+3, 2) // min at (7,-3)
	}
	bounds := [][2]float64{{-10, 10}, {-10, 10}}
	result, iters := NelderMead([]float64{0, 0}, 1.0, bounds, 100, f)
	if result[0] < 6 || result[0] > 8 || result[1] < -4 || result[1] > -2 {
		t.Fatalf("Nelder-Mead did not converge: (%.4f, %.4f) iters=%d", result[0], result[1], iters)
	}
	t.Logf("Nelder-Mead converged: (%.4f, %.4f) iters=%d", result[0], result[1], iters)
}

// TestFabricDomains verifies all domains have valid ranges.
func TestFabricDomains(t *testing.T) {
	domains := FabricDomains()
	if len(domains) < 4 {
		t.Fatalf("too few domains: %d", len(domains))
	}
	seen := make(map[string]bool)
	for _, d := range domains {
		if d.Name == "" {
			t.Fatal("domain with empty name")
		}
		if seen[d.Name] {
			t.Fatalf("duplicate domain: %s", d.Name)
		}
		seen[d.Name] = true
		if d.Max <= d.Min {
			t.Fatalf("domain %s: max=%f <= min=%f", d.Name, d.Max, d.Min)
		}
		if d.Default < d.Min || d.Default > d.Max {
			t.Fatalf("domain %s: default=%f out of [%f, %f]", d.Name, d.Default, d.Min, d.Max)
		}
	}
}

// TestEvaluateMetric verifies the objective function produces sane values.
func TestEvaluateMetric(t *testing.T) {
	o := NewOnlineOptimizer("")
	snaps := []MetricSnapshot{
		{AliveCells: 10, RecoveringCells: 0, CrashedRecent: 0, AvgCPUPercent: 40, AvgRAMPercent: 50, AvgDiskPercent: 30, AvgLatencyMs: 50, ThroughputMBps: 100},
		{AliveCells: 10, RecoveringCells: 0, CrashedRecent: 0, AvgCPUPercent: 45, AvgRAMPercent: 55, AvgDiskPercent: 35, AvgLatencyMs: 55, ThroughputMBps: 90},
	}
	fitness, breakdown := o.Evaluate(snaps)
	if fitness <= 0 || fitness > 1 {
		t.Fatalf("fitness out of range: %f", fitness)
	}
	if breakdown["health"] != 1.0 {
		t.Fatalf("expected health=1.0, got %f", breakdown["health"])
	}
	t.Logf("Evaluate: fitness=%.4f breakdown=%v", fitness, breakdown)
}

// TestEvaluateDegraded verifies penalty for crashes.
func TestEvaluateDegraded(t *testing.T) {
	o := NewOnlineOptimizer("")
	snaps := []MetricSnapshot{
		{AliveCells: 5, RecoveringCells: 3, CrashedRecent: 2, AvgCPUPercent: 80, AvgRAMPercent: 85, AvgDiskPercent: 60, AvgLatencyMs: 300, ThroughputMBps: 20},
	}
	fitness, breakdown := o.Evaluate(snaps)
	if fitness >= 0.8 {
		t.Fatalf("degraded fitness too high: %f", fitness)
	}
	if breakdown["health"] > 0.6 {
		t.Fatalf("health too high for degraded: %f", breakdown["health"])
	}
	t.Logf("Degraded fitness=%.4f breakdown=%v", fitness, breakdown)
}

// TestOnlineOptimizerPersistence round-trips state through disk.
func TestOnlineOptimizerPersistence(t *testing.T) {
	dir := t.TempDir()
	o1 := NewOnlineOptimizer(dir)

	// Set some state
	o1.ApplyParams(map[string]float64{"transport_path_weight": 0.75, "proxy_bandwidth_mbps": 200})
	o1.AddSnapshot(MetricSnapshot{AliveCells: 8, Timestamp: tnow()})
	if err := o1.SaveState(); err != nil {
		t.Fatal(err)
	}

	// Check file exists
	stateFile := filepath.Join(dir, "optimizer-state.json")
	if _, err := os.Stat(stateFile); err != nil {
		t.Fatal(err)
	}

	// Load into new optimizer
	o2 := NewOnlineOptimizer(dir)
	if err := o2.LoadState(); err != nil {
		t.Fatal(err)
	}

	p := o2.CurrentParams()
	if p["transport_path_weight"] != 0.75 {
		t.Fatalf("persisted param mismatch: %v", p)
	}
	if len(o2.Metrics(10)) != 1 {
		t.Fatalf("snapshots not restored: %d", len(o2.Metrics(10)))
	}
}

func tnow() time.Time { return time.Now() }
