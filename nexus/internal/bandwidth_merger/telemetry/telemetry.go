// Package telemetry implements the Telemetry & Learning Engine (Part 7 backlog).
//
// Architecture per roadmap §2:
//
//	Live Metrics → RAM Ring Buffer → Statistics Aggregator → Session Learning
//
// Design rules (per roadmap §23, §28):
//   - Raw metrics belong only in RAM.
//   - Persistent storage contains summaries only.
//   - Never save every sample. Always save summary.
//   - Storage size must remain constant.
package telemetry

import (
	"math"
	"sort"
	"sync"
	"time"
)

// ── Constants ──

const (
	// DefaultRingSize is the default number of samples in the ring buffer.
	DefaultRingSize = 10000

	// DefaultWindowSeconds is the default aggregation window.
	DefaultWindowSeconds = 300 // 5 minutes

	// SampleTypes identifies metric sources.
	SampleTypeThroughput = "throughput"
	SampleTypeRTT        = "rtt"
	SampleTypeCPU        = "cpu"
	SampleTypeThermal    = "thermal"
	SampleTypeLoss       = "loss"
	SampleTypeUtility    = "utility"
	SampleTypeMemory     = "memory"
	SampleTypeBattery    = "battery"
)

// ── Sample ──

// Sample represents one telemetry data point.
type Sample struct {
	Type      string    `json:"type"`
	Value     float64   `json:"value"`
	Timestamp time.Time `json:"timestamp"`
}

// ── Ring Buffer ──
// Per roadmap §5: Fixed-size, oldest auto-overwritten, RAM usage never grows forever.

// RingBuffer stores telemetry samples in a fixed-size circular buffer.
// Thread-safe. Oldest samples are automatically overwritten when full.
type RingBuffer struct {
	mu      sync.Mutex
	samples []Sample
	maxSize int
	write   int // next write index
	count   int // total samples written (for wrap detection)
}

// NewRingBuffer creates a ring buffer with the given capacity.
func NewRingBuffer(maxSize int) *RingBuffer {
	if maxSize <= 0 {
		maxSize = DefaultRingSize
	}
	return &RingBuffer{
		samples: make([]Sample, maxSize),
		maxSize: maxSize,
	}
}

// Add appends a sample. Silently overwrites oldest when full.
func (rb *RingBuffer) Add(sampleType string, value float64) {
	rb.mu.Lock()
	defer rb.mu.Unlock()

	rb.samples[rb.write] = Sample{
		Type:      sampleType,
		Value:     value,
		Timestamp: time.Now(),
	}
	rb.write = (rb.write + 1) % rb.maxSize
	rb.count++
}

// Len returns the number of samples (capped at maxSize).
func (rb *RingBuffer) Len() int {
	rb.mu.Lock()
	defer rb.mu.Unlock()
	if rb.count < rb.maxSize {
		return rb.count
	}
	return rb.maxSize
}

// Recent returns the last n samples in chronological order.
func (rb *RingBuffer) Recent(n int) []Sample {
	rb.mu.Lock()
	defer rb.mu.Unlock()

	if n <= 0 || n > rb.maxSize {
		n = rb.maxSize
	}

	actualCount := rb.count
	if actualCount > rb.maxSize {
		actualCount = rb.maxSize
	}
	if n > actualCount {
		n = actualCount
	}

	result := make([]Sample, n)
	start := (rb.write - n + rb.maxSize) % rb.maxSize
	for i := 0; i < n; i++ {
		idx := (start + i) % rb.maxSize
		result[i] = rb.samples[idx]
	}
	return result
}

// RecentByType returns the last n samples of a specific type.
func (rb *RingBuffer) RecentByType(sampleType string, n int) []Sample {
	rb.mu.Lock()
	defer rb.mu.Unlock()

	// Collect matching samples from newest to oldest.
	var filtered []Sample
	count := 0
	for i := 0; i < rb.maxSize && count < rb.count; i++ {
		idx := (rb.write - 1 - i + rb.maxSize) % rb.maxSize
		if rb.samples[idx].Type == sampleType && !rb.samples[idx].Timestamp.IsZero() {
			filtered = append(filtered, rb.samples[idx])
			count++
		}
		if len(filtered) >= n {
			break
		}
	}

	// Reverse to chronological order.
	for i, j := 0, len(filtered)-1; i < j; i, j = i+1, j-1 {
		filtered[i], filtered[j] = filtered[j], filtered[i]
	}
	return filtered
}

