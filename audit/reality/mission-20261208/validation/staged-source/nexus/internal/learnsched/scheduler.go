// Package learnsched implements the continuous passive-update scheduler with
// shadow execution. It observes execution outcomes and adjusts bounded local
// scoring weights. It does not train models, exchange model weights, or call AI.
//
// Key features:
//   - Local weight updates from workload outcomes
//   - Shadow execution: passive replicas for failover and validation
//   - Bounded heuristic adjustment based on feedback
//   - Structured observation exchange through Knowledge Fabric, not learned models
//
// The passive loop:
//
//	Schedule → Execute → Observe → Score → Update → Repeat
package learnsched

import (
	"log/slog"
	"math"
	"sync"
	"time"
)

// ── Execution Record ──

// ExecutionOutcome captures the result of a scheduled execution.
type ExecutionOutcome struct {
	WorkloadID     string        `json:"workload_id"`
	NodeID         string        `json:"node_id"`
	ScheduledScore float64       `json:"scheduled_score"` // score at scheduling time
	ActualDuration time.Duration `json:"actual_duration"`
	ActualCPU      float64       `json:"actual_cpu"`
	ActualRAM      float64       `json:"actual_ram"`
	Failed         bool          `json:"failed"`
	FailureReason  string        `json:"failure_reason,omitempty"`
	CompletedAt    time.Time     `json:"completed_at"`
}

// ── Shadow Execution ──

// ShadowSpec describes a shadow (passive replica) for failover/validation.
type ShadowSpec struct {
	PrimaryNodeID string    `json:"primary_node_id"`
	ShadowNodeID  string    `json:"shadow_node_id"`
	WorkloadID    string    `json:"workload_id"`
	Ready         bool      `json:"ready"`
	LastSynced    time.Time `json:"last_synced"`
}

// ── Continuous Passive-Update Scheduler ──

// Scheduler continuously adjusts local scoring weights from execution outcomes.
type Scheduler struct {
	mu       sync.RWMutex
	outcomes []ExecutionOutcome
	shadows  map[string]*ShadowSpec // workload ID → shadow

	// Scoring weights, updated by the passive outcome loop.
	cpuWeight         float64
	ramWeight         float64
	latencyWeight     float64
	reliabilityWeight float64
	costWeight        float64
	localityWeight    float64

	// Passive update parameters.
	learningRate    float64
	momentum        float64
	explorationRate float64 // probability of trying non-optimal placement
}

// NewScheduler creates a continuous learning scheduler.
func NewScheduler() *Scheduler {
	return &Scheduler{
		outcomes:          make([]ExecutionOutcome, 0, 1000),
		shadows:           make(map[string]*ShadowSpec),
		cpuWeight:         0.25,
		ramWeight:         0.20,
		latencyWeight:     0.20,
		reliabilityWeight: 0.15,
		costWeight:        0.15,
		localityWeight:    0.05,
		learningRate:      0.01,
		momentum:          0.9,
		explorationRate:   0.1,
	}
}

// RecordOutcome feeds an execution result to the passive update loop.
func (s *Scheduler) RecordOutcome(outcome ExecutionOutcome) {
	s.mu.Lock()
	s.outcomes = append(s.outcomes, outcome)
	if len(s.outcomes) > 1000 {
		s.outcomes = s.outcomes[1:]
	}
	s.mu.Unlock()

	// Update synchronously, bounded by caller rate.
	// In production, use a worker pool if throughput exceeds 100 executions/sec.
	s.learnFromOutcome(outcome)
}

// learnFromOutcome adjusts scheduling weights based on a single execution.
// This is bounded heuristic tuning, not ML training.
func (s *Scheduler) learnFromOutcome(outcome ExecutionOutcome) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if len(s.outcomes) < 10 {
		return // need some history for meaningful adjustments
	}

	// Calculate scoring error.
	predictedScore := outcome.ScheduledScore
	actualScore := s.computeActualScore(outcome)
	error := predictedScore - actualScore

	// Adjust weights with a small bounded correction.
	// If a dimension was over-weighted, reduce its weight.
	// If under-weighted, increase it.
	adjustment := s.learningRate * error

	s.cpuWeight -= adjustment * 0.2
	s.ramWeight -= adjustment * 0.15
	s.latencyWeight -= adjustment * 0.15
	s.reliabilityWeight -= adjustment * 0.15
	s.costWeight -= adjustment * 0.1
	s.localityWeight -= adjustment * 0.05

	// Normalize weights to sum to 1.0
	total := s.cpuWeight + s.ramWeight + s.latencyWeight + s.reliabilityWeight + s.costWeight + s.localityWeight
	if total > 0 {
		s.cpuWeight /= total
		s.ramWeight /= total
		s.latencyWeight /= total
		s.reliabilityWeight /= total
		s.costWeight /= total
		s.localityWeight /= total
	}

	slog.Info("Updated scheduling weights", "cpu", s.cpuWeight, "ram", s.ramWeight, "latency", s.latencyWeight, "reliability", s.reliabilityWeight, "cost", s.costWeight, "locality", s.localityWeight, "error", error)
}

