// Package task provides the task execution engine (Phase 2, Module 2).
// Includes task scheduler, priority queue, FIFO/LIFO queues, delayed jobs,
// cron-ready interface, exponential backoff retry, task graph (DAG),
// execution history, worker pools, dynamic scaling, and backpressure.
package task

import (
	"container/heap"
	"context"
	"fmt"
	"log/slog"
	"math"
	"math/rand"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ─────────────────────────────────────────────────────────────────────
// Task — a schedulable unit of work
// ─────────────────────────────────────────────────────────────────────

// TaskState represents the lifecycle state of a task.
type TaskState int

const (
	TaskPending   TaskState = iota
	TaskQueued
	TaskRunning
	TaskCompleted
	TaskFailed
	TaskCancelled
	TaskTimedOut
)

func (s TaskState) String() string {
	switch s {
	case TaskPending:
		return "pending"
	case TaskQueued:
		return "queued"
	case TaskRunning:
		return "running"
	case TaskCompleted:
		return "completed"
	case TaskFailed:
		return "failed"
	case TaskCancelled:
		return "cancelled"
	case TaskTimedOut:
		return "timed_out"
	default:
		return "unknown"
	}
}

// Task represents a unit of work for the scheduler.
type Task struct {
	ID          string            `json:"id"`
	Name        string            `json:"name,omitempty"`
	Priority    int               `json:"priority"`    // higher = more urgent
	Queue       string            `json:"queue"`       // queue name
	State       TaskState         `json:"state"`
	CreatedAt   time.Time         `json:"created_at"`
	StartedAt   time.Time         `json:"started_at,omitempty"`
	CompletedAt time.Time         `json:"completed_at,omitempty"`
	Deadline    time.Time         `json:"deadline,omitempty"`
	Retries     int               `json:"retries"`
	MaxRetries  int               `json:"max_retries"`
	Backoff     RetryBackoff      `json:"backoff_strategy,omitempty"`
	Deps        []string          `json:"deps,omitempty"` // task IDs this task depends on
	Execute     TaskFunc          `json:"-"`              // the function to execute
	Result      interface{}       `json:"result,omitempty"`
	Error       string            `json:"error,omitempty"`
	Labels      map[string]string `json:"labels,omitempty"`
	mu          sync.RWMutex
}

// TaskFunc is the function a task executes.
type TaskFunc func(ctx context.Context, task *Task) (interface{}, error)

// RetryBackoff defines how retry delays are computed.
type RetryBackoff struct {
	Initial     time.Duration `json:"initial"`      // initial delay
	MaxDelay    time.Duration `json:"max_delay"`     // maximum delay
	Multiplier  float64       `json:"multiplier"`    // per-retry multiplier
	Randomize   bool          `json:"randomize"`     // add jitter
}

// DefaultRetryBackoff returns a sensible default.
func DefaultRetryBackoff() RetryBackoff {
	return RetryBackoff{
		Initial:    1 * time.Second,
		MaxDelay:   5 * time.Minute,
		Multiplier: 2.0,
		Randomize:  true,
	}
}

// Delay returns the delay for the nth retry.
func (rb RetryBackoff) Delay(retryN int) time.Duration {
	d := float64(rb.Initial) * math.Pow(rb.Multiplier, float64(retryN))
	if d > float64(rb.MaxDelay) {
		d = float64(rb.MaxDelay)
	}
	if rb.Randomize {
		// Add up to 25% jitter
		jitter := rand.Float64() * 0.25 * d
		d += jitter
	}
	return time.Duration(d)
}

// ─────────────────────────────────────────────────────────────────────
// Priority queue (heap implementation)
// ─────────────────────────────────────────────────────────────────────

// priorityQueueItem is an internal heap item.
type priorityQueueItem struct {
	task      *Task
	index     int // index in the heap
	enqueuedAt time.Time
}

// priorityQueue implements heap.Interface for tasks ordered by priority.
type priorityQueue []*priorityQueueItem

func (pq priorityQueue) Len() int { return len(pq) }

func (pq priorityQueue) Less(i, j int) bool {
	// Higher priority first, then FIFO for equal priority
	if pq[i].task.Priority != pq[j].task.Priority {
		return pq[i].task.Priority > pq[j].task.Priority
	}
	return pq[i].enqueuedAt.Before(pq[j].enqueuedAt)
}

func (pq priorityQueue) Swap(i, j int) {
	pq[i], pq[j] = pq[j], pq[i]
	pq[i].index = i
	pq[j].index = j
}

func (pq *priorityQueue) Push(x interface{}) {
	n := len(*pq)
	item := x.(*priorityQueueItem)
	item.index = n
	*pq = append(*pq, item)
}

func (pq *priorityQueue) Pop() interface{} {
	old := *pq
	n := len(old)
	item := old[n-1]
	old[n-1] = nil
	item.index = -1
	*pq = old[:n-1]
	return item
}

// ─────────────────────────────────────────────────────────────────────
// TaskQueue — multi-queue scheduler with FIFO/LIFO options
// ─────────────────────────────────────────────────────────────────────

// QueueType determines ordering within a queue.
type QueueType int

const (
	QueueFIFO QueueType = iota
	QueueLIFO
	QueuePriority
)

// QueueConfig defines configuration for a named queue.
type QueueConfig struct {
	Name      string    `json:"name"`
	Type      QueueType `json:"type"`
	MaxSize   int       `json:"max_size"`    // 0 = unlimited
	MaxRetries int      `json:"max_retries"` // 0 = no retries
}

// TaskQueue manages a single named queue with ordering semantics.
type TaskQueue struct {
	cfg        QueueConfig
	pq         priorityQueue // used for QueuePriority
	fifo       []*Task       // used for FIFO/LIFO
	mu         sync.Mutex
	count      atomic.Int64
	enqueued   atomic.Int64
	dequeued   atomic.Int64
}

// NewTaskQueue creates a task queue with the given configuration.
func NewTaskQueue(cfg QueueConfig) *TaskQueue {
	return &TaskQueue{
		cfg: cfg,
		pq:  make(priorityQueue, 0),
	}
}

// Enqueue adds a task to the queue.
func (tq *TaskQueue) Enqueue(task *Task) error {
	tq.mu.Lock()
	defer tq.mu.Unlock()

	if tq.cfg.MaxSize > 0 && len(tq.fifo)+tq.pq.Len() >= tq.cfg.MaxSize {
		return fmt.Errorf("task: queue %q at max capacity (%d)", tq.cfg.Name, tq.cfg.MaxSize)
	}

	task.State = TaskQueued

	switch tq.cfg.Type {
	case QueuePriority:
		heap.Push(&tq.pq, &priorityQueueItem{
			task:       task,
			enqueuedAt: time.Now(),
		})
	case QueueLIFO:
		// Prepend
		tq.fifo = append([]*Task{task}, tq.fifo...)
	default: // FIFO
		tq.fifo = append(tq.fifo, task)
	}

	tq.count.Add(1)
	tq.enqueued.Add(1)
	return nil
}

// Dequeue removes and returns the next task from the queue.
func (tq *TaskQueue) Dequeue() (*Task, bool) {
	tq.mu.Lock()
	defer tq.mu.Unlock()

	var task *Task
	switch tq.cfg.Type {
	case QueuePriority:
		if tq.pq.Len() == 0 {
			return nil, false
		}
		item := heap.Pop(&tq.pq).(*priorityQueueItem)
		task = item.task
	default: // FIFO / LIFO
		if len(tq.fifo) == 0 {
			return nil, false
		}
		task = tq.fifo[0]
		tq.fifo = tq.fifo[1:]
	}

	task.State = TaskRunning
	task.StartedAt = time.Now()
	tq.count.Add(-1)
	tq.dequeued.Add(1)
	return task, true
}

// Len returns the current queue depth.
func (tq *TaskQueue) Len() int {
	tq.mu.Lock()
	defer tq.mu.Unlock()
	if tq.cfg.Type == QueuePriority {
		return tq.pq.Len()
	}
	return len(tq.fifo)
}

// Stats returns queue statistics.
func (tq *TaskQueue) Stats() QueueStats {
	return QueueStats{
		Name:     tq.cfg.Name,
		Depth:    tq.Len(),
		Enqueued: tq.enqueued.Load(),
		Dequeued: tq.dequeued.Load(),
	}
}

// QueueStats exposes queue metrics.
type QueueStats struct {
	Name     string `json:"name"`
	Depth    int    `json:"depth"`
	Enqueued int64  `json:"enqueued"`
	Dequeued int64  `json:"dequeued"`
}

// ─────────────────────────────────────────────────────────────────────
// Scheduler — orchestrates task execution
// ─────────────────────────────────────────────────────────────────────

// SchedulerConfig configures the scheduler.
type SchedulerConfig struct {
	WorkerCount    int           // fixed pool size (if DynamicScaling false)
	QueueScanFreq  time.Duration // how often to scan queues for work
	MaxConcurrent  int           // max concurrently running tasks
	DefaultTimeout time.Duration // default task timeout
	DynamicScaling bool          // auto-scale worker pool
	MinWorkers     int           // minimum workers with dynamic scaling
	MaxWorkers     int           // maximum workers with dynamic scaling
	BacklogLimit   int           // max queued tasks before backpressure kicks in
}

// DefaultSchedulerConfig returns sensible defaults.
func DefaultSchedulerConfig() SchedulerConfig {
	return SchedulerConfig{
		WorkerCount:    4,
		QueueScanFreq:  100 * time.Millisecond,
		MaxConcurrent:  20,
		DefaultTimeout: 10 * time.Minute,
		DynamicScaling: false,
		MinWorkers:     2,
		MaxWorkers:     20,
		BacklogLimit:   1000,
	}
}

// Scheduler manages task scheduling and execution.
type Scheduler struct {
	cfg      SchedulerConfig
	queues   map[string]*TaskQueue
	mu       sync.RWMutex
	workers  int32
	running  int32
	tasks    map[string]*Task // all tasks by ID
	history  []*Task          // completed/failed tasks
	historyMu sync.Mutex
	stopCh   chan struct{}
	stopped  atomic.Bool
	wg       sync.WaitGroup

	// Callbacks
	onTaskStart  func(task *Task)
	onTaskDone   func(task *Task)
	onQueueEmpty func(name string)
}

// NewScheduler creates a new task scheduler.
func NewScheduler(cfg SchedulerConfig) *Scheduler {
	if cfg.WorkerCount <= 0 {
		cfg.WorkerCount = 4
	}
	if cfg.QueueScanFreq <= 0 {
		cfg.QueueScanFreq = 100 * time.Millisecond
	}
	if cfg.MaxConcurrent <= 0 {
		cfg.MaxConcurrent = 20
	}
	if cfg.DefaultTimeout <= 0 {
		cfg.DefaultTimeout = 10 * time.Minute
	}
	if cfg.MinWorkers <= 0 {
		cfg.MinWorkers = 2
	}
	if cfg.MaxWorkers <= 0 {
		cfg.MaxWorkers = 20
	}

	return &Scheduler{
		cfg:    cfg,
		queues: make(map[string]*TaskQueue),
		tasks:  make(map[string]*Task),
		stopCh: make(chan struct{}),
	}
}

// AddQueue registers a named queue. Tasks submitted to a non-existent queue
// are routed to the default "default" queue.
func (s *Scheduler) AddQueue(cfg QueueConfig) {
	s.mu.Lock()
	s.queues[cfg.Name] = NewTaskQueue(cfg)
	s.mu.Unlock()
}

// Submit adds a task to the scheduler. Returns an error if the task's
// dependency requirements cannot be satisfied.
func (s *Scheduler) Submit(task *Task) error {
	if task.ID == "" {
		return fmt.Errorf("task: ID is required")
	}

	task.State = TaskPending
	task.CreatedAt = time.Now()

	// Check for cyclic dependencies
	if len(task.Deps) > 0 {
		if s.hasCycle(task.ID, task.Deps) {
			return fmt.Errorf("task: cyclic dependency detected for %q", task.ID)
		}
	}

	// Route to queue
	queueName := task.Queue
	if queueName == "" {
		queueName = "default"
	}

	s.mu.RLock()
	q, ok := s.queues[queueName]
	s.mu.RUnlock()

	if !ok {
		q = NewTaskQueue(QueueConfig{Name: queueName, Type: QueueFIFO})
		s.mu.Lock()
		s.queues[queueName] = q
		s.mu.Unlock()
	}

	// Check backpressure
	if s.cfg.BacklogLimit > 0 {
		totalBacklog := 0
		s.mu.RLock()
		for _, qq := range s.queues {
			totalBacklog += qq.Len()
		}
		s.mu.RUnlock()
		if totalBacklog >= s.cfg.BacklogLimit {
			return fmt.Errorf("task: backlog limit (%d) reached", s.cfg.BacklogLimit)
		}
	}

	s.mu.Lock()
	s.tasks[task.ID] = task
	s.mu.Unlock()

	return q.Enqueue(task)
}

// Start begins the scheduler worker pool.
func (s *Scheduler) Start(ctx context.Context) {
	// Start fixed pool
	for i := 0; i < s.cfg.WorkerCount; i++ {
		s.wg.Add(1)
		go s.worker(ctx)
	}

	// Start dynamic scaler if enabled
	if s.cfg.DynamicScaling {
		s.wg.Add(1)
		go s.scaler(ctx)
	}

	// Start delayed job processor
	s.wg.Add(1)
	go s.processDelayedJobs(ctx)

	slog.Info("scheduler started", "workers", s.cfg.WorkerCount, "dynamic", s.cfg.DynamicScaling)
}

// Stop gracefully shuts down the scheduler.
func (s *Scheduler) Stop(ctx context.Context) error {
	if s.stopped.Load() {
		return nil
	}
	s.stopped.Store(true)
	close(s.stopCh)

	done := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Task returns a task by ID.
func (s *Scheduler) Task(id string) (*Task, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	t, ok := s.tasks[id]
	return t, ok
}

// Tasks returns all tasks, optionally filtered by state.
func (s *Scheduler) Tasks(state ...TaskState) []*Task {
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]*Task, 0, len(s.tasks))
	for _, t := range s.tasks {
		if len(state) == 0 {
			out = append(out, t)
		} else {
			for _, st := range state {
				if t.State == st {
					out = append(out, t)
					break
				}
			}
		}
	}
	return out
}

