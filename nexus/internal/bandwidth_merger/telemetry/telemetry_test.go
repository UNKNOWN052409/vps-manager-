package telemetry

import (
	"math"
	"testing"
	"time"
)

func TestRingBufferAdd(t *testing.T) {
	rb := NewRingBuffer(10)
	rb.Add(SampleTypeCPU, 45.0)
	rb.Add(SampleTypeCPU, 50.0)
	rb.Add(SampleTypeThermal, 60.0)

	if rb.Len() != 3 {
		t.Errorf("expected 3, got %d", rb.Len())
	}

	all := rb.All()
	if len(all) != 3 {
		t.Errorf("expected 3 samples, got %d", len(all))
	}
}

func TestRingBufferAutoOverwrite(t *testing.T) {
	rb := NewRingBuffer(3)
	for i := 0; i < 10; i++ {
		rb.Add(SampleTypeCPU, float64(i))
	}

	if rb.Len() != 3 {
		t.Errorf("expected 3 (max size), got %d", rb.Len())
	}

	recent := rb.Recent(3)
	if len(recent) != 3 {
		t.Errorf("expected 3 recent, got %d", len(recent))
	}
	// Should be 7, 8, 9
	if recent[0].Value != 7.0 || recent[2].Value != 9.0 {
		t.Errorf("expected 7,8,9 got %v,%v,%v", recent[0].Value, recent[1].Value, recent[2].Value)
	}
}

func TestRingBufferRecentByType(t *testing.T) {
	rb := NewRingBuffer(10)
	rb.Add(SampleTypeCPU, 45.0)
	rb.Add(SampleTypeRTT, 30.0)
	rb.Add(SampleTypeCPU, 50.0)
	rb.Add(SampleTypeThermal, 65.0)

	cpus := rb.RecentByType(SampleTypeCPU, 10)
	if len(cpus) != 2 {
		t.Errorf("expected 2 CPU samples, got %d", len(cpus))
	}
	if cpus[0].Value != 45.0 || cpus[1].Value != 50.0 {
		t.Errorf("expected [45,50], got %v", cpus)
	}
}

func TestRingBufferReset(t *testing.T) {
	rb := NewRingBuffer(5)
	rb.Add(SampleTypeCPU, 1.0)
	rb.Reset()
	if rb.Len() != 0 {
		t.Errorf("expected 0 after reset, got %d", rb.Len())
	}
}

func TestAggregatorEmpty(t *testing.T) {
	agg := NewAggregator()
	stats := agg.Compute(nil)
	if stats.Count != 0 {
		t.Errorf("expected 0 count, got %d", stats.Count)
	}
}

func TestAggregatorBasic(t *testing.T) {
	agg := NewAggregator()
	vals := []float64{1, 2, 3, 4, 5}
	stats := agg.Compute(vals)

	if stats.Count != 5 {
		t.Errorf("expected 5, got %d", stats.Count)
	}
	if stats.Min != 1.0 {
		t.Errorf("expected min 1, got %f", stats.Min)
	}
	if stats.Max != 5.0 {
		t.Errorf("expected max 5, got %f", stats.Max)
	}
	if stats.Average != 3.0 {
		t.Errorf("expected avg 3, got %f", stats.Average)
	}
	if stats.Median != 3.0 {
		t.Errorf("expected median 3, got %f", stats.Median)
	}
	if stats.Sum != 15.0 {
		t.Errorf("expected sum 15, got %f", stats.Sum)
	}
}

func TestAggregatorMedian(t *testing.T) {
	agg := NewAggregator()

	// Odd count.
	stats := agg.Compute([]float64{1, 2, 3, 4, 5})
	if stats.Median != 3.0 {
		t.Errorf("expected median 3, got %f", stats.Median)
	}

	// Even count.
	stats = agg.Compute([]float64{1, 2, 3, 4})
	if stats.Median != 2.5 {
		t.Errorf("expected median 2.5, got %f", stats.Median)
	}
}

func TestAggregatorP95P99(t *testing.T) {
	agg := NewAggregator()
	// 0..99 = 100 values. P95 ~= 94.05, P99 ~= 98.01
	vals := make([]float64, 100)
	for i := 0; i < 100; i++ {
		vals[i] = float64(i)
	}
	stats := agg.Compute(vals)

	if stats.P95 < 93 || stats.P95 > 96 {
		t.Errorf("expected P95 ~94, got %f", stats.P95)
	}
	if stats.P99 < 97 || stats.P99 > 100 {
		t.Errorf("expected P99 ~98, got %f", stats.P99)
	}
}

func TestAggregatorStdDev(t *testing.T) {
	agg := NewAggregator()
	vals := []float64{1, 2, 3, 4, 5}
	stats := agg.Compute(vals)

	// Population stddev of [1,2,3,4,5] = sqrt(2) ≈ 1.414
	expected := math.Sqrt(2.0)
	if math.Abs(stats.StdDev-expected) > 0.01 {
		t.Errorf("expected stddev ~1.414, got %f", stats.StdDev)
	}
}

func TestAggregatorSlope(t *testing.T) {
	agg := NewAggregator()
	// 10, 20, 30, 40, 50 → slope ≈ 10
	vals := []float64{10, 20, 30, 40, 50}
	stats := agg.Compute(vals)
	if stats.Slope < 9 || stats.Slope > 11 {
		t.Errorf("expected slope ~10, got %f", stats.Slope)
	}
}

func TestSessionSummarize(t *testing.T) {
	rb := NewRingBuffer(100)
	rb.Add(SampleTypeThroughput, 100.0)
	rb.Add(SampleTypeThroughput, 200.0)
	rb.Add(SampleTypeRTT, 30.0)
	rb.Add(SampleTypeRTT, 40.0)
	rb.Add(SampleTypeCPU, 45.0)
	rb.Add(SampleTypeCPU, 55.0)
	rb.Add(SampleTypeThermal, 60.0)

	learner := NewSessionLearner(rb)
	summary := learner.Summarize("transfer-1", "dev-1", 1000000,
		mustParseTime(t, "2026-01-01T00:00:00Z"),
		mustParseTime(t, "2026-01-01T01:00:00Z"),
		65536, 4, 3, 0.9, 1500, 2000000)

	if summary.TransferID != "transfer-1" {
		t.Errorf("expected transfer-1, got %s", summary.TransferID)
	}
	if summary.AvgThroughput != 150.0 {
		t.Errorf("expected avg throughput 150, got %f", summary.AvgThroughput)
	}
	if summary.AvgCPU != 50.0 {
		t.Errorf("expected avg CPU 50, got %f", summary.AvgCPU)
	}
	if summary.BestChunkSize != 65536 {
		t.Errorf("expected chunk 65536, got %d", summary.BestChunkSize)
	}
}

func mustParseTime(t *testing.T, s string) time.Time {
	tm, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatalf("parse time %q: %v", s, err)
	}
	return tm
}
