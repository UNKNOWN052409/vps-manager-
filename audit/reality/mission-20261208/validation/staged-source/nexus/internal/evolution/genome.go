// Package evolution implements the Evolution Engine — the meta-loop that closes
// the Fabric autonomy loop from Telemetry → Benchmark → Knowledge → Digital Twin
// → Policy Evolution → Architecture Evolution → Runtime Evolution → Validation.
//
// Every engine in Fabric publishes telemetry to the Evolution Engine. The engine
// maintains genomes for every subsystem, runs systematic benchmarks, simulates
// changes in the digital twin before deploying them, and evolves policies and
// architecture over time.
package evolution

import (
	"fmt"
	"log/slog"
	"math"
	"sort"
	"sync"
	"time"
)

// ── Genome Types ──

// GenomeKind identifies which subsystem a genome belongs to.
type GenomeKind string

const (
	GenomeExecution GenomeKind = "execution"
	GenomeTransport GenomeKind = "transport"
	GenomeMemory    GenomeKind = "memory"
	GenomeSecurity  GenomeKind = "security"
	GenomePolicy    GenomeKind = "policy"
	GenomeBandwidth GenomeKind = "bandwidth"
	GenomeStability GenomeKind = "stability"
	GenomeSession   GenomeKind = "session"
	GenomeKnowledge GenomeKind = "knowledge"
	GenomeEvolution GenomeKind = "evolution" // meta: evolution engine's own genome
)

// GenomeID uniquely identifies a genome within a kind.
type GenomeID string

// Genome is the interface every genome type must implement.
// Every subsystem gets its own genome that learns continuously.
type Genome interface {
	// ID returns the unique identifier for this genome.
	ID() GenomeID
	// Kind returns which subsystem this genome belongs to.
	Kind() GenomeKind
	// Observe ingests a telemetry observation and updates the genome.
	// This is the "every observation improves the genome" contract.
	Observe(obs Observation) error
	// Snapshot returns a serializable snapshot of the genome's current state.
	Snapshot() GenomeSnapshot
	// Age returns how long this genome has been accumulating observations.
	Age() time.Duration
	// ObservationCount returns how many observations have been ingested.
	ObservationCount() int64
}

// Observation is a single telemetry data point from any subsystem.
type Observation struct {
	// Source identifies the subsystem that produced this observation.
	// e.g. "execution_cognition", "adaptive_transport", "bandwidth_loop"
	Source string `json:"source"`

	// Metric is the observed value name.
	// e.g. "latency_ms", "throughput_mbps", "error_rate", "cpu_usage"
	Metric string `json:"metric"`

	// Value is the observed numeric value.
	Value float64 `json:"value"`

	// Labels provide context (cell ID, workload type, protocol, etc.)
	Labels map[string]string `json:"labels,omitempty"`

	// Timestamp when the observation was made.
	Timestamp time.Time `json:"timestamp"`

	// Tags allow extra structured metadata.
	Tags []string `json:"tags,omitempty"`
}

// GenomeSnapshot is a serializable view of a genome at a point in time.
type GenomeSnapshot struct {
	ID               GenomeID           `json:"id"`
	Kind             GenomeKind         `json:"kind"`
	ObservationCount int64              `json:"observation_count"`
	AgeSeconds       float64            `json:"age_seconds"`
	Profile          map[string]float64 `json:"profile"`
	Labels           map[string]string  `json:"labels,omitempty"`
	TopMetrics       []MetricSummary    `json:"top_metrics,omitempty"`
	LastUpdated      time.Time          `json:"last_updated"`
}

// MetricSummary summarizes a single metric's observed behavior.
type MetricSummary struct {
	Metric    string  `json:"metric"`
	Count     int64   `json:"count"`
	Mean      float64 `json:"mean"`
	StdDev    float64 `json:"std_dev"`
	Min       float64 `json:"min"`
	Max       float64 `json:"max"`
	P50       float64 `json:"p50"`
	P95       float64 `json:"p95"`
	P99       float64 `json:"p99"`
	Trend     float64 `json:"trend"` // positive = increasing, negative = decreasing
	TrendDesc string  `json:"trend_desc"`
}

// ── Generic Genome Implementation ──

