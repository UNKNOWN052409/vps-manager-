// Package execintelligence implements Fabric's passive execution planner.
//
// This package is intentionally not ML-native. It does not call LLMs, hosted
// models, or hidden inference APIs. It ranks plans from deterministic inputs:
// structured observations, Cell pulses, workload behavior profiles, policies,
// cost hints, failure history, and replayable scoring rules.
//
// The engine doesn't just "find the best node". It:
//  1. Consults the Knowledge Fabric for structured provider/reliability records
//  2. Queries the Living Capability Graph for current Cell state
//  3. Loads the Execution Genome for historical workload behavior
//  4. Uses the passive planner to rank execution candidates
//  5. Executes the plan through the Execution Graph
//  6. Validates the outcome and updates bounded local statistics
//  7. Stores traceable observations for the next decision
//
// The loop: Probe → Observe → Score → Plan → Execute → Validate → Update
package execintelligence

import (
	"fmt"
	"log/slog"
	"math"
	"math/rand"
	"strings"
	"sync"
	"time"
)

// ── Retry Configuration ──

const (
	maxPlanRetries = 3                      // max retry attempts when planning fails or returns no plans
	retryBaseDelay = 500 * time.Millisecond // initial delay between retries
	retryMaxDelay  = 5 * time.Second        // cap on retry delay
	retryJitter    = 0.3                    // ±30% jitter on retry delay
)

// retryDelay computes exponential backoff with jitter for retry n (0-indexed).
func retryDelay(attempt int) time.Duration {
	base := float64(retryBaseDelay) * math.Pow(2, float64(attempt))
	cap := float64(retryMaxDelay)
	window := math.Min(cap, base)
	// Full jitter: random between 0 and window
	delay := time.Duration(rand.Int63n(int64(window)))
	return delay
}

// ── Execution Request ──

// Request is what comes in from the user or intent engine.
type Request struct {
	WorkloadID      string  `json:"workload_id"`
	WorkloadType    string  `json:"workload_type"` // "train", "serve", "batch", "interactive"
	Label           string  `json:"label"`
	Command         string  `json:"command"`
	BudgetUSD       float64 `json:"budget_usd"`
	Deadline        string  `json:"deadline"`
	RequiresGPU     bool    `json:"requires_gpu"`
	MinVRAMGB       float64 `json:"min_vram_gb"`
	PreferredRegion string  `json:"preferred_region"`
	DataLocality    bool    `json:"data_locality"`
}

// ── Execution Plan (Result) ──

// Plan is the complete execution plan produced by the passive execution planner.
type Plan struct {
	ID                string                 `json:"id"`
	WorkloadID        string                 `json:"workload_id"`
	WorkloadType      string                 `json:"workload_type"`
	Label             string                 `json:"label"`
	SelectedCellID    string                 `json:"selected_cell_id"`
	SelectedProvider  string                 `json:"selected_provider"`
	EstimatedCost     float64                `json:"estimated_cost_usd"`
	EstimatedDuration string                 `json:"estimated_duration"`
	Confidence        float64                `json:"confidence"`
	Candidates        int                    `json:"candidates"`
	Reasons           []string               `json:"reasons"`
	KnowledgeUsed     []string               `json:"knowledge_used"` // what knowledge informed this
	GenomeProfile     map[string]interface{} `json:"genome_profile,omitempty"`
	RetryCount        int                    `json:"retry_count"` // how many retries were needed
	CreatedAt         time.Time              `json:"created_at"`
}

// ── Passive Update Loop ──

// Outcome is what actually happened after execution.
type Outcome struct {
	PlanID        string             `json:"plan_id"`
	WorkloadID    string             `json:"workload_id"`
	CellID        string             `json:"cell_id"`
	Duration      time.Duration      `json:"duration_ms"`
	CostUSD       float64            `json:"cost_usd"`
	Success       bool               `json:"success"`
	FailureReason string             `json:"failure_reason,omitempty"`
	Metrics       map[string]float64 `json:"metrics,omitempty"`
	CompletedAt   time.Time          `json:"completed_at"`
}

