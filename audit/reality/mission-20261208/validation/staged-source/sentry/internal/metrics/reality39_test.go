package metrics

import (
	"encoding/json"
	"math"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestReality39LabelIdentity(t *testing.T) {
	r := NewRegistry()
	for _, iface := range []string{"eth0", "eth1"} {
		r.Counter("packets", "packets", map[string]string{"interface": iface}).Inc()
		r.Gauge("bytes", "bytes", map[string]string{"interface": iface}).Set(float64(len(iface)))
		r.Histogram("latency", "latency", []float64{1, 2}, map[string]string{"interface": iface}).Observe(1)
	}
	if got := len(r.Snapshot()); got != 6 {
		t.Fatalf("distinct label series collapsed: got %d, want 6", got)
	}
	if r.Gauge("bytes", "bytes", map[string]string{"interface": "eth0"}) == r.Gauge("bytes", "bytes", map[string]string{"interface": "eth1"}) {
		t.Fatal("independent interfaces share a gauge")
	}
}

func TestReality39LabelInputOwnership(t *testing.T) {
	r := NewRegistry()
	labels := map[string]string{"interface": "eth0", "zone": "west"}
	g := r.Gauge("owned", "owned", labels)
	g.Set(4)
	labels["interface"] = "mutated"
	if g != r.Gauge("owned", "owned", map[string]string{"zone": "west", "interface": "eth0"}) {
		t.Fatal("equivalent label ordering changed identity")
	}
	b, err := r.ExportPrometheus()
	if err != nil || strings.Contains(string(b), "mutated") || !strings.Contains(string(b), `interface="eth0"`) {
		t.Fatalf("caller mutated registered labels: %s, %v", b, err)
	}
}

func TestReality39CounterPrecisionAndMonotonicity(t *testing.T) {
	c := NewRegistry().Counter("fraction", "fraction", nil)
	c.Add(.00025)
	c.Add(.00025)
	if math.Abs(c.Value()-.0005) > 1e-12 {
		t.Fatalf("small measured increments lost: %.12g", c.Value())
	}
	before := c.Value()
	for _, bad := range []float64{-1, math.NaN(), math.Inf(1), math.Inf(-1)} {
		c.Add(bad)
	}
	if c.Value() != before {
		t.Fatalf("invalid increment changed monotonic counter: %g -> %g", before, c.Value())
	}
}

func TestReality39ConcurrentCounter(t *testing.T) {
	c := NewRegistry().Counter("parallel", "parallel", nil)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				c.Add(.125)
			}
		}()
	}
	wg.Wait()
	if c.Value() != 100 {
		t.Fatalf("lost concurrent increments: %g", c.Value())
	}
}

func TestReality39HistogramPrometheus(t *testing.T) {
	r := NewRegistry()
	h := r.Histogram("latency_seconds", "latency", []float64{1, 5, 10}, map[string]string{"node": "a"})
	for _, v := range []float64{.5, 3, 7, 20} {
		h.Observe(v)
	}
	b, err := r.ExportPrometheus()
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	for _, want := range []string{
		`latency_seconds_bucket{le="1",node="a"} 1`,
		`latency_seconds_bucket{le="5",node="a"} 2`,
		`latency_seconds_bucket{le="10",node="a"} 3`,
		`latency_seconds_bucket{le="+Inf",node="a"} 4`,
		`latency_seconds_count{node="a"} 4`,
	} {
		if !strings.Contains(text, want+"\n") {
			t.Errorf("missing valid cumulative sample %q in:\n%s", want, text)
		}
	}
	if strings.Contains(text, `"{`) {
		t.Fatal("nested label braces are invalid Prometheus syntax")
	}
}