// genericGenome is a reusable genome implementation that works for any subsystem.
// It stores metric observations and computes statistical summaries with trending.
type genericGenome struct {
	mu           sync.RWMutex
	id           GenomeID
	kind         GenomeKind
	created      time.Time
	lastUpdated  time.Time
	obsCount     int64
	metrics      map[string][]float64 // metric name → values (bounded ring buffer)
	maxPerMetric int
	labels       map[string]string
	trends       map[string]trendData // metric → trend calculation
}

type trendData struct {
	lastFive []float64
	slope    float64
}

const (
	defaultValuesPerMetric = 1000 // ring buffer size per metric
	minTrendPoints         = 5    // minimum points for trend calculation

	// ParamReliabilityWeight is the allowlisted parameter name for runtime policy evolution.
	ParamReliabilityWeight = "reliability_weight"
)

// NewGenome creates a generic genome for any subsystem.
func NewGenome(id GenomeID, kind GenomeKind) Genome {
	return &genericGenome{
		id:           id,
		kind:         kind,
		created:      time.Now(),
		lastUpdated:  time.Now(),
		metrics:      make(map[string][]float64),
		maxPerMetric: defaultValuesPerMetric,
		labels:       make(map[string]string),
		trends:       make(map[string]trendData),
	}
}

// NewNamedGenome creates a genome with initial labels.
func NewNamedGenome(id GenomeID, kind GenomeKind, labels map[string]string) Genome {
	g := NewGenome(id, kind).(*genericGenome)
	g.labels = labels
	return g
}

func (g *genericGenome) ID() GenomeID { return g.id }

func (g *genericGenome) Kind() GenomeKind { return g.kind }

func (g *genericGenome) Age() time.Duration { return time.Since(g.created) }

func (g *genericGenome) ObservationCount() int64 { return g.obsCount }

func (g *genericGenome) Observe(obs Observation) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	g.obsCount++
	g.lastUpdated = time.Now()

	// Store metric value in ring buffer
	buf := g.metrics[obs.Metric]
	buf = append(buf, obs.Value)
	if len(buf) > g.maxPerMetric {
		// Remove oldest 10% when full
		trim := len(buf) / 10
		buf = buf[trim:]
	}
	g.metrics[obs.Metric] = buf

	// Update trend
	td := g.trends[obs.Metric]
	td.lastFive = append(td.lastFive, obs.Value)
	if len(td.lastFive) > 10 {
		td.lastFive = td.lastFive[len(td.lastFive)-10:]
	}
	if len(td.lastFive) >= minTrendPoints {
		td.slope = computeSlope(td.lastFive)
	}
	g.trends[obs.Metric] = td

	return nil
}

func (g *genericGenome) Snapshot() GenomeSnapshot {
	g.mu.RLock()
	defer g.mu.RUnlock()

	top := make([]MetricSummary, 0, len(g.metrics))
	for metric, vals := range g.metrics {
		summary := summarizeMetric(metric, vals, g.trends[metric])
		top = append(top, summary)
	}

	sort.Slice(top, func(i, j int) bool {
		return top[i].Count > top[j].Count // most observed first
	})

	profile := make(map[string]float64)
	for _, ms := range top {
		profile[ms.Metric+"_mean"] = ms.Mean
		profile[ms.Metric+"_p95"] = ms.P95
		profile[ms.Metric+"_p99"] = ms.P99
		profile[ms.Metric+"_trend"] = ms.Trend
	}

	ls := make(map[string]string)
	for k, v := range g.labels {
		ls[k] = v
	}

	return GenomeSnapshot{
		ID:               g.id,
		Kind:             g.kind,
		ObservationCount: g.obsCount,
		AgeSeconds:       time.Since(g.created).Seconds(),
		Profile:          profile,
		Labels:           ls,
		TopMetrics:       top,
		LastUpdated:      g.lastUpdated,
	}
}

// ── Statistical Helpers ──

