package execintelligence

import (
	"errors"
	"math"
	"testing"
	"time"
)

// ── Test fixtures ──

type fixtureCell struct {
	cellID   string
	provider string
	costUSD  float64
	totalT   time.Duration
	score    float64
	reasons  []string
}

func (c fixtureCell) GetCellID() string           { return c.cellID }
func (c fixtureCell) GetProvider() string         { return c.provider }
func (c fixtureCell) GetCostUSD() float64         { return c.costUSD }
func (c fixtureCell) GetTotalTime() time.Duration { return c.totalT }
func (c fixtureCell) GetScore() float64           { return c.score }
func (c fixtureCell) GetReasons() []string        { return c.reasons }

type fixtureGenome struct{}

func (fixtureGenome) Profile() map[string]interface{} {
	return map[string]interface{}{"type": "genome_profile", "exec_count": float64(10)}
}

func TestNewEngine(t *testing.T) {
	e := NewEngine()
	if e == nil {
		t.Fatal("NewEngine returned nil")
	}
	if len(e.planHistory) != 0 {
		t.Fatalf("expected empty history, got %d", len(e.planHistory))
	}
	if e.maxHistory != 100 {
		t.Fatalf("expected maxHistory=100, got %d", e.maxHistory)
	}
}

func TestEngine_Execute_Success(t *testing.T) {
	e := NewEngine()

	// Wire up all callbacks
	e.OnKnowledge(func(domain, target, key string) (float64, bool) {
		return 0.99, true
	})
	e.OnCapability(func(workloadType string, max int) ([]interface{}, error) {
		return []interface{}{fixtureCell{cellID: "cell-1", provider: "do"}}, nil
	})
	e.OnGenome(
		func(workloadID string) (interface{}, bool) { return fixtureGenome{}, true },
		func(workloadID string, sig interface{}) {},
	)
	e.OnPlanner(func(workloadID string, constraints interface{}, cells interface{}) ([]interface{}, error) {
		return []interface{}{fixtureCell{
			cellID: "cell-1", provider: "do",
			costUSD: 0.50, totalT: 5 * time.Minute,
			score: 0.95, reasons: []string{"best fit"},
		}}, nil
	})

	req := Request{
		WorkloadID:   "wl-1",
		WorkloadType: "train",
		Label:        "test-run",
		BudgetUSD:    10.0,
		RequiresGPU:  true,
	}

	plan, err := e.Execute(req)
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	if plan.SelectedCellID != "cell-1" {
		t.Fatalf("expected cell-1, got %s", plan.SelectedCellID)
	}
	if plan.SelectedProvider != "do" {
		t.Fatalf("expected provider do, got %s", plan.SelectedProvider)
	}
	if plan.EstimatedCost != 0.50 {
		t.Fatalf("expected cost 0.50, got %.2f", plan.EstimatedCost)
	}
	if plan.Confidence != 0.95 {
		t.Fatalf("expected confidence 0.95, got %.2f", plan.Confidence)
	}
	if len(plan.Reasons) != 1 || plan.Reasons[0] != "best fit" {
		t.Fatalf("expected reasons [best fit], got %v", plan.Reasons)
	}
	if len(plan.KnowledgeUsed) == 0 {
		t.Fatal("expected knowledge to be gathered")
	}
	if plan.GenomeProfile == nil {
		t.Fatal("expected genome profile to be loaded")
	}
	if plan.RetryCount != 0 {
		t.Fatalf("expected 0 retries, got %d", plan.RetryCount)
	}
}

func TestEngine_Execute_NoPlans(t *testing.T) {
	e := NewEngine()
	e.OnPlanner(func(workloadID string, constraints interface{}, cells interface{}) ([]interface{}, error) {
		return nil, nil
	})
	e.OnCapability(func(workloadType string, max int) ([]interface{}, error) {
		return nil, nil
	})

	req := Request{Label: "no-plan-test"}
	_, err := e.Execute(req)
	if err == nil {
		t.Fatal("expected error for no plans")
	}
}

func TestEngine_Execute_PlannerError(t *testing.T) {
	e := NewEngine()
	e.OnPlanner(func(workloadID string, constraints interface{}, cells interface{}) ([]interface{}, error) {
		return nil, errors.New("planning failed: temporary unavailability")
	})

	req := Request{Label: "planner-error"}
	_, err := e.Execute(req)
	if err == nil {
		t.Fatal("expected error from planner")
	}
}

