// Package executor implements the Execution Graph Runtime — a DAG-based execution
// engine with replay, checkpointing, and speculative execution support.
//
// The execution graph represents a workload as a directed acyclic graph of tasks.
// Each task has inputs, outputs, and dependencies. The runtime:
//   - Schedules tasks respecting dependency order
//   - Checkpoints intermediate results for replay
//   - Supports speculative execution (run ahead of confirmed inputs)
//   - Can replay from any checkpoint for recovery
//   - Tracks lineage for debugging and auditing
package execgraph

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log/slog"
	"sort"
	"sync"
	"time"
)

// ── Graph Types ──

// TaskStatus represents the state of a single task in the execution graph.
type TaskStatus string

const (
	TaskPending    TaskStatus = "pending"
	TaskReady      TaskStatus = "ready" // dependencies met, waiting to run
	TaskRunning    TaskStatus = "running"
	TaskCompleted  TaskStatus = "completed"
	TaskFailed     TaskStatus = "failed"
	TaskSkipped    TaskStatus = "skipped"
	TaskCheckpoint TaskStatus = "checkpoint" // completed + state saved
)

// Task is a single unit of work in the execution graph.
type Task struct {
	ID           string                 `json:"id"`
	Label        string                 `json:"label"`
	Action       string                 `json:"action"`     // what to do
	Input        string                 `json:"input"`      // input data reference
	Output       string                 `json:"output"`     // output data reference
	DependsOn    []string               `json:"depends_on"` // task IDs
	Status       TaskStatus             `json:"status"`
	Priority     int                    `json:"priority"` // 0-100, higher = more urgent
	MaxRetries   int                    `json:"max_retries"`
	Retries      int                    `json:"retries"`
	StartedAt    *time.Time             `json:"started_at,omitempty"`
	CompletedAt  *time.Time             `json:"completed_at,omitempty"`
	Result       string                 `json:"result,omitempty"`
	Error        string                 `json:"error,omitempty"`
	CheckpointID string                 `json:"checkpoint_id,omitempty"`
	Speculative  bool                   `json:"speculative"` // true if speculatively executed
	Metadata     map[string]interface{} `json:"metadata,omitempty"`
}

// ExecutionGraph is a DAG of tasks to execute.
type ExecutionGraph struct {
	ID        string    `json:"id"`
	IntentID  string    `json:"intent_id"`
	Tasks     []*Task   `json:"tasks"`
	CreatedAt time.Time `json:"created_at"`
	Version   int       `json:"version"`
}

// ── Checkpoint ──

// Checkpoint saves the intermediate state of a task for later replay.
type Checkpoint struct {
	TaskID    string      `json:"task_id"`
	GraphID   string      `json:"graph_id"`
	Data      interface{} `json:"data"`
	CreatedAt time.Time   `json:"created_at"`
	Hash      string      `json:"hash"` // content hash for integrity verification
}

// CheckpointStore persists and retrieves checkpoints.
type CheckpointStore struct {
	mu          sync.RWMutex
	checkpoints map[string]*Checkpoint // taskID → checkpoint
}

// NewCheckpointStore creates a checkpoint store.
func NewCheckpointStore() *CheckpointStore {
	return &CheckpointStore{
		checkpoints: make(map[string]*Checkpoint),
	}
}

// Save persists a checkpoint.
func (cs *CheckpointStore) Save(taskID string, data interface{}) *Checkpoint {
	cs.mu.Lock()
	defer cs.mu.Unlock()

	dataJSON, _ := json.Marshal(data)
	cp := &Checkpoint{
		TaskID:    taskID,
		Data:      data,
		CreatedAt: time.Now(),
		Hash:      fmt.Sprintf("%x", sha256Hash(dataJSON)),
	}
	cs.checkpoints[taskID] = cp
	return cp
}

// Get retrieves a checkpoint.
func (cs *CheckpointStore) Get(taskID string) *Checkpoint {
	cs.mu.RLock()
	defer cs.mu.RUnlock()
	return cs.checkpoints[taskID]
}

// Delete removes a checkpoint.
func (cs *CheckpointStore) Delete(taskID string) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	delete(cs.checkpoints, taskID)
}

// sha256Hash computes a SHA-256 hex digest. Uses crypto/sha256.
func sha256Hash(data []byte) string {
	h := sha256.Sum256(data)
	return fmt.Sprintf("%x", h)
}

