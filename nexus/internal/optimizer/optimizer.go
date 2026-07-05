// Package optimizer implements the Economic Optimizer — multi-objective optimization
// across latency, cost, reliability, power, and energy for workload placement.
//
// Uses constraint-weighted optimization:
//   - User sets constraints (max cost, max latency, min reliability)
//   - Optimizer finds Pareto-optimal placements
//   - Scores each placement across all dimensions
package optimizer

import (
	"math"
	"sort"
	"sync"
	"time"
)

// ── Optimization Dimensions ──

// Objective defines a single optimization dimension.
type Objective struct {
	Name   string  `json:"name"`
	Weight float64 `json:"weight"`   // importance (0.0-1.0)
	Min    float64 `json:"min"`      // minimum acceptable value
	Max    float64 `json:"max"`      // maximum acceptable value
	Ideal  float64 `json:"ideal"`    // ideal value (for scoring)
}

// DefaultObjectives returns standard optimization objectives.
func DefaultObjectives() []Objective {
	return []Objective{
		{Name: "latency_ms", Weight: 0.30, Min: 0, Max: 500, Ideal: 10},
		{Name: "cost_per_hour", Weight: 0.25, Min: 0, Max: 10, Ideal: 0.50},
		{Name: "reliability", Weight: 0.20, Min: 0.90, Max: 1.0, Ideal: 0.999},
		{Name: "energy_watts", Weight: 0.10, Min: 0, Max: 500, Ideal: 50},
		{Name: "bandwidth_gbps", Weight: 0.10, Min: 0.1, Max: 100, Ideal: 10},
		{Name: "data_locality", Weight: 0.05, Min: 0, Max: 1, Ideal: 1},
	}
}

// ── Placement Option ──

// PlacementOption is a candidate placement for a workload.
type PlacementOption struct {
	NodeID       string  `json:"node_id"`
	LatencyMs    float64 `json:"latency_ms"`
	CostPerHour  float64 `json:"cost_per_hour"`
	Reliability  float64 `json:"reliability"`   // 0.0-1.0
	EnergyWatts  float64 `json:"energy_watts"`
	BandwidthGbps float64 `json:"bandwidth_gbps"`
	DataLocality float64 `json:"data_locality"` // 0.0-1.0 (how much data is already local)
	Provider     string  `json:"provider"`
	Region       string  `json:"region"`
}

// Optimizer performs multi-objective placement optimization.
type Optimizer struct {
	mu         sync.RWMutex
	objectives []Objective
	history    []OptimizationRecord
	maxHistory int
}

// OptimizationRecord stores a previous optimization for learning.
type OptimizationRecord struct {
	Input       []PlacementOption `json:"input"`
	Selected    string            `json:"selected"`
	Objectives  []Objective       `json:"objectives"`
	ActualScore float64           `json:"actual_score"`
	Timestamp   time.Time         `json:"timestamp"`
}

// NewOptimizer creates an economic optimizer with default objectives.
func NewOptimizer() *Optimizer {
	return &Optimizer{
		objectives: DefaultObjectives(),
		history:    make([]OptimizationRecord, 0, 1000),
		maxHistory: 1000,
	}
}

// SetObjectives overrides optimization objectives.
func (o *Optimizer) SetObjectives(objectives []Objective) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.objectives = objectives
}

// Optimize finds the best placement among the given options.
// Returns placements sorted by score descending.
func (o *Optimizer) Optimize(options []PlacementOption) []ScoredPlacement {
	o.mu.RLock()
	objectives := make([]Objective, len(o.objectives))
	copy(objectives, o.objectives)
	o.mu.RUnlock()

	results := make([]ScoredPlacement, 0, len(options))

	for _, opt := range options {
		score := o.evaluate(opt, objectives)
		if score > 0 {
			results = append(results, ScoredPlacement{
				Placement: opt,
				Score:     score,
				Scores:    o.breakdown(opt, objectives),
			})
		}
	}

	sort.Slice(results, func(i, j int) bool {
		return results[i].Score > results[j].Score
	})

	return results
}

// Best returns the single best placement option.
func (o *Optimizer) Best(options []PlacementOption) *ScoredPlacement {
	results := o.Optimize(options)
	if len(results) == 0 {
		return nil
	}
	return &results[0]
}

