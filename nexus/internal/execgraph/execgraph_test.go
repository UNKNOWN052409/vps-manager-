package execgraph

import (
	"context"
	"testing"
	"time"
)

func TestNewGraph(t *testing.T) {
	g := NewGraph("test-graph")
	if g == nil {
		t.Fatal("NewGraph returned nil")
	}
	if g.Name != "test-graph" {
		t.Fatalf("expected name 'test-graph', got %s", g.Name)
	}
	stats := g.Stats()
	if stats["total"] != 0 {
		t.Fatalf("expected 0 tasks, got %v", stats["total"])
	}
}

func TestAddTask(t *testing.T) {
	g := NewGraph("g")
	task := g.AddTask("t1", "process-data", "transform", "input://data", "output://result")
	if task == nil {
		t.Fatal("AddTask returned nil")
	}
	if task.ID != "t1" {
		t.Fatalf("expected ID t1, got %s", task.ID)
	}
	if task.Status != TaskPending {
		t.Fatalf("expected initial status 'pending', got %s", task.Status)
	}
}

func TestAddTask_DuplicateID(t *testing.T) {
	g := NewGraph("g")
	g.AddTask("t1", "first", "echo", "", "")
	g.AddTask("t1", "second", "echo", "", "") // should overwrite
	task := g.GetTask("t1")
	if task.Label != "second" {
		t.Fatalf("expected last label 'second', got %s", task.Label)
	}
}

func TestGetTask_Nonexistent(t *testing.T) {
	g := NewGraph("g")
	if g.GetTask("unknown") != nil {
		t.Fatal("expected nil for unknown task")
	}
}

func TestAddEdge(t *testing.T) {
	g := NewGraph("g")
	g.AddTask("a", "A", "echo", "", "")
	g.AddTask("b", "B", "echo", "", "")
	g.AddEdge("a", "b")

	b := g.GetTask("b")
	if len(b.DependsOn) != 1 || b.DependsOn[0] != "a" {
		t.Fatalf("expected b to depend on a, got %v", b.DependsOn)
	}
}

func TestAddEdge_Circular(t *testing.T) {
	g := NewGraph("g")
	g.AddTask("a", "A", "echo", "", "")
	g.AddTask("b", "B", "echo", "", "")
	g.AddTask("c", "C", "echo", "", "")
	g.AddEdge("a", "b")
	g.AddEdge("b", "c")

	// This would create a cycle a → b → c → a
	g.AddEdge("c", "a")
	if len(g.Cycles) == 0 {
		t.Fatal("expected cycle detection")
	}
}

func TestGetReadyTasks(t *testing.T) {
	g := NewGraph("g")
	g.AddTask("a", "A", "echo", "", "")
	g.AddTask("b", "B", "echo", "", "")
	g.AddEdge("a", "b")

	// A has no dependencies → ready
	ready := g.GetReadyTasks()
	if len(ready) != 1 || ready[0].ID != "a" {
		t.Fatalf("expected only task 'a' ready, got %v", tasksToIDs(ready))
	}
}

func TestGetReadyTasks_DependencyNotMet(t *testing.T) {
	g := NewGraph("g")
	g.AddTask("a", "A", "echo", "", "")
	g.AddTask("b", "B", "echo", "", "")
	g.AddEdge("a", "b")

	// Mark A as completed
	a := g.GetTask("a")
	a.Status = TaskCompleted

	// Now B should be ready
	ready := g.GetReadyTasks()
	if len(ready) != 1 || ready[0].ID != "b" {
		t.Fatalf("expected only 'b' ready (dependency met), got %v", tasksToIDs(ready))
	}
}

func TestGetReadyTasks_NothingReady(t *testing.T) {
	g := NewGraph("g")
	g.AddTask("a", "A", "echo", "", "")
	g.AddTask("b", "B", "echo", "", "")
	g.AddEdge("a", "b")

	// A is pending, B depends on A → nothing ready
	g.GetTask("a").Status = TaskRunning
	ready := g.GetReadyTasks()
	if len(ready) != 0 {
		t.Fatalf("expected 0 ready tasks, got %d", len(ready))
	}
}

func TestUpdateTaskStatus(t *testing.T) {
	g := NewGraph("g")
	g.AddTask("t1", "T1", "echo", "", "")
	g.UpdateTaskStatus("t1", TaskRunning)

	task := g.GetTask("t1")
	if task.Status != TaskRunning {
		t.Fatalf("expected status 'running', got %s", task.Status)
	}
	if task.StartedAt.IsZero() {
		t.Fatal("expected StartedAt to be set")
	}
}

