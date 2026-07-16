// Package performance implements Performance Optimization (Part 11 narrowest wedge).
//
// Architecture per roadmap:
//   Memory Pool → Buffer Pool → Queue Manager → Adaptive Performance Modes
//
// Design rules (per roadmap):
//   - Prefer pool/acquire/reuse over allocate/free.
//   - Memory should almost never be allocated during steady-state transfer.
//   - Queues must have backpressure. Never overflow queues.
//   - Everything optional must have fallback.
package performance

import (
	"sync"
	"sync/atomic"
	"time"
)

// ── Adaptive Performance Mode ──

// Mode represents a performance operating mode.
// Per roadmap §24: Runtime switches based on Global Performance Budget.
type Mode int

const (
	ModeMaximum     Mode = 0 // max throughput, high resource usage
	ModeBalanced    Mode = 1 // normal operation, good balance
	ModePowerSaving Mode = 2 // reduced power consumption, lower throughput
	ModeSafe        Mode = 3 // minimum resource usage, maximum stability
)

func (m Mode) String() string {
	switch m {
	case ModeMaximum:
		return "maximum"
	case ModeBalanced:
		return "balanced"
	case ModePowerSaving:
		return "power_saving"
	case ModeSafe:
		return "safe"
	default:
		return "unknown"
	}
}

// Int returns the mode as an integer for comparison.
func (m Mode) Int() int {
	return int(m)
}

// ── Memory Pool ──
// Per roadmap §4: Pool → Reuse → Return → Reuse. Never allocate during steady state.

// MemoryPool is a generic pool for reusable objects.
// Wraps sync.Pool with reset callback for clean reuse.
type MemoryPool[T any] struct {
	pool    sync.Pool
	NewFn   func() *T
	ResetFn func(*T)
}

// NewMemoryPool creates a memory pool.
func NewMemoryPool[T any](newFn func() *T, resetFn func(*T)) *MemoryPool[T] {
	return &MemoryPool[T]{
		NewFn:   newFn,
		ResetFn: resetFn,
		pool: sync.Pool{
			New: func() interface{} {
				return newFn()
			},
		},
	}
}

// Acquire gets an object from the pool (or creates new).
func (mp *MemoryPool[T]) Acquire() *T {
	return mp.pool.Get().(*T)
}

// Release returns an object to the pool after resetting.
func (mp *MemoryPool[T]) Release(obj *T) {
	if mp.ResetFn != nil {
		mp.ResetFn(obj)
	}
	mp.pool.Put(obj)
}

// ── Buffer Pool ──
// Per roadmap §5: Packet buffers, chunk buffers, compression buffers, socket buffers, manifest buffers.
// All managed by reusable pools.

// BufferPool manages byte buffers of different sizes.
type BufferPool struct {
	pools    map[int]*BufferPoolEntry
	minSize  int
}

// BufferPoolEntry tracks one buffer size pool.
type BufferPoolEntry struct {
	pool   sync.Pool
	Size   int
	Got    int64 // atomic counter
	Put    int64 // atomic counter
}

// NewBufferPool creates a buffer pool with standard sizes:
// 1024 (1K), 4096 (4K), 16384 (16K), 65536 (64K).
func NewBufferPool() *BufferPool {
	bp := &BufferPool{
		pools:   make(map[int]*BufferPoolEntry),
		minSize: 1024,
	}

	for _, size := range []int{1024, 4096, 16384, 65536} {
		s := size
		bp.pools[size] = &BufferPoolEntry{
			Size: s,
			pool: sync.Pool{
				New: func() interface{} {
					buf := make([]byte, s)
					return &buf
				},
			},
		}
	}

	return bp
}

// Get returns a byte buffer of at least the requested size.
// Automatically picks the smallest pool that fits.
func (bp *BufferPool) Get(size int) []byte {
	if size <= 0 {
		size = bp.minSize
	}

	entry := bp.findPool(size)
	if entry == nil {
		// No fitting pool — allocate directly.
		buf := make([]byte, size)
		return buf
	}

	atomic.AddInt64(&entry.Got, 1)
	bufPtr := entry.pool.Get().(*[]byte)
	return *bufPtr
}

// Put returns a buffer to the pool. Buffer is zeroed before return.
func (bp *BufferPool) Put(buf []byte) {
	if buf == nil {
		return
	}

	size := cap(buf)
	entry := bp.findPool(size)

	// Clear the buffer (security: prevent data leakage between uses).
	for i := range buf {
		buf[i] = 0
	}

	if entry != nil {
		atomic.AddInt64(&entry.Put, 1)
		entry.pool.Put(&buf)
	}
	// If no matching pool, let GC collect it.
}

// PutSmall returns a buffer but caps the zeroing to first 256 bytes for efficiency.
func (bp *BufferPool) PutSmall(buf []byte) {
	if buf == nil {
		return
	}

	size := cap(buf)
	entry := bp.findPool(size)

	// Only clear first 256 bytes for speed.
	clearLen := 256
	if len(buf) < clearLen {
		clearLen = len(buf)
	}
	for i := 0; i < clearLen; i++ {
		buf[i] = 0
	}

	if entry != nil {
		atomic.AddInt64(&entry.Put, 1)
		entry.pool.Put(&buf)
	}
}