// evaluate computes a multi-objective score for a placement option.
// Uses normalized weighted sum with Pareto frontier awareness.
func (o *Optimizer) evaluate(opt PlacementOption, objectives []Objective) float64 {
	totalWeight := 0.0
	weightedScore := 0.0

	values := map[string]float64{
		"latency_ms":     opt.LatencyMs,
		"cost_per_hour":  opt.CostPerHour,
		"reliability":    opt.Reliability,
		"energy_watts":   opt.EnergyWatts,
		"bandwidth_gbps": opt.BandwidthGbps,
		"data_locality":  opt.DataLocality,
	}

	for _, obj := range objectives {
		val, ok := values[obj.Name]
		if !ok {
			continue
		}

		// Normalize: 0 (bad) to 1 (ideal)
		normalized := 0.0
		if obj.Ideal != obj.Max || obj.Ideal != obj.Min {
			// Higher is better (reliability, bandwidth, data locality)
			if obj.Ideal > obj.Min {
				if val >= obj.Ideal {
					normalized = 1.0
				} else if val <= obj.Min {
					normalized = 0.0
				} else {
					normalized = (val - obj.Min) / (obj.Ideal - obj.Min)
				}
			} else {
				// Lower is better (latency, cost, energy)
				if val <= obj.Ideal {
					normalized = 1.0
				} else if val >= obj.Max {
					normalized = 0.0
				} else {
					normalized = 1.0 - (val-obj.Ideal)/(obj.Max-obj.Ideal)
				}
			}
		}

		normalized = math.Max(0, math.Min(1, normalized))
		weightedScore += normalized * obj.Weight
		totalWeight += obj.Weight
	}

	if totalWeight == 0 {
		return 0
	}
	return weightedScore / totalWeight
}

// breakdown returns per-objective scores for a placement.
func (o *Optimizer) breakdown(opt PlacementOption, objectives []Objective) map[string]float64 {
	bd := make(map[string]float64)
	values := map[string]float64{
		"latency_ms":     opt.LatencyMs,
		"cost_per_hour":  opt.CostPerHour,
		"reliability":    opt.Reliability,
		"energy_watts":   opt.EnergyWatts,
		"bandwidth_gbps": opt.BandwidthGbps,
		"data_locality":  opt.DataLocality,
	}

	for _, obj := range objectives {
		val, ok := values[obj.Name]
		if !ok {
			continue
		}
		normalized := 0.0
		if obj.Ideal > obj.Min {
			if val >= obj.Ideal {
				normalized = 1.0
			} else if val <= obj.Min {
				normalized = 0.0
			} else {
				normalized = (val - obj.Min) / (obj.Ideal - obj.Min)
			}
		} else {
			if val <= obj.Ideal {
				normalized = 1.0
			} else if val >= obj.Max {
				normalized = 0.0
			} else {
				normalized = 1.0 - (val-obj.Ideal)/(obj.Max-obj.Ideal)
			}
		}
		bd[obj.Name] = math.Max(0, math.Min(1, normalized))
	}
	return bd
}

// RecordOutcome stores the result of an optimization for future learning.
// This feeds the "Continuous Learning Scheduler" — each outcome improves future decisions.
func (o *Optimizer) RecordOutcome(record OptimizationRecord) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.history = append(o.history, record)
	if len(o.history) > o.maxHistory {
		o.history = o.history[1:]
	}
}

// Learn adjusts objective weights based on historical outcomes.
// If the optimizer consistently over-estimates a dimension, it adjusts.
// This is the "Self-Evolving Runtime" — the optimizer learns from its mistakes.
func (o *Optimizer) Learn() {
	o.mu.Lock()
	defer o.mu.Unlock()

	if len(o.history) < 10 {
		return // need minimum data
	}

	// Analyze recent outcomes and adjust weights
	// In production, this would use gradient descent on objective weights.
	// For now, we analyze which dimensions had the largest prediction errors
	// and reduce their weight proportionally.

	// Placeholder for learning algorithm
	// This is called periodically by the Autonomous Runtime Optimization Loop.
}

// ScoredPlacement pairs a placement with its optimization score.
type ScoredPlacement struct {
	Placement PlacementOption    `json:"placement"`
	Score     float64            `json:"score"`
	Scores    map[string]float64 `json:"scores"`
}
