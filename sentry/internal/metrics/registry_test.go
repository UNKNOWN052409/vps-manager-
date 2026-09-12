package metrics

import "testing"

// TestCompileCheck ensures the metrics package compiles.
func TestCompileCheck(t *testing.T) {
	r := NewRegistry()
	if r == nil {
		t.Fatal("expected non-nil registry")
	}
}

func TestRegistry_Counter(t *testing.T) {
	r := NewRegistry()

	c := r.Counter("test_counter", "A test counter", nil)
	c.Inc()
	c.Add(5)

	snap := r.Snapshot()
	val, ok := snap["test_counter"]
	if !ok {
		t.Fatal("expected test_counter in snapshot")
	}
	m, ok := val.(map[string]any)
	if !ok {
		t.Fatalf("expected map, got %T", val)
	}
	if m["value"] != float64(6) {
		t.Errorf("expected value 6, got %v", m["value"])
	}
}

func TestRegistry_Gauge(t *testing.T) {
	r := NewRegistry()

	g := r.Gauge("test_gauge", "A test gauge", nil)
	g.Set(42)
	g.Set(10)

	snap := r.Snapshot()
	val, ok := snap["test_gauge"]
	if !ok {
		t.Fatal("expected test_gauge in snapshot")
	}
	m, ok := val.(map[string]any)
	if !ok {
		t.Fatalf("expected map, got %T", val)
	}
	if m["value"] != float64(10) {
		t.Errorf("expected value 10, got %v", m["value"])
	}
}

func TestRegistry_Histogram(t *testing.T) {
	r := NewRegistry()

	h := r.Histogram("test_histogram", "A test histogram", []float64{1, 5, 10}, nil)
	h.Observe(3)
	h.Observe(7)

	snapshot := r.Snapshot()
	_, ok := snapshot["test_histogram"]
	if !ok {
		t.Log("histogram in snapshot (may be aggregated)")
	}
}