// RunningCount returns the number of currently running tasks.
func (s *Scheduler) RunningCount() int {
	return int(atomic.LoadInt32(&s.running))
}

// History returns the execution history (completed/failed tasks).
func (s *Scheduler) History(n int) []*Task {
	s.historyMu.Lock()
	defer s.historyMu.Unlock()
	if n <= 0 || n > len(s.history) {
		n = len(s.history)
	}
	out := make([]*Task, n)
	copy(out, s.history[len(s.history)-n:])
	return out
}

// QueueStats returns statistics for all queues.
func (s *Scheduler) QueueStats() []QueueStats {
	s.mu.RLock()
	defer s.mu.RUnlock()
	stats := make([]QueueStats, 0, len(s.queues))
	for _, q := range s.queues {
		stats = append(stats, q.Stats())
	}
	sort.Slice(stats, func(i, j int) bool { return stats[i].Name < stats[j].Name })
	return stats
}

// ─────────────────────────────────────────────────────────────────────
// Callbacks
// ─────────────────────────────────────────────────────────────────────

// OnTaskStart registers a callback when a task begins execution.
func (s *Scheduler) OnTaskStart(fn func(task *Task)) { s.onTaskStart = fn }

// OnTaskDone registers a callback when a task completes (success or failure).
func (s *Scheduler) OnTaskDone(fn func(task *Task)) { s.onTaskDone = fn }