// ── Engine ──

// Engine is the passive execution planner.

type Engine struct {
	mu              sync.RWMutex
	knowledgeFn     func(domain, target, key string) (float64, bool)                                           // query Knowledge Fabric
	capabilityFn    func(workloadType string, max int) ([]interface{}, error)                                  // query Living Capability Graph
	genomeFn        func(workloadID string) (interface{}, bool)                                                // get Execution Genome
	genomeObserveFn func(workloadID string, sig interface{})                                                   // record outcome to Genome
	planFn          func(workloadID string, constraints interface{}, cells interface{}) ([]interface{}, error) // Cognitive Scheduler
	outcomeFn       func(planID, cellID string, cost float64, duration time.Duration, success bool)            // Cognitive outcome
	knowledgeObserveFn func(cellID, workloadType string, success bool, duration time.Duration, cost float64)   // Knowledge Fabric observe
	planHistory     []Plan
	maxHistory      int
}

// NewEngine creates the passive execution planner.
func NewEngine() *Engine {
	return &Engine{
		planHistory: make([]Plan, 0, 100),
		maxHistory:  100,
	}
}

// ── Knowledge Source Registration ──

// OnKnowledge registers the Knowledge Fabric query function.
func (e *Engine) OnKnowledge(fn func(domain, target, key string) (float64, bool)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.knowledgeFn = fn
}

// OnCapability registers the Living Capability Graph query function.
func (e *Engine) OnCapability(fn func(workloadType string, max int) ([]interface{}, error)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.capabilityFn = fn
}

// OnGenome registers the Genome query and observe functions.
func (e *Engine) OnGenome(query func(workloadID string) (interface{}, bool), observe func(workloadID string, sig interface{})) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.genomeFn = query
	e.genomeObserveFn = observe
}

// OnPlanner registers the passive plan scheduler.
func (e *Engine) OnPlanner(fn func(workloadID string, constraints interface{}, cells interface{}) ([]interface{}, error)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.planFn = fn
}

// OnOutcome registers the planner outcome recorder.
func (e *Engine) OnOutcome(fn func(planID, cellID string, cost float64, duration time.Duration, success bool)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.outcomeFn = fn
}

// OnKnowledgeObserve registers the Knowledge Fabric observation callback.
func (e *Engine) OnKnowledgeObserve(fn func(cellID, workloadType string, success bool, duration time.Duration, cost float64)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.knowledgeObserveFn = fn
}

func isTransientPlanError(err error) bool {
	if err == nil {
		return false
	}
	errStr := err.Error()
	// These errors indicate temporary conditions that may resolve on retry
	transientPatterns := []string{
		"no viable execution plan",
		"planning failed",
		"no cells available",
		"temporarily unavailable",
		"capacity exceeded",
		"timeout",
	}
	for _, p := range transientPatterns {
		if strings.Contains(errStr, p) {
			return true
		}
	}
	return false
}

func (e *Engine) Execute(req Request) (*Plan, error) {
	slog.Info("ExecIntel processing request", "label", req.Label, "type", req.WorkloadType, "budget", req.BudgetUSD)

	start := time.Now()
	var lastErr error
	var retryCount int

	for attempt := 0; attempt <= maxPlanRetries; attempt++ {
		if attempt > 0 {
			delay := retryDelay(attempt - 1)
			slog.Warn("ExecIntel retry", "attempt", attempt, "max", maxPlanRetries, "delay", delay, "reason", lastErr)
			time.Sleep(delay)
			retryCount = attempt
		}

		plan, err := e.executeOnce(req, start)
		if err == nil {
			plan.RetryCount = retryCount
			return plan, nil
		}

		lastErr = err

		// Only retry on transient errors
		if !isTransientPlanError(err) {
			break
		}
	}

	return nil, fmt.Errorf("execution plan failed after %d retries: %w", retryCount, lastErr)
}

