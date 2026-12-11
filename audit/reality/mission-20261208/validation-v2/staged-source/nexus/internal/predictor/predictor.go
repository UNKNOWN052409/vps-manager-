// Package predictor implements passive failure signals and latency forecasts.
//
// It does not use ML models. It forecasts risk from local historical telemetry
// with trend slopes, thresholds, anomaly rules, and EWMA smoothing.
//
// Signals:
//   - Failure risk based on metric trend anomalies
//   - Latency forecast using exponentially weighted moving averages
//   - Disk-full risk from usage slope and remaining capacity
package predictor

import (
	"fmt"
	"math"
	"sync"
	"time"
)

// ── Failure Prediction ──

// FailureType categorizes the kind of predicted failure.
type FailureType string

const (
	FailureOOM      FailureType = "oom"
	FailureDisk     FailureType = "disk_full"
	FailureNetwork  FailureType = "network_partition"
	FailureCrash    FailureType = "process_crash"
	FailureProvider FailureType = "provider_outage"
	FailureLatency  FailureType = "high_latency"
)

// FailurePrediction is a forecast that a node may fail.
type FailurePrediction struct {
	NodeID          string        `json:"node_id"`
	Type            FailureType   `json:"type"`
	Probability     float64       `json:"probability"`   // 0.0-1.0
	TimeToEvent     time.Duration `json:"time_to_event"` // estimated time until failure
	Severity        int           `json:"severity"`      // 1-5 (1=info, 5=critical)
	Evidence        string        `json:"evidence"`      // why we think this
	SuggestedAction string        `json:"suggested_action"`
	Timestamp       time.Time     `json:"timestamp"`
}

// ── Latency Prediction ──

// LatencyForecast predicts future network conditions between two nodes.
type LatencyForecast struct {
	FromNode   string        `json:"from_node"`
	ToNode     string        `json:"to_node"`
	RTTMs      float64       `json:"rtt_ms"`
	JitterMs   float64       `json:"jitter_ms"`
	Confidence float64       `json:"confidence"`
	Window     time.Duration `json:"window"`
	Timestamp  time.Time     `json:"timestamp"`
}

// ── Metric Store ──

// MetricPoint is a single telemetry data point.
type MetricPoint struct {
	Timestamp time.Time `json:"timestamp"`
	Name      string    `json:"name"`
	Value     float64   `json:"value"`
	Unit      string    `json:"unit"`
}

// MetricStore tracks historical metrics with bounded memory.
type MetricStore struct {
	mu        sync.Mutex
	data      map[string][]MetricPoint // metric name → points
	maxPoints int
}

// NewMetricStore creates a metric store.
func NewMetricStore(maxPoints int) *MetricStore {
	return &MetricStore{
		data:      make(map[string][]MetricPoint),
		maxPoints: maxPoints,
	}
}

// Record adds a metric point.
func (ms *MetricStore) Record(name string, value float64, unit string) {
	ms.mu.Lock()
	defer ms.mu.Unlock()
	ms.data[name] = append(ms.data[name], MetricPoint{
		Timestamp: time.Now(),
		Name:      name,
		Value:     value,
		Unit:      unit,
	})
	if len(ms.data[name]) > ms.maxPoints {
		ms.data[name] = ms.data[name][len(ms.data[name])-ms.maxPoints:]
	}
}

// Recent returns the last N points for a metric.
func (ms *MetricStore) Recent(name string, n int) []MetricPoint {
	ms.mu.Lock()
	defer ms.mu.Unlock()
	points := ms.data[name]
	if n > len(points) {
		n = len(points)
	}
	if n <= 0 {
		return nil
	}
	out := make([]MetricPoint, n)
	copy(out, points[len(points)-n:])
	return out
}

// Trend computes the slope of recent metric values (positive = increasing).
func (ms *MetricStore) Trend(name string, window int) float64 {
	points := ms.Recent(name, window)
	if len(points) < 2 {
		return 0
	}

	n := float64(len(points))
	sumX := 0.0
	sumY := 0.0
	sumXY := 0.0
	sumX2 := 0.0

	base := points[0].Timestamp.Unix()
	for _, p := range points {
		x := float64(p.Timestamp.Unix() - base)
		y := p.Value
		sumX += x
		sumY += y
		sumXY += x * y
		sumX2 += x * x
	}

	denom := n*sumX2 - sumX*sumX
	if denom == 0 {
		return 0
	}
	return (n*sumXY - sumX*sumY) / denom
}

// ── Passive Signal Engine ──

// Engine is the top-level passive signal system.
type Engine struct {
	mu               sync.Mutex
	metrics          *MetricStore
	predictions      []FailurePrediction
	latencyForecasts map[string]*LatencyForecast // key: "from→to"

	// Thresholds for failure detection
	oomMemThreshold     float64 // memory growth rate (MB/s) that indicates OOM
	diskGrowthThreshold float64 // disk usage growth rate (GB/h) that indicates full
	latencySpikeThr     float64 // ms increase over baseline that triggers warning
}

// NewEngine creates a passive signal engine.
func NewEngine() *Engine {
	return &Engine{
		metrics:             NewMetricStore(5000),
		predictions:         make([]FailurePrediction, 0, 100),
		latencyForecasts:    make(map[string]*LatencyForecast),
		oomMemThreshold:     50.0,  // 50 MB/s sustained growth → OOM warning
		diskGrowthThreshold: 1.0,   // 1 GB/h growth → disk full warning
		latencySpikeThr:     100.0, // 100ms over baseline → warning
	}
}