// computeActualScore calculates a post-hoc score for an execution outcome.
func (s *Scheduler) computeActualScore(outcome ExecutionOutcome) float64 {
	score := 1.0

	if outcome.Failed {
		score -= 0.8
	}

	// CPU efficiency: if actual CPU << scheduled, we over-provisioned
	if outcome.ActualCPU > 0 && outcome.ActualCPU < 0.2 {
		score -= 0.1 // moderate over-provisioning
	}

	// Duration penalty for slow execution
	if outcome.ActualDuration > 5*time.Minute {
		score -= 0.1
	}

	return math.Max(0, score)
}

// CreateShadow creates a passive replica for instant failover.
func (s *Scheduler) CreateShadow(primaryNodeID, shadowNodeID, workloadID string) *ShadowSpec {
	s.mu.Lock()
	defer s.mu.Unlock()

	shadow := &ShadowSpec{
		PrimaryNodeID: primaryNodeID,
		ShadowNodeID:  shadowNodeID,
		WorkloadID:    workloadID,
		Ready:         true,
		LastSynced:    time.Now(),
	}
	s.shadows[workloadID] = shadow

	slog.Info("Shadow created for workload", "workload", workloadID, "primary", primaryNodeID, "shadow", shadowNodeID)
	return shadow
}

// GetShadow returns the shadow spec for a workload.
func (s *Scheduler) GetShadow(workloadID string) *ShadowSpec {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.shadows[workloadID]
}

// ShouldExplore returns whether the scheduler should try a non-optimal placement
// (exploration vs exploitation trade-off).
func (s *Scheduler) ShouldExplore() bool {
	return math.Mod(float64(time.Now().Unix()), 100.0)/100.0 < s.explorationRate
}

// Weights returns the current passive scheduling weights.
func (s *Scheduler) Weights() map[string]float64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return map[string]float64{
		"cpu":         s.cpuWeight,
		"ram":         s.ramWeight,
		"latency":     s.latencyWeight,
		"reliability": s.reliabilityWeight,
		"cost":        s.costWeight,
		"locality":    s.localityWeight,
	}
}

// SetLearningRate adjusts how fast the passive weights adapt.
func (s *Scheduler) SetLearningRate(rate float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.learningRate = math.Max(0.001, math.Min(0.1, rate))
}

// RecentOutcomes returns the last N execution outcomes.
func (s *Scheduler) RecentOutcomes(n int) []ExecutionOutcome {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if n > len(s.outcomes) {
		n = len(s.outcomes)
	}
	return s.outcomes[len(s.outcomes)-n:]
}

// Stats returns learning scheduler statistics.
func (s *Scheduler) Stats() map[string]interface{} {
	s.mu.RLock()
	defer s.mu.RUnlock()

	totalExecutions := len(s.outcomes)
	failed := 0
	for _, o := range s.outcomes {
		if o.Failed {
			failed++
		}
	}
	successRate := 1.0
	if totalExecutions > 0 {
		successRate = float64(totalExecutions-failed) / float64(totalExecutions)
	}

	return map[string]interface{}{
		"total_executions": totalExecutions,
		"failed":           failed,
		"success_rate":     math.Round(successRate*1000) / 10,
		"shadows":          len(s.shadows),
		"exploration_rate": s.explorationRate,
		"learning_rate":    s.learningRate,
		"weights": map[string]float64{
			"cpu":         s.cpuWeight,
			"ram":         s.ramWeight,
			"latency":     s.latencyWeight,
			"reliability": s.reliabilityWeight,
			"cost":        s.costWeight,
			"locality":    s.localityWeight,
		},
	}
}