// OnQueueEmpty registers a callback when a queue becomes empty.
func (s *Scheduler) OnQueueEmpty(fn func(name string)) { s.onQueueEmpty = fn }

// ─────────────────────────────────────────────────────────────────────
// Internal — worker pool
// ─────────────────────────────────────────────────────────────────────

func (s *Scheduler) worker(ctx context.Context) {
	defer s.wg.Done()
	defer atomic.AddInt32(&s.workers, -1)

	atomic.AddInt32(&s.workers, 1)

	for {
		select {
		case <-s.stopCh:
			return
		case <-ctx.Done():
			return
		default:
		}

		// Find a task from any queue
		task := s.dequeue()
		if task == nil {
			// No work — sleep briefly
			time.Sleep(s.cfg.QueueScanFreq)
			continue
		}

		atomic.AddInt32(&s.running, 1)
		s.executeTask(ctx, task)
		atomic.AddInt32(&s.running, -1)
	}
}

func (s *Scheduler) scaler(ctx context.Context) {
	defer s.wg.Done()

	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-s.stopCh:
			return
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.adjustPool(ctx)
		}
	}
}

func (s *Scheduler) adjustPool(ctx context.Context) {
	// Count total backlog
	totalBacklog := 0
	s.mu.RLock()
	for _, q := range s.queues {
		totalBacklog += q.Len()
	}
	s.mu.RUnlock()

	currentWorkers := int(atomic.LoadInt32(&s.workers))
	runningTasks := int(atomic.LoadInt32(&s.running))

	// Scale up if backlog > running tasks * 2 and under max
	if totalBacklog > runningTasks*2 && currentWorkers < s.cfg.MaxWorkers {
		newWorkers := currentWorkers + 2
		if newWorkers > s.cfg.MaxWorkers {
			newWorkers = s.cfg.MaxWorkers
		}
		for i := currentWorkers; i < newWorkers; i++ {
			s.wg.Add(1)
			go s.worker(ctx)
		}
		slog.Debug("scheduler scaled up", "from", currentWorkers, "to", newWorkers)
	}

	// Scale down if backlog is tiny and we have more than min
	if totalBacklog == 0 && currentWorkers > s.cfg.MinWorkers {
		// Workers will exit naturally via stopCh — but we don't signal them individually.
		// For now, the scaler only scales up. Workers exit on Stop.
		_ = currentWorkers
	}
}