// RecordMetric feeds a metric for analysis.
func (e *Engine) RecordMetric(name string, value float64, unit string) {
	e.metrics.Record(name, value, unit)
}

// PredictFailures analyzes all metrics and returns failure risk signals.
func (e *Engine) PredictFailures(nodeID string) []FailurePrediction {
	e.mu.Lock()
	defer e.mu.Unlock()

	var predictions []FailurePrediction

	// 1. OOM risk: check memory growth trend.
	memTrend := e.metrics.Trend("mem_used_mb", 20)
	if memTrend > e.oomMemThreshold {
		prob := math.Min(0.95, 0.3+memTrend/e.oomMemThreshold*0.5)
		predictions = append(predictions, FailurePrediction{
			NodeID:          nodeID,
			Type:            FailureOOM,
			Probability:     prob,
			Severity:        int(prob * 5),
			Evidence:        fmt.Sprintf("Memory growing at %.1f MB/s", memTrend),
			SuggestedAction: "Scale up memory or migrate workload",
			Timestamp:       time.Now(),
		})
	}

	// 2. Disk-full risk.
	diskTrend := e.metrics.Trend("disk_used_gb", 10)
	if diskTrend > e.diskGrowthThreshold {
		// Estimate time until full
		recent := e.metrics.Recent("disk_used_gb", 1)
		diskUsed := recent[0].Value
		recent2 := e.metrics.Recent("disk_total_gb", 1)
		if len(recent2) > 0 {
			diskTotal := recent2[0].Value
			remaining := diskTotal - diskUsed
			if remaining > 0 && diskTrend > 0 {
				hoursUntilFull := remaining / diskTrend
				prob := math.Min(0.9, 0.2+diskTrend/e.diskGrowthThreshold*0.4)
				predictions = append(predictions, FailurePrediction{
					NodeID:          nodeID,
					Type:            FailureDisk,
					Probability:     prob,
					TimeToEvent:     time.Duration(hoursUntilFull) * time.Hour,
					Severity:        int(prob * 5),
					Evidence:        fmt.Sprintf("Disk growing at %.2f GB/h, %.1f GB remaining (~%.0f hours)", diskTrend, remaining, hoursUntilFull),
					SuggestedAction: "Clean up disk or attach additional storage",
					Timestamp:       time.Now(),
				})
			}
		}
	}

	// 3. Latency anomaly detection
	for _, forecast := range e.latencyForecasts {
		recent := e.metrics.Recent("latency_"+nodeID, 10)
		if len(recent) >= 5 {
			var recentValues []float64
			for _, p := range recent {
				recentValues = append(recentValues, p.Value)
			}
			avg := average(recentValues)
			if avg > forecast.RTTMs+e.latencySpikeThr {
				predictions = append(predictions, FailurePrediction{
					NodeID:          nodeID,
					Type:            FailureLatency,
					Probability:     0.6,
					Severity:        3,
					Evidence:        fmt.Sprintf("Latency spike: avg %.0fms vs baseline %.0fms", avg, forecast.RTTMs),
					SuggestedAction: "Re-route traffic to alternative path",
					Timestamp:       time.Now(),
				})
			}
		}
	}

	e.predictions = append(e.predictions, predictions...)
	if len(e.predictions) > 1000 {
		e.predictions = e.predictions[len(e.predictions)-1000:]
	}

	return predictions
}

// PredictLatency forecasts network latency between two nodes with EWMA smoothing.
func (e *Engine) PredictLatency(fromNode, toNode string, rttMs, jitterMs float64) *LatencyForecast {
	e.mu.Lock()
	defer e.mu.Unlock()

	key := fromNode + "→" + toNode

	// EWMA smoothing
	existing, ok := e.latencyForecasts[key]
	var lastTimestamp time.Time
	smoothRTT := rttMs
	smoothJitter := jitterMs
	if ok && existing != nil {
		alpha := 0.3
		smoothRTT = alpha*rttMs + (1-alpha)*existing.RTTMs
		smoothJitter = alpha*jitterMs + (1-alpha)*existing.JitterMs
		lastTimestamp = existing.Timestamp
	}

	// Calculate confidence based on MetricStore data
	// Read metric count safely through the public method
	confidence := 0.3 // default low confidence for first measurement
	if ok && existing != nil {
		confidence = math.Min(0.95, 0.5+float64(len(e.metrics.Recent("latency_"+fromNode, 100)))*0.005)
	}

	forecast := &LatencyForecast{
		FromNode:   fromNode,
		ToNode:     toNode,
		RTTMs:      smoothRTT,
		JitterMs:   smoothJitter,
		Confidence: confidence,
		Window:     time.Since(lastTimestamp),
		Timestamp:  time.Now(),
	}

	e.latencyForecasts[key] = forecast
	return forecast
}

// RecentPredictions returns the last N failure predictions.
func (e *Engine) RecentPredictions(n int) []FailurePrediction {
	e.mu.Lock()
	defer e.mu.Unlock()
	if n > len(e.predictions) {
		n = len(e.predictions)
	}
	return e.predictions[len(e.predictions)-n:]
}

// SetThresholds tunes detection sensitivity at runtime.
func (e *Engine) SetThresholds(oom, disk, latency float64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.oomMemThreshold = oom
	e.diskGrowthThreshold = disk
	e.latencySpikeThr = latency
}

func average(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	sum := 0.0
	for _, v := range values {
		sum += v
	}
	return sum / float64(len(values))
}
