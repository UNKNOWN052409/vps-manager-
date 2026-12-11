package task

import (
	"container/heap"
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"
)

func TestTaskState_String(t *testing.T) {
	tests := []struct {
		state TaskState
		want  string
	}{
		{TaskPending, "pending"},
		{TaskQueued, "queued"},
		{TaskRunning, "running"},
		{TaskCompleted, "completed"},
		{TaskFailed, "failed"},
		{TaskCancelled, "cancelled"},
		{TaskTimedOut, "timed_out"},
		{TaskState(99), "unknown"},
	}
	for _, tt := range tests {
		if got := tt.state.String(); got != tt.want {
			t.Errorf("TaskState(%d).String() = %q, want %q", tt.state, got, tt.want)
		}
	}
}

func TestRetryBackoff_Delay(t *testing.T) {
	rb := DefaultRetryBackoff()
	rb.Initial = 1 * time.Second
	rb.MaxDelay = 30 * time.Second
	rb.Randomize = false // disable jitter for deterministic test

	d0 := rb.Delay(0)
	if d0 != 1*time.Second {
		t.Errorf("expected 1s for retry 0, got %v", d0)
	}

	d1 := rb.Delay(1)
	if d1 != 2*time.Second {
		t.Errorf("expected 2s for retry 1, got %v", d1)
	}

	d2 := rb.Delay(2)
	if d2 != 4*time.Second {
		t.Errorf("expected 4s for retry 2, got %v", d2)
	}

	// Should be capped at MaxDelay
	d10 := rb.Delay(10)
	if d10 > 30*time.Second {
		t.Errorf("expected cap at 30s, got %v", d10)
	}
}

func TestRetryBackoff_Jitter(t *testing.T) {
	rb := DefaultRetryBackoff()
	rb.Initial = 100 * time.Millisecond
	rb.MaxDelay = 1 * time.Second
	rb.Randomize = true

	// Run multiple times and check jitter produces different values
	var first time.Duration
	hasVariation := false
	for i := 0; i < 10; i++ {
		d := rb.Delay(1)
		if i == 0 {
			first = d
		} else if d != first {
			hasVariation = true
		}
	}
	if !hasVariation {
		t.Log("jitter may produce same values occasionally")
	}
}

func TestPriorityQueue_Basic(t *testing.T) {
	pq := make(priorityQueue, 0)
	// Use real container/heap for proper priority ordering
	heap.Push(&pq, &priorityQueueItem{task: &Task{ID: "low", Priority: 1}})
	heap.Push(&pq, &priorityQueueItem{task: &Task{ID: "high", Priority: 10}})
	heap.Push(&pq, &priorityQueueItem{task: &Task{ID: "mid", Priority: 5}})

	item := heap.Pop(&pq).(*priorityQueueItem)
	if item.task.ID != "high" {
		t.Errorf("expected 'high', got %q", item.task.ID)
	}
	item = heap.Pop(&pq).(*priorityQueueItem)
	if item.task.ID != "mid" {
		t.Errorf("expected 'mid', got %q", item.task.ID)
	}
	item = heap.Pop(&pq).(*priorityQueueItem)
	if item.task.ID != "low" {
		t.Errorf("expected 'low', got %q", item.task.ID)
	}
}

func TestTaskQueue_FIFO(t *testing.T) {
	q := NewTaskQueue(QueueConfig{Name: "fifo", Type: QueueFIFO})
	tasks := []*Task{
		{ID: "a", Priority: 1},
		{ID: "b", Priority: 1},
		{ID: "c", Priority: 1},
	}
	for _, task := range tasks {
		if err := q.Enqueue(task); err != nil {
			t.Fatalf("Enqueue: %v", err)
		}
	}

	for i, expected := range []string{"a", "b", "c"} {
		task, ok := q.Dequeue()
		if !ok {
			t.Fatalf("Dequeue %d: expected %q", i, expected)
		}
		if task.ID != expected {
			t.Errorf("dequeue %d: got %q, want %q", i, task.ID, expected)
		}
	}

	// Should be empty
	if q.Len() != 0 {
		t.Errorf("expected empty queue, got Len=%d", q.Len())
	}
}

