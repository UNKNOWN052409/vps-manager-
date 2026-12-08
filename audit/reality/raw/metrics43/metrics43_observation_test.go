package metrics

import (
 "encoding/json"
 "math"
 "testing"
 "time"
)

// These are observation probes, not additional product-contract acceptance tests.
func TestMetrics43ObserveUninitializedGauge(t *testing.T) {
 r := NewRegistry()
 r.Gauge("unobserved", "never sampled", nil)
 row := r.Snapshot()["unobserved"].(map[string]any)
 if row["value"] != float64(0) || row["status"] != "current" || !row["observed_at"].(time.Time).IsZero() {
  t.Fatalf("source behavior changed: %#v", row)
 }
 data, err := json.Marshal(row)
 if err != nil { t.Fatal(err) }
 t.Logf("METRICS43_OBSERVATION uninitialized=%s", data)
}

func TestMetrics43ObserveReporterAfterUnavailable(t *testing.T) {
 r := NewRegistry()
 reporter := NewReporter(r, time.Millisecond)
 value := float64(42)
 reporter.AddMetric("dynamic_probe", func() float64 { return value })
 reporter.report()
 before := r.Snapshot()["dynamic_probe"].(map[string]any)
 value = math.NaN()
 for i := 0; i < 4; i++ { reporter.report() }
 time.Sleep(5 * time.Millisecond)
 after := r.Snapshot()["dynamic_probe"].(map[string]any)
 if after["value"] != float64(42) || after["status"] != "current" || !after["observed_at"].(time.Time).Equal(before["observed_at"].(time.Time)) {
  t.Fatalf("source behavior changed: before=%#v after=%#v", before, after)
 }
 if _, ok := after["stale_at"]; ok { t.Fatalf("unexpected expiry: %#v", after) }
 data, err := json.Marshal(map[string]any{"before": before, "after_four_unavailable_observations": after})
 if err != nil { t.Fatal(err) }
 t.Logf("METRICS43_OBSERVATION reporter=%s", data)
}
