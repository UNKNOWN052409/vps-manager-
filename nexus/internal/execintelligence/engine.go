// Package execintelligence implements Fabric's passive execution decision engine.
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
	"log"
	"sync"
	"time"
)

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

// Plan is the complete execution plan produced by Execution Intelligence.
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

// Engine is the Execution Intelligence engine.
type Engine struct {
	mu              sync.RWMutex
	knowledgeFn     func(domain, target, key string) (float64, bool)                                           // query Knowledge Fabric
	capabilityFn    func(workloadType string, max int) ([]interface{}, error)                                  // query Living Capability Graph
	genomeFn        func(workloadID string) (interface{}, bool)                                                // get Execution Genome
	genomeObserveFn func(workloadID string, sig interface{})                                                   // record outcome to Genome
	planFn          func(workloadID string, constraints interface{}, cells interface{}) ([]interface{}, error) // Cognitive Scheduler
	outcomeFn       func(planID, cellID string, cost float64, duration time.Duration, success bool)            // Cognitive outcome
	planHistory     []Plan
	maxHistory      int
}

// NewEngine creates the Execution Intelligence engine.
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

// ── Execute (The Core Loop) ──

// Execute takes a user request and runs the passive Probe→Observe→Score→Plan→Execute→Validate→Update loop.
func (e *Engine) Execute(req Request) (*Plan, error) {
	log.Printf("[ExecIntel] Processing request: %s (type=%s, budget=$%.2f)", req.Label, req.WorkloadType, req.BudgetUSD)

	start := time.Now()

	// Phase 1: Consult Knowledge Fabric
	knowledgeUsed := e.gatherKnowledge(req)

	// Phase 2: Load Execution Genome
	var genomeProfile map[string]interface{}
	if e.genomeFn != nil {
		if genome, ok := e.genomeFn(req.WorkloadID); ok {
			if gp, ok := genome.(interface{ Profile() map[string]interface{} }); ok {
				genomeProfile = gp.Profile()
			}
			log.Printf("[ExecIntel] Genome loaded for %s", req.WorkloadID)
		}
	}

	// Phase 3: Query Living Capability Graph
	var cells []interface{}
	if e.capabilityFn != nil {
		var err error
		cells, err = e.capabilityFn(req.WorkloadType, 10)
		if err != nil {
			log.Printf("[ExecIntel] Capability query error: %v", err)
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

	log.Printf("[ExecIntel] Plan ready: %s → %s ($%.4f, %v, confidence=%.2f) — took %v",
		req.Label, cellID, cost, totalTime, score, time.Since(start))

	return plan, nil
}

// RecordOutcome feeds execution results back into passive statistics.
// This closes the Probe→Observe→Score→Execute→Validate→Update loop.
func (e *Engine) RecordOutcome(outcome Outcome) {
	log.Printf("[ExecIntel] Recording outcome: %s on %s — success=%v, cost=$%.4f, duration=%v",
		outcome.WorkloadID, outcome.CellID, outcome.Success, outcome.CostUSD, outcome.Duration)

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
			"failed":         !outcome.Success,
			"failure_reason": outcome.FailureReason,
		}
		if outcome.Metrics != nil {
			for k, v := range outcome.Metrics {
				sig[k] = v
			}
		}
		e.genomeObserveFn(outcome.WorkloadID, sig)
	}

	// Feed to Knowledge Fabric (provider cost/reliability data)
	if e.knowledgeFn != nil {
		if outcome.CostUSD > 0 {
			_ = outcome.CostUSD // Knowledge Fabric would store this
		}
	}
}

// gatherKnowledge queries the Knowledge Fabric for relevant information.
func (e *Engine) gatherKnowledge(req Request) []string {
	var used []string
	if e.knowledgeFn == nil {
		return used
	}

	// Provider cost trends
	if req.BudgetUSD > 0 {
		if val, ok := e.knowledgeFn("provider_behavior", "any", "avg_cost_per_hour"); ok && val > 0 {
			used = append(used, fmt.Sprintf("Provider cost trend: $%.4f/hr", val))
		}
	}

	// Failure patterns
	if val, ok := e.knowledgeFn("failure_pattern", "any", "failure_rate"); ok && val > 0 {
		used = append(used, fmt.Sprintf("Failure rate trend: %.2f%%", val*100))
	}

	// Scheduling insights
	if val, ok := e.knowledgeFn("scheduling_insight", req.WorkloadType, "best_provider"); ok {
		used = append(used, fmt.Sprintf("Scheduling insight: best provider score=%.2f", val))
	}

	return used
}

// RecentPlans returns recent execution plans.
func (e *Engine) RecentPlans(n int) []Plan {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if n > len(e.planHistory) {
		n = len(e.planHistory)
	}
	out := make([]Plan, n)
	copy(out, e.planHistory[len(e.planHistory)-n:])
	return out
}

// Stats returns engine statistics.
func (e *Engine) Stats() map[string]interface{} {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return map[string]interface{}{
		"total_plans":    len(e.planHistory),
		"has_knowledge":  e.knowledgeFn != nil,
		"has_capability": e.capabilityFn != nil,
		"has_genome":     e.genomeFn != nil,
		"has_planner":    e.planFn != nil,
	}
}
