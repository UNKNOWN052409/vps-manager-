// Package policy implements the Policy Intelligence Engine — high-level business
// policies compiled into runtime decisions.
//
// Examples:
//   - "All workloads must run in at least 2 regions"
//   - "Cost for project X cannot exceed $500/month"
//   - "Customer data must stay in EU regions"
//   - "GPU workloads get priority over CPU workloads"
//   - "No workloads on provider Y during business hours"
//
// Policies are compiled from human-readable rules into enforceable constraints
// that the scheduler and optimizer respect.
package policy

import (
	"fmt"
	"sync"
	"time"
)

// ── Policy ──

// Severity defines how strictly a policy is enforced.
type Severity string

const (
	SeverityMandatory Severity = "mandatory" // cannot be violated
	SeverityStrong    Severity = "strong"    // strong preference, warn if violated
	SeverityAdvisory  Severity = "advisory"  // soft recommendation
)

// Effect is the action taken when a policy condition matches.
type Effect string

const (
	EffectAllow      Effect = "allow"
	EffectDeny       Effect = "deny"
	EffectWarn       Effect = "warn"
	EffectPrioritize Effect = "prioritize"
	EffectRequire    Effect = "require"
)

// Policy is a single business rule.
type Policy struct {
	ID          string            `json:"id"`
	Label       string            `json:"label"`
	Description string            `json:"description"`
	Severity    Severity          `json:"severity"`
	Effect      Effect            `json:"effect"`
	Conditions  []Condition       `json:"conditions"`
	Tags        map[string]string `json:"tags,omitempty"`
	Enabled     bool              `json:"enabled"`
	CreatedAt   time.Time         `json:"created_at"`
	UpdatedAt   time.Time         `json:"updated_at"`
	Version     int               `json:"version"`
}

// Condition is a single predicate in a policy rule.
type Condition struct {
	Field    string      `json:"field"`    // e.g. "workload.region", "node.provider", "cost.monthly"
	Operator string      `json:"operator"` // "==", "!=", ">", ">=", "<", "<=", "in", "contains", "matches"
	Value    interface{} `json:"value"`
}

// ── Evaluation ──

// EvaluationContext provides data for policy evaluation.
type EvaluationContext struct {
	WorkloadID string                 `json:"workload_id"`
	NodeID     string                 `json:"node_id,omitempty"`
	Action     string                 `json:"action"` // "place", "provision", "migrate", "destroy"
	Data       map[string]interface{} `json:"data"`   // arbitrary context
}

// EvaluationResult is the outcome of evaluating a policy against a context.
type EvaluationResult struct {
	PolicyID    string   `json:"policy_id"`
	PolicyLabel string   `json:"policy_label"`
	Effect      Effect   `json:"effect"`
	Severity    Severity `json:"severity"`
	Matched     bool     `json:"matched"`
	Reason      string   `json:"reason"`
}

// ── Engine ──

// Engine compiles and evaluates policies.
type Engine struct {
	mu       sync.RWMutex
	policies map[string]*Policy
}

// NewEngine creates a policy intelligence engine.
func NewEngine() *Engine {
	return &Engine{
		policies: make(map[string]*Policy),
	}
}

// AddPolicy registers a business policy.
func (e *Engine) AddPolicy(p *Policy) {
	e.mu.Lock()
	defer e.mu.Unlock()
	p.Version = 1
	p.CreatedAt = time.Now()
	p.UpdatedAt = time.Now()
	e.policies[p.ID] = p
}

// RemovePolicy deletes a policy.
func (e *Engine) RemovePolicy(id string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.policies, id)
}

// Evaluate checks all enabled policies against a context and returns results.
func (e *Engine) Evaluate(ctx EvaluationContext) []EvaluationResult {
	e.mu.RLock()
	defer e.mu.RUnlock()

	var results []EvaluationResult

	for _, p := range e.policies {
		if !p.Enabled {
			continue
		}

		matched := e.evaluateConditions(p.Conditions, ctx.Data)
		if matched {
			results = append(results, EvaluationResult{
				PolicyID:    p.ID,
				PolicyLabel: p.Label,
				Effect:      p.Effect,
				Severity:    p.Severity,
				Matched:     true,
				Reason:      fmt.Sprintf("Policy '%s' applied with effect %s", p.Label, p.Effect),
			})
		}
	}

	return results
}