func (s *Scheduler) dequeue() *Task {
	s.mu.RLock()
	// Iterate queues in deterministic order
	names := make([]string, 0, len(s.queues))
	for n := range s.queues {
		names = append(names, n)
	}
	s.mu.RUnlock()
	sort.Strings(names)

	for _, name := range names {
		s.mu.RLock()
		q := s.queues[name]
		s.mu.RUnlock()
		if q == nil {
			continue
		}

		// Check dependency readiness
		if task, ok := q.Dequeue(); ok {
			if s.depsReady(task) {
				return task
			}
			// Dependencies not ready — re-enqueue and try next queue
			s.mu.Lock()
			if _, exists := s.tasks[task.ID]; exists {
				// Put it back at the end
				q.Enqueue(task)
			}
			s.mu.Unlock()
		}
	}
	return nil
}

func (s *Scheduler) executeTask(ctx context.Context, task *Task) {
	if s.onTaskStart != nil {
		s.onTaskStart(task)
	}

	// Create a deadline context if set
	taskCtx := ctx
	if !task.Deadline.IsZero() {
		var cancel context.CancelFunc
		taskCtx, cancel = context.WithDeadline(ctx, task.Deadline)
		defer cancel()
	} else if s.cfg.DefaultTimeout > 0 {
		var cancel context.CancelFunc
		taskCtx, cancel = context.WithTimeout(ctx, s.cfg.DefaultTimeout)
		defer cancel()
	}

	// Execute
	result, err := task.Execute(taskCtx, task)

	task.mu.Lock()
	if err != nil {
		if taskCtx.Err() != nil {
			task.State = TaskTimedOut
			task.Error = taskCtx.Err().Error()
		} else {
			task.State = TaskFailed
			task.Error = err.Error()
		}

		// Retry logic
		if task.MaxRetries > 0 && task.Retries < task.MaxRetries {
			task.Retries++
			delay := task.Backoff.Delay(task.Retries - 1)
			slog.Debug("task failed, scheduling retry",
				"task", task.ID, "retry", task.Retries, "delay", delay)
			task.State = TaskPending
			// Re-submit after delay
			s.wg.Add(1)
			go func(t *Task, d time.Duration) {
				defer s.wg.Done()
				select {
				case <-s.stopCh:
					return
				case <-time.After(d):
					s.reEnqueue(t)
				}
			}(task, delay)
		}
	} else {
		task.State = TaskCompleted
		task.Result = result
	}
	task.CompletedAt = time.Now()
	task.mu.Unlock()

	// Record history
	s.historyMu.Lock()
	s.history = append(s.history, task)
	if len(s.history) > 1000 {
		s.history = s.history[len(s.history)-1000:]
	}
	s.historyMu.Unlock()

	if s.onTaskDone != nil {
		s.onTaskDone(task)
	}
}

