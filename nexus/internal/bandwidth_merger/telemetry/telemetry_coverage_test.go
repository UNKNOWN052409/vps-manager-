package telemetry

import (
	"testing"
)

// ── Coverage: NewRingBuffer (zero), Recent (wrap), RecentByType,
//    All, percentile ──

func TestNewRingBufferZeroSize(t *testing.T) {
	rb := NewRingBuffer(0)
	if rb.maxSize != DefaultRingSize {
		t.Errorf("maxSize = %d, want %d", rb.maxSize, DefaultRingSize)
	}
}

func TestRingBufferRecentWrap(t *testing.T) {
	rb := NewRingBuffer(3)
	for i := 0; i < 10; i++ {
		rb.Add("cpu", float64(i))
	}
	if rb.Len() != 3 {
		t.Errorf("Len after wrap = %d, want 3", rb.Len())
	}
	samples := rb.Recent(3)
	if len(samples) != 3 {
		t.Fatalf("Recent(3) = %d", len(samples))
	}
	// Last 3 values: 7, 8, 9
	if samples[0].Value != 7 || samples[2].Value != 9 {
		t.Errorf("wrap values: %v, %v, %v", samples[0].Value, samples[1].Value, samples[2].Value)
	}
}

func TestRingBufferRecentByType(t *testing.T) {
	rb := NewRingBuffer(100)
	rb.Add("cpu", 50.0)
	rb.Add("mem", 30.0)
	rb.Add("cpu", 55.0)
	rb.Add("cpu", 60.0)

	cpuSamples := rb.RecentByType("cpu", 2)
	if len(cpuSamples) != 2 {
		t.Errorf("RecentByType(cpu,2) = %d, want 2", len(cpuSamples))
	}
	if len(cpuSamples) >= 2 {
		if cpuSamples[0].Value != 55.0 || cpuSamples[1].Value != 60.0 {
			t.Errorf("cpu order: %v, %v", cpuSamples[0].Value, cpuSamples[1].Value)
		}
	}

	nonexistent := rb.RecentByType("nonexistent", 5)
	if len(nonexistent) != 0 {
		t.Errorf("RecentByType(nonexistent) = %d, want 0", len(nonexistent))
	}
}

func TestRingBufferAll(t *testing.T) {
	rb := NewRingBuffer(10)
	rb.Add("cpu", 1.0)
	rb.Add("mem", 2.0)
	all := rb.All()
	if len(all) != 2 {
		t.Errorf("All() = %d, want 2", len(all))
	}
}

func TestPercentileEdgeCases(t *testing.T) {
	if p := percentile(nil, 50.0); p != 0 {
		t.Errorf("percentile(nil) = %f, want 0", p)
	}
	if p := percentile([]float64{}, 50.0); p != 0 {
		t.Errorf("percentile(empty) = %f, want 0", p)
	}
	if p := percentile([]float64{99.0}, 50.0); p != 99.0 {
		t.Errorf("percentile(single) = %f, want 99.0", p)
	}
}

func TestPercentileInterpolation(t *testing.T) {
	sorted := []float64{10.0, 20.0, 30.0, 40.0, 50.0}
	if p := percentile(sorted, 0.0); p != 10.0 {
		t.Errorf("percentile(0) = %f, want 10.0", p)
	}
	if p := percentile(sorted, 100.0); p != 50.0 {
		t.Errorf("percentile(100) = %f, want 50.0", p)
	}
	if p := percentile(sorted, 50.0); p != 30.0 {
		t.Errorf("percentile(50) = %f, want 30.0", p)
	}
}

func TestAggregatorComputeEmpty(t *testing.T) {
	a := NewAggregator()
	stats := a.Compute(nil)
	if stats.Count != 0 {
		t.Errorf("empty Count = %d, want 0", stats.Count)
	}
}

func TestAggregatorComputeSingle(t *testing.T) {
	a := NewAggregator()
	stats := a.Compute([]float64{42.0})
	if stats.Count != 1 || stats.Min != 42.0 || stats.Max != 42.0 {
		t.Errorf("single: count=%d min=%.1f max=%.1f", stats.Count, stats.Min, stats.Max)
	}
	if stats.Median != 42.0 {
		t.Errorf("median = %f, want 42.0", stats.Median)
	}
}

func TestAggregatorComputeEvenMedian(t *testing.T) {
	a := NewAggregator()
	stats := a.Compute([]float64{10.0, 20.0, 30.0, 40.0})
	if stats.Median != 25.0 {
		t.Errorf("even median = %f, want 25.0", stats.Median)
	}
}

func TestAggregatorComputeSlope(t *testing.T) {
	a := NewAggregator()
	stats := a.Compute([]float64{10.0, 20.0, 30.0, 40.0, 50.0})
	if stats.Slope <= 0 {
		t.Errorf("expected positive slope, got %.2f", stats.Slope)
	}
}