func TestReality39HistogramOwnsCanonicalBuckets(t *testing.T) {
	r := NewRegistry()
	buckets := []float64{5, 1, 1, math.NaN(), math.Inf(1)}
	h := r.Histogram("bounds", "bounds", buckets, nil)
	buckets[0] = 99
	h.Observe(.5)
	h.Observe(math.NaN())
	h.Observe(math.Inf(1))
	if h.Count() != 1 {
		t.Fatalf("nonfinite observations counted: %d", h.Count())
	}
	b, _ := r.ExportPrometheus()
	if strings.Contains(string(b), `le="99"`) || strings.Count(string(b), `le="1"`) != 1 || strings.Contains(string(b), `le="NaN"`) {
		t.Fatalf("mutable or noncanonical buckets: %s", b)
	}
}

type sampleGauge39 interface {
	SetSample(float64, time.Time, time.Duration, string, string, string)
}

func TestReality39ExpiredSampleBecomesStale(t *testing.T) {
	r := NewRegistry()
	g := r.Gauge("sample", "sample", nil)
	measured, ok := g.(sampleGauge39)
	if !ok {
		t.Fatal("measured gauge has no expiry/provenance contract")
	}
	measured.SetSample(42, time.Now().Add(-10*time.Second), time.Second, "fixture source", "bytes", "fixture process")
	if !math.IsNaN(g.Value()) {
		t.Fatal("expired observation still presented as current")
	}
	entry := r.Snapshot()["sample"].(map[string]any)
	if entry["status"] != "stale" || entry["value"] != nil || entry["source"] != "fixture source" || entry["unit"] != "bytes" {
		t.Fatalf("missing stale/provenance contract: %#v", entry)
	}
	if _, err := json.Marshal(r.Snapshot()); err != nil {
		t.Fatalf("unavailable sample broke JSON: %v", err)
	}
	b, _ := r.ExportPrometheus()
	if !strings.Contains(string(b), "sample NaN\n") {
		t.Fatalf("stale Prometheus sample not unknown: %s", b)
	}
}

func TestReality39FreshSampleMetadata(t *testing.T) {
	r := NewRegistry()
	g := r.Gauge("sample", "sample", nil)
	measured, ok := g.(sampleGauge39)
	if !ok {
		t.Fatal("measured gauge has no sample contract")
	}
	measured.SetSample(12.25, time.Now(), time.Minute, "fixture", "percent", "OS-visible")
	entry := r.Snapshot()["sample"].(map[string]any)
	if g.Value() != 12.25 || entry["status"] != "current" || entry["stale_at"] == nil || entry["observed_at"] == nil {
		t.Fatalf("fresh sample lost metadata/value: %#v", entry)
	}
}

func TestReality39UnavailableSampleJSON(t *testing.T) {
	r := NewRegistry()
	r.Gauge("unknown", "unknown", nil).Set(math.NaN())
	entry := r.Snapshot()["unknown"].(map[string]any)
	if entry["value"] != nil || entry["status"] != "unavailable" {
		t.Fatalf("failed measurement is numeric: %#v", entry)
	}
	if _, err := json.Marshal(r.Snapshot()); err != nil {
		t.Fatal(err)
	}
}

func TestReality39ReporterLifecycle(t *testing.T) {
	defer func() {
		if v := recover(); v != nil {
			t.Errorf("lifecycle panicked: %v", v)
		}
	}()
	r := NewReporter(NewRegistry(), 0)
	r.Stop()
	for i := 0; i < 3; i++ {
		r.Start(time.Millisecond)
		r.Start(time.Millisecond)
		time.Sleep(2 * time.Millisecond)
		r.Stop()
		r.Stop()
	}
}

func TestReality39SystemMonitorLifecycle(t *testing.T) {
	defer func() {
		if v := recover(); v != nil {
			t.Errorf("monitor lifecycle panicked: %v", v)
		}
	}()
	sm := NewSystemMonitor(NewRegistry(), time.Hour)
	sm.Stop()
	for i := 0; i < 2; i++ {
		sm.Start()
		sm.Start()
		sm.Stop()
		sm.Stop()
	}
}