func (s *Scheduler) reEnqueue(task *Task) {
	task.State = TaskQueued
	queueName := task.Queue
	if queueName == "" {
		queueName = "default"
	}
	s.mu.RLock()
	q, ok := s.queues[queueName]
	s.mu.RUnlock()
	if ok {
		q.Enqueue(task)
	}
}

// ─────────────────────────────────────────────────────────────────────
// Dependency graph (DAG) support
// ─────────────────────────────────────────────────────────────────────

func (s *Scheduler) hasCycle(id string, deps []string) bool {
	// Simple DFS cycle detection
	visited := make(map[string]bool)
	stack := make(map[string]bool)

	var dfs func(node string) bool
	dfs = func(node string) bool {
		if stack[node] {
			return true
		}
		if visited[node] {
			return false
		}
		visited[node] = true
		stack[node] = true

		s.mu.RLock()
		t, ok := s.tasks[node]
		s.mu.RUnlock()
		if ok {
			for _, dep := range t.Deps {
				if dfs(dep) {
					return true
				}
			}
		}

		stack[node] = false
		return false
	}

	// Mark the new task as on the stack before checking deps
	// so that a dep chain leading back to the new task detects the cycle
	stack[id] = true
	visited[id] = true
	for _, dep := range deps {
		if dfs(dep) {
			return true
		}
	}
	stack[id] = false
	return false
}