// CheckPlacement checks if a workload can be placed on a specific node.
func (e *Engine) CheckPlacement(workloadID, nodeID string, data map[string]interface{}) (bool, string) {
	ctx := EvaluationContext{
		WorkloadID: workloadID,
		NodeID:     nodeID,
		Action:     "place",
		Data:       data,
	}

	results := e.Evaluate(ctx)
	for _, r := range results {
		if r.Effect == EffectDeny && r.Severity == SeverityMandatory {
			return false, r.Reason
		}
	}
	return true, "allowed"
}

// evaluateConditions checks all conditions against the data context.
func (e *Engine) evaluateConditions(conditions []Condition, data map[string]interface{}) bool {
	if len(conditions) == 0 {
		return false
	}

	for _, c := range conditions {
		val, ok := resolveField(c.Field, data)
		if !ok {
			return false
		}
		if !e.evaluateCondition(c, val) {
			return false
		}
	}
	return true
}

func (e *Engine) evaluateCondition(c Condition, actual interface{}) bool {
	switch c.Operator {
	case "==":
		return fmt.Sprintf("%v", actual) == fmt.Sprintf("%v", c.Value)
	case "!=":
		return fmt.Sprintf("%v", actual) != fmt.Sprintf("%v", c.Value)
	case ">":
		a, b := toFloat64(actual), toFloat64(c.Value)
		return a > b
	case ">=":
		a, b := toFloat64(actual), toFloat64(c.Value)
		return a >= b
	case "<":
		a, b := toFloat64(actual), toFloat64(c.Value)
		return a < b
	case "<=":
		a, b := toFloat64(actual), toFloat64(c.Value)
		return a <= b
	case "in":
		str := fmt.Sprintf("%v", actual)
		if list, ok := c.Value.([]interface{}); ok {
			for _, item := range list {
				if fmt.Sprintf("%v", item) == str {
					return true
				}
			}
		}
		return false
	case "contains":
		str := fmt.Sprintf("%v", actual)
		substr := fmt.Sprintf("%v", c.Value)
		return contains(str, substr)
	default:
		return false
	}
}

// resolveField extracts a value from the data map using dot notation.
func resolveField(field string, data map[string]interface{}) (interface{}, bool) {
	// Simple field access (no nesting for now)
	val, ok := data[field]
	return val, ok
}

func toFloat64(v interface{}) float64 {
	switch val := v.(type) {
	case float64:
		return val
	case int:
		return float64(val)
	case int64:
		return float64(val)
	case string:
		var f float64
		_, _ = fmt.Sscanf(val, "%f", &f)
		return f
	default:
		return 0
	}
}

func contains(s, substr string) bool {
	return len(s) >= len(substr) && containsStr(s, substr)
}

func containsStr(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}

// ListPolicies returns all registered policies.
func (e *Engine) ListPolicies() []*Policy {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make([]*Policy, 0, len(e.policies))
	for _, p := range e.policies {
		out = append(out, p)
	}
	return out
}

// ── Built-in Policies ──

// DefaultPolicies returns sensible default business policies.
func DefaultPolicies() []*Policy {
	return []*Policy{
		{
			ID:          "min-redundancy",
			Label:       "Minimum Regional Redundancy",
			Description: "Production workloads must run in at least 2 regions",
			Severity:    SeverityStrong,
			Effect:      EffectRequire,
			Conditions: []Condition{
				{Field: "workload.tier", Operator: "==", Value: "production"},
			},
			Enabled: true,
		},
		{
			ID:          "no-burstable",
			Label:       "No Burstable Instances for Production",
			Description: "Production workloads cannot use burstable (t-series) instances",
			Severity:    SeverityMandatory,
			Effect:      EffectDeny,
			Conditions: []Condition{
				{Field: "workload.tier", Operator: "==", Value: "production"},
				{Field: "node.instance_type", Operator: "contains", Value: "t"},
			},
			Enabled: true,
		},
		{
			ID:          "cost-cap",
			Label:       "Monthly Cost Cap",
			Description: "Total monthly cost cannot exceed $5000",
			Severity:    SeverityStrong,
			Effect:      EffectWarn,
			Conditions: []Condition{
				{Field: "cost.monthly", Operator: ">", Value: 5000.0},
			},
			Enabled: true,
		},
	}
}