func TestUpdateTaskStatus_Completed(t *testing.T) {
	g := NewGraph("g")
	g.AddTask("t1", "T1", "echo", "", "")
	g.UpdateTaskStatus("t1", TaskRunning)
	g.UpdateTaskStatus("t1", TaskCompleted)

	task := g.GetTask("t1")
	if task.Status != TaskCompleted {
		t.Fatalf("expected status 'completed', got %s", task.Status)
	}
	if task.CompletedAt.IsZero() {
		t.Fatal("expected CompletedAt to be set")
	}
	if task.Duration <= 0 {
		t.Fatal("expected positive duration")
	}
}

func TestUpdateTaskStatus_Nonexistent(t *testing.T) {
	g := NewGraph("g")
	g.UpdateTaskStatus("unknown", TaskRunning) // should not panic
}

func TestSetTaskOutput(t *testing.T) {
	g := NewGraph("g")
	g.AddTask("t1", "T1", "echo", "", "")
	g.SetTaskOutput("t1", "output://result.txt")
	task := g.GetTask("t1")
	if task.Output != "output://result.txt" {
		t.Fatalf("expected output 'output://result.txt', got %s", task.Output)
	}
}

func TestSetTaskOutput_Nonexistent(t *testing.T) {
	g := NewGraph("g")
	g.SetTaskOutput("unknown", "test") // should not panic
}

func TestStatusString(t *testing.T) {
	statuses := []TaskStatus{TaskPending, TaskReady, TaskRunning, TaskCompleted, TaskFailed, TaskSkipped, TaskCheckpoint}
	for _, s := range statuses {
		if TaskStatus(s.String()) != s {
			t.Fatalf("String() for %s failed", s)
		}
	}
}

func TestGetDownstreamTasks(t *testing.T) {
	g := NewGraph("g")
	g.AddTask("a", "A", "echo", "", "")
	g.AddTask("b", "B", "echo", "", "")
	g.AddTask("c", "C", "echo", "", "")
	g.AddEdge("a", "b")
	g.AddEdge("a", "c")

	downstream := g.GetDownstreamTasks("a")
	if len(downstream) != 2 {
		t.Fatalf("expected 2 downstream tasks, got %d", len(downstream))
	}
}

func TestGetDownstreamTasks_None(t *testing.T) {
	g := NewGraph("g")
	g.AddTask("a", "A", "echo", "", "")
	downstream := g.GetDownstreamTasks("a")
	if len(downstream) != 0 {
		t.Fatalf("expected 0 downstream tasks, got %d", len(downstream))
	}
}

func TestGetDownstreamTasks_Nonexistent(t *testing.T) {
	g := NewGraph("g")
	if g.GetDownstreamTasks("unknown") != nil {
		t.Fatal("expected nil for unknown task")
	}
}

func TestStats(t *testing.T) {
	g := NewGraph("g")
	g.AddTask("a", "A", "echo", "", "")
	g.AddTask("b", "B", "echo", "", "")
	g.AddEdge("a", "b")
	g.UpdateTaskStatus("a", TaskCompleted)
	g.UpdateTaskStatus("b", TaskRunning)

	stats := g.Stats()
	if stats["total"] != 2 {
		t.Fatalf("expected total=2, got %v", stats["total"])
	}
	if stats["completed"] != 1 {
		t.Fatalf("expected completed=1, got %v", stats["completed"])
	}
	if stats["running"] != 1 {
		t.Fatalf("expected running=1, got %v", stats["running"])
	}
}

func TestSnapshot(t *testing.T) {
	g := NewGraph("g")
	g.AddTask("t1", "T1", "echo", "", "")
	snap := g.Snapshot()
	if snap == "" {
		t.Fatal("expected non-empty snapshot")
	}
	// Snapshot should be valid JSON
	if snap[0] != '{' {
		t.Fatalf("expected JSON object, got %s", snap[:1])
	}
}

func TestCheckpoint(t *testing.T) {
	g := NewGraph("g")
	g.AddTask("t1", "T1", "echo", "", "")
	g.UpdateTaskStatus("t1", TaskCompleted)

	// Checkpoint should be saved in the timeline
	g.Checkpoint()
	if len(g.timeline) != 1 {
		t.Fatalf("expected 1 checkpoint in timeline, got %d", len(g.timeline))
	}
}

func TestCheckpoint_Empty(t *testing.T) {
	g := NewGraph("g")
	g.Checkpoint() // should not panic on empty graph
}