// ── Graph Runtime ──

// TaskHandler executes a single task in the graph.
type TaskHandler func(ctx context.Context, task *Task, graph *ExecutionGraph) error

// Runtime executes DAG-based execution graphs with checkpointing and replay support.
type Runtime struct {
	mu          sync.RWMutex
	graphs      map[string]*ExecutionGraph
	handler     map[string]TaskHandler // action → handler
	checkpoints *CheckpointStore
	history     []ExecutionGraph // completed graphs for replay
	maxHistory  int
}

// NewRuntime creates an execution graph runtime.
func NewRuntime() *Runtime {
	return &Runtime{
		graphs:      make(map[string]*ExecutionGraph),
		handler:     make(map[string]TaskHandler),
		checkpoints: NewCheckpointStore(),
		history:     make([]ExecutionGraph, 0, 100),
		maxHistory:  100,
	}
}

// RegisterHandler registers a handler for a task action.
func (r *Runtime) RegisterHandler(action string, handler TaskHandler) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.handler[action] = handler
}

// SubmitGraph adds an execution graph for scheduling.
// All tasks are initialized to Pending status by default.
func (r *Runtime) SubmitGraph(graph *ExecutionGraph) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, t := range graph.Tasks {
		if t.Status == "" {
			t.Status = TaskPending
		}
	}
	r.graphs[graph.ID] = graph
}

// Execute runs an execution graph, respecting task dependencies and priorities.
// Supports speculative execution: tasks whose dependencies are not all met but
// are "likely" to be met can be executed speculatively for faster completion.
func (r *Runtime) Execute(ctx context.Context, graphID string, speculative bool) error {
	r.mu.RLock()
	graph, ok := r.graphs[graphID]
	r.mu.RUnlock()

	if !ok {
		return fmt.Errorf("graph %s not found", graphID)
	}

	slog.Info("Starting execution graph", "graph", graphID, "tasks", len(graph.Tasks), "speculative", speculative)

	completed := make(map[string]bool)
	var mu sync.Mutex
	var wg sync.WaitGroup
	errCh := make(chan error, len(graph.Tasks))

	// Track ready tasks
	for {
		// Check if all tasks are complete
		allDone := true
		for _, task := range graph.Tasks {
			if task.Status != TaskCompleted && task.Status != TaskFailed && task.Status != TaskSkipped {
				allDone = false
				break
			}
		}
		if allDone {
			break
		}

		// Find tasks that are ready to execute
		var readyTasks []*Task
		for _, task := range graph.Tasks {
			if task.Status != TaskPending && task.Status != TaskReady {
				continue
			}
			if task.Status == TaskRunning {
				continue
			}

			// Check dependencies
			depsMet := true
			for _, dep := range task.DependsOn {
				if !completed[dep] {
					depsMet = false
					break
				}
			}

			if depsMet {
				task.Status = TaskReady
				readyTasks = append(readyTasks, task)
			} else if speculative && task.Speculative {
				// Run speculatively even if deps not met
				task.Status = TaskReady
				readyTasks = append(readyTasks, task)
			}
		}

		if len(readyTasks) == 0 {
			// Nothing ready — check for deadlock
			hasPending := false
			for _, t := range graph.Tasks {
				if t.Status == TaskPending {
					hasPending = true
					break
				}
			}
			if !hasPending {
				break
			}
			time.Sleep(100 * time.Millisecond)
			continue
		}

		// Sort by priority (highest first)
		sort.Slice(readyTasks, func(i, j int) bool {
			return readyTasks[i].Priority > readyTasks[j].Priority
		})

		// Execute ready tasks
		for _, task := range readyTasks {
			wg.Add(1)
			go func(t *Task) {
				defer wg.Done()
				r.executeTask(ctx, t, graph, &mu, completed, errCh)
			}(task)
		}

		wg.Wait()

		// Check for errors
		select {
		case err := <-errCh:
			slog.Error("Execution graph failed", "graph", graphID, "error", err)
			return err
		default:
		}
	}

	// Checkpoint the entire graph
	graph.Version++
	slog.Info("Execution graph completed", "graph", graphID, "version", graph.Version)

	r.mu.Lock()
	// Save to history for replay
	cp := *graph
	r.history = append(r.history, cp)
	if len(r.history) > r.maxHistory {
		r.history = r.history[1:]
	}
	r.mu.Unlock()

	return nil
}

