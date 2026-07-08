package execgraph

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func TestNewRuntime(t *testing.T) {
	r := NewRuntime()
	if r == nil {
		t.Fatal("NewRuntime returned nil")
	}
}

func TestSubmitAndGetGraph(t *testing.T) {
	r := NewRuntime()
	g := &ExecutionGraph{
		ID: "graph-1",
		Tasks: []*Task{
			{ID: "t1", Label: "Task 1", Action: "echo", Status: TaskPending},
		},
	}
	r.SubmitGraph(g)

	got := r.GetGraph("graph-1")
	if got == nil {
		t.Fatal("GetGraph returned nil")
	}
	if got.ID != "graph-1" {
		t.Fatalf("expected graph-1, got %s", got.ID)
	}
}

func TestGetGraph_Nonexistent(t *testing.T) {
	r := NewRuntime()
	if r.GetGraph("unknown") != nil {
		t.Fatal("expected nil for unknown graph")
	}
}

func TestListGraphs(t *testing.T) {
	r := NewRuntime()
	r.SubmitGraph(&ExecutionGraph{ID: "g1", Tasks: []*Task{{ID: "t1", Status: TaskPending}}})
	r.SubmitGraph(&ExecutionGraph{ID: "g2", Tasks: []*Task{{ID: "t2", Status: TaskPending}}})
	r.SubmitGraph(&ExecutionGraph{ID: "g3", Tasks: []*Task{{ID: "t3", Status: TaskPending}}})

	graphs := r.ListGraphs()
	if len(graphs) != 3 {
		t.Fatalf("expected 3 graphs, got %d", len(graphs))
	}
}

func TestRegisterHandler(t *testing.T) {
	r := NewRuntime()
	called := false
	r.RegisterHandler("echo", func(ctx context.Context, task *Task, graph *ExecutionGraph) error {
		called = true
		return nil
	})

	r.SubmitGraph(&ExecutionGraph{ID: "test", Tasks: []*Task{
		{ID: "t1", Action: "echo", Status: TaskPending},
	}})

	err := r.Execute(context.Background(), "test", false)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !called {
		t.Fatal("handler was not called")
	}
}

func TestExecute_NoHandler(t *testing.T) {
	r := NewRuntime()
	r.SubmitGraph(&ExecutionGraph{ID: "test", Tasks: []*Task{
		{ID: "t1", Action: "nonexistent", Status: TaskPending},
	}})

	err := r.Execute(context.Background(), "test", false)
	if err == nil {
		t.Fatal("expected error for unregistered handler")
	}
}

func TestExecute_DAG(t *testing.T) {
	r := NewRuntime()
	execOrder := make([]string, 0)

	r.RegisterHandler("step1", func(ctx context.Context, task *Task, graph *ExecutionGraph) error {
		execOrder = append(execOrder, "step1")
		return nil
	})
	r.RegisterHandler("step2", func(ctx context.Context, task *Task, graph *ExecutionGraph) error {
		execOrder = append(execOrder, "step2")
		return nil
	})
	r.RegisterHandler("step3", func(ctx context.Context, task *Task, graph *ExecutionGraph) error {
		execOrder = append(execOrder, "step3")
		return nil
	})

	r.SubmitGraph(&ExecutionGraph{ID: "dag", Tasks: []*Task{
		{ID: "a", Action: "step1", Status: TaskPending},
		{ID: "b", Action: "step2", DependsOn: []string{"a"}, Status: TaskPending},
		{ID: "c", Action: "step3", DependsOn: []string{"b"}, Status: TaskPending},
	}})

	err := r.Execute(context.Background(), "dag", false)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}

	if len(execOrder) != 3 {
		t.Fatalf("expected 3 executions, got %d", len(execOrder))
	}
	if execOrder[0] != "step1" || execOrder[1] != "step2" || execOrder[2] != "step3" {
		t.Fatalf("expected order step1,step2,step3, got %v", execOrder)
	}
}

func TestExecute_FanOut(t *testing.T) {
	r := NewRuntime()
	executed := make(map[string]bool)

	r.RegisterHandler("gen", func(ctx context.Context, task *Task, graph *ExecutionGraph) error {
		executed["gen"] = true
		return nil
	})
	r.RegisterHandler("proc", func(ctx context.Context, task *Task, graph *ExecutionGraph) error {
		executed[task.ID] = true
		return nil
	})

	r.SubmitGraph(&ExecutionGraph{ID: "fanout", Tasks: []*Task{
		{ID: "a", Action: "gen", Status: TaskPending},
		{ID: "b", Action: "proc", DependsOn: []string{"a"}, Status: TaskPending},
		{ID: "c", Action: "proc", DependsOn: []string{"a"}, Status: TaskPending},
		{ID: "d", Action: "proc", DependsOn: []string{"a"}, Status: TaskPending},
	}})

	err := r.Execute(context.Background(), "fanout", false)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}

	if !executed["gen"] || !executed["b"] || !executed["c"] || !executed["d"] {
		t.Fatalf("not all tasks executed: %v", executed)
	}
}