// All returns all samples in chronological order.
func (rb *RingBuffer) All() []Sample {
	return rb.Recent(rb.Len())
}

// Reset clears all samples.
func (rb *RingBuffer) Reset() {
	rb.mu.Lock()
	defer rb.mu.Unlock()
	rb.samples = make([]Sample, rb.maxSize)
	rb.write = 0
	rb.count = 0
}

// ── Statistics Aggregator ──
// Per roadmap §6: Every few seconds → Average, Median, Min, Max, P95, P99, StdDev, Trend, Slope.

// Stats contains computed statistics for a set of samples.
type Stats struct {
	Count    int     `json:"count"`
	Min      float64 `json:"min"`
	Max      float64 `json:"max"`
	Average  float64 `json:"average"`
	Median   float64 `json:"median"`
	P95      float64 `json:"p95"`
	P99      float64 `json:"p99"`
	StdDev   float64 `json:"std_dev"`
	Slope    float64 `json:"slope"`     // linear regression slope
	Sum      float64 `json:"sum"`
}

// Aggregator computes statistics over samples.
type Aggregator struct{}

// NewAggregator creates an aggregator.
func NewAggregator() *Aggregator {
	return &Aggregator{}
}

// Compute calculates full statistics from a set of values.
// Statistical functions: average, median, P95, P99, min, max, stddev, slope.
func (a *Aggregator) Compute(values []float64) Stats {
	if len(values) == 0 {
		return Stats{}
	}

	n := len(values)
	sorted := make([]float64, n)
	copy(sorted, values)
	sort.Float64s(sorted)

	// Basic stats.
	minVal := sorted[0]
	maxVal := sorted[n-1]

	var sum float64
	for _, v := range values {
		sum += v
	}
	avg := sum / float64(n)

	// Median.
	var median float64
	if n%2 == 0 {
		median = (sorted[n/2-1] + sorted[n/2]) / 2.0
	} else {
		median = sorted[n/2]
	}

	// P95, P99.
	p95 := percentile(sorted, 95.0)
	p99 := percentile(sorted, 99.0)

	// Standard deviation (population).
	var varianceSum float64
	for _, v := range values {
		diff := v - avg
		varianceSum += diff * diff
	}
	stdDev := math.Sqrt(varianceSum / float64(n))

	// Slope via simple linear regression.
	var slope float64
	if n >= 2 {
		var xMean, yMean float64
		for i, v := range values {
			xMean += float64(i)
			yMean += v
		}
		xMean /= float64(n)
		yMean /= float64(n)

		var num, den float64
		for i, v := range values {
			x := float64(i) - xMean
			y := v - yMean
			num += x * y
			den += x * x
		}
		if den != 0 {
			slope = num / den
		}
	}

	return Stats{
		Count:   n,
		Min:     minVal,
		Max:     maxVal,
		Average: avg,
		Median:  median,
		P95:     p95,
		P99:     p99,
		StdDev:  stdDev,
		Slope:   slope,
		Sum:     sum,
	}
}

// percentile computes the p-th percentile from a sorted slice.
func percentile(sorted []float64, p float64) float64 {
	n := len(sorted)
	if n == 0 {
		return 0
	}
	if n == 1 {
		return sorted[0]
	}

	// Linear interpolation between adjacent values.
	rank := p / 100.0 * float64(n-1)
	lower := int(math.Floor(rank))
	upper := int(math.Ceil(rank))
	if lower == upper {
		return sorted[lower]
	}
	fraction := rank - float64(lower)
	return sorted[lower] + fraction*(sorted[upper]-sorted[lower])
}

// ── Session Learning ──
// Per roadmap §18: Transfer Ends → Aggregator → Summary → Update Profile → Delete Raw Metrics.

