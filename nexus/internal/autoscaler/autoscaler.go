// Package autoscaler implements Predictive Autoscaling — scaling resources
// before demand arrives using EWMA-based forecasting.
//
// Uses sliding-window analysis of historical load patterns to predict future
// demand. Supports:
//   - Predictive scale-up: provision resources ahead of predicted spikes
//   - Predictive scale-down: de-provision when demand is forecasted to drop
//   - Min/max bounds: respect configured capacity constraints
//   - Cooldown: prevent flapping during volatile periods
package autoscaler

import (
	"fmt"
	"log"
	"sync"
	"time"
)

// ── Metrics ──

// LoadSample is a single measurement of resource usage.
type LoadSample struct {
	Timestamp    time.Time `json:"timestamp"`
	CPUPercent   float64   `json:"cpu_percent"`
	RAMPercent   float64   `json:"ram_percent"`
	Connections  int       `json:"connections"`
	RequestRate  float64   `json:"request_rate"` // req/s
	LatencyP99Ms float64   `json:"latency_p99_ms"`
}

// ── Policy ──

// ScalingPolicy defines how the autoscaler makes decisions.
type ScalingPolicy struct {
	MinNodes         int           `json:"min_nodes"`
	MaxNodes         int           `json:"max_nodes"`
	ScaleUpThr       float64       `json:"scale_up_threshold"`   // CPU% above this → scale up
	ScaleDownThr     float64       `json:"scale_down_threshold"` // CPU% below this → scale down
	Cooldown         time.Duration `json:"cooldown"`             // min time between scaling actions
	Lookback         time.Duration `json:"lookback"`             // window for load analysis
	PredictionWindow time.Duration `json:"prediction_window"`    // how far ahead to predict
	StepSize         int           `json:"step_size"`            // nodes to add/remove per action
}

// DefaultPolicy returns sensible defaults for web workloads.
func DefaultPolicy() ScalingPolicy {
	return ScalingPolicy{
		MinNodes:         2,
		MaxNodes:         20,
		ScaleUpThr:       70.0, // scale up at 70% CPU
		ScaleDownThr:     30.0, // scale down at 30% CPU
		Cooldown:         2 * time.Minute,
		Lookback:         30 * time.Minute,
		PredictionWindow: 15 * time.Minute,
		StepSize:         1,
	}
}

// ── Predictor ──

// Predictor forecasts future load using linear regression on historical samples.
type Predictor struct {
	mu         sync.Mutex
	samples    []LoadSample
	maxSamples int
}

// NewPredictor creates a load predictor.
func NewPredictor(maxSamples int) *Predictor {
	return &Predictor{
		samples:    make([]LoadSample, 0, maxSamples),
		maxSamples: maxSamples,
	}
}

// Record adds a load sample for analysis.
func (p *Predictor) Record(s LoadSample) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.samples = append(p.samples, s)
	if len(p.samples) > p.maxSamples {
		p.samples = p.samples[1:]
	}
}

// Predict forecasts the average CPU load in the prediction window.
// Uses simple linear regression on recent data points.
func (p *Predictor) Predict(window time.Duration) (float64, float64, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if len(p.samples) < 5 {
		return 0, 0, fmt.Errorf("insufficient data: %d samples < 5", len(p.samples))
	}

	n := float64(len(p.samples))
	sumX := 0.0
	sumY := 0.0
	sumXY := 0.0
	sumX2 := 0.0

	base := p.samples[0].Timestamp.Unix()
	for _, s := range p.samples {
		x := float64(s.Timestamp.Unix() - base)
		y := s.CPUPercent
		sumX += x
		sumY += y
		sumXY += x * y
		sumX2 += x * x
	}

	slope := (n*sumXY - sumX*sumY) / (n*sumX2 - sumX*sumX)
	intercept := (sumY - slope*sumX) / n

	// Predict at future point
	futureX := float64(time.Now().Add(window).Unix() - base)
	predicted := intercept + slope*futureX

	// Confidence: based on R² of the regression
	meanY := sumY / n
	var ssTot, ssRes float64
	for _, s := range p.samples {
		y := s.CPUPercent
		ssTot += (y - meanY) * (y - meanY)
		predY := intercept + slope*float64(s.Timestamp.Unix()-base)
		ssRes += (y - predY) * (y - predY)
	}
	r2 := 1.0
	if ssTot > 0 {
		r2 = 1.0 - ssRes/ssTot
	}

	if predicted < 0 {
		predicted = 0
	}
	return predicted, r2, nil
}

// ── Autoscaler ──

// Decision represents a scaling action.
type Decision struct {
	Action       string    `json:"action"` // "scale_up", "scale_down", "none"
	CurrentNodes int       `json:"current_nodes"`
	TargetNodes  int       `json:"target_nodes"`
	Reason       string    `json:"reason"`
	PredictedCPU float64   `json:"predicted_cpu"`
	Confidence   float64   `json:"confidence"`
	Timestamp    time.Time `json:"timestamp"`
}

