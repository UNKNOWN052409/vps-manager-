package telemetry

import (
	"testing"
)

func TestRingBufferZeroSizeUsesDefault(t *testing.T) {
	rb := NewRingBuffer(0)
	rb.Add(SampleTypeCPU, 50.0)
	samples := rb.RecentByType(SampleTypeCPU, 5)
	if len(samples) == 0 {
		t.Fatalf("expected at least 1 sample (zero size uses default), got 0")
	}
}

func TestRingBufferWrap(t *testing.T) {
	rb := NewRingBuffer(3)
	for i := 0; i < 6; i++ {
		rb.Add(SampleTypeCPU, float64(i*10))
	}
	samples := rb.RecentByType(SampleTypeCPU, 10)
	if len(samples) != 3 {
		t.Fatalf("expected 3 samples after wrap, got %d", len(samples))
	}
}

func TestRingBufferRecentByTypeMaxN(t *testing.T) {
	rb := NewRingBuffer(10)
	for i := 0; i < 5; i++ {
		rb.Add(SampleTypeCPU, float64(i))
	}
	samples := rb.RecentByType(SampleTypeCPU, 2)
	if len(samples) > 2 {
		t.Fatalf("expected at most 2 samples, got %d", len(samples))
	}
}

func TestRingBufferAllEmpty(t *testing.T) {
	rb := NewRingBuffer(10)
	samples := rb.All()
	if len(samples) != 0 {
		t.Fatalf("expected 0 samples from empty buffer, got %d", len(samples))
	}
}

func TestRingBufferAllAfterAdd(t *testing.T) {
	rb := NewRingBuffer(10)
	rb.Add(SampleTypeCPU, 1.0)
	rb.Add(SampleTypeMemory, 2.0)
	rb.Add(SampleTypeRTT, 3.0)
	samples := rb.All()
	if len(samples) != 3 {
		t.Fatalf("expected 3 samples, got %d", len(samples))
	}
}

func TestRingBufferReset(t *testing.T) {
	rb := NewRingBuffer(10)
	rb.Add(SampleTypeCPU, 50.0)
	rb.Add(SampleTypeMemory, 70.0)
	rb.Reset()
	samples := rb.All()
	if len(samples) != 0 {
		t.Fatalf("expected 0 samples after Reset, got %d", len(samples))
	}
}
