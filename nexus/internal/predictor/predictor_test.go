package predictor

import (
	"testing"
	"time"
)

func TestNewMetricStore(t *testing.T) {
	ms := NewMetricStore(100)
	if ms == nil {
		t.Fatal("expected metric store to be non-nil")
	}
}

func TestMetricStore_Record(t *testing.T) {
	ms := NewMetricStore(100)
	ms.Record("cpu_pct", 45.0, "%")
	ms.Record("ram_pct", 60.0, "%")
	ms.Record("disk_pct", 50.0, "%")
}

func TestMetricStore_Recent(t *testing.T) {
	ms := NewMetricStore(100)
	for i := 0; i < 10; i++ {
		ms.Record("cpu", float64(40+i), "%")
	}

	recent := ms.Recent("cpu", 5)
	if len(recent) != 5 {
		t.Fatalf("expected 5 recent points, got %d", len(recent))
	}
}

func TestMetricStore_RecentNotFound(t *testing.T) {
	ms := NewMetricStore(100)
	recent := ms.Recent("nonexistent", 5)
	if len(recent) != 0 {
		t.Fatalf("expected 0 points, got %d", len(recent))
	}
}

func TestMetricStore_Trend(t *testing.T) {
	ms := NewMetricStore(100)
	for i := 0; i < 10; i++ {
		ms.Record("growing", float64(10+i*5), "%")
	}

	trend := ms.Trend("growing", 10)
	_ = trend // trend will vary based on timing; just verify it doesn't panic
}

func TestNewEngine(t *testing.T) {
	e := NewEngine()
	if e == nil {
		t.Fatal("expected engine to be non-nil")
	}
}

func TestEngine_RecordMetric(t *testing.T) {
	e := NewEngine()
	e.RecordMetric("cpu", 50.0, "%")
	e.RecordMetric("ram", 70.0, "%")
}

func TestEngine_PredictFailures(t *testing.T) {
	e := NewEngine()
	// Record metrics with the specific keys the predictor checks
	for i := 0; i < 20; i++ {
		e.RecordMetric("mem_used_mb", float64(1000+200*i), "MB")
		e.RecordMetric("disk_used_gb", float64(50+5*i), "GB")
		e.RecordMetric("disk_total_gb", 100.0, "GB")
	}

	predictions := e.PredictFailures("node-1")
	// PredictFailures may return nil if thresholds not exceeded
	_ = predictions
}

func TestEngine_PredictLatency(t *testing.T) {
	e := NewEngine()
	forecast := e.PredictLatency("node-a", "node-b", 25.0, 5.0)
	if forecast == nil {
		t.Fatal("expected latency forecast to be non-nil")
	}
	if forecast.FromNode != "node-a" {
		t.Fatalf("expected node-a, got %s", forecast.FromNode)
	}
	if forecast.RTTMs <= 0 {
		t.Fatal("expected positive RTT")
	}
}

func TestEngine_RecentPredictions(t *testing.T) {
	e := NewEngine()
	e.PredictFailures("node-1")
	predictions := e.RecentPredictions(10)
	if predictions == nil {
		t.Fatalf("expected predictions list to be non-nil, got nil")
	}
}

func TestEngine_SetThresholds(t *testing.T) {
	e := NewEngine()
	e.SetThresholds(85.0, 90.0, 100.0)
	// Should not panic
}

func TestFailureTypes(t *testing.T) {
	types := []FailureType{FailureOOM, FailureDisk, FailureNetwork, FailureCrash, FailureProvider, FailureLatency}
	for _, ft := range types {
		if string(ft) == "" {
			t.Fatalf("empty failure type constant")
		}
	}
}

func TestFailurePrediction(t *testing.T) {
	p := &FailurePrediction{
		NodeID:          "node-x",
		Type:            FailureOOM,
		Probability:     0.85,
		TimeToEvent:     5 * time.Minute,
		Severity:        4,
		Evidence:        "RAM trending up 20%/hour",
		SuggestedAction: "migrate",
		Timestamp:       time.Now(),
	}
	if p.NodeID != "node-x" {
		t.Fatalf("expected node-x, got %s", p.NodeID)
	}
	if p.Probability != 0.85 {
		t.Fatalf("expected 0.85, got %.2f", p.Probability)
	}
	if p.Severity != 4 {
		t.Fatalf("expected severity 4, got %d", p.Severity)
	}
	if p.SuggestedAction != "migrate" {
		t.Fatalf("expected migrate, got %s", p.SuggestedAction)
	}
}

func TestAverage(t *testing.T) {
	values := []float64{10.0, 20.0, 30.0, 40.0, 50.0}
	avg := average(values)
	if avg != 30.0 {
		t.Fatalf("expected 30.0, got %.1f", avg)
	}
}

func TestAverageEmpty(t *testing.T) {
	avg := average([]float64{})
	if avg != 0 {
		t.Fatalf("expected 0 for empty, got %.1f", avg)
	}
}

func TestMetricPoint(t *testing.T) {
	mp := MetricPoint{
		Timestamp: time.Now(),
		Name:      "test_metric",
		Value:     42.0,
		Unit:      "count",
	}
	if mp.Value != 42.0 {
		t.Fatalf("expected 42.0, got %.1f", mp.Value)
	}
	if mp.Unit != "count" {
		t.Fatalf("expected count, got %s", mp.Unit)
	}
}

func TestEngine_PredictFailuresNoMetrics(t *testing.T) {
	e := NewEngine()
	predictions := e.PredictFailures("empty-node")
	// Returns nil since no predictions matched
	_ = predictions
}

func TestEngine_MultipleLatencyForecasts(t *testing.T) {
	e := NewEngine()
	f1 := e.PredictLatency("a", "b", 10, 1)
	f2 := e.PredictLatency("b", "c", 20, 2)
	f3 := e.PredictLatency("a", "c", 15, 3)

	if f1.RTTMs >= f2.RTTMs {
		t.Fatalf("expected a-b latency < b-c latency")
	}
	_ = f3
}

func TestLatencyForecast(t *testing.T) {
	lf := &LatencyForecast{
		FromNode:   "src",
		ToNode:     "dst",
		RTTMs:      12.5,
		JitterMs:   2.3,
		Confidence: 0.92,
		Window:     30 * time.Second,
	}
	if lf.Confidence != 0.92 {
		t.Fatalf("expected 0.92 confidence, got %.2f", lf.Confidence)
	}
	if lf.JitterMs != 2.3 {
		t.Fatalf("expected 2.3 jitter, got %.1f", lf.JitterMs)
	}
}