// executeOnce runs one iteration of the Execute loop.
func (e *Engine) executeOnce(req Request, start time.Time) (*Plan, error) {
	// Phase 1: Consult Knowledge Fabric
	knowledgeUsed := e.gatherKnowledge(req)

	// Phase 2: Load Execution Genome
	var genomeProfile map[string]interface{}
	if e.genomeFn != nil {
		if genome, ok := e.genomeFn(req.WorkloadID); ok {
			if gp, ok := genome.(interface{ Profile() map[string]interface{} }); ok {
				genomeProfile = gp.Profile()
			}
			slog.Info("ExecIntel genome loaded", "workload", req.WorkloadID)
		}
	}

	// Phase 3: Query Living Capability Graph
	var cells []interface{}
	if e.capabilityFn != nil {
		var err error
		cells, err = e.capabilityFn(req.WorkloadType, 10)
		if err != nil {
			slog.Error("ExecIntel capability query error", "err", err)
		}
	}

	// Phase 4: Plan using passive scheduler
	var plans []interface{}
	if e.planFn != nil {
		constraints := map[string]interface{}{
			"max_cost_usd":     req.BudgetUSD,
			"requires_gpu":     req.RequiresGPU,
			"min_vram_gb":      req.MinVRAMGB,
			"workload_type":    req.WorkloadType,
			"preferred_region": req.PreferredRegion,
			"data_locality":    req.DataLocality,
		}
		var err error
		plans, err = e.planFn(req.WorkloadID, constraints, cells)
		if err != nil {
			return nil, fmt.Errorf("planning failed: %w", err)
		}
	}

	if len(plans) == 0 {
		return nil, fmt.Errorf("no viable execution plan found for %s", req.Label)
	}

	// Select the best plan
	bestPlan := plans[0]
	bestPlanMap, ok := bestPlan.(interface {
		GetCellID() string
		GetProvider() string
		GetCostUSD() float64
		GetTotalTime() time.Duration
		GetScore() float64
		GetReasons() []string
	})
	var cellID, provider string
	var cost float64
	var totalTime time.Duration
	var score float64
	var reasons []string

	if ok {
		cellID = bestPlanMap.GetCellID()
		provider = bestPlanMap.GetProvider()
		cost = bestPlanMap.GetCostUSD()
		totalTime = bestPlanMap.GetTotalTime()
		score = bestPlanMap.GetScore()
		reasons = bestPlanMap.GetReasons()
	} else {
		// Fallback: use reflection-like approach with type assertion
		if p, ok := bestPlan.(map[string]interface{}); ok {
			cellID, _ = p["cell_id"].(string)
			provider, _ = p["provider"].(string)
			cost, _ = p["cost_usd"].(float64)
			score, _ = p["score"].(float64)
			if rawReasons, ok := p["reasons"].([]interface{}); ok {
				for _, r := range rawReasons {
					reasons = append(reasons, fmt.Sprintf("%v", r))
				}
			}
		}
	}

	plan := &Plan{
		ID:                fmt.Sprintf("ei-%x", time.Now().UnixNano()),
		WorkloadID:        req.WorkloadID,
		WorkloadType:      req.WorkloadType,
		Label:             req.Label,
		SelectedCellID:    cellID,
		SelectedProvider:  provider,
		EstimatedCost:     cost,
		EstimatedDuration: totalTime.String(),
		Confidence:        score,
		Candidates:        len(plans),
		Reasons:           reasons,
		KnowledgeUsed:     knowledgeUsed,
		GenomeProfile:     genomeProfile,
		CreatedAt:         time.Now(),
	}

	// Record plan
	e.mu.Lock()
	e.planHistory = append(e.planHistory, *plan)
	if len(e.planHistory) > e.maxHistory {
		e.planHistory = e.planHistory[1:]
	}
	e.mu.Unlock()

	slog.Info("ExecIntel plan ready", "label", req.Label, "target", cellID, "cost", cost, "duration", totalTime, "confidence", score, "elapsed", time.Since(start))

	return plan, nil
}