// SessionSummary aggregates all measurements from one transfer session.
// Per roadmap §7: Store ONLY device profile, best PMTU, BDP, avg RTT, best chunk, etc.
type SessionSummary struct {
	TransferID      string        `json:"transfer_id"`
	DeviceID        string        `json:"device_id"`
	Duration        time.Duration `json:"duration"`
	BytesTransferred int64        `json:"bytes_transferred"`

	// Throughput stats.
	AvgThroughput   float64 `json:"avg_throughput"`
	PeakThroughput  float64 `json:"peak_throughput"`

	// RTT stats.
	AvgRTT          float64 `json:"avg_rtt"`
	MinRTT          float64 `json:"min_rtt"`

	// System stats.
	AvgCPU          float64 `json:"avg_cpu"`
	PeakCPU         float64 `json:"peak_cpu"`
	AvgThermal      float64 `json:"avg_thermal"`
	PeakThermal     float64 `json:"peak_thermal"`

	// Learned preferences.
	BestChunkSize   int     `json:"best_chunk_size"`
	BestStreams     int     `json:"best_streams"`
	BestCompression int     `json:"best_compression"`
	BestUtility     float64 `json:"best_utility"`
	BestPMTU        int     `json:"best_pmtu"`
	BestBDP         int64   `json:"best_bdp"`

	// Timestamps.
	StartTime       time.Time `json:"start_time"`
	EndTime         time.Time `json:"end_time"`
}

// SessionLearner processes raw samples into a summary at end of transfer.
// Per roadmap §18: Aggregator → Summary → Update Profile → Delete Raw Metrics.
type SessionLearner struct {
	ring *RingBuffer
}

// NewSessionLearner creates a session learner that reads from a ring buffer.
func NewSessionLearner(ring *RingBuffer) *SessionLearner {
	return &SessionLearner{ring: ring}
}

// Summarize computes a complete session summary from ring buffer data.
// After calling, raw data should be discarded per roadmap §18.
func (sl *SessionLearner) Summarize(transferID, deviceID string, bytesTransferred int64,
	startTime, endTime time.Time, bestChunkSize, bestStreams, bestCompression int,
	bestUtility float64, bestPMTU int, bestBDP int64) SessionSummary {

	agg := NewAggregator()

	// Compute per-type stats.
	throughputVals := extractValues(sl.ring.RecentByType(SampleTypeThroughput, DefaultRingSize))
	rttVals := extractValues(sl.ring.RecentByType(SampleTypeRTT, DefaultRingSize))
	cpuVals := extractValues(sl.ring.RecentByType(SampleTypeCPU, DefaultRingSize))
	thermalVals := extractValues(sl.ring.RecentByType(SampleTypeThermal, DefaultRingSize))

	duration := endTime.Sub(startTime)

	throughputStats := agg.Compute(throughputVals)
	rttStats := agg.Compute(rttVals)
	cpuStats := agg.Compute(cpuVals)
	thermalStats := agg.Compute(thermalVals)

	return SessionSummary{
		TransferID:      transferID,
		DeviceID:        deviceID,
		Duration:        duration,
		BytesTransferred: bytesTransferred,
		AvgThroughput:   throughputStats.Average,
		PeakThroughput:  throughputStats.Max,
		AvgRTT:          rttStats.Average,
		MinRTT:          rttStats.Min,
		AvgCPU:          cpuStats.Average,
		PeakCPU:         cpuStats.Max,
		AvgThermal:      thermalStats.Average,
		PeakThermal:     thermalStats.Max,
		BestChunkSize:   bestChunkSize,
		BestStreams:     bestStreams,
		BestCompression: bestCompression,
		BestUtility:     bestUtility,
		BestPMTU:        bestPMTU,
		BestBDP:         bestBDP,
		StartTime:       startTime,
		EndTime:         endTime,
	}
}

// extractValues pulls float64 values from a slice of Samples.
func extractValues(samples []Sample) []float64 {
	vals := make([]float64, len(samples))
	for i, s := range samples {
		vals[i] = s.Value
	}
	return vals
}
