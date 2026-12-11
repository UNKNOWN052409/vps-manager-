// Package intent implements the Intent Engine — the core abstraction where users
// specify only the desired outcome, and the runtime decides execution.
//
// Users express intents like:
//
//	"Run this model, budget $4, need answer in 5 minutes"
//	"Deploy this web service, <10ms p99 latency, us-east region"
//	"Train this model, 8 GPUs, checkpoint every hour"
//
// The Intent Engine compiles these into execution plans, negotiates resources,
// and manages the full lifecycle — placement, execution, monitoring, recovery.
package intent

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"
)

// ── Intent ──

// Status represents the lifecycle state of an intent.
type Status string

const (
	StatusPending     Status = "pending"
	StatusCompiling   Status = "compiling"
	StatusNegotiating Status = "negotiating"
	StatusDeploying   Status = "deploying"
	StatusRunning     Status = "running"
	StatusMigrating   Status = "migrating"
	StatusCompleted   Status = "completed"
	StatusFailed      Status = "failed"
	StatusCancelled   Status = "cancelled"
)

// Intent is a user's desired outcome. It is the top-level abstraction in the runtime.
type Intent struct {
	ID        string            `json:"id"`
	Label     string            `json:"label"`   // user-friendly name
	Goal      string            `json:"goal"`    // what to achieve ("run model", "serve web app")
	Payload   string            `json:"payload"` // what to run (model path, container image, command)
	Budget    *Budget           `json:"budget,omitempty"`
	Deadline  *time.Time        `json:"deadline,omitempty"`
	Tags      map[string]string `json:"tags,omitempty"`
	CreatedAt time.Time         `json:"created_at"`
	Status    Status            `json:"status"`
	Owner     string            `json:"owner"`    // user label who submitted this
	Priority  int               `json:"priority"` // 0=normal, 1=high, 2=critical

	// Compiled plan (set by the engine)
	Plan *ExecutionPlan `json:"plan,omitempty"`
}

// Budget constrains resource usage for an intent.
type Budget struct {
	MaxCostUSD  float64 `json:"max_cost_usd,omitempty"`
	MaxRAMGB    float64 `json:"max_ram_gb,omitempty"`
	MaxGPUs     int     `json:"max_gpus,omitempty"`
	MaxDuration string  `json:"max_duration,omitempty"` // e.g. "30m", "2h"
	MaxNodes    int     `json:"max_nodes,omitempty"`
}

// ── Execution Plan ──

// ExecutionPlan is the compiled output of an intent — a DAG of steps.
type ExecutionPlan struct {
	IntentID  string          `json:"intent_id"`
	Steps     []ExecutionStep `json:"steps"`
	TotalCost float64         `json:"total_cost_est"`
	TotalTime time.Duration   `json:"total_time_est"`
	CreatedAt time.Time       `json:"created_at"`
	Version   int             `json:"version"`
	Status    string          `json:"status,omitempty"` // "", "budget_exceeded", "deadline_missed" // bumped on re-plan
}

// ExecutionStep is a single unit of work in the plan.
type ExecutionStep struct {
	ID          string     `json:"id"`
	Action      string     `json:"action"`     // "provision", "deploy", "execute", "monitor", "cleanup"
	Target      string     `json:"target"`     // node ID or "any"
	Payload     string     `json:"payload"`    // command or spec
	DependsOn   []string   `json:"depends_on"` // step IDs that must complete first
	Status      Status     `json:"status"`
	Result      string     `json:"result,omitempty"`
	StartedAt   *time.Time `json:"started_at,omitempty"`
	CompletedAt *time.Time `json:"completed_at,omitempty"`
	Retries     int        `json:"retries"`
	MaxRetries  int        `json:"max_retries"`
}

// ── Engine ──

// Engine compiles intents into execution plans and manages their lifecycle.
type Engine struct {
	mu        sync.RWMutex
	intents   map[string]*Intent
	plans     map[string]*ExecutionPlan
	handlers  map[string]StepHandler // action → handler
	execMu    sync.Mutex
	executing map[string]bool // guards against concurrent Execute() calls
}

// StepHandler executes a single step of an execution plan.
type StepHandler func(ctx context.Context, step *ExecutionStep, intent *Intent) error

// NewEngine creates an intent engine.
func NewEngine() *Engine {
	return &Engine{
		intents:   make(map[string]*Intent),
		plans:     make(map[string]*ExecutionPlan),
		handlers:  make(map[string]StepHandler),
		executing: make(map[string]bool),
	}
}

// RegisterHandler registers a handler for a specific action type.
func (e *Engine) RegisterHandler(action string, handler StepHandler) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.handlers[action] = handler
}