// Stats returns get/put counts per size.
func (bp *BufferPool) Stats() map[int]struct{ Got, Put int64 } {
	result := make(map[int]struct{ Got, Put int64 })
	for size, entry := range bp.pools {
		result[size] = struct{ Got, Put int64 }{
			Got: atomic.LoadInt64(&entry.Got),
			Put: atomic.LoadInt64(&entry.Put),
		}
	}
	return result
}

// findPool finds the smallest pool that fits the requested size.
func (bp *BufferPool) findPool(size int) *BufferPoolEntry {
	var best *BufferPoolEntry
	for s, entry := range bp.pools {
		if s >= size {
			if best == nil || s < best.Size {
				best = entry
			}
		}
	}
	return best
}

// ── Queue Manager ──
// Per roadmap §10: Network Queue, Compression Queue, Storage Queue, Telemetry Queue,
// Recovery Queue, Priority Queue. Each queue serves one purpose.

// QueueType identifies the type of queue.
type QueueType int

const (
	QueueNetwork     QueueType = 0
	QueueCompression QueueType = 1
	QueueStorage     QueueType = 2
	QueueTelemetry   QueueType = 3
	QueueRecovery    QueueType = 4
	QueuePriority    QueueType = 5
)

func (qt QueueType) String() string {
	switch qt {
	case QueueNetwork:
		return "network"
	case QueueCompression:
		return "compression"
	case QueueStorage:
		return "storage"
	case QueueTelemetry:
		return "telemetry"
	case QueueRecovery:
		return "recovery"
	case QueuePriority:
		return "priority"
	default:
		return "unknown"
	}
}

// Queue is a typed channel-backed queue with backpressure.
// Per roadmap §11: Queue Full → Slow Producer → Drain Queue → Resume.
type Queue[T any] struct {
	ch      chan T
	name    string
	dropped int64 // atomic counter
}

// NewQueue creates a queue with the given depth and backpressure behavior.
// depth=0 means unbuffered (synchronous).
func NewQueue[T any](name string, depth int) *Queue[T] {
	return &Queue[T]{
		ch:   make(chan T, depth),
		name: name,
	}
}

// Send enqueues an item. Blocks until space is available (backpressure).
func (q *Queue[T]) Send(item T) {
	q.ch <- item
}

// TrySend attempts to enqueue without blocking.
// Returns false if queue is full (caller should fallback).
func (q *Queue[T]) TrySend(item T) bool {
	select {
	case q.ch <- item:
		return true
	default:
		atomic.AddInt64(&q.dropped, 1)
		return false
	}
}

// Receive dequeues an item. Blocks until one is available.
func (q *Queue[T]) Receive() T {
	return <-q.ch
}

// TryReceive attempts to dequeue without blocking.
// Returns false if queue is empty.
func (q *Queue[T]) TryReceive() (T, bool) {
	select {
	case item := <-q.ch:
		return item, true
	default:
		var zero T
		return zero, false
	}
}

// Len returns the current queue length.
func (q *Queue[T]) Len() int {
	return len(q.ch)
}

// Cap returns the queue capacity.
func (q *Queue[T]) Cap() int {
	return cap(q.ch)
}

// Dropped returns how many items were dropped (from TrySend failures).
func (q *Queue[T]) Dropped() int64 {
	return atomic.LoadInt64(&q.dropped)
}

// Close closes the queue. No more sends allowed.
func (q *Queue[T]) Close() {
	close(q.ch)
}

// QueueManager manages multiple typed queues.
type QueueManager struct {
	queues map[QueueType]interface{}
}

// NewQueueManager creates a queue manager with default capacities.
func NewQueueManager() *QueueManager {
	qm := &QueueManager{
		queues: make(map[QueueType]interface{}),
	}
	qm.queues[QueueNetwork] = NewQueue[[]byte]("network", 1000)
	qm.queues[QueueCompression] = NewQueue[[]byte]("compression", 500)
	qm.queues[QueueStorage] = NewQueue[[]byte]("storage", 200)
	qm.queues[QueueTelemetry] = NewQueue[interface{}]("telemetry", 1000)
	qm.queues[QueueRecovery] = NewQueue[interface{}]("recovery", 100)
	qm.queues[QueuePriority] = NewQueue[interface{}]("priority", 100)
	return qm
}

// Get returns a queue by type.
func (qm *QueueManager) Get(qt QueueType) interface{} {
	return qm.queues[qt]
}

// ── Performance Ticker ──
// Helper for adaptive loops with configurable interval based on mode.

// Ticker provides adaptive timing based on performance mode.
type Ticker struct {
	interval time.Duration
	ticker   *time.Ticker
}

// NewTicker creates a ticker with mode-appropriate interval.
func NewTicker(mode Mode) *Ticker {
	return &Ticker{
		interval: intervalForMode(mode),
		ticker:   time.NewTicker(intervalForMode(mode)),
	}
}

// C returns the ticker channel.
func (t *Ticker) C() <-chan time.Time {
	return t.ticker.C
}

// Stop stops the ticker.
func (t *Ticker) Stop() {
	t.ticker.Stop()
}

// Reset changes the ticker interval for a new mode.
func (t *Ticker) Reset(mode Mode) {
	t.ticker.Reset(intervalForMode(mode))
}

func intervalForMode(mode Mode) time.Duration {
	switch mode {
	case ModeMaximum:
		return 10 * time.Millisecond
	case ModeBalanced:
		return 50 * time.Millisecond
	case ModePowerSaving:
		return 200 * time.Millisecond
	case ModeSafe:
		return 500 * time.Millisecond
	default:
		return 50 * time.Millisecond
	}
}