func TestExecute_TaskFailure(t *testing.T) {
	r := NewRuntime()
	r.RegisterHandler("fail", func(ctx context.Context, task *Task, graph *ExecutionGraph) error {
		return fmt.Errorf("simulated failure")
	})
	r.RegisterHandler("dependent", func(ctx context.Context, task *Task, graph *ExecutionGraph) error {
		return nil
	})

	r.SubmitGraph(&ExecutionGraph{ID: "fail-test", Tasks: []*Task{
		{ID: "t1", Action: "fail", Status: TaskPending},
		{ID: "t2", Action: "dependent", DependsOn: []string{"t1"}, Status: TaskPending},
	}})

	err := r.Execute(context.Background(), "fail-test", false)
	if err == nil {
		t.Fatal("expected error from failed task")
	}
}

func TestExecute_NonexistentGraph(t *testing.T) {
	r := NewRuntime()
	err := r.Execute(context.Background(), "unknown", false)
	if err == nil {
		t.Fatal("expected error for unknown graph")
	}
}

func TestCheckpointStore(t *testing.T) {
	cs := NewCheckpointStore()
	cp := cs.Save("task-1", map[string]string{"key": "value"})
	if cp == nil {
		t.Fatal("Save returned nil")
	}
	if cp.TaskID != "task-1" {
		t.Fatalf("expected task-1, got %s", cp.TaskID)
	}
	if cp.Hash == "" {
		t.Fatal("expected non-empty hash")
	}

	got := cs.Get("task-1")
	if got == nil {
		t.Fatal("Get returned nil")
	}

	cs.Delete("task-1")
	if cs.Get("task-1") != nil {
		t.Fatal("expected nil after delete")
	}
}

func TestCheckpointStore_Nonexistent(t *testing.T) {
	cs := NewCheckpointStore()
	if cs.Get("unknown") != nil {
		t.Fatal("expected nil for unknown checkpoint")
	}
}

func TestCheckpointStore_Overwrite(t *testing.T) {
	cs := NewCheckpointStore()
	cs.Save("t1", "old")
	cs.Save("t1", "new")
	cp := cs.Get("t1")
	data, ok := cp.Data.(string)
	if !ok || data != "new" {
		t.Fatalf("expected overwritten data 'new', got %v", cp.Data)
	}
}

func TestHistory(t *testing.T) {
	r := NewRuntime()
	r.RegisterHandler("noop", func(ctx context.Context, task *Task, graph *ExecutionGraph) error {
		return nil
	})

	r.SubmitGraph(&ExecutionGraph{ID: "g1", Tasks: []*Task{{ID: "t1", Action: "noop", Status: TaskPending}}})
	r.SubmitGraph(&ExecutionGraph{ID: "g2", Tasks: []*Task{{ID: "t2", Action: "noop", Status: TaskPending}}})

	if err := r.Execute(context.Background(), "g1", false); err != nil {
		t.Fatalf("execute g1 failed: %v", err)
	}
	if err := r.Execute(context.Background(), "g2", false); err != nil {
		t.Fatalf("execute g2 failed: %v", err)
	}

	history := r.History()
	if len(history) < 2 {
		t.Fatalf("expected >=2 graphs in history, got %d", len(history))
	}
}

func TestExecute_ContextCancel(t *testing.T) {
	r := NewRuntime()
	r.RegisterHandler("slow", func(ctx context.Context, task *Task, graph *ExecutionGraph) error {
		select {
		case <-time.After(10 * time.Second):
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})

	r.SubmitGraph(&ExecutionGraph{ID: "cancel-test", Tasks: []*Task{
		{ID: "t1", Action: "slow", Status: TaskPending},
	}})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()

	err := r.Execute(ctx, "cancel-test", false)
	if err == nil {
		t.Fatal("expected error from cancelled context")
	}
}

func TestTaskStatusConstants(t *testing.T) {
	if TaskPending != "pending" {
		t.Fatalf("expected pending, got %s", TaskPending)
	}
	if TaskCompleted != "completed" {
		t.Fatalf("expected completed, got %s", TaskCompleted)
	}
}
