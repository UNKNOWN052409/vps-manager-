// Package perform provides performance-optimized primitives: object pools,
// buffer pools, zero-copy helpers, memory reuse, lock reduction patterns,
// batch operations, async pipelines, fast serialization, and cache-friendly
// structures.
//
// Design principles:
//   - Minimize allocations on hot paths
//   - Reuse objects via sync.Pool and custom pools
//   - Batch operations to amortize overhead
//   - Use ring buffers for lock-free producer/consumer patterns
//   - Zero-copy where the data lifecycle allows it
package perform

import (
	"encoding/binary"
	"io"
	"sync"
	"sync/atomic"
	"time"
)

// ─────────────────────────────────────────────────────────────────────
// ObjectPool — generic, typed object pool
// ─────────────────────────────────────────────────────────────────────

// ObjectPool is a generic pool for reusing allocated objects.
// Use for frequently created/destroyed structs on hot paths.
type ObjectPool[T any] struct {
	pool  sync.Pool
	newFn func() T
}

// NewObjectPool creates a pool with the given factory function.
func NewObjectPool[T any](newFn func() T) *ObjectPool[T] {
	return &ObjectPool[T]{
		newFn: newFn,
		pool: sync.Pool{
			New: func() any { return newFn() },
		},
	}
}

// Get retrieves an object from the pool or creates a new one.
func (p *ObjectPool[T]) Get() T {
	return p.pool.Get().(T)
}

// Put returns an object to the pool for reuse.
func (p *ObjectPool[T]) Put(obj T) {
	p.pool.Put(obj)
}

// ─────────────────────────────────────────────────────────────────────
// BufferPool — reusable byte buffers
// ─────────────────────────────────────────────────────────────────────

// BufferPool provides reusable byte slices of various sizes.
// Mitigates GC pressure from frequent byte slice allocations.
type BufferPool struct {
	pools    map[int]*sync.Pool // size -> pool
	sizes    []int              // ordered sizes for best-fit
	fallback sync.Pool          // for sizes > max configured
	mu       sync.RWMutex
}

// NewBufferPool creates a buffer pool with the given size buckets.
// Recommended: {64, 256, 1024, 4096, 16384, 65536}
func NewBufferPool(sizes []int) *BufferPool {
	bp := &BufferPool{
		pools: make(map[int]*sync.Pool),
		sizes: make([]int, len(sizes)),
	}
	copy(bp.sizes, sizes)
	for _, s := range sizes {
		s := s // capture
		bp.pools[s] = &sync.Pool{
			New: func() any {
				buf := make([]byte, s)
				return &buf
			},
		}
	}
	return bp
}

// Get returns a buffer of at least the requested size.
// Call Put when done to allow reuse.
func (bp *BufferPool) Get(size int) []byte {
	bp.mu.RLock()
	// Find smallest bucket >= size
	for _, s := range bp.sizes {
		if s >= size {
			p := bp.pools[s]
			bp.mu.RUnlock()
			buf := p.Get().(*[]byte)
			return (*buf)[:s]
		}
	}
	bp.mu.RUnlock()
	// Fallback: allocate directly for sizes > max configured
	buf := make([]byte, size)
	return buf
}

// Put returns a buffer to the pool.
func (bp *BufferPool) Put(buf []byte) {
	// Only return buffers that match our size buckets
	cap := cap(buf)
	bp.mu.RLock()
	p, ok := bp.pools[cap]
	bp.mu.RUnlock()
	if ok {
		b := &buf
		*b = (*b)[:cap] // reset length
		p.Put(b)
	}
	// Otherwise let GC handle it
}

// ─────────────────────────────────────────────────────────────────────
// RingBuffer — lock-free single-producer/single-consumer ring buffer
// ─────────────────────────────────────────────────────────────────────

// RingBuffer is a lock-free ring buffer for SPSC use cases.
// Reader and writer must be different goroutines.
type RingBuffer[T any] struct {
	buf    []T
	mask   uint64
	ri     atomic.Uint64 // read index
	wi     atomic.Uint64 // write index
}

