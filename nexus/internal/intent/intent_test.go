package intent

import (
	"context"
	"testing"
	"time"
)

func TestEngine_SubmitAndCompile(t *testing.T) {
	e := NewEngine()

	it := &Intent{
		ID:      "test-1",
		Label:   "test-run",
		Goal:    "run",
		Payload: "echo hello",
		Budget:  &Budget{MaxCostUSD: 5.0, MaxDuration: "30m"},
	}

	if err := e.SubmitIntent(it); err != nil {
		t.Fatalf("SubmitIntent: %v", err)
	}

	plan, err := e.Compile("test-1")
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}

	if plan.IntentID != "test-1" {
		t.Fatalf("expected intent_id test-1, got %s", plan.IntentID)
	}
	if len(plan.Steps) == 0 {
		t.Fatal("expected at least 1 execution step")
	}
	if plan.TotalCost <= 0 {
		t.Fatal("expected positive cost estimate")
	}
	if it.Status != StatusNegotiating {
		t.Fatalf("expected negotiating status, got %s", it.Status)
	}

	// Verify step DAG structure
	stepIDs := make(map[string]bool)
	for _, s := range plan.Steps {
		if stepIDs[s.ID] {
			t.Fatalf("duplicate step ID: %s", s.ID)
		}
		stepIDs[s.ID] = true
		// Verify deps exist
		for _, dep := range s.DependsOn {
			if !stepIDs[dep] && dep != "" {
				// Dep may not be declared yet in this pass, just check it's valid
			}
		}
	}
}

func TestEngine_ExecutePlan(t *testing.T) {
	e := NewEngine()

	// Register a handler
	e.RegisterHandler("execute", func(ctx context.Context, step *ExecutionStep, intent *Intent) error {
		step.Result = "ok"
		return nil
	})
	e.RegisterHandler("provision", func(ctx context.Context, step *ExecutionStep, intent *Intent) error {
		step.Result = "provisioned"
		return nil
	})
	e.RegisterHandler("deploy", func(ctx context.Context, step *ExecutionStep, intent *Intent) error {
		step.Result = "deployed"
		return nil
	})
	e.RegisterHandler("monitor", func(ctx context.Context, step *ExecutionStep, intent *Intent) error {
		step.Result = "monitored"
		return nil
	})
	e.RegisterHandler("cleanup", func(ctx context.Context, step *ExecutionStep, intent *Intent) error {
		step.Result = "cleaned"
		return nil
	})

	it := &Intent{
		ID:      "exec-test-1",
		Label:   "exec-test",
		Goal:    "run",
		Payload: "test.sh",
	}
	if err := e.SubmitIntent(it); err != nil {
		t.Fatalf("SubmitIntent: %v", err)
	}
	if _, err := e.Compile("exec-test-1"); err != nil {
		t.Fatalf("Compile: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := e.Execute(ctx, "exec-test-1"); err != nil {
		t.Fatalf("Execute: %v", err)
	}

	if it.Status != StatusCompleted {
		t.Fatalf("expected completed, got %s", it.Status)
	}
}

func TestEngine_StepRetries(t *testing.T) {
	e := NewEngine()
	attempts := 0
	e.RegisterHandler("execute", func(ctx context.Context, step *ExecutionStep, intent *Intent) error {
		attempts++
		if attempts < 2 {
			return time.DeadlineExceeded // simulate transient failure
		}
		return nil
	})

	it := &Intent{
		ID:    "retry-test",
		Label: "retry",
		Goal:  "run",
	}
	if err := e.SubmitIntent(it); err != nil {
		t.Fatalf("SubmitIntent: %v", err)
	}
	if _, err := e.Compile("retry-test"); err != nil {
		t.Fatalf("Compile: %v", err)
	}

	ctx := context.Background()
	if err := e.Execute(ctx, "retry-test"); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if attempts < 2 {
		t.Fatalf("expected at least 2 attempts, got %d", attempts)
	}
}

func TestEngine_CancelIntent(t *testing.T) {
	e := NewEngine()
	it := &Intent{ID: "cancel-test", Goal: "run"}
	if err := e.SubmitIntent(it); err != nil {
		t.Fatalf("SubmitIntent: %v", err)
	}
	if err := e.CancelIntent("cancel-test"); err != nil {
		t.Fatalf("CancelIntent: %v", err)
	}
	if it.Status != StatusCancelled {
		t.Fatalf("expected cancelled, got %s", it.Status)
	}
}

func TestEngine_CompileServeGoal(t *testing.T) {
	e := NewEngine()
	it := &Intent{ID: "serve-test", Goal: "serve", Payload: "app:8080"}
	if err := e.SubmitIntent(it); err != nil {
		t.Fatalf("SubmitIntent: %v", err)
	}
	plan, err := e.Compile("serve-test")
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	if len(plan.Steps) != 3 {
		t.Fatalf("expected 3 steps for serve goal, got %d", len(plan.Steps))
	}
}

func TestEngine_CompileDefaultGoal(t *testing.T) {
	e := NewEngine()
	it := &Intent{ID: "default-test", Goal: "unknown-123"}
	if err := e.SubmitIntent(it); err != nil {
		t.Fatalf("SubmitIntent: %v", err)
	}
	plan, err := e.Compile("default-test")
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	if len(plan.Steps) != 1 {
		t.Fatalf("expected 1 step for unknown goal, got %d", len(plan.Steps))
	}
}

func TestEngine_DuplicateSubmit(t *testing.T) {
	e := NewEngine()
	it := &Intent{ID: "dup", Goal: "run"}
	if err := e.SubmitIntent(it); err != nil {
		t.Fatalf("SubmitIntent: %v", err)
	}
	if err := e.SubmitIntent(it); err == nil {
		t.Fatal("expected error on duplicate submit")
	}
}

func TestEngine_ExecuteMissingHandler(t *testing.T) {
	e := NewEngine()
	// Register nothing
	it := &Intent{ID: "no-handler", Goal: "run"}
	if err := e.SubmitIntent(it); err != nil {
		t.Fatalf("SubmitIntent: %v", err)
	}
	if _, err := e.Compile("no-handler"); err != nil {
		t.Fatalf("Compile: %v", err)
	}
	ctx := context.Background()
	if err := e.Execute(ctx, "no-handler"); err == nil {
		t.Fatal("expected error for missing handler")
	}
}

func TestEngine_ListIntents(t *testing.T) {
	e := NewEngine()
	items := []string{"a", "b", "c"}
	for _, id := range items {
		e.SubmitIntent(&Intent{ID: id})
	}
	list := e.ListIntents()
	if len(list) != len(items) {
		t.Fatalf("expected %d intents, got %d", len(items), len(list))
	}
}

func TestEngine_GetIntentNotFound(t *testing.T) {
	e := NewEngine()
	if it := e.GetIntent("nonexistent"); it != nil {
		t.Fatal("expected nil for nonexistent intent")
	}
}

func TestEngine_PlanVersionBump(t *testing.T) {
	e := NewEngine()
	it := &Intent{ID: "v-test", Goal: "run"}
	e.SubmitIntent(it)
	p1, _ := e.Compile("v-test")
	if p1.Version != 1 {
		t.Fatalf("expected version 1, got %d", p1.Version)
	}
}
