// Package metrics provides a real metrics implementation with Prometheus export.
package metrics

import (
	"bytes"
	"fmt"
	"log/slog"
	"math"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// CounterImpl implements Counter.
type CounterImpl struct {
	name   string
	help   string
	labels map[string]string
	value  atomic.Uint64
}

func (c *CounterImpl) Inc() {
	c.Add(1)
}

func (c *CounterImpl) Add(delta float64) {
	if delta < 0 || math.IsNaN(delta) || math.IsInf(delta, 0) {
		return
	}
	for {
		old := c.value.Load()
		next := math.Float64frombits(old) + delta
		if math.IsInf(next, 0) {
			return
		}
		if c.value.CompareAndSwap(old, math.Float64bits(next)) {
			return
		}
	}
}

func (c *CounterImpl) Value() float64 {
	return math.Float64frombits(c.value.Load())
}

// GaugeImpl implements Gauge. Sample metadata is updated under the same lock as
// its value so a failed collector cannot make an old observation look fresh.
type GaugeImpl struct {
	name       string
	help       string
	labels     map[string]string
	mu         sync.RWMutex
	value      float64
	observedAt time.Time
	maxAge     time.Duration
	source     string
	unit       string
	scope      string
}

func (g *GaugeImpl) Set(value float64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.value, g.observedAt = value, time.Now()
}

func (g *GaugeImpl) Add(delta float64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.value += delta
	g.observedAt = time.Now()
}

// SetSample supplies the provenance and expiry of a measured system value.
// A non-finite observation denotes unavailable data, never a successful zero.
func (g *GaugeImpl) SetSample(value float64, at time.Time, maxAge time.Duration, source, unit, scope string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.value, g.observedAt, g.maxAge = value, at, maxAge
	g.source, g.unit, g.scope = source, unit, scope
}

func (g *GaugeImpl) sample(now time.Time) (float64, map[string]any) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	value := g.value
	meta := map[string]any{"observed_at": g.observedAt, "source": g.source, "unit": g.unit, "scope": g.scope, "method": "collector observation"}
	status := "current"
	if g.maxAge > 0 {
		expires := g.observedAt.Add(g.maxAge)
		meta["stale_at"] = expires
		if g.observedAt.IsZero() || !now.Before(expires) || now.Before(g.observedAt) {
			value, status = math.NaN(), "stale"
		}
	}
	if status == "current" && (math.IsNaN(value) || math.IsInf(value, 0)) {
		value, status = math.NaN(), "unavailable"
	}
	meta["status"] = status
	return value, meta
}

func (g *GaugeImpl) Value() float64 {
	value, _ := g.sample(time.Now())
	return value
}

// HistogramImpl implements Histogram.
type HistogramImpl struct {
	name    string
	help    string
	labels  map[string]string
	buckets []float64
	mu      sync.Mutex
	counts  []uint64
	sum     float64
	count   uint64
}

func newHistogram(name, help string, buckets []float64, labels map[string]string) *HistogramImpl {
	if len(buckets) == 0 {
		buckets = DefaultHistogramBuckets
	}
	// Copy caller-owned boundaries and canonicalize valid finite buckets.
	clean := append([]float64(nil), buckets...)
	sort.Float64s(clean)
	buckets = make([]float64, 0, len(clean))
	for _, bound := range clean {
		if math.IsNaN(bound) || math.IsInf(bound, 0) {
			continue
		}
		if len(buckets) == 0 || buckets[len(buckets)-1] != bound {
			buckets = append(buckets, bound)
		}
	}
	return &HistogramImpl{
		name:    name,
		help:    help,
		labels:  cloneLabels(labels),
		buckets: buckets,
		counts:  make([]uint64, len(buckets)+1),
	}
}

func (h *HistogramImpl) Observe(value float64) {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()

	h.count++
	h.sum += value

	for i, b := range h.buckets {
		if value <= b {
			h.counts[i]++
			return
		}
	}
	h.counts[len(h.counts)-1]++
}

func (h *HistogramImpl) Count() uint64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.count
}

func (h *HistogramImpl) Sum() float64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.sum
}

func (h *HistogramImpl) SnapshotCounts() []uint64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]uint64, len(h.counts))
	copy(out, h.counts)
	return out
}