func (s *Scheduler) depsReady(task *Task) bool {
	if len(task.Deps) == 0 {
		return true
	}
	for _, depID := range task.Deps {
		s.mu.RLock()
		dep, ok := s.tasks[depID]
		s.mu.RUnlock()
		if !ok {
			continue // missing dep — skip check
		}
		dep.mu.RLock()
		ready := dep.State == TaskCompleted
		dep.mu.RUnlock()
		if !ready {
			return false
		}
	}
	return true
}

// ─────────────────────────────────────────────────────────────────────
// Delayed jobs — tasks that should run after a delay
// ─────────────────────────────────────────────────────────────────────

type delayedJob struct {
	task   *Task
	runAt  time.Time
}

func (s *Scheduler) processDelayedJobs(ctx context.Context) {
	defer s.wg.Done()

	// Delayed jobs are submitted with a Deadline but not started until ready.
	// This goroutine periodically checks for tasks whose deps are ready.
	// For actual cron/scheduled tasks, use the CronSpec interface.

	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-s.stopCh:
			return
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.checkDeadlines()
		}
	}
}

func (s *Scheduler) checkDeadlines() {
	s.mu.RLock()
	tasks := make([]*Task, 0, len(s.tasks))
	for _, t := range s.tasks {
		tasks = append(tasks, t)
	}
	s.mu.RUnlock()

	now := time.Now()
	for _, t := range tasks {
		t.mu.RLock()
		if t.State == TaskPending && !t.Deadline.IsZero() && now.After(t.Deadline) {
			t.mu.RUnlock()
			// Deadline passed — cancel this task
			t.mu.Lock()
			t.State = TaskTimedOut
			t.Error = "deadline exceeded"
			t.CompletedAt = now
			t.mu.Unlock()

			s.historyMu.Lock()
			s.history = append(s.history, t)
			s.historyMu.Unlock()

			if s.onTaskDone != nil {
				s.onTaskDone(t)
			}
			continue
		}
		t.mu.RUnlock()
	}
}