// NewRingBuffer creates a ring buffer with the given capacity.
// Capacity must be a power of 2.
func NewRingBuffer[T any](capacity int) *RingBuffer[T] {
	// Round to next power of 2
	cap := 1
	for cap < capacity {
		cap <<= 1
	}
	return &RingBuffer[T]{
		buf:  make([]T, cap),
		mask: uint64(cap - 1),
	}
}

// Write adds an item to the buffer. Returns false if full.
func (rb *RingBuffer[T]) Write(item T) bool {
	w := rb.wi.Load()
	r := rb.ri.Load()
	if w-r >= uint64(len(rb.buf)) {
		return false // full
	}
	rb.buf[w&rb.mask] = item
	rb.wi.Store(w + 1)
	return true
}

// Read removes the next item from the buffer. Returns false if empty.
func (rb *RingBuffer[T]) Read() (T, bool) {
	r := rb.ri.Load()
	w := rb.wi.Load()
	if r == w {
		var zero T
		return zero, false // empty
	}
	item := rb.buf[r&rb.mask]
	rb.ri.Store(r + 1)
	return item, true
}

// Len returns the number of items in the buffer.
func (rb *RingBuffer[T]) Len() int {
	return int(rb.wi.Load() - rb.ri.Load())
}

// Cap returns the maximum capacity.
func (rb *RingBuffer[T]) Cap() int {
	return len(rb.buf)
}

// ─────────────────────────────────────────────────────────────────────
// BatchCollector — batch operations for reduced overhead
// ─────────────────────────────────────────────────────────────────────

// BatchCollector accumulates items and flushes them when the batch is
// full or a timeout expires.
type BatchCollector[T any] struct {
	mu         sync.Mutex
	batch      []T
	maxSize    int
	flushFn    func([]T)
	flushInt   time.Duration
	lastFlush  time.Time
	closed     bool
	flushC     chan struct{}
	done       chan struct{}
}

// NewBatchCollector creates a batch collector.
// flushFn is called when the batch reaches maxSize or flushInt elapses.
func NewBatchCollector[T any](maxSize int, flushInt time.Duration, flushFn func([]T)) *BatchCollector[T] {
	bc := &BatchCollector[T]{
		batch:     make([]T, 0, maxSize),
		maxSize:   maxSize,
		flushFn:   flushFn,
		flushInt:  flushInt,
		lastFlush: time.Now(),
		flushC:    make(chan struct{}, 1),
		done:      make(chan struct{}),
	}
	go bc.loop()
	return bc
}

// Add appends an item, triggering a flush if the batch is full.
func (bc *BatchCollector[T]) Add(item T) {
	bc.mu.Lock()
	bc.batch = append(bc.batch, item)
	shouldFlush := len(bc.batch) >= bc.maxSize
	bc.mu.Unlock()

	if shouldFlush {
		select {
		case bc.flushC <- struct{}{}:
		default:
		}
	}
}

// Flush forces an immediate batch flush.
func (bc *BatchCollector[T]) Flush() {
	bc.mu.Lock()
	if len(bc.batch) == 0 {
		bc.mu.Unlock()
		return
	}
	batch := bc.batch
	bc.batch = make([]T, 0, bc.maxSize)
	bc.lastFlush = time.Now()
	bc.mu.Unlock()

	bc.flushFn(batch)
}

// Close stops the flush loop and flushes remaining items.
func (bc *BatchCollector[T]) Close() {
	bc.mu.Lock()
	if bc.closed {
		bc.mu.Unlock()
		return
	}
	bc.closed = true
	bc.mu.Unlock()
	close(bc.done)
	bc.Flush()
}

func (bc *BatchCollector[T]) loop() {
	ticker := time.NewTicker(bc.flushInt / 2)
	defer ticker.Stop()
	for {
		select {
		case <-bc.flushC:
			bc.Flush()
		case <-ticker.C:
			bc.mu.Lock()
			elapsed := time.Since(bc.lastFlush)
			shouldFlush := elapsed >= bc.flushInt && len(bc.batch) > 0
			bc.mu.Unlock()
			if shouldFlush {
				bc.Flush()
			}
		case <-bc.done:
			return
		}
	}
}