func TestPriority(t *testing.T) {
	g := NewGraph("g")
	t1 := g.AddTask("t1", "low", "echo", "", "")
	t2 := g.AddTask("t2", "high", "echo", "", "")
	t1.Priority = 10
	t2.Priority = 90

	// When both are ready, the higher priority task comes first
	g.UpdateTaskStatus("t1", TaskReady)
	g.UpdateTaskStatus("t2", TaskReady)

	ready := g.GetReadyTasks()
	if len(ready) != 2 || ready[0].ID != "t2" {
		t.Fatalf("expected high-priority task first, got %v", tasksToIDs(ready))
	}
}

func TestExecuteConcurrently(t *testing.T) {
	g := NewGraph("g")
	g.AddTask("a", "A", "echo", "", "")
	g.AddTask("b", "B", "echo", "", "")
	g.AddTask("c", "C", "echo", "", "")
	g.AddEdge("a", "c")
	g.AddEdge("b", "c")

	// A and B are independent and should both be ready
	g.GetTask("a").Status = TaskCompleted
	g.GetTask("b").Status = TaskCompleted

	ready := g.GetReadyTasks()
	if len(ready) != 1 || ready[0].ID != "c" {
		t.Fatalf("expected only 'c' ready after both deps met, got %v", tasksToIDs(ready))
	}
}

func TestReset(t *testing.T) {
	g := NewGraph("g")
	g.AddTask("a", "A", "echo", "", "")
	g.AddEdge("a", "b") // b doesn't exist, edge won't work
	_ = g.Snapshot()
	g.Reset()

	// Reset should clear all task statuses back to pending
	if len(g.nodes) != 0 {
		t.Fatalf("expected 0 nodes after reset, got %d", len(g.nodes))
	}
}

// ── DAG Execution Integration Test ──

func TestSimpleDAG_Execute(t *testing.T) {
	g := NewGraph("test-dag")

	// Create a simple linear pipeline: a → b → c
	g.AddTask("a", "Stage 1", "preprocess", "in://raw", "")
	g.AddTask("b", "Stage 2", "transform", "", "")
	g.AddTask("c", "Stage 3", "analyze", "", "")
	g.AddEdge("a", "b")
	g.AddEdge("b", "c")

	// Execute step by step
	step1 := g.GetReadyTasks()
	if len(step1) != 1 || step1[0].ID != "a" {
		t.Fatalf("step1: expected 'a' ready, got %v", tasksToIDs(step1))
	}
	g.UpdateTaskStatus("a", TaskRunning)
	g.UpdateTaskStatus("a", TaskCompleted)
	g.SetTaskOutput("a", "out://preprocessed")

	step2 := g.GetReadyTasks()
	if len(step2) != 1 || step2[0].ID != "b" {
		t.Fatalf("step2: expected 'b' ready, got %v", tasksToIDs(step2))
	}
	g.UpdateTaskStatus("b", TaskRunning)
	g.UpdateTaskStatus("b", TaskCompleted)
	g.SetTaskOutput("b", "out://transformed")

	step3 := g.GetReadyTasks()
	if len(step3) != 1 || step3[0].ID != "c" {
		t.Fatalf("step3: expected 'c' ready, got %v", tasksToIDs(step3))
	}
	g.UpdateTaskStatus("c", TaskRunning)
	g.UpdateTaskStatus("c", TaskCompleted)

	stats := g.Stats()
	if stats["completed"] != 3 {
		t.Fatalf("expected 3 completed, got %v", stats["completed"])
	}
}

func TestFanOutDAG(t *testing.T) {
	g := NewGraph("fan-out")
	// a → b, a → c, a → d (parallel fan-out)
	g.AddTask("a", "Source", "generate", "", "")
	g.AddTask("b", "Worker 1", "process", "", "")
	g.AddTask("c", "Worker 2", "process", "", "")
	g.AddTask("d", "Worker 3", "process", "", "")
	g.AddEdge("a", "b")
	g.AddEdge("a", "c")
	g.AddEdge("a", "d")

	g.UpdateTaskStatus("a", TaskCompleted)

	ready := g.GetReadyTasks()
	if len(ready) != 3 {
		t.Fatalf("expected 3 ready after 'a' done, got %d: %v", len(ready), tasksToIDs(ready))
	}
}

// ── Helper ──

func tasksToIDs(tasks []*Task) []string {
	ids := make([]string, len(tasks))
	for i, t := range tasks {
		ids[i] = t.ID
	}
	return ids
}