// RegistryImpl implements Registry.
type RegistryImpl struct {
	mu         sync.RWMutex
	counters   map[string]*CounterImpl
	gauges     map[string]*GaugeImpl
	histograms map[string]*HistogramImpl
}

// NewRegistry creates a metrics registry.
func NewRegistry() *RegistryImpl {
	return &RegistryImpl{
		counters:   make(map[string]*CounterImpl),
		gauges:     make(map[string]*GaugeImpl),
		histograms: make(map[string]*HistogramImpl),
	}
}

// Counter creates or returns a counter.
func (r *RegistryImpl) Counter(name, help string, labels map[string]string) Counter {
	r.mu.Lock()
	defer r.mu.Unlock()

	key := metricKey(name, labels)
	if c, ok := r.counters[key]; ok {
		return c
	}

	c := &CounterImpl{
		name:   name,
		help:   help,
		labels: cloneLabels(labels),
	}
	r.counters[key] = c
	return c
}

// Gauge creates or returns a gauge.
func (r *RegistryImpl) Gauge(name, help string, labels map[string]string) Gauge {
	r.mu.Lock()
	defer r.mu.Unlock()

	key := metricKey(name, labels)
	if g, ok := r.gauges[key]; ok {
		return g
	}

	g := &GaugeImpl{
		name:   name,
		help:   help,
		labels: cloneLabels(labels),
	}
	r.gauges[key] = g
	return g
}

// Histogram creates or returns a histogram.
func (r *RegistryImpl) Histogram(name, help string, buckets []float64, labels map[string]string) Histogram {
	r.mu.Lock()
	defer r.mu.Unlock()

	key := metricKey(name, labels)
	if h, ok := r.histograms[key]; ok {
		return h
	}

	h := newHistogram(name, help, buckets, labels)
	r.histograms[key] = h
	return h
}

// Snapshot returns all current metric values.
func (r *RegistryImpl) Snapshot() map[string]any {
	r.mu.RLock()
	defer r.mu.RUnlock()

	snap := make(map[string]any)

	for name, c := range r.counters {
		snap[name] = map[string]any{
			"type":  "counter",
			"value": c.Value(),
			"help":  c.help,
		}
	}

	for name, g := range r.gauges {
		value, meta := g.sample(time.Now())
		var exportedValue any = value
		if math.IsNaN(value) || math.IsInf(value, 0) {
			exportedValue = nil
		}
		entry := map[string]any{"type": "gauge", "value": exportedValue, "help": g.help, "labels": cloneLabels(g.labels)}
		for k, v := range meta {
			entry[k] = v
		}
		snap[name] = entry
	}

	for name, h := range r.histograms {
		snap[name] = map[string]any{
			"type":    "histogram",
			"count":   h.Count(),
			"sum":     h.Sum(),
			"buckets": append([]float64(nil), h.buckets...),
			"help":    h.help,
		}
	}

	return snap
}