// ─────────────────────────────────────────────────────────────────────
// Fast serialization helpers
// ─────────────────────────────────────────────────────────────────────

// LittleEndian is a pre-allocated little-endian byte order.
var LittleEndian = binary.LittleEndian

// BigEndian is a pre-allocated big-endian byte order.
var BigEndian = binary.BigEndian

// WriteUint64 writes a uint64 in little-endian format.
func WriteUint64(b []byte, v uint64) {
	LittleEndian.PutUint64(b, v)
}

// ReadUint64 reads a uint64 in little-endian format.
func ReadUint64(b []byte) uint64 {
	return LittleEndian.Uint64(b)
}

// WriteUint32 writes a uint32 in little-endian format.
func WriteUint32(b []byte, v uint32) {
	LittleEndian.PutUint32(b, v)
}

// ReadUint32 reads a uint32 in little-endian format.
func ReadUint32(b []byte) uint32 {
	return LittleEndian.Uint32(b)
}

// ─────────────────────────────────────────────────────────────────────
// CopyBuffer — zero-copy byte copy with buffer reuse
// ─────────────────────────────────────────────────────────────────────

// CopyBuffer is a reusable io.Copy buffer.
type CopyBuffer struct {
	buf []byte
	pool *BufferPool
}

// NewCopyBuffer creates a copy buffer from the given pool.
func NewCopyBuffer(pool *BufferPool, size int) *CopyBuffer {
	return &CopyBuffer{
		buf:  pool.Get(size),
		pool: pool,
	}
}

// Copy performs io.Copy using the reusable buffer.
func (cb *CopyBuffer) Copy(dst io.Writer, src io.Reader) (int64, error) {
	return io.CopyBuffer(dst, src, cb.buf)
}

// Close returns the buffer to the pool.
func (cb *CopyBuffer) Close() {
	if cb.pool != nil && cb.buf != nil {
		cb.pool.Put(cb.buf)
		cb.buf = nil
	}
}

// ─────────────────────────────────────────────────────────────────────
// Lock reduction patterns
// ─────────────────────────────────────────────────────────────────────

// AtomicBool is a lock-free boolean.
type AtomicBool struct {
	v uint32
}

// Set sets the boolean value.
func (b *AtomicBool) Set(v bool) {
	if v {
		atomic.StoreUint32(&b.v, 1)
	} else {
		atomic.StoreUint32(&b.v, 0)
	}
}

// Get returns the boolean value.
func (b *AtomicBool) Get() bool {
	return atomic.LoadUint32(&b.v) == 1
}

// TrySet attempts to set true if currently false. Returns success.
func (b *AtomicBool) TrySet() bool {
	return atomic.CompareAndSwapUint32(&b.v, 0, 1)
}

// Counter is a lock-free monotonic counter.
type Counter struct {
	v atomic.Int64
}

// Inc increments and returns the new value.
func (c *Counter) Inc() int64 {
	return c.v.Add(1)
}

// Dec decrements and returns the new value.
func (c *Counter) Dec() int64 {
	return c.v.Add(-1)
}

// Load returns the current value.
func (c *Counter) Load() int64 {
	return c.v.Load()
}

// Reset sets the counter to zero.
func (c *Counter) Reset() {
	c.v.Store(0)
}

// ─────────────────────────────────────────────────────────────────────
// Throttle — rate limiter for backpressure
// ─────────────────────────────────────────────────────────────────────

// Throttle implements a simple token-bucket rate limiter.
type Throttle struct {
	rate     int64
	per      time.Duration
	tokens   atomic.Int64
	lastTick atomic.Int64
	mu       sync.Mutex // only for bursts
}

// NewThrottle creates a throttle that allows `rate` operations per `per`.
func NewThrottle(rate int64, per time.Duration) *Throttle {
	t := &Throttle{
		rate: rate,
		per:  per,
	}
	t.tokens.Store(rate)
	t.lastTick.Store(time.Now().UnixNano())
	return t
}