// SubmitIntent registers a new intent for execution.
func (e *Engine) SubmitIntent(intent *Intent) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	if _, exists := e.intents[intent.ID]; exists {
		return fmt.Errorf("intent %s already exists", intent.ID)
	}

	intent.Status = StatusPending
	intent.CreatedAt = time.Now()
	e.intents[intent.ID] = intent
	return nil
}

// Compile generates an execution plan from an intent.
func (e *Engine) Compile(intentID string) (*ExecutionPlan, error) {
	e.mu.Lock()
	intent, ok := e.intents[intentID]
	if !ok {
		e.mu.Unlock()
		return nil, fmt.Errorf("intent %s not found", intentID)
	}
	intent.Status = StatusCompiling
	e.mu.Unlock()

	plan := &ExecutionPlan{
		IntentID:  intentID,
		CreatedAt: time.Now(),
		Version:   1,
	}

	// Compile intent goal into execution steps
	// The compiler translates high-level goals into concrete actions.
	steps := e.compileGoal(intent)
	plan.Steps = steps

	// Estimate cost and time
	plan.TotalCost = estimateCost(steps)
	plan.TotalTime = estimateTime(steps)

	// ── Budget / Deadline Enforcement ──
	// Validate that the compiled plan fits within constraints.
	// If a constraint would be violated, mark it and let the caller decide.
	if err := ValidateBudget(intent.Budget, steps); err != nil {
		slog.Warn("Intent budget validation failed", "intent", intentID, "error", err)
		plan.Status = "budget_exceeded"
	}
	if err := ValidateDeadline(intent.Deadline); err != nil {
		slog.Warn("Intent deadline validation failed", "intent", intentID, "error", err)
		plan.Status = "deadline_missed"
	}

	e.mu.Lock()
	e.plans[intentID] = plan
	intent.Plan = plan
	intent.Status = StatusNegotiating
	e.mu.Unlock()

	return plan, nil
}

// Execute runs an execution plan by dispatching each step to its handler.
func (e *Engine) Execute(ctx context.Context, intentID string) error {
	// Guard: only one goroutine may execute an intent at a time.
	e.execMu.Lock()
	if e.executing[intentID] {
		e.execMu.Unlock()
		return fmt.Errorf("intent %s is already executing", intentID)
	}
	e.executing[intentID] = true
	e.execMu.Unlock()
	defer func() {
		e.execMu.Lock()
		delete(e.executing, intentID)
		e.execMu.Unlock()
	}()

	e.mu.RLock()
	plan, ok := e.plans[intentID]
	intent, iok := e.intents[intentID]
	e.mu.RUnlock()

	if !ok || !iok {
		return fmt.Errorf("plan/intent %s not found", intentID)
	}

	intent.Status = StatusDeploying

	// Track completed steps
	completed := make(map[string]bool)

	for i := range plan.Steps {
		step := &plan.Steps[i]
		// Check dependencies
		allDepsMet := true
		for _, dep := range step.DependsOn {
			if !completed[dep] {
				allDepsMet = false
				break
			}
		}
		if !allDepsMet {
			continue
		}

		// Find handler
		e.mu.RLock()
		handler, ok := e.handlers[step.Action]
		e.mu.RUnlock()

		if !ok {
			step.Status = StatusFailed
			step.Result = fmt.Sprintf("no handler for action: %s", step.Action)
			return fmt.Errorf("step %s: %s", step.ID, step.Result)
		}

		// Execute step with retries
		now := time.Now()
		step.StartedAt = &now
		step.Status = StatusRunning

		var lastErr error
		for attempt := 0; attempt <= step.MaxRetries; attempt++ {
			if err := handler(ctx, step, intent); err != nil {
				lastErr = err
				step.Retries++
				continue
			}
			lastErr = nil
			break
		}

		if lastErr != nil {
			step.Status = StatusFailed
			step.Result = lastErr.Error()
			intent.Status = StatusFailed
			return fmt.Errorf("step %s failed after %d retries: %w", step.ID, step.Retries, lastErr)
		}

		now2 := time.Now()
		step.CompletedAt = &now2
		step.Status = StatusCompleted
		completed[step.ID] = true
	}

	intent.Status = StatusCompleted
	return nil
}

// GetIntent returns an intent by ID.
func (e *Engine) GetIntent(id string) *Intent {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.intents[id]
}

// ListIntents returns all intents.
func (e *Engine) ListIntents() []*Intent {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make([]*Intent, 0, len(e.intents))
	for _, v := range e.intents {
		out = append(out, v)
	}
	return out
}

// CancelIntent cancels a running intent.
func (e *Engine) CancelIntent(id string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	intent, ok := e.intents[id]
	if !ok {
		return fmt.Errorf("intent %s not found", id)
	}
	intent.Status = StatusCancelled
	return nil
}

