package evolution

import (
	"math"
	"testing"
	"time"
)

func TestNewGenome(t *testing.T) {
	g := NewGenome("test-exec", GenomeExecution)
	if g.ID() != "test-exec" {
		t.Fatalf("ID = %s, want test-exec", g.ID())
	}
	if g.Kind() != GenomeExecution {
		t.Fatalf("Kind = %s, want execution", g.Kind())
	}
	if g.ObservationCount() != 0 {
		t.Fatalf("ObservationCount = %d, want 0", g.ObservationCount())
	}
	if g.Age() < 0 {
		t.Fatalf("Age negative")
	}
}

func TestGenomeObserveAndSnapshot(t *testing.T) {
	g := NewGenome("test-transport", GenomeTransport)

	// Observe some latency metrics
	for i := 0; i < 100; i++ {
		obs := Observation{
			Source: "adaptive_transport",
			Metric: "latency_ms",
			Value:  float64(20 + i%10), // 20-29 ms
			Labels: map[string]string{"cell": "cell-1"},
		}
		if err := g.Observe(obs); err != nil {
			t.Fatalf("Observe error: %v", err)
		}
	}

	if g.ObservationCount() != 100 {
		t.Fatalf("ObservationCount = %d, want 100", g.ObservationCount())
	}

	snap := g.Snapshot()
	if snap.ID != "test-transport" {
		t.Fatalf("snapshot ID = %s", snap.ID)
	}
	if snap.Kind != GenomeTransport {
		t.Fatalf("snapshot Kind = %s", snap.Kind)
	}
	if snap.ObservationCount != 100 {
		t.Fatalf("snapshot ObservationCount = %d", snap.ObservationCount)
	}

	// Check metric summary
	found := false
	for _, ms := range snap.TopMetrics {
		if ms.Metric == "latency_ms" {
			found = true
			if ms.Count != 100 {
				t.Fatalf("metric count = %d, want 100", ms.Count)
			}
			if ms.Mean < 24 || ms.Mean > 25 {
				t.Fatalf("metric mean = %.2f, expected ~24.5", ms.Mean)
			}
			if ms.Min < 20 || ms.Max > 29 {
				t.Fatalf("min/max out of range: min=%.2f max=%.2f", ms.Min, ms.Max)
			}
			if ms.P50 < 24 || ms.P50 > 25 {
				t.Fatalf("p50 = %.2f, expected ~24.5", ms.P50)
			}
			if ms.P95 < 28 || ms.P95 > 29 {
				t.Fatalf("p95 = %.2f, expected ~28.5", ms.P95)
			}
		}
	}
	if !found {
		t.Fatal("latency_ms metric not found in snapshot")
	}

	// Check profile entries
	if snap.Profile["latency_ms_mean"] < 24 {
		t.Fatalf("profile latency_ms_mean = %.2f", snap.Profile["latency_ms_mean"])
	}
}

func TestGenomeTrendDetection(t *testing.T) {
	g := NewGenome("test-trend", GenomeExecution)

	// Inject increasing values (warming trend)
	for i := 0; i < 20; i++ {
		obs := Observation{
			Source: "execution_cognition",
			Metric: "execution_time_ms",
			Value:  float64(100 + i*10), // 100 → 290 ms (increasing)
		}
		g.Observe(obs)
	}

	snap := g.Snapshot()
	for _, ms := range snap.TopMetrics {
		if ms.Metric == "execution_time_ms" {
			if ms.TrendDesc != "increasing" {
				t.Fatalf("trend = %s, want increasing (slope=%.4f)", ms.TrendDesc, ms.Trend)
			}
			if ms.Trend <= 0 {
				t.Fatalf("trend slope = %.4f, want positive", ms.Trend)
			}
			return
		}
	}
	t.Fatal("execution_time_ms metric not found")
}

func TestGenomeDecreasingTrend(t *testing.T) {
	g := NewGenome("test-improving", GenomeMemory)

	// Inject decreasing values (improvement)
	for i := 0; i < 20; i++ {
		obs := Observation{
			Source: "semantic_memory",
			Metric: "cache_miss_latency_ms",
			Value:  float64(200 - i*8), // 200 → 48 ms (decreasing = improving)
		}
		g.Observe(obs)
	}

	snap := g.Snapshot()
	for _, ms := range snap.TopMetrics {
		if ms.Metric == "cache_miss_latency_ms" {
			if ms.TrendDesc != "decreasing" {
				t.Fatalf("trend = %s, want decreasing (slope=%.4f)", ms.TrendDesc, ms.Trend)
			}
			if ms.Trend >= 0 {
				t.Fatalf("trend slope = %.4f, want negative", ms.Trend)
			}
			return
		}
	}
	t.Fatal("cache_miss_latency_ms metric not found")
}

func TestGenomeStableTrend(t *testing.T) {
	g := NewGenome("test-stable", GenomeSecurity)

	// Inject stable values
	for i := 0; i < 20; i++ {
		obs := Observation{
			Source: "security",
			Metric: "auth_latency_ms",
			Value:  5.0, // always 5ms — stable
		}
		g.Observe(obs)
	}

	snap := g.Snapshot()
	for _, ms := range snap.TopMetrics {
		if ms.Metric == "auth_latency_ms" {
			if ms.TrendDesc != "stable" {
				t.Fatalf("trend = %s, want stable (slope=%.4f)", ms.TrendDesc, ms.Trend)
			}
			return
		}
	}
	t.Fatal("auth_latency_ms metric not found")
}