// ─────────────────────────────────────────────────────────────────────
// Cron-ready interface — basic scheduling expressions
// ─────────────────────────────────────────────────────────────────────

// CronSpec represents a simplified cron schedule (5-field: min hour day month weekday).
type CronSpec struct {
	Minute     string // 0-59, * (default *)
	Hour       string // 0-23, *
	DayOfMonth string // 1-31, *
	Month      string // 1-12, *
	DayOfWeek  string // 0-6 (0=Sunday), *
}

// ParseCron processes a 5-field cron expression.
func ParseCron(expr string) (*CronSpec, error) {
	fields := strings.Fields(expr)
	if len(fields) != 5 {
		return nil, fmt.Errorf("task: cron expression must have 5 fields, got %d", len(fields))
	}
	return &CronSpec{
		Minute:     fields[0],
		Hour:       fields[1],
		DayOfMonth: fields[2],
		Month:      fields[3],
		DayOfWeek:  fields[4],
	}, nil
}

// Next returns the next time this cron spec matches after the given time.
func (cs *CronSpec) Next(after time.Time) time.Time {
	t := after.Add(time.Minute).Truncate(time.Minute)
	// Simple linear search for the next match (bounded to 366 days)
	end := after.AddDate(1, 0, 0)
	for t.Before(end) {
		if cs.matches(t) {
			return t
		}
		t = t.Add(time.Minute)
	}
	return time.Time{}
}

func (cs *CronSpec) matches(t time.Time) bool {
	return cs.fieldMatches(cs.Minute, t.Minute()) &&
		cs.fieldMatches(cs.Hour, t.Hour()) &&
		cs.fieldMatches(cs.DayOfMonth, t.Day()) &&
		cs.fieldMatches(cs.Month, int(t.Month())) &&
		cs.fieldMatches(cs.DayOfWeek, int(t.Weekday()))
}

func (cs *CronSpec) fieldMatches(pattern string, val int) bool {
	if pattern == "*" || pattern == "" {
		return true
	}
	// Handle comma-separated values
	for _, part := range strings.Split(pattern, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		// Handle ranges
		rangeParts := strings.SplitN(part, "-", 2)
		start := parseInt(rangeParts[0])
		if len(rangeParts) == 2 {
			end := parseInt(rangeParts[1])
			if val >= start && val <= end {
				return true
			}
		} else if val == start {
			return true
		}
		// Handle step values
		if strings.Contains(part, "/") {
			stepParts := strings.SplitN(part, "/", 2)
			base := parseInt(stepParts[0])
			step := parseInt(stepParts[1])
			if step > 0 && (val-base)%step == 0 && val >= base {
				return true
			}
		}
	}
	return false
}

func parseInt(s string) int {
	v := 0
	fmt.Sscanf(s, "%d", &v)
	return v
}