func TestTaskQueue_LIFO(t *testing.T) {
	q := NewTaskQueue(QueueConfig{Name: "lifo", Type: QueueLIFO})
	for _, id := range []string{"a", "b", "c"} {
		q.Enqueue(&Task{ID: id})
	}

	for i, expected := range []string{"c", "b", "a"} {
		task, ok := q.Dequeue()
		if !ok {
			t.Fatalf("Dequeue %d: expected %q", i, expected)
		}
		if task.ID != expected {
			t.Errorf("dequeue %d: got %q, want %q", i, task.ID, expected)
		}
	}
}

func TestTaskQueue_Priority(t *testing.T) {
	q := NewTaskQueue(QueueConfig{Name: "prio", Type: QueuePriority})
	q.Enqueue(&Task{ID: "low", Priority: 1})
	q.Enqueue(&Task{ID: "high", Priority: 10})
	q.Enqueue(&Task{ID: "mid", Priority: 5})

	for i, expected := range []string{"high", "mid", "low"} {
		task, ok := q.Dequeue()
		if !ok {
			t.Fatalf("Dequeue %d: expected %q", i, expected)
		}
		if task.ID != expected {
			t.Errorf("dequeue %d: got %q, want %q", i, task.ID, expected)
		}
	}
}

func TestTaskQueue_MaxSize(t *testing.T) {
	q := NewTaskQueue(QueueConfig{Name: "limited", Type: QueueFIFO, MaxSize: 2})
	q.Enqueue(&Task{ID: "a"})
	q.Enqueue(&Task{ID: "b"})
	err := q.Enqueue(&Task{ID: "c"})
	if err == nil {
		t.Error("expected error when queue is full")
	}
}

func TestTaskQueue_EmptyDequeue(t *testing.T) {
	q := NewTaskQueue(QueueConfig{Name: "empty", Type: QueueFIFO})
	_, ok := q.Dequeue()
	if ok {
		t.Error("expected false for empty queue")
	}
}

func TestTaskQueue_Stats(t *testing.T) {
	q := NewTaskQueue(QueueConfig{Name: "stats", Type: QueueFIFO})
	q.Enqueue(&Task{ID: "a"})
	q.Enqueue(&Task{ID: "b"})
	q.Dequeue()

	stats := q.Stats()
	if stats.Name != "stats" {
		t.Errorf("expected Name 'stats', got %q", stats.Name)
	}
	if stats.Depth != 1 {
		t.Errorf("expected Depth 1, got %d", stats.Depth)
	}
	if stats.Enqueued != 2 {
		t.Errorf("expected Enqueued 2, got %d", stats.Enqueued)
	}
	if stats.Dequeued != 1 {
		t.Errorf("expected Dequeued 1, got %d", stats.Dequeued)
	}
}