func TestGenomeMultipleMetrics(t *testing.T) {
	g := NewGenome("test-multi", GenomeBandwidth)

	// Observe bandwidth metrics
	for i := 0; i < 50; i++ {
		g.Observe(Observation{Source: "bandwidth", Metric: "throughput_mbps", Value: 800 + float64(i%50)})
		g.Observe(Observation{Source: "bandwidth", Metric: "congestion", Value: float64(i % 5)})
		g.Observe(Observation{Source: "bandwidth", Metric: "packet_loss_pct", Value: 0.01 + float64(i%10)*0.01})
	}

	snap := g.Snapshot()
	metrics := make(map[string]bool)
	for _, ms := range snap.TopMetrics {
		metrics[ms.Metric] = true
	}

	if !metrics["throughput_mbps"] {
		t.Fatal("throughput_mbps not found")
	}
	if !metrics["congestion"] {
		t.Fatal("congestion not found")
	}
	if !metrics["packet_loss_pct"] {
		t.Fatal("packet_loss_pct not found")
	}
}

func TestGenomeRegistry(t *testing.T) {
	r := NewRegistry()

	g1 := NewGenome("exec-1", GenomeExecution)
	g2 := NewGenome("exec-2", GenomeExecution)
	g3 := NewGenome("transport-1", GenomeTransport)

	r.Register(g1)
	r.Register(g2)
	r.Register(g3)

	stats := r.Stats()
	if stats["total_genomes"].(int) != 3 {
		t.Fatalf("total_genomes = %d, want 3", stats["total_genomes"])
	}

	all := r.All()
	if len(all[GenomeExecution]) != 2 {
		t.Fatalf("execution genomes = %d, want 2", len(all[GenomeExecution]))
	}
	if len(all[GenomeTransport]) != 1 {
		t.Fatalf("transport genomes = %d, want 1", len(all[GenomeTransport]))
	}
}

func TestGenomeRegistryGetOrCreate(t *testing.T) {
	r := NewRegistry()

	g := r.GetOrCreate(GenomePolicy, "policy-main")
	if g == nil {
		t.Fatal("GetOrCreate returned nil")
	}
	if g.ID() != "policy-main" {
		t.Fatalf("ID = %s", g.ID())
	}
	if g.Kind() != GenomePolicy {
		t.Fatalf("Kind = %s", g.Kind())
	}

	// Get the same one again
	g2 := r.GetOrCreate(GenomePolicy, "policy-main")
	if g2 != g {
		t.Fatal("GetOrCreate returned different instance for same ID")
	}
}

func TestGenomeRingBuffer(t *testing.T) {
	// Push more observations than the ring buffer max and verify it doesn't grow unbounded
	g := NewGenome("test-ring", GenomeSession).(*genericGenome)

	for i := 0; i < 5000; i++ {
		obs := Observation{
			Source: "session",
			Metric: "reconnect_ms",
			Value:  float64(100 + i%100),
		}
		g.Observe(obs)
	}

	// Internal ring buffer should not exceed maxPerMetric
	g.mu.RLock()
	bufLen := len(g.metrics["reconnect_ms"])
	g.mu.RUnlock()

	if bufLen > g.maxPerMetric {
		t.Fatalf("ring buffer length = %d, exceeds max %d", bufLen, g.maxPerMetric)
	}
}

func TestComputeSlope(t *testing.T) {
	// Increasing values
	vals := []float64{10, 20, 30, 40, 50}
	slope := computeSlope(vals)
	if slope < 9 || slope > 11 {
		t.Fatalf("increasing slope = %.4f, want ~10", slope)
	}

	// Decreasing values
	vals = []float64{50, 40, 30, 20, 10}
	slope = computeSlope(vals)
	if slope > -9 || slope < -11 {
		t.Fatalf("decreasing slope = %.4f, want ~-10", slope)
	}

	// Flat values
	vals = []float64{25, 25, 25, 25, 25}
	slope = computeSlope(vals)
	if math.Abs(slope) > 0.01 {
		t.Fatalf("flat slope = %.4f, want ~0", slope)
	}

	// Single value (edge case)
	slope = computeSlope([]float64{42})
	if slope != 0 {
		t.Fatalf("single value slope = %.4f, want 0", slope)
	}

	// Empty
	slope = computeSlope([]float64{})
	if slope != 0 {
		t.Fatalf("empty slope = %.4f, want 0", slope)
	}
}

func TestNamedGenome(t *testing.T) {
	labels := map[string]string{"region": "us-east", "version": "2.0"}
	g := NewNamedGenome("named-test", GenomeKnowledge, labels)
	snap := g.Snapshot()

	if snap.Labels["region"] != "us-east" {
		t.Fatalf("label region = %s", snap.Labels["region"])
	}
	if snap.Labels["version"] != "2.0" {
		t.Fatalf("label version = %s", snap.Labels["version"])
	}
}

// ── Ensure time import is used ──
var _ = time.Now