func TestEngine_Execute_RetriesOnTransient(t *testing.T) {
	e := NewEngine()
	attempt := 0

	e.OnCapability(func(workloadType string, max int) ([]interface{}, error) {
		return []interface{}{fixtureCell{cellID: "c1"}}, nil
	})
	e.OnPlanner(func(workloadID string, constraints interface{}, cells interface{}) ([]interface{}, error) {
		attempt++
		if attempt < 3 {
			return nil, errors.New("no viable execution plan")
		}
		return []interface{}{fixtureCell{
			cellID: "c1", provider: "do",
			costUSD: 1.0, totalT: 1 * time.Minute,
			score: 0.8, reasons: []string{"retry success"},
		}}, nil
	})

	req := Request{Label: "retry-test"}
	plan, err := e.Execute(req)
	if err != nil {
		t.Fatalf("Execute should succeed after retries: %v", err)
	}
	if plan.RetryCount != 2 {
		t.Fatalf("expected 2 retries, got %d", plan.RetryCount)
	}
}

func TestEngine_Execute_NoRetryOnNonTransient(t *testing.T) {
	e := NewEngine()
	e.OnPlanner(func(workloadID string, constraints interface{}, cells interface{}) ([]interface{}, error) {
		return nil, errors.New("invalid workload type")
	})

	req := Request{Label: "non-transient"}
	_, err := e.Execute(req)
	if err == nil {
		t.Fatal("expected error for non-transient failure")
	}
}

func TestEngine_RecordOutcome(t *testing.T) {
	e := NewEngine()
	outcomeCalled := false
	observeCalled := false

	e.OnOutcome(func(planID, cellID string, cost float64, duration time.Duration, success bool) {
		outcomeCalled = true
	})
	e.OnGenome(
		nil,
		func(workloadID string, sig interface{}) {
			observeCalled = true
			if workloadID != "wl-1" {
				t.Fatalf("expected workloadID wl-1, got %s", workloadID)
			}
		},
	)

	outcome := Outcome{
		PlanID:      "plan-1",
		WorkloadID:  "wl-1",
		CellID:      "cell-1",
		Duration:    30 * time.Second,
		CostUSD:     0.25,
		Success:     true,
		CompletedAt: time.Now(),
	}
	e.RecordOutcome(outcome)

	if !outcomeCalled {
		t.Fatal("outcome callback not called")
	}
	if !observeCalled {
		t.Fatal("genome observe callback not called")
	}
}

func TestEngine_RecordOutcome_NoCallbacks(t *testing.T) {
	e := NewEngine()
	// Should not panic when no callbacks are registered
	e.RecordOutcome(Outcome{
		PlanID: "p1", WorkloadID: "w1", CellID: "c1",
	})
}

func TestEngine_GatherKnowledge(t *testing.T) {
	e := NewEngine()
	e.OnKnowledge(func(domain, target, key string) (float64, bool) {
		if domain == "gpu" {
			return 4, true
		}
		return 0, false
	})

	used := e.gatherKnowledge(Request{
		WorkloadType: "train",
		RequiresGPU:  true,
	})
	if len(used) == 0 {
		t.Fatal("expected knowledge to be gathered for GPU request")
	}
}

func TestEngine_PlanHistory(t *testing.T) {
	e := NewEngine()
	e.OnCapability(func(workloadType string, max int) ([]interface{}, error) {
		return []interface{}{fixtureCell{cellID: "c1"}}, nil
	})
	e.OnPlanner(func(workloadID string, constraints interface{}, cells interface{}) ([]interface{}, error) {
		return []interface{}{fixtureCell{
			cellID: "c1", costUSD: 0.5, totalT: time.Minute,
			score: 0.9, reasons: []string{"good"},
		}}, nil
	})
	e.OnKnowledge(func(domain, target, key string) (float64, bool) { return 0, false })

	req := Request{Label: "hist-test", WorkloadID: "wl-1"}
	_, err := e.Execute(req)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}

	history := e.PlanHistory()
	if len(history) != 1 {
		t.Fatalf("expected 1 history entry, got %d", len(history))
	}
}

func TestEngine_Stats(t *testing.T) {
	e := NewEngine()
	stats := e.Stats()
	if stats["max_history"] != 100 {
		t.Fatalf("expected max_history 100, got %v", stats["max_history"])
	}
	if stats["total_plans"] != 0 {
		t.Fatalf("expected 0 total plans, got %v", stats["total_plans"])
	}
}

func TestEngine_Execute_FallbackMapPlan(t *testing.T) {
	e := NewEngine()
	e.OnPlanner(func(workloadID string, constraints interface{}, cells interface{}) ([]interface{}, error) {
		return []interface{}{map[string]interface{}{
			"cell_id":  "map-cell",
			"provider": "aws",
			"cost_usd": 1.5,
			"score":    0.75,
			"reasons":  []interface{}{"map plan"},
		}}, nil
	})
	e.OnCapability(func(workloadType string, max int) ([]interface{}, error) {
		return []interface{}{fixtureCell{cellID: "map-cell"}}, nil
	})

	req := Request{Label: "map-plan"}
	plan, err := e.Execute(req)
	if err != nil {
		t.Fatalf("Execute with map plan: %v", err)
	}
	if plan.SelectedCellID != "map-cell" {
		t.Fatalf("expected map-cell, got %s", plan.SelectedCellID)
	}
	if plan.EstimatedCost != 1.5 {
		t.Fatalf("expected cost 1.5, got %.2f", plan.EstimatedCost)
	}
}