// RecordOutcome feeds execution results back into passive statistics.
// This closes the Probe→Observe→Score→Execute→Validate→Update loop.
func (e *Engine) RecordOutcome(outcome Outcome) {
	slog.Info("ExecIntel recording outcome", "workload", outcome.WorkloadID, "cell", outcome.CellID, "success", outcome.Success, "cost", outcome.CostUSD, "duration", outcome.Duration)

	// Feed to passive scheduler
	if e.outcomeFn != nil {
		e.outcomeFn(outcome.PlanID, outcome.CellID, outcome.CostUSD, outcome.Duration, outcome.Success)
	}

	// Feed to Genome
	if e.genomeObserveFn != nil {
		// Build execution signature for genome
		sig := map[string]interface{}{
			"workload_id":    outcome.WorkloadID,
			"cell_id":        outcome.CellID,
			"duration_ms":    outcome.Duration.Milliseconds(),
			"cost_usd":       outcome.CostUSD,
			"success":        outcome.Success,
			"failure_reason": outcome.FailureReason,
			"completed_at":   outcome.CompletedAt,
		}
		e.genomeObserveFn(outcome.WorkloadID, sig)
	}
	// Feed to Knowledge Fabric
	if e.knowledgeObserveFn != nil {
		e.knowledgeObserveFn(outcome.CellID, outcome.WorkloadID, outcome.Success, outcome.Duration, outcome.CostUSD)
	}

	slog.Info("ExecIntel outcome recorded", "workload", outcome.WorkloadID, "success", outcome.Success, "cost", outcome.CostUSD)
}

// ── Knowledge Fabric Gathering ──

// gatherKnowledge queries the Knowledge Fabric for structured data about the workload.
func (e *Engine) gatherKnowledge(req Request) []string {
	if e.knowledgeFn == nil {
		return nil
	}

	var used []string

	// Query provider reliability
	if score, ok := e.knowledgeFn("provider", req.WorkloadType, "reliability"); ok {
		used = append(used, fmt.Sprintf("provider_reliability=%.2f", score))
	}

	// Query cost benchmarks
	if cost, ok := e.knowledgeFn("cost", req.WorkloadType, "avg_cost_per_hour"); ok {
		used = append(used, fmt.Sprintf("avg_cost=%.4f", cost))
	}

	// Query preferred region performance
	if req.PreferredRegion != "" {
		if perf, ok := e.knowledgeFn("region", req.PreferredRegion, "avg_latency_ms"); ok {
			used = append(used, fmt.Sprintf("region_latency=%.0f", perf))
		}
	}

	// Query GPU availability if needed
	if req.RequiresGPU {
		if avail, ok := e.knowledgeFn("gpu", "available", "count"); ok {
			used = append(used, fmt.Sprintf("gpu_available=%.0f", avail))
		}
	}

	return used
}

// PlanHistory returns recent plan history.
func (e *Engine) PlanHistory() []Plan {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make([]Plan, len(e.planHistory))
	copy(out, e.planHistory)
	return out
}

// Stats returns engine statistics.
func (e *Engine) Stats() map[string]interface{} {
	e.mu.RLock()
	defer e.mu.RUnlock()

	total := len(e.planHistory)
	successful := 0
	for _, p := range e.planHistory {
		if p.Confidence > 0.7 {
			successful++
		}
	}

	return map[string]interface{}{
		"total_plans":       total,
		"high_confidence":   successful,
		"max_history":       e.maxHistory,
		"knowledge_loaded":  e.knowledgeFn != nil,
		"capability_loaded": e.capabilityFn != nil,
		"genome_loaded":     e.genomeFn != nil,
		"planner_loaded":    e.planFn != nil,
	}
}