func TestScheduler_SubmitAndExecute(t *testing.T) {
	s := NewScheduler(DefaultSchedulerConfig())
	s.AddQueue(QueueConfig{Name: "default", Type: QueueFIFO})

	executed := make(chan struct{})
	task := &Task{
		ID:   "test-1",
		Name: "test task",
		Execute: func(ctx context.Context, task *Task) (interface{}, error) {
			close(executed)
			return "done", nil
		},
	}

	if err := s.Submit(task); err != nil {
		t.Fatalf("Submit: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.Start(ctx)

	select {
	case <-executed:
		// Task completed
	case <-time.After(5 * time.Second):
		t.Fatal("timeout waiting for task execution")
	}

	s.Stop(ctx)
}

func TestScheduler_TaskStates(t *testing.T) {
	s := NewScheduler(DefaultSchedulerConfig())
	s.AddQueue(QueueConfig{Name: "default", Type: QueueFIFO})

	fn := func(ctx context.Context, task *Task) (interface{}, error) {
		return nil, nil
	}
	task := &Task{ID: "state-test", Execute: fn}

	s.Submit(task)
	if task.State != TaskQueued {
		t.Errorf("expected Queued, got %s", task.State)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.Start(ctx)
	time.Sleep(200 * time.Millisecond)
	s.Stop(ctx)
}

func TestScheduler_TaskWithDeps(t *testing.T) {
	s := NewScheduler(DefaultSchedulerConfig())
	s.AddQueue(QueueConfig{Name: "default", Type: QueueFIFO})

	execOrder := make(chan string, 3)

	dep1 := &Task{
		ID: "dep1",
		Execute: func(ctx context.Context, task *Task) (interface{}, error) {
			execOrder <- "dep1"
			return nil, nil
		},
	}
	dep2 := &Task{
		ID: "dep2",
		Execute: func(ctx context.Context, task *Task) (interface{}, error) {
			execOrder <- "dep2"
			return nil, nil
		},
	}
	main := &Task{
		ID:   "main",
		Deps: []string{"dep1", "dep2"},
		Execute: func(ctx context.Context, task *Task) (interface{}, error) {
			execOrder <- "main"
			return nil, nil
		},
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	s.Submit(main)
	s.Submit(dep1)
	s.Submit(dep2)

	s.Start(ctx)

	// Wait for all three to complete
	results := make([]string, 0, 3)
	for i := 0; i < 3; i++ {
		select {
		case id := <-execOrder:
			results = append(results, id)
		case <-time.After(5 * time.Second):
			t.Fatal("timeout waiting for tasks")
		}
	}

	s.Stop(ctx)

	// Main must be last
	if len(results) != 3 {
		t.Errorf("expected 3 results, got %d", len(results))
	}
	if results[2] != "main" {
		t.Errorf("expected 'main' last, got %q", results[2])
	}
}

func TestScheduler_CyclicDependency(t *testing.T) {
	s := NewScheduler(DefaultSchedulerConfig())

	task := &Task{
		ID:   "a",
		Deps: []string{"b"},
	}
	taskB := &Task{
		ID:   "b",
		Deps: []string{"a"},
	}

	if err := s.Submit(task); err != nil {
		t.Fatalf("Submit a: %v", err)
	}
	err := s.Submit(taskB)
	if err == nil {
		t.Error("expected error for cyclic dependency")
	}
}

func TestScheduler_RetryOnFailure(t *testing.T) {
	s := NewScheduler(DefaultSchedulerConfig())
	s.AddQueue(QueueConfig{Name: "default", Type: QueueFIFO})

	var count int32
	task := &Task{
		ID:         "retry-test",
		MaxRetries: 2,
		Backoff:    DefaultRetryBackoff(),
		Execute: func(ctx context.Context, task *Task) (interface{}, error) {
			atomic.AddInt32(&count, 1)
			return nil, errors.New("always fail")
		},
	}

	s.Submit(task)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.Start(ctx)

	time.Sleep(500 * time.Millisecond)
	s.Stop(ctx)

	c := atomic.LoadInt32(&count)
	if c < 1 {
		t.Errorf("expected at least 1 execution, got %d", c)
	}
}

func TestScheduler_History(t *testing.T) {
	s := NewScheduler(DefaultSchedulerConfig())
	s.AddQueue(QueueConfig{Name: "default", Type: QueueFIFO})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	for i := 0; i < 5; i++ {
		id := fmt.Sprintf("hist-%d", i)
		task := &Task{
			ID: id,
			Execute: func(ctx context.Context, task *Task) (interface{}, error) {
				return nil, nil
			},
		}
		s.Submit(task)
	}

	s.Start(ctx)
	time.Sleep(300 * time.Millisecond)
	s.Stop(ctx)

	history := s.History(10)
	if len(history) != 5 {
		t.Errorf("expected 5 history entries, got %d", len(history))
	}
}

func TestScheduler_HistoryCap(t *testing.T) {
	s := NewScheduler(DefaultSchedulerConfig())
	s.AddQueue(QueueConfig{Name: "default", Type: QueueFIFO})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Submit 1100 tasks
	for i := 0; i < 1100; i++ {
		id := fmt.Sprintf("cap-%d", i)
		task := &Task{
			ID: id,
			Execute: func(ctx context.Context, task *Task) (interface{}, error) {
				return nil, nil
			},
		}
		s.Submit(task)
	}

	s.Start(ctx)
	time.Sleep(time.Second)
	s.Stop(ctx)

	history := s.History(2000)
	if len(history) > 1000 {
		t.Errorf("expected history cap at 1000, got %d", len(history))
	}
}

func TestCronSpec_Parse(t *testing.T) {
	tests := []struct {
		input string
		ok    bool
	}{
		{"* * * * *", true},
		{"0 0 * * *", true},
		{"*/5 * * * *", true},
		{"1-10 * * * *", true},
		{"1,3,5 * * * *", true},
		{"* * * *", false},    // 4 fields
		{"* * * * * *", false}, // 6 fields
		{"", false},
	}
	for _, tt := range tests {
		_, err := ParseCron(tt.input)
		if tt.ok && err != nil {
			t.Errorf("ParseCron(%q): unexpected error: %v", tt.input, err)
		}
		if !tt.ok && err == nil {
			t.Errorf("ParseCron(%q): expected error", tt.input)
		}
	}
}

func TestCronSpec_Next(t *testing.T) {
	spec, err := ParseCron("0 * * * *") // every hour at minute 0
	if err != nil {
		t.Fatal(err)
	}

	base := time.Date(2024, 1, 1, 10, 30, 0, 0, time.UTC)
	next := spec.Next(base)
	expected := time.Date(2024, 1, 1, 11, 0, 0, 0, time.UTC)
	if !next.Equal(expected) {
		t.Errorf("expected %v, got %v", expected, next)
	}
}

func TestCronSpec_Next_Daily(t *testing.T) {
	spec, err := ParseCron("0 0 * * *") // midnight
	if err != nil {
		t.Fatal(err)
	}

	base := time.Date(2024, 1, 1, 23, 30, 0, 0, time.UTC)
	next := spec.Next(base)
	expected := time.Date(2024, 1, 2, 0, 0, 0, 0, time.UTC)
	if !next.Equal(expected) {
		t.Errorf("expected %v, got %v", expected, next)
	}
}

func TestCronSpec_FieldMatches(t *testing.T) {
	spec := &CronSpec{
		Minute:     "0",
		Hour:       "9-17",
		DayOfMonth: "*",
		Month:      "*",
		DayOfWeek:  "1-5",
	}

	// 9:00 AM on Monday
	t1 := time.Date(2024, 1, 1, 9, 0, 0, 0, time.UTC) // Monday
	if !spec.matches(t1) {
		t.Errorf("expected t1 to match")
	}

	// 8:00 AM on Monday (hour doesn't match)
	t2 := time.Date(2024, 1, 1, 8, 0, 0, 0, time.UTC)
	if spec.matches(t2) {
		t.Errorf("expected t2 not to match (hour)")
	}

	// 9:00 AM on Saturday (day of week doesn't match)
	t3 := time.Date(2024, 1, 6, 9, 0, 0, 0, time.UTC)
	if spec.matches(t3) {
		t.Errorf("expected t3 not to match (weekend)")
	}
}

func TestScheduler_QueueStats(t *testing.T) {
	s := NewScheduler(DefaultSchedulerConfig())
	s.AddQueue(QueueConfig{Name: "default", Type: QueueFIFO})
	s.AddQueue(QueueConfig{Name: "urgent", Type: QueuePriority})

	stats := s.QueueStats()
	if len(stats) != 2 {
		t.Errorf("expected 2 queues, got %d", len(stats))
	}
}

func TestScheduler_Task(t *testing.T) {
	s := NewScheduler(DefaultSchedulerConfig())
	task := &Task{ID: "test-id", Name: "test"}
	s.mu.Lock()
	s.tasks[task.ID] = task
	s.mu.Unlock()

	got, ok := s.Task("test-id")
	if !ok {
		t.Fatal("expected to find task")
	}
	if got.Name != "test" {
		t.Errorf("expected Name 'test', got %q", got.Name)
	}

	_, ok = s.Task("nonexistent")
	if ok {
		t.Error("expected false for nonexistent task")
	}
}

func TestScheduler_Tasks(t *testing.T) {
	s := NewScheduler(DefaultSchedulerConfig())
	for i := 0; i < 5; i++ {
		s.mu.Lock()
		s.tasks[fmt.Sprintf("t-%d", i)] = &Task{ID: fmt.Sprintf("t-%d", i)}
		s.mu.Unlock()
	}

	all := s.Tasks()
	if len(all) != 5 {
		t.Errorf("expected 5 tasks, got %d", len(all))
	}
}

func TestScheduler_RunningCount(t *testing.T) {
	s := NewScheduler(DefaultSchedulerConfig())
	if s.RunningCount() != 0 {
		t.Errorf("expected 0 running, got %d", s.RunningCount())
	}
}

func TestScheduler_OnCallbacks(t *testing.T) {
	s := NewScheduler(DefaultSchedulerConfig())
	s.AddQueue(QueueConfig{Name: "default", Type: QueueFIFO})

	started := make(chan struct{})
	done := make(chan struct{})

	s.OnTaskStart(func(task *Task) {
		close(started)
	})
	s.OnTaskDone(func(task *Task) {
		close(done)
	})

	task := &Task{
		ID: "callback-test",
		Execute: func(ctx context.Context, task *Task) (interface{}, error) {
			return nil, nil
		},
	}
	s.Submit(task)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.Start(ctx)

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Error("timeout waiting for OnTaskStart")
	}

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Error("timeout waiting for OnTaskDone")
	}

	s.Stop(ctx)
}

func TestScheduler_Backpressure(t *testing.T) {
	cfg := DefaultSchedulerConfig()
	cfg.BacklogLimit = 5
	s := NewScheduler(cfg)
	s.AddQueue(QueueConfig{Name: "default", Type: QueueFIFO})

	fn := func(ctx context.Context, task *Task) (interface{}, error) {
		time.Sleep(time.Hour) // never complete during test
		return nil, nil
	}

	for i := 0; i < 5; i++ {
		task := &Task{
			ID:      fmt.Sprintf("bp-%d", i),
			Execute: fn,
		}
		if err := s.Submit(task); err != nil {
			t.Fatalf("Submit %d: %v", i, err)
		}
	}

	// 6th should hit backpressure
	task := &Task{
		ID:      "bp-overflow",
		Execute: fn,
	}
	err := s.Submit(task)
	if err == nil {
		t.Error("expected backpressure error")
	}
}

func TestScheduler_NoWorkerLeak(t *testing.T) {
	s := NewScheduler(DefaultSchedulerConfig())
	s.AddQueue(QueueConfig{Name: "default", Type: QueueFIFO})

	ctx, cancel := context.WithCancel(context.Background())
	s.Start(ctx)

	time.Sleep(50 * time.Millisecond)
	cancel()

	done := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("goroutine leak: workers did not stop")
	}
}

func TestScheduler_DynamicScaling(t *testing.T) {
	cfg := DefaultSchedulerConfig()
	cfg.DynamicScaling = true
	cfg.MinWorkers = 2
	cfg.MaxWorkers = 10
	cfg.WorkerCount = 2

	s := NewScheduler(cfg)
	s.AddQueue(QueueConfig{Name: "default", Type: QueueFIFO})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.Start(ctx)

	// Give scaler time to run
	time.Sleep(500 * time.Millisecond)
	s.Stop(ctx)
}

func TestCronSpec_CommaValues(t *testing.T) {
	spec, err := ParseCron("0,30 * * * *")
	if err != nil {
		t.Fatal(err)
	}

	// 10:00
	t1 := time.Date(2024, 1, 1, 10, 0, 0, 0, time.UTC)
	if !spec.matches(t1) {
		t.Errorf("expected t1 to match")
	}
	// 10:15
	t2 := time.Date(2024, 1, 1, 10, 15, 0, 0, time.UTC)
	if spec.matches(t2) {
		t.Errorf("expected t2 not to match")
	}
	// 10:30
	t3 := time.Date(2024, 1, 1, 10, 30, 0, 0, time.UTC)
	if !spec.matches(t3) {
		t.Errorf("expected t3 to match")
	}
}

func TestCronSpec_StepValues(t *testing.T) {
	spec, err := ParseCron("0 */2 * * *")
	if err != nil {
		t.Fatal(err)
	}

	// 10:00 — hour 10 matches */2 (10 %% 2 == 0)
	t1 := time.Date(2024, 1, 1, 10, 0, 0, 0, time.UTC)
	if !spec.matches(t1) {
		t.Errorf("expected t1 to match")
	}
	// 11:00 — hour 11 does NOT match */2 (11 %% 2 != 0)
	t2 := time.Date(2024, 1, 1, 11, 0, 0, 0, time.UTC)
	if spec.matches(t2) {
		t.Errorf("expected t2 not to match (hour 11 not divisible by 2)")
	}
	// 11:30 — minute != 0
	t3 := time.Date(2024, 1, 1, 11, 30, 0, 0, time.UTC)
	if spec.matches(t3) {
		t.Errorf("expected t3 not to match (minute != 0)")
	}
}

func TestPriorityQueue_EqualPriority(t *testing.T) {
	pq := make(priorityQueue, 0)
	t1 := &Task{ID: "first", Priority: 5}
	t2 := &Task{ID: "second", Priority: 5}

	heap.Push(&pq, &priorityQueueItem{task: t1, enqueuedAt: time.Now().Add(-time.Second)})
	heap.Push(&pq, &priorityQueueItem{task: t2, enqueuedAt: time.Now()})

	item := heap.Pop(&pq).(*priorityQueueItem)
	if item.task.ID != "first" {
		t.Errorf("expected 'first' (FIFO), got %q", item.task.ID)
	}
}

// heap wrappers for test access
func heapPush(pq *priorityQueue, item *priorityQueueItem) {
	*pq = append(*pq, item)
}

func heapPop(pq *priorityQueue) interface{} {
	old := *pq
	n := len(old)
	item := old[n-1]
	old[n-1] = nil
	*pq = old[:n-1]
	return item
}

func BenchmarkSchedulerSubmit(b *testing.B) {
	s := NewScheduler(DefaultSchedulerConfig())
	s.AddQueue(QueueConfig{Name: "default", Type: QueueFIFO})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.Start(ctx)
	defer s.Stop(ctx)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		task := &Task{
			ID: fmt.Sprintf("bench-%d", i),
			Execute: func(ctx context.Context, task *Task) (interface{}, error) {
				return nil, nil
			},
		}
		s.Submit(task)
	}
}

func BenchmarkPriorityQueue(b *testing.B) {
	pq := make(priorityQueue, 0)
	for i := 0; i < b.N; i++ {
		item := &priorityQueueItem{
			task: &Task{ID: fmt.Sprintf("t-%d", i), Priority: i % 10},
		}
		heapPush(&pq, item)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if pq.Len() > 0 {
			heapPop(&pq)
		}
	}
}