func TestRetryDelay(t *testing.T) {
	// Test that retry delays are within expected bounds
	for i := 0; i < 3; i++ {
		d := retryDelay(i)
		if d < 0 {
			t.Fatalf("attempt %d: negative delay %v", i, d)
		}
		maxExpected := time.Duration(float64(retryBaseDelay)*math.Pow(2, float64(i)) + float64(retryMaxDelay))
		if d > maxExpected+retryMaxDelay {
			t.Fatalf("attempt %d: delay %v exceeds max %v", i, d, maxExpected)
		}
	}
}

func TestIsTransientPlanError(t *testing.T) {
	tests := []struct {
		err      error
		expected bool
	}{
		{errors.New("no viable execution plan found"), true},
		{errors.New("planning failed: capacity exceeded"), true},
		{errors.New("timeout waiting for cells"), true},
		{errors.New("invalid workload type"), false},
		{errors.New("unknown error"), false},
		{nil, false},
	}
	for _, tt := range tests {
		got := isTransientPlanError(tt.err)
		if got != tt.expected {
			t.Errorf("isTransientPlanError(%v) = %v, want %v", tt.err, got, tt.expected)
		}
	}
}

func TestEngine_Execute_FullPipelineIntegration(t *testing.T) {
	// Test the complete pipeline: knowledge → capability → genome → plan → execute
	e := NewEngine()

	knowledgeCalls := 0
	e.OnKnowledge(func(domain, target, key string) (float64, bool) {
		knowledgeCalls++
		switch domain {
		case "cost":
			return 0.75, true
		case "provider":
			if target == "train" {
				return 0.95, true
			}
		}
		return 0, false
	})

	e.OnCapability(func(workloadType string, max int) ([]interface{}, error) {
		if max != 10 {
			t.Fatalf("expected max=10, got %d", max)
		}
		return []interface{}{
			fixtureCell{cellID: "fast-node", provider: "do", costUSD: 1.0},
			fixtureCell{cellID: "cheap-node", provider: "hetzner", costUSD: 0.5},
		}, nil
	})

	genomeLoaded := false
	e.OnGenome(
		func(workloadID string) (interface{}, bool) {
			if workloadID == "integ-test" {
				genomeLoaded = true
				return fixtureGenome{}, true
			}
			return nil, false
		},
		func(workloadID string, sig interface{}) {},
	)

	e.OnPlanner(func(workloadID string, constraints interface{}, cells interface{}) ([]interface{}, error) {
		// Verify constraints passed correctly
		constraintMap, ok := constraints.(map[string]interface{})
		if !ok {
			return nil, errors.New("constraints not a map")
		}
		if constraintMap["workload_type"] != "batch" {
			return nil, errors.New("wrong workload type")
		}
		// Return plans sorted by score
		return []interface{}{
			fixtureCell{
				cellID: "fast-node", provider: "do",
				costUSD: 1.0, totalT: 2 * time.Minute,
				score: 0.9, reasons: []string{"fast execution"},
			},
			fixtureCell{
				cellID: "cheap-node", provider: "hetzner",
				costUSD: 0.5, totalT: 10 * time.Minute,
				score: 0.7, reasons: []string{"cheapest"},
			},
		}, nil
	})

	req := Request{
		WorkloadID:   "integ-test",
		WorkloadType: "batch",
		Label:        "integration-test",
		BudgetUSD:    5.0,
	}

	plan, err := e.Execute(req)
	if err != nil {
		t.Fatalf("Integration Execute failed: %v", err)
	}

	if !genomeLoaded {
		t.Fatal("genome was not loaded")
	}
	if knowledgeCalls < 1 {
		t.Fatal("knowledge was not queried")
	}
	if plan.SelectedCellID != "fast-node" {
		t.Fatalf("expected best plan (fast-node), got %s", plan.SelectedCellID)
	}
	if plan.Candidates != 2 {
		t.Fatalf("expected 2 candidates, got %d", plan.Candidates)
	}
	if plan.Confidence != 0.9 {
		t.Fatalf("expected confidence 0.9, got %.2f", plan.Confidence)
	}
}

func TestEngine_NoCallbacksRegistered(t *testing.T) {
	// Engine should not panic when no callbacks are set
	e := NewEngine()

	// No knowledge, capability, genome, or planner registered
	_, err := e.Execute(Request{Label: "no-callbacks"})
	if err == nil {
		t.Fatal("expected error when no planner is registered")
	}
}