// ExportPrometheus returns metrics in Prometheus text format.
func (r *RegistryImpl) ExportPrometheus() ([]byte, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	var buf bytes.Buffer

	// Sort metric names for deterministic output
	seen := make(map[string]bool)

	// Counters
	for _, c := range r.counters {
		name := c.name
		if !seen[name] {
			buf.WriteString(fmt.Sprintf("# HELP %s %s\n", name, c.help))
			buf.WriteString(fmt.Sprintf("# TYPE %s counter\n", name))
			seen[name] = true
		}
		labels := formatLabels(c.labels)
		buf.WriteString(fmt.Sprintf("%s%s %v\n", name, labels, c.Value()))
	}

	// Gauges
	for _, g := range r.gauges {
		name := g.name
		if !seen[name] {
			buf.WriteString(fmt.Sprintf("# HELP %s %s\n", name, g.help))
			buf.WriteString(fmt.Sprintf("# TYPE %s gauge\n", name))
			seen[name] = true
		}
		labels := formatLabels(g.labels)
		buf.WriteString(fmt.Sprintf("%s%s %v\n", name, labels, g.Value()))
	}

	// Histograms
	for _, h := range r.histograms {
		name := h.name
		if !seen[name] {
			buf.WriteString(fmt.Sprintf("# HELP %s %s\n", name, h.help))
			buf.WriteString(fmt.Sprintf("# TYPE %s histogram\n", name))
			seen[name] = true
		}
		h.mu.Lock()
		counts := make([]uint64, len(h.counts))
		copy(counts, h.counts)
		sum := h.sum
		count := h.count
		h.mu.Unlock()

		labels := formatLabels(h.labels)
		bucketLabels := cloneLabels(h.labels)
		if bucketLabels == nil {
			bucketLabels = make(map[string]string)
		}
		var cumulative uint64
		for i, b := range h.buckets {
			cumulative += counts[i]
			bucketLabels["le"] = fmt.Sprintf("%g", b)
			buf.WriteString(fmt.Sprintf("%s_bucket%s %d\n", name, formatLabels(bucketLabels), cumulative))
		}
		bucketLabels["le"] = "+Inf"
		buf.WriteString(fmt.Sprintf("%s_bucket%s %d\n", name, formatLabels(bucketLabels), count))
		buf.WriteString(fmt.Sprintf("%s_sum%s %g\n", name, labels, sum))
		buf.WriteString(fmt.Sprintf("%s_count%s %d\n", name, labels, count))
	}

	return buf.Bytes(), nil
}

// Reset clears all metrics.
func (r *RegistryImpl) Reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.counters = make(map[string]*CounterImpl)
	r.gauges = make(map[string]*GaugeImpl)
	r.histograms = make(map[string]*HistogramImpl)
}

func cloneLabels(labels map[string]string) map[string]string {
	if len(labels) == 0 {
		return nil
	}
	out := make(map[string]string, len(labels))
	for key, value := range labels {
		out[key] = value
	}
	return out
}

func metricKey(name string, labels map[string]string) string { return name + formatLabels(labels) }

func formatLabels(labels map[string]string) string {
	if len(labels) == 0 {
		return ""
	}

	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var parts []string
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s=%q", k, labels[k]))
	}
	return "{" + strings.Join(parts, ",") + "}"
}

// ── Reporter ──

// ReporterImpl periodically emits metrics.
type ReporterImpl struct {
	lifecycle sync.Mutex
	running   bool
	registry  Registry
	interval  time.Duration
	stopCh    chan struct{}
	dynamic   map[string]func() float64
	mu        sync.Mutex
	wg        sync.WaitGroup
}

// NewReporter creates a periodic metrics reporter.
func NewReporter(registry Registry, interval time.Duration) *ReporterImpl {
	return &ReporterImpl{
		registry: registry,
		interval: interval,
		stopCh:   make(chan struct{}),
		dynamic:  make(map[string]func() float64),
	}
}

func (r *ReporterImpl) Start(interval time.Duration) {
	r.lifecycle.Lock()
	defer r.lifecycle.Unlock()
	if r.running {
		return
	}
	if interval > 0 {
		r.interval = interval
	}
	if r.interval <= 0 {
		r.interval = 15 * time.Second
	}
	r.stopCh = make(chan struct{})
	stop := r.stopCh
	r.running = true
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		defer func() {
			if rv := recover(); rv != nil {
				slog.Error("[Metrics] Panic in reporter", "panic", rv)
			}
		}()
		ticker := time.NewTicker(r.interval)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				r.report()
			case <-stop:
				return
			}
		}
	}()
}

func (r *ReporterImpl) Stop() {
	r.lifecycle.Lock()
	defer r.lifecycle.Unlock()
	if !r.running {
		return
	}
	close(r.stopCh)
	r.wg.Wait()
	r.running = false
}

func (r *ReporterImpl) AddMetric(name string, valueFn func() float64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.dynamic[name] = valueFn
}

func (r *ReporterImpl) report() {
	r.mu.Lock()
	dynamic := make(map[string]func() float64, len(r.dynamic))
	for k, v := range r.dynamic {
		dynamic[k] = v
	}
	r.mu.Unlock()

	for name, fn := range dynamic {
		val := fn()
		if !math.IsNaN(val) && !math.IsInf(val, 0) {
			g := r.registry.Gauge(name, "dynamic metric", nil)
			g.Set(val)
		}
	}
}