func (r *Runtime) executeTask(ctx context.Context, task *Task, graph *ExecutionGraph, mu *sync.Mutex, completed map[string]bool, errCh chan<- error) {
	// Check for existing checkpoint
	if cp := r.checkpoints.Get(task.ID); cp != nil {
		mu.Lock()
		task.Status = TaskCompleted
		task.CheckpointID = cp.Hash[:12]
		task.Result = fmt.Sprintf("replayed from checkpoint %s", cp.Hash[:12])
		completed[task.ID] = true
		mu.Unlock()
		return
	}

	now := time.Now()
	mu.Lock()
	task.Status = TaskRunning
	task.StartedAt = &now
	task.Retries = 0
	action := task.Action
	mu.Unlock()

	r.mu.RLock()
	handler, ok := r.handler[action]
	r.mu.RUnlock()

	if !ok {
		mu.Lock()
		task.Status = TaskFailed
		task.Error = fmt.Sprintf("no handler for action: %s", action)
		mu.Unlock()
		errCh <- fmt.Errorf("task %s: %s", task.ID, task.Error)
		return
	}

	var lastErr error
	for attempt := 0; attempt <= task.MaxRetries; attempt++ {
		if attempt > 0 {
			time.Sleep(time.Duration(attempt) * time.Second) // backoff
		}
		if err := handler(ctx, task, graph); err != nil {
			lastErr = err
			mu.Lock()
			task.Retries++
			mu.Unlock()
			continue
		}
		lastErr = nil
		break
	}

	now2 := time.Now()
	mu.Lock()
	defer mu.Unlock()

	if lastErr != nil {
		task.Status = TaskFailed
		task.Error = lastErr.Error()
		task.CompletedAt = &now2
		errCh <- fmt.Errorf("task %s failed: %w", task.ID, lastErr)
		return
	}

	task.Status = TaskCompleted
	task.CompletedAt = &now2
	completed[task.ID] = true

	// Save checkpoint
	r.checkpoints.Save(task.ID, map[string]interface{}{
		"task_id": task.ID,
		"result":  task.Result,
		"output":  task.Output,
	})
}

// Replay re-executes a graph from its checkpoints (skipping completed tasks).
func (r *Runtime) Replay(ctx context.Context, graphID string) error {
	r.mu.RLock()
	var original *ExecutionGraph
	for i := len(r.history) - 1; i >= 0; i-- {
		if r.history[i].ID == graphID {
			original = &r.history[i]
			break
		}
	}
	r.mu.RUnlock()

	if original == nil {
		return fmt.Errorf("graph %s not found in history", graphID)
	}

	// Create a fresh copy with checkpoints pre-populated
	replay := &ExecutionGraph{
		ID:        original.ID + "-replay",
		IntentID:  original.IntentID,
		CreatedAt: time.Now(),
		Version:   original.Version + 1,
	}

	for _, t := range original.Tasks {
		cp := r.checkpoints.Get(t.ID)
		task := &Task{
			ID:         t.ID,
			Label:      t.Label,
			Action:     t.Action,
			Input:      t.Input,
			Output:     t.Output,
			DependsOn:  t.DependsOn,
			Status:     TaskPending,
			MaxRetries: t.MaxRetries,
		}
		if cp != nil {
			task.Status = TaskCompleted
			task.CheckpointID = cp.Hash[:12]
			task.Result = "replayed"
		}
		replay.Tasks = append(replay.Tasks, task)
	}

	r.mu.Lock()
	r.graphs[replay.ID] = replay
	r.mu.Unlock()

	return r.Execute(ctx, replay.ID, false)
}

// GetGraph returns an execution graph by ID.
func (r *Runtime) GetGraph(id string) *ExecutionGraph {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.graphs[id]
}

// ListGraphs returns all execution graphs.
func (r *Runtime) ListGraphs() []*ExecutionGraph {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]*ExecutionGraph, 0, len(r.graphs))
	for _, g := range r.graphs {
		out = append(out, g)
	}
	return out
}

// History returns the execution history for replay.
func (r *Runtime) History() []ExecutionGraph {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]ExecutionGraph, len(r.history))
	copy(out, r.history)
	return out
}