// Autoscaler drives predictive scaling decisions.
type Autoscaler struct {
	mu           sync.Mutex
	predictor    *Predictor
	policy       ScalingPolicy
	currentNodes int
	lastAction   time.Time
	decisions    []Decision
}

// NewAutoscaler creates a predictive autoscaler.
func NewAutoscaler(policy ScalingPolicy, initialNodes int) *Autoscaler {
	return &Autoscaler{
		predictor:    NewPredictor(1000),
		policy:       policy,
		currentNodes: initialNodes,
		lastAction:   time.Now().Add(-policy.Cooldown), // allow immediate first action
		decisions:    make([]Decision, 0, 100),
	}
}

// RecordLoad feeds a load sample to the autoscaler.
func (a *Autoscaler) RecordLoad(s LoadSample) {
	a.predictor.Record(s)
}

// Evaluate checks if scaling is needed based on predicted load.
// Returns the scaling decision.
func (a *Autoscaler) Evaluate() *Decision {
	a.mu.Lock()
	defer a.mu.Unlock()

	predictedCPU, confidence, err := a.predictor.Predict(a.policy.PredictionWindow)
	if err != nil {
		return &Decision{
			Action:       "none",
			CurrentNodes: a.currentNodes,
			TargetNodes:  a.currentNodes,
			Reason:       "insufficient data: " + err.Error(),
			Timestamp:    time.Now(),
		}
	}

	// Check cooldown
	if time.Since(a.lastAction) < a.policy.Cooldown {
		return &Decision{
			Action:       "none",
			CurrentNodes: a.currentNodes,
			TargetNodes:  a.currentNodes,
			Reason:       "cooldown active",
			PredictedCPU: predictedCPU,
			Confidence:   confidence,
			Timestamp:    time.Now(),
		}
	}

	// Check bounds
	if a.currentNodes >= a.policy.MaxNodes && predictedCPU > a.policy.ScaleUpThr {
		return &Decision{
			Action:       "none",
			CurrentNodes: a.currentNodes,
			TargetNodes:  a.currentNodes,
			Reason:       "at max capacity, still overloaded",
			PredictedCPU: predictedCPU,
			Confidence:   confidence,
			Timestamp:    time.Now(),
		}
	}

	if a.currentNodes <= a.policy.MinNodes && predictedCPU < a.policy.ScaleDownThr {
		return &Decision{
			Action:       "none",
			CurrentNodes: a.currentNodes,
			TargetNodes:  a.currentNodes,
			Reason:       "at min capacity, load is low",
			PredictedCPU: predictedCPU,
			Confidence:   confidence,
			Timestamp:    time.Now(),
		}
	}

	// Make decision
	decision := &Decision{
		CurrentNodes: a.currentNodes,
		PredictedCPU: predictedCPU,
		Confidence:   confidence,
		Timestamp:    time.Now(),
	}

	if predictedCPU > a.policy.ScaleUpThr {
		target := a.currentNodes + a.policy.StepSize
		if target > a.policy.MaxNodes {
			target = a.policy.MaxNodes
		}
		decision.Action = "scale_up"
		decision.TargetNodes = target
		decision.Reason = fmt.Sprintf("predicted CPU %.1f%% > threshold %.0f%%", predictedCPU, a.policy.ScaleUpThr)
		a.currentNodes = target
		a.lastAction = time.Now()
	} else if predictedCPU < a.policy.ScaleDownThr {
		target := a.currentNodes - a.policy.StepSize
		if target < a.policy.MinNodes {
			target = a.policy.MinNodes
		}
		decision.Action = "scale_down"
		decision.TargetNodes = target
		decision.Reason = fmt.Sprintf("predicted CPU %.1f%% < threshold %.0f%%", predictedCPU, a.policy.ScaleDownThr)
		a.currentNodes = target
		a.lastAction = time.Now()
	} else {
		decision.Action = "none"
		decision.TargetNodes = a.currentNodes
		decision.Reason = "within normal range"
	}

	a.decisions = append(a.decisions, *decision)
	if len(a.decisions) > 1000 {
		a.decisions = a.decisions[1:]
	}

	log.Printf("[Autoscaler] %s: %d→%d nodes (predicted CPU: %.1f%%, confidence: %.2f)",
		decision.Action, decision.CurrentNodes, decision.TargetNodes, predictedCPU, confidence)

	return decision
}

// SetPolicy updates the scaling policy at runtime.
func (a *Autoscaler) SetPolicy(p ScalingPolicy) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.policy = p
}

// CurrentNodes returns the current node count.
func (a *Autoscaler) CurrentNodes() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.currentNodes
}

// RecentDecisions returns the last N decisions.
func (a *Autoscaler) RecentDecisions(n int) []Decision {
	a.mu.Lock()
	defer a.mu.Unlock()
	if n > len(a.decisions) {
		n = len(a.decisions)
	}
	return a.decisions[len(a.decisions)-n:]
}