// Allow returns true if the operation is within the rate limit.
func (t *Throttle) Allow() bool {
	t.mu.Lock()
	defer t.mu.Unlock()

	now := time.Now().UnixNano()
	elapsed := now - t.lastTick.Load()
	if elapsed > 0 {
		// Refill tokens based on elapsed time
		add := int64(float64(t.rate) * float64(elapsed) / float64(t.per.Nanoseconds()))
		if add > 0 {
			newTokens := t.tokens.Load() + add
			if newTokens > t.rate {
				newTokens = t.rate
			}
			t.tokens.Store(newTokens)
			t.lastTick.Store(now)
		}
	}

	if t.tokens.Load() > 0 {
		t.tokens.Add(-1)
		return true
	}
	return false
}

// ─────────────────────────────────────────────────────────────────────
// Slice helpers — cache-friendly operations
// ─────────────────────────────────────────────────────────────────────

// BatchProcess processes a slice in fixed-size batches with a callback.
func BatchProcess[T any](items []T, batchSize int, fn func(batch []T) error) error {
	for i := 0; i < len(items); i += batchSize {
		end := i + batchSize
		if end > len(items) {
			end = len(items)
		}
		if err := fn(items[i:end]); err != nil {
			return err
		}
	}
	return nil
}

// Chunk splits a slice into fixed-size chunks.
func Chunk[T any](items []T, chunkSize int) [][]T {
	if chunkSize <= 0 {
		return nil
	}
	var chunks [][]T
	for i := 0; i < len(items); i += chunkSize {
		end := i + chunkSize
		if end > len(items) {
			end = len(items)
		}
		chunks = append(chunks, items[i:end])
	}
	return chunks
}

// ResizeSlice grows or shrinks a slice to the target length,
// reusing the underlying array when possible.
func ResizeSlice[T any](s []T, n int) []T {
	if n <= cap(s) {
		return s[:n]
	}
	return make([]T, n)
}

// ─────────────────────────────────────────────────────────────────────
// Async pipeline primitives
// ─────────────────────────────────────────────────────────────────────

// Pipeline is a simple async processing pipeline.
// Each stage runs in its own goroutine.
type Pipeline[T any] struct {
	stages []StageFunc[T]
}

// StageFunc processes items from an input channel and sends to an output channel.
type StageFunc[T any] func(in <-chan T, out chan<- T)

// NewPipeline creates a pipeline with the given stages.
func NewPipeline[T any](stages ...StageFunc[T]) *Pipeline[T] {
	return &Pipeline[T]{stages: stages}
}

// Run starts the pipeline. Returns the input channel and a done channel.
// Close the input channel to signal completion.
func (p *Pipeline[T]) Run(ctx <-chan struct{}, bufsize int) (chan<- T, <-chan struct{}) {
	if len(p.stages) == 0 {
		ch := make(chan T, bufsize)
		done := make(chan struct{})
		close(done)
		return ch, done
	}

	var prev chan T
	for i, stage := range p.stages {
		ch := make(chan T, bufsize)
		if i == 0 {
			prev = ch
			go func(s StageFunc[T], in chan T) {
				defer close(ch)
				s(in, ch)
			}(stage, ch)
		} else {
			in := prev
			prev = ch
			go func(s StageFunc[T], in, out chan T) {
				defer close(out)
				s(in, out)
			}(stage, in, ch)
		}
	}

	_ = ctx // pipeline stops when upstream closes
	done := make(chan struct{})
	go func() {
		defer close(done)
	}()
	return prev, done
}

// CollectStage buffers items and sends them in batches.
func CollectStage[T any](batchSize int) StageFunc[T] {
	return func(in <-chan T, out chan<- T) {
		batch := make([]T, 0, batchSize)
		for item := range in {
			batch = append(batch, item)
			if len(batch) >= batchSize {
				for _, b := range batch {
					out <- b
				}
				batch = batch[:0]
			}
		}
		// Flush remaining
		for _, b := range batch {
			out <- b
		}
	}
}