// ── Compilation Logic ──

// compileGoal translates a high-level intent into concrete execution steps.
// This is the "Execution Compiler" — it transforms applications into optimized
// distributed execution plans.
func (e *Engine) compileGoal(intent *Intent) []ExecutionStep {
	var steps []ExecutionStep

	switch intent.Goal {
	case "run", "execute", "train":
		// Run-style intents execute the provided command. Do not add synthetic
		// provision/deploy/monitor/cleanup steps unless those handlers are real.
		steps = append(steps,
			ExecutionStep{
				ID:         fmt.Sprintf("%s-execute", intent.ID),
				Action:     "execute",
				Payload:    intent.Payload,
				DependsOn:  []string{},
				MaxRetries: 1,
			},
		)

	case "serve", "deploy", "host":
		steps = append(steps,
			ExecutionStep{
				ID:         fmt.Sprintf("%s-provision", intent.ID),
				Action:     "provision",
				DependsOn:  []string{},
				MaxRetries: 3,
			},
			ExecutionStep{
				ID:         fmt.Sprintf("%s-deploy", intent.ID),
				Action:     "deploy",
				DependsOn:  []string{fmt.Sprintf("%s-provision", intent.ID)},
				Payload:    intent.Payload,
				MaxRetries: 2,
			},
			ExecutionStep{
				ID:         fmt.Sprintf("%s-healthcheck", intent.ID),
				Action:     "monitor",
				DependsOn:  []string{fmt.Sprintf("%s-deploy", intent.ID)},
				MaxRetries: 5,
			},
		)

	default:
		// Generic: just execute
		steps = append(steps,
			ExecutionStep{
				ID:         fmt.Sprintf("%s-execute", intent.ID),
				Action:     "execute",
				Payload:    intent.Payload,
				MaxRetries: 2,
			},
		)
	}

	return steps
}

// ── Cost / Time Estimators ──

func estimateCost(steps []ExecutionStep) float64 {
	// In production, this would use historical data + provider pricing.
	// For now, use a simple per-step heuristic.
	cost := 0.0
	for _, s := range steps {
		switch s.Action {
		case "provision":
			cost += 0.10 // $0.10 per provision
		case "deploy":
			cost += 0.05
		case "execute":
			cost += 1.00
		case "monitor":
			cost += 0.01
		case "cleanup":
			cost += 0.01
		}
	}
	return cost
}

func estimateTime(steps []ExecutionStep) time.Duration {
	// In production, this would use historical execution times.
	return 30 * time.Second
}

// BudgetExceededError is returned when an execution would exceed the intent's budget.
type BudgetExceededError struct {
	BudgetUSD    float64
	EstimatedUSD float64
}

func (e BudgetExceededError) Error() string {
	return fmt.Sprintf("estimated cost $%.2f exceeds budget $%.2f", e.EstimatedUSD, e.BudgetUSD)
}

// DeadlineMissedError is returned when an execution cannot meet its deadline.
type DeadlineMissedError struct {
	Deadline            time.Time
	EstimatedCompletion time.Time
}

func (e DeadlineMissedError) Error() string {
	return fmt.Sprintf("estimated completion %s exceeds deadline %s", e.EstimatedCompletion.Format(time.RFC3339), e.Deadline.Format(time.RFC3339))
}

// ValidateBudget checks if the estimated cost fits within the intent's budget.
// Returns nil if no budget is set or the budget is sufficient.
func ValidateBudget(budget *Budget, steps []ExecutionStep) error {
	if budget == nil || budget.MaxCostUSD <= 0 {
		return nil // no budget constraint
	}
	estimated := estimateCost(steps)
	if estimated > budget.MaxCostUSD {
		return BudgetExceededError{BudgetUSD: budget.MaxCostUSD, EstimatedUSD: estimated}
	}
	return nil
}

// ValidateDeadline checks if the estimated completion time meets the deadline.
// Returns nil if no deadline is set or the deadline is achievable.
func ValidateDeadline(deadline *time.Time) error {
	if deadline == nil || deadline.IsZero() {
		return nil // no deadline constraint
	}
	// Deadline must be in the future
	if deadline.Before(time.Now()) {
		return DeadlineMissedError{
			Deadline:            *deadline,
			EstimatedCompletion: time.Now(),
		}
	}
	estimatedCompletion := time.Now().Add(estimateTime(nil))
	if estimatedCompletion.After(*deadline) {
		return DeadlineMissedError{
			Deadline:            *deadline,
			EstimatedCompletion: estimatedCompletion,
		}
	}
	return nil
}
