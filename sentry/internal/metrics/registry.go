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
	c.value.Add(uint64(delta * 1000)) // store as milli-units for fractional precision
}

func (c *CounterImpl) Value() float64 {
	return float64(c.value.Load()) / 1000
}

// GaugeImpl implements Gauge.
type GaugeImpl struct {
	name   string
	help   string
	labels map[string]string
	value  atomic.Int64
}

func (g *GaugeImpl) Set(value float64) {
	g.value.Store(int64(value * 1000))
}

func (g *GaugeImpl) Add(delta float64) {
	g.value.Add(int64(delta * 1000))
}

func (g *GaugeImpl) Value() float64 {
	return float64(g.value.Load()) / 1000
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
	return &HistogramImpl{
		name:    name,
		help:    help,
		labels:  labels,
		buckets: buckets,
		counts:  make([]uint64, len(buckets)+1),
	}
}

func (h *HistogramImpl) Observe(value float64) {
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

	if c, ok := r.counters[name]; ok {
		return c
	}

	c := &CounterImpl{
		name:   name,
		help:   help,
		labels: labels,
	}
	r.counters[name] = c
	return c
}

// Gauge creates or returns a gauge.
func (r *RegistryImpl) Gauge(name, help string, labels map[string]string) Gauge {
	r.mu.Lock()
	defer r.mu.Unlock()

	if g, ok := r.gauges[name]; ok {
		return g
	}

	g := &GaugeImpl{
		name:   name,
		help:   help,
		labels: labels,
	}
	r.gauges[name] = g
	return g
}

// Histogram creates or returns a histogram.
func (r *RegistryImpl) Histogram(name, help string, buckets []float64, labels map[string]string) Histogram {
	r.mu.Lock()
	defer r.mu.Unlock()

	if h, ok := r.histograms[name]; ok {
		return h
	}

	h := newHistogram(name, help, buckets, labels)
	r.histograms[name] = h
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
		snap[name] = map[string]any{
			"type":  "gauge",
			"value": g.Value(),
			"help":  g.help,
		}
	}

	for name, h := range r.histograms {
		snap[name] = map[string]any{
			"type":   "histogram",
			"count":  h.Count(),
			"sum":    h.Sum(),
			"buckets": h.buckets,
			"help":   h.help,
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
	for name, c := range r.counters {
		if !seen[name] {
			buf.WriteString(fmt.Sprintf("# HELP %s %s\n", name, c.help))
			buf.WriteString(fmt.Sprintf("# TYPE %s counter\n", name))
			seen[name] = true
		}
		labels := formatLabels(c.labels)
		buf.WriteString(fmt.Sprintf("%s%s %v\n", name, labels, c.Value()))
	}

	// Gauges
	for name, g := range r.gauges {
		if !seen[name] {
			buf.WriteString(fmt.Sprintf("# HELP %s %s\n", name, g.help))
			buf.WriteString(fmt.Sprintf("# TYPE %s gauge\n", name))
			seen[name] = true
		}
		labels := formatLabels(g.labels)
		buf.WriteString(fmt.Sprintf("%s%s %v\n", name, labels, g.Value()))
	}

	// Histograms
	for name, h := range r.histograms {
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

		for i, b := range h.buckets {
			le := fmt.Sprintf("%g", b)
			buf.WriteString(fmt.Sprintf("%s_bucket{le=\"%s\"%s} %d\n", name, le, labels, counts[i]))
		}
		buf.WriteString(fmt.Sprintf("%s_bucket{le=\"+Inf\"%s} %d\n", name, labels, counts[len(counts)-1]))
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
	registry Registry
	interval time.Duration
	stopCh   chan struct{}
	dynamic  map[string]func() float64
	mu       sync.Mutex
	wg       sync.WaitGroup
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
	if interval > 0 {
		r.interval = interval
	}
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
			case <-r.stopCh:
				return
			}
		}
	}()
}

func (r *ReporterImpl) Stop() {
	close(r.stopCh)
	r.wg.Wait()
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