func summarizeMetric(name string, values []float64, td trendData) MetricSummary {
	if len(values) == 0 {
		return MetricSummary{Metric: name}
	}

	n := len(values)
	sum := 0.0
	min := values[0]
	max := values[0]
	for _, v := range values {
		sum += v
		if v < min {
			min = v
		}
		if v > max {
			max = v
		}
	}
	mean := sum / float64(n)

	// Std dev
	var varianceSum float64
	for _, v := range values {
		d := v - mean
		varianceSum += d * d
	}
	stdDev := math.Sqrt(varianceSum / float64(n))

	// Percentiles (sorted copy)
	sorted := make([]float64, n)
	copy(sorted, values)
	sort.Float64s(sorted)

	p50 := sorted[int(float64(n)*0.5)]
	p95 := sorted[int(float64(n)*0.95)]
	p99 := sorted[int(float64(n)*0.99)]

	trend := td.slope
	trendDesc := "stable"
	if trend > 0.01 {
		trendDesc = "increasing"
	} else if trend < -0.01 {
		trendDesc = "decreasing"
	}

	return MetricSummary{
		Metric:    name,
		Count:     int64(n),
		Mean:      math.Round(mean*100) / 100,
		StdDev:    math.Round(stdDev*100) / 100,
		Min:       math.Round(min*100) / 100,
		Max:       math.Round(max*100) / 100,
		P50:       math.Round(p50*100) / 100,
		P95:       math.Round(p95*100) / 100,
		P99:       math.Round(p99*100) / 100,
		Trend:     math.Round(trend*10000) / 10000,
		TrendDesc: trendDesc,
	}
}

// computeSlope performs simple linear regression on the last N values.
// Returns the slope (positive = increasing trend).
func computeSlope(values []float64) float64 {
	n := len(values)
	if n < 2 {
		return 0
	}

	xMean := float64(n-1) / 2.0
	yMean := 0.0
	for _, v := range values {
		yMean += v
	}
	yMean /= float64(n)

	var num, den float64
	for i := 0; i < n; i++ {
		x := float64(i) - xMean
		y := values[i] - yMean
		num += x * y
		den += x * x
	}

	if den == 0 {
		return 0
	}
	return num / den
}

// ── Genome Registry ──

// Registry manages all genomes across all subsystems.
// It is the central store of learned behavior for the entire Fabric runtime.
type Registry struct {
	mu      sync.RWMutex
	genomes map[GenomeKind]map[GenomeID]Genome
}

// NewRegistry creates an empty genome registry.
func NewRegistry() *Registry {
	return &Registry{
		genomes: make(map[GenomeKind]map[GenomeID]Genome),
	}
}

// Register adds a genome to the registry.
func (r *Registry) Register(g Genome) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	kindMap, ok := r.genomes[g.Kind()]
	if !ok {
		kindMap = make(map[GenomeID]Genome)
		r.genomes[g.Kind()] = kindMap
	}
	kindMap[g.ID()] = g
	return nil
}

// Get retrieves a genome by kind and ID.
func (r *Registry) Get(kind GenomeKind, id GenomeID) (Genome, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	kindMap, ok := r.genomes[kind]
	if !ok {
		return nil, fmt.Errorf("evolution: no genomes for kind %s", kind)
	}
	g, ok := kindMap[id]
	if !ok {
		return nil, fmt.Errorf("evolution: genome %s/%s not found", kind, id)
	}
	return g, nil
}

// GetOrCreate retrieves a genome, creating a default one if it doesn't exist.
func (r *Registry) GetOrCreate(kind GenomeKind, id GenomeID) Genome {
	r.mu.Lock()
	defer r.mu.Unlock()

	kindMap, ok := r.genomes[kind]
	if !ok {
		kindMap = make(map[GenomeID]Genome)
		r.genomes[kind] = kindMap
	}
	if existing, ok := kindMap[id]; ok {
		return existing
	}
	g := NewGenome(id, kind)
	kindMap[id] = g
	return g
}

// All returns all registered genomes, grouped by kind.
func (r *Registry) All() map[GenomeKind][]Genome {
	r.mu.RLock()
	defer r.mu.RUnlock()

	result := make(map[GenomeKind][]Genome)
	for kind, kindMap := range r.genomes {
		list := make([]Genome, 0, len(kindMap))
		for _, g := range kindMap {
			list = append(list, g)
		}
		result[kind] = list
	}
	return result
}

// Stats returns registry-level statistics.
func (r *Registry) Stats() map[string]interface{} {
	r.mu.RLock()
	defer r.mu.RUnlock()

	totalGenomes := 0
	totalObs := int64(0)
	kindCounts := make(map[GenomeKind]int)

	for kind, kindMap := range r.genomes {
		kindCounts[kind] = len(kindMap)
		totalGenomes += len(kindMap)
		for _, g := range kindMap {
			totalObs += g.ObservationCount()
		}
	}

	return map[string]interface{}{
		"total_genomes":      totalGenomes,
		"total_observations": totalObs,
		"by_kind":            kindCounts,
	}
}

// ── Ensure genome package compiles standalone ──

var _ = slog.Info
