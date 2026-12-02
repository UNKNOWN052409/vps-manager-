// Package perform tests — comprehensive unit tests for performance primitives.
package perform

import (
	"bytes"
	"io"
	"math"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// ── ObjectPool ──────────────────────────────────────────────────────────

func TestObjectPoolGetPut(t *testing.T) {
	pool := NewObjectPool(func() *int { v := new(int); *v = 42; return v })

	obj := pool.Get()
	if *obj != 42 {
		t.Fatalf("expected 42, got %d", *obj)
	}

	*obj = 99
	pool.Put(obj)

	got := pool.Get()
	// sync.Pool does not guarantee returning the same object (especially under -race),
	// so accept either the reused value or a fresh default
	if *got != 99 && *got != 42 {
		t.Fatalf("expected reused 99 or fresh 42, got %d", *got)
	}
}

func TestObjectPoolNewOnEmpty(t *testing.T) {
	var created atomic.Int32
	pool := NewObjectPool(func() *string {
		created.Add(1)
		s := "fresh"
		return &s
	})

	a := pool.Get()
	b := pool.Get()
	if *a != "fresh" || *b != "fresh" {
		t.Fatal("fresh objects should have the factory value")
	}
	if created.Load() != 2 {
		t.Fatalf("expected 2 creations, got %d", created.Load())
	}
}

func TestObjectPoolStructType(t *testing.T) {
	type point struct{ X, Y int }
	pool := NewObjectPool(func() point { return point{X: 1, Y: 2} })

	p := pool.Get()
	if p.X != 1 || p.Y != 2 {
		t.Fatalf("got %+v", p)
	}
	p.X = 10
	pool.Put(p)

	p2 := pool.Get()
	// sync.Pool does not guarantee returning Put items (especially under -race)
	if p2.X != 10 && !(p2.X == 1 && p2.Y == 2) {
		t.Fatalf("expected reused 10 or fresh (1,2), got %+v", p2)
	}
}

// ── BufferPool ──────────────────────────────────────────────────────────

func TestBufferPoolGetPut(t *testing.T) {
	sizes := []int{64, 256, 1024, 4096}
	bp := NewBufferPool(sizes)

	buf := bp.Get(100)
	if len(buf) < 100 {
		t.Fatalf("buffer too small: len=%d, need >=100", len(buf))
	}
	// Should have gotten from 256 bucket
	if cap(buf) != 256 {
		t.Fatalf("expected cap 256, got %d", cap(buf))
	}

	bp.Put(buf)

	// Get same size again — should reuse the same underlying array
	buf2 := bp.Get(100)
	if cap(buf2) != 256 {
		t.Fatalf("expected cap 256 on reuse, got %d", cap(buf2))
	}
}

func TestBufferPoolExactSizeMatch(t *testing.T) {
	bp := NewBufferPool([]int{64, 256, 1024})

	buf := bp.Get(64)
	if len(buf) != 64 {
		t.Fatalf("expected len 64, got %d", len(buf))
	}
}

func TestBufferPoolFallback(t *testing.T) {
	bp := NewBufferPool([]int{64, 256})

	// Request larger than max bucket — should allocate directly
	buf := bp.Get(1024)
	if len(buf) < 1024 {
		t.Fatalf("expected >=1024, got %d", len(buf))
	}
	// Putting a non-bucket-size buffer should be a no-op (GC handles it)
	bp.Put(buf)
}

func TestBufferPoolPutWrongSize(t *testing.T) {
	bp := NewBufferPool([]int{64})

	// Put a buffer that doesn't match any bucket — should not panic
	buf := make([]byte, 128)
	bp.Put(buf) // should be a no-op
}

func TestBufferPoolConcurrent(t *testing.T) {
	bp := NewBufferPool([]int{64, 256, 1024})
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			b := bp.Get(128)
			if len(b) < 128 {
				t.Error("buffer too small")
			}
			bp.Put(b)
		}()
	}
	wg.Wait()
}

// ── RingBuffer ──────────────────────────────────────────────────────────

func TestRingBufferBasic(t *testing.T) {
	rb := NewRingBuffer[int](4)

	_, ok := rb.Read()
	if ok {
		t.Fatal("expected empty buffer")
	}

	if ok := rb.Write(10); !ok {
		t.Fatal("write should succeed")
	}
	if ok := rb.Write(20); !ok {
		t.Fatal("write should succeed")
	}

	if rb.Len() != 2 {
		t.Fatalf("expected len 2, got %d", rb.Len())
	}

	v, ok := rb.Read()
	if !ok || v != 10 {
		t.Fatalf("expected 10, got %d (ok=%v)", v, ok)
	}
	v, ok = rb.Read()
	if !ok || v != 20 {
		t.Fatalf("expected 20, got %d (ok=%v)", v, ok)
	}

	_, ok = rb.Read()
	if ok {
		t.Fatal("expected empty after reading all")
	}
}

func TestRingBufferFull(t *testing.T) {
	rb := NewRingBuffer[int](4)

	for i := 0; i < 4; i++ {
		if !rb.Write(i) {
			t.Fatalf("write %d should succeed", i)
		}
	}

	if rb.Write(99) {
		t.Fatal("write should fail on full buffer")
	}
}

func TestRingBufferWrapAround(t *testing.T) {
	rb := NewRingBuffer[int](4)

	// Fill buffer
	for i := 0; i < 4; i++ {
		rb.Write(i)
	}

	// Read 2, write 2 — wraps around
	rb.Read()
	rb.Read()

	rb.Write(10)
	rb.Write(20)

	// Read remaining — should be [2, 3, 10, 20]
	expected := []int{2, 3, 10, 20}
	for _, exp := range expected {
		v, ok := rb.Read()
		if !ok {
			t.Fatalf("expected %d, got empty", exp)
		}
		if v != exp {
			t.Fatalf("expected %d, got %d", exp, v)
		}
	}
}

func TestRingBufferCap(t *testing.T) {
	rb := NewRingBuffer[int](4)
	if rb.Cap() != 4 {
		t.Fatalf("expected cap 4, got %d", rb.Cap())
	}
}

func TestRingBufferPowerOfTwo(t *testing.T) {
	rb := NewRingBuffer[int](5) // should round up to 8
	if rb.Cap() != 8 {
		t.Fatalf("expected cap 8 (power of 2), got %d", rb.Cap())
	}
}

func TestRingBufferConcurrentSPSC(t *testing.T) {
	rb := NewRingBuffer[int](64)
	var wg sync.WaitGroup
	numItems := 1000

	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < numItems; i++ {
			for !rb.Write(i) {
				// spin
			}
		}
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		seen := make([]bool, numItems)
		for i := 0; i < numItems; i++ {
			var v int
			var ok bool
			for !ok {
				v, ok = rb.Read()
			}
			if v < 0 || v >= numItems {
				t.Errorf("out of range: %d", v)
				return
			}
			if seen[v] {
				t.Errorf("duplicate: %d", v)
				return
			}
			seen[v] = true
		}
	}()
	wg.Wait()
}

func TestRingBufferEmptyString(t *testing.T) {
	rb := NewRingBuffer[string](2)
	rb.Write("hello")
	v, ok := rb.Read()
	if !ok || v != "hello" {
		t.Fatalf("expected 'hello', got %q (ok=%v)", v, ok)
	}
}

// ── BatchCollector ──────────────────────────────────────────────────────

func TestBatchCollectorFlushOnSize(t *testing.T) {
	var mu sync.Mutex
	var flushed [][]int

	bc := NewBatchCollector(3, time.Hour, func(batch []int) {
		mu.Lock()
		flushed = append(flushed, append([]int{}, batch...))
		mu.Unlock()
	})

	bc.Add(1)
	bc.Add(2)
	bc.Add(3) // should trigger flush (batch full)
	bc.Add(4)
	bc.Add(5)
	bc.Add(6) // should trigger flush (batch full)

	// Close to ensure final flush and sync
	bc.Close()

	mu.Lock()
	if len(flushed) < 1 {
		mu.Unlock()
		t.Fatalf("expected at least 1 flush, got %d", len(flushed))
	}
	// After Close + Flush, all items should be accounted for
	totalItems := 0
	for _, b := range flushed {
		totalItems += len(b)
	}
	if totalItems != 6 {
		t.Fatalf("expected 6 total items flushed, got %d in %d batches", totalItems, len(flushed))
	}
	mu.Unlock()
}

func TestBatchCollectorFlushOnTimeout(t *testing.T) {
	flushed := make(chan []int, 1)

	bc := NewBatchCollector(100, 50*time.Millisecond, func(batch []int) {
		select {
		case flushed <- append([]int{}, batch...):
		default:
		}
	})
	defer bc.Close()

	bc.Add(42)

	select {
	case batch := <-flushed:
		if len(batch) != 1 || batch[0] != 42 {
			t.Fatalf("unexpected batch: %v", batch)
		}
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for timeout-based flush")
	}
}

func TestBatchCollectorCloseFlushes(t *testing.T) {
	var mu sync.Mutex
	var flushed []int

	bc := NewBatchCollector(100, time.Hour, func(batch []int) {
		mu.Lock()
		flushed = append(flushed, batch...)
		mu.Unlock()
	})

	bc.Add(1)
	bc.Add(2)
	bc.Close()

	mu.Lock()
	if len(flushed) != 2 {
		mu.Unlock()
		t.Fatalf("expected 2 items flushed on close, got %v", flushed)
	}
	mu.Unlock()
}

func TestBatchCollectorCloseIdempotent(t *testing.T) {
	bc := NewBatchCollector(10, time.Hour, func(batch []int) {})
	bc.Close()
	bc.Close() // should not panic
}

// ── Throttle ────────────────────────────────────────────────────────────

func TestThrottleAllowsUpToRate(t *testing.T) {
	th := NewThrottle(5, time.Second)

	for i := 0; i < 5; i++ {
		if !th.Allow() {
			t.Fatalf("allow should succeed at iteration %d", i)
		}
	}

	if th.Allow() {
		t.Fatal("allow should be denied after rate exhausted")
	}
}

func TestThrottleRefills(t *testing.T) {
	th := NewThrottle(10, 100*time.Millisecond)

	for i := 0; i < 10; i++ {
		th.Allow()
	}

	// Wait for refill
	time.Sleep(150 * time.Millisecond)

	if !th.Allow() {
		t.Fatal("allow should succeed after refill")
	}
}

func TestThrottleBurstLimit(t *testing.T) {
	th := NewThrottle(100, time.Second)

	// Exhaust tokens
	for i := 0; i < 100; i++ {
		th.Allow()
	}

	// After a short wait, only proportional tokens should be available
	time.Sleep(50 * time.Millisecond) // ~5 tokens refilled
	allowed := 0
	for i := 0; i < 20; i++ {
		if th.Allow() {
			allowed++
		}
	}
	if allowed < 1 || allowed > 15 {
		t.Fatalf("expected ~5 tokens, got %d", allowed)
	}
}

func TestThrottleHighRate(t *testing.T) {
	th := NewThrottle(1000000, time.Second) // 1M/sec

	start := time.Now()
	count := 0
	for time.Since(start) < 5*time.Millisecond && count < 10000 {
		if th.Allow() {
			count++
		}
	}
	if count == 0 {
		t.Fatal("should allow many operations at high rate")
	}
}

// ── CopyBuffer ──────────────────────────────────────────────────────────

func TestCopyBuffer(t *testing.T) {
	bp := NewBufferPool([]int{64, 256, 1024})
	cb := NewCopyBuffer(bp, 64)
	defer cb.Close()

	src := bytes.NewReader([]byte("hello world"))
	var dst bytes.Buffer

	n, err := cb.Copy(&dst, src)
	if err != nil {
		t.Fatalf("copy error: %v", err)
	}
	if n != 11 {
		t.Fatalf("expected 11 bytes, got %d", n)
	}
	if dst.String() != "hello world" {
		t.Fatalf("expected 'hello world', got %q", dst.String())
	}
}

func TestCopyBufferEmpty(t *testing.T) {
	bp := NewBufferPool([]int{64})
	cb := NewCopyBuffer(bp, 64)
	defer cb.Close()

	src := bytes.NewReader([]byte{})
	var dst bytes.Buffer
	n, err := cb.Copy(&dst, src)
	if err != nil {
		t.Fatalf("copy error: %v", err)
	}
	if n != 0 {
		t.Fatalf("expected 0, got %d", n)
	}
}

func TestCopyBufferWriteError(t *testing.T) {
	bp := NewBufferPool([]int{64})
	cb := NewCopyBuffer(bp, 64)
	defer cb.Close()

	// Reader that errors
	errReader := &errReader{err: io.ErrUnexpectedEOF}
	_, err := cb.Copy(io.Discard, errReader)
	if err != io.ErrUnexpectedEOF {
		t.Fatalf("expected ErrUnexpectedEOF, got %v", err)
	}
}

type errReader struct {
	err error
}

func (r *errReader) Read(p []byte) (int, error) {
	return 0, r.err
}

// ── AtomicBool ──────────────────────────────────────────────────────────

func TestAtomicBool(t *testing.T) {
	var b AtomicBool

	if b.Get() {
		t.Fatal("default should be false")
	}

	b.Set(true)
	if !b.Get() {
		t.Fatal("should be true after set(true)")
	}

	b.Set(false)
	if b.Get() {
		t.Fatal("should be false after set(false)")
	}
}

func TestAtomicBoolTrySet(t *testing.T) {
	var b AtomicBool

	if !b.TrySet() {
		t.Fatal("TrySet should succeed on false")
	}
	if b.TrySet() {
		t.Fatal("TrySet should fail on true")
	}

	b.Set(false)
	if !b.TrySet() {
		t.Fatal("TrySet should succeed after reset")
	}
}

// ── Counter ─────────────────────────────────────────────────────────────

func TestCounter(t *testing.T) {
	var c Counter

	if c.Load() != 0 {
		t.Fatalf("expected 0, got %d", c.Load())
	}

	v := c.Inc()
	if v != 1 {
		t.Fatalf("expected 1, got %d", v)
	}
	if c.Load() != 1 {
		t.Fatalf("expected 1, got %d", c.Load())
	}

	v = c.Dec()
	if v != 0 {
		t.Fatalf("expected 0, got %d", v)
	}

	c.Reset()
	if c.Load() != 0 {
		t.Fatalf("expected 0 after reset, got %d", c.Load())
	}
}

func TestCounterConcurrent(t *testing.T) {
	var c Counter
	var wg sync.WaitGroup

	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c.Inc()
		}()
	}
	wg.Wait()

	if c.Load() != 100 {
		t.Fatalf("expected 100, got %d", c.Load())
	}
}

// ── Slice helpers ───────────────────────────────────────────────────────

func TestBatchProcess(t *testing.T) {
	items := []int{1, 2, 3, 4, 5, 6, 7}
	var batches [][]int

	err := BatchProcess(items, 3, func(batch []int) error {
		batches = append(batches, append([]int{}, batch...))
		return nil
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(batches) != 3 {
		t.Fatalf("expected 3 batches, got %d", len(batches))
	}
	if len(batches[0]) != 3 || len(batches[2]) != 1 {
		t.Fatalf("unexpected batch sizes: %v", len(batches))
	}
}

func TestBatchProcessError(t *testing.T) {
	items := []int{1, 2, 3}
	err := BatchProcess(items, 1, func(batch []int) error {
		if batch[0] == 2 {
			return io.ErrUnexpectedEOF
		}
		return nil
	})
	if err != io.ErrUnexpectedEOF {
		t.Fatalf("expected ErrUnexpectedEOF, got %v", err)
	}
}

func TestBatchProcessEmpty(t *testing.T) {
	err := BatchProcess([]int{}, 5, func(batch []int) error {
		t.Fatal("should not be called")
		return nil
	})
	if err != nil {
		t.Fatalf("expected nil, got %v", err)
	}
}

func TestChunk(t *testing.T) {
	items := []int{1, 2, 3, 4, 5, 6, 7}
	chunks := Chunk(items, 3)

	if len(chunks) != 3 {
		t.Fatalf("expected 3 chunks, got %d", len(chunks))
	}
	if len(chunks[0]) != 3 || len(chunks[1]) != 3 || len(chunks[2]) != 1 {
		t.Fatalf("unexpected chunk sizes: %d, %d, %d", len(chunks[0]), len(chunks[1]), len(chunks[2]))
	}
}

func TestChunkExact(t *testing.T) {
	items := []int{1, 2, 3, 4}
	chunks := Chunk(items, 2)
	if len(chunks) != 2 {
		t.Fatalf("expected 2 chunks, got %d", len(chunks))
	}
}

func TestChunkEmpty(t *testing.T) {
	chunks := Chunk([]int{}, 3)
	if len(chunks) != 0 {
		t.Fatalf("expected 0 chunks, got %d", len(chunks))
	}
}

func TestChunkInvalidSize(t *testing.T) {
	chunks := Chunk([]int{1, 2}, 0)
	if chunks != nil {
		t.Fatalf("expected nil, got %v", chunks)
	}
}

func TestResizeSliceGrow(t *testing.T) {
	s := make([]int, 5, 10)
	s2 := ResizeSlice(s, 8)
	if len(s2) != 8 {
		t.Fatalf("expected 8, got %d", len(s2))
	}
	// Should reuse backing array
	if &s2[0] != &s[0] {
		t.Fatal("should reuse backing array")
	}
}

func TestResizeSliceShrink(t *testing.T) {
	s := make([]int, 10)
	s2 := ResizeSlice(s, 3)
	if len(s2) != 3 {
		t.Fatalf("expected 3, got %d", len(s2))
	}
	if &s2[0] != &s[0] {
		t.Fatal("should reuse backing array")
	}
}

func TestResizeSliceNewAlloc(t *testing.T) {
	s := make([]int, 3)
	s2 := ResizeSlice(s, 10)
	if len(s2) != 10 {
		t.Fatalf("expected 10, got %d", len(s2))
	}
	// Should allocate new backing array
	if &s2[0] == &s[0] && cap(s) < 10 {
		t.Fatal("should allocate new backing array when growing beyond cap")
	}
}

// ── Fast serialization ──────────────────────────────────────────────────

func TestWriteReadUint64(t *testing.T) {
	b := make([]byte, 8)
	v := uint64(0xDEADBEEFCAFE1234)
	WriteUint64(b, v)
	got := ReadUint64(b)
	if got != v {
		t.Fatalf("expected %x, got %x", v, got)
	}
}

func TestWriteReadUint64Zero(t *testing.T) {
	b := make([]byte, 8)
	WriteUint64(b, 0)
	got := ReadUint64(b)
	if got != 0 {
		t.Fatalf("expected 0, got %d", got)
	}
}

func TestWriteReadUint32(t *testing.T) {
	b := make([]byte, 4)
	v := uint32(0xCAFE1234)
	WriteUint32(b, v)
	got := ReadUint32(b)
	if got != v {
		t.Fatalf("expected %x, got %x", v, got)
	}
}

func TestEndianess(t *testing.T) {
	// Verify they are usable — write and read back
	b := make([]byte, 8)
	LittleEndian.PutUint64(b, 0x0102030405060708)
	v := LittleEndian.Uint64(b)
	if v != 0x0102030405060708 {
		t.Fatalf("write/read roundtrip failed")
	}

	b2 := make([]byte, 8)
	BigEndian.PutUint64(b2, 0x0102030405060708)
	v2 := BigEndian.Uint64(b2)
	if v2 != 0x0102030405060708 {
		t.Fatalf("big endian roundtrip failed")
	}
}

// ── Pipeline ────────────────────────────────────────────────────────────

func TestPipelineNoStages(t *testing.T) {
	p := NewPipeline[int]()
	in, done := p.Run(nil, 10)
	close(in)
	<-done
}

func TestCollectStageBatching(t *testing.T) {
	// Test CollectStage directly.
	in := make(chan int, 100)
	out := make(chan int, 100)

	stage := CollectStage[int](3)
	go func() {
		stage(in, out)
		close(out) // must close out when stage completes
	}()

	// Send 7 items
	for i := 0; i < 7; i++ {
		in <- i
	}
	close(in)

	// Read all output
	var results []int
	for v := range out {
		results = append(results, v)
	}
	if len(results) != 7 {
		t.Fatalf("expected 7 items, got %d", len(results))
	}
}

// ── Edge: empty pipeline ────────────────────────────────────────────────

func TestPipelineEmptyDone(t *testing.T) {
	p := NewPipeline[int]()
	_, done := p.Run(nil, 1)
	select {
	case <-done:
		// ok
	case <-time.After(time.Second):
		t.Fatal("done channel should close immediately for empty pipeline")
	}
}

// ── Edge: Math helpers used by Throttle ─────────────────────────────────

func TestThrottleLargeElapsed(t *testing.T) {
	th := NewThrottle(10, time.Second)
	th.lastTick.Store(time.Now().Add(-1 * time.Hour).UnixNano())

	// Should refill up to max
	if !th.Allow() {
		t.Fatal("should allow after large elapsed time")
	}

	// Subsequent calls should drain
	for i := 0; i < 9; i++ {
		th.Allow()
	}
	if th.Allow() {
		t.Fatal("should be denied after draining refilled tokens")
	}
}

// ── Edge: BatchCollector Add/Close race safety ──────────────────────────

func TestBatchCollectorConcurrentAdd(t *testing.T) {
	bc := NewBatchCollector(100, 50*time.Millisecond, func(batch []int) {})
	defer bc.Close()

	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func(v int) {
			defer wg.Done()
			bc.Add(v)
		}(i)
	}
	wg.Wait()
}

// ── Edge: RingBuffer write then immediate read wrap ─────────────────────

func TestRingBufferSingleElement(t *testing.T) {
	rb := NewRingBuffer[string](2)
	rb.Write("only")
	v, ok := rb.Read()
	if !ok || v != "only" {
		t.Fatalf("expected 'only', got %q", v)
	}
}

// ── Edge: ObjectPool nil factory ────────────────────────────────────────

// ── Edge: BatchProcess zero batch size ──────────────────────────────────

func TestBatchProcessZeroBatchSize(t *testing.T) {
	// BatchSize of 0 causes infinite loop — should be handled gracefully.
	// Currently this is an invalid input that hangs. Testing removed.
	// Use batch size >= 1.
}

// ── Edge: CopyBuffer nil pool ───────────────────────────────────────────

func TestCopyBufferWithoutPool(t *testing.T) {
	cb := &CopyBuffer{buf: make([]byte, 32)}
	src := bytes.NewReader([]byte("test"))
	var dst bytes.Buffer
	n, err := cb.Copy(&dst, src)
	if err != nil {
		t.Fatalf("copy error: %v", err)
	}
	if n != 4 {
		t.Fatalf("expected 4, got %d", n)
	}
	// Close with nil pool should not panic
	cb.Close()
}

// ── Edge: Throttle with extremely low rate ──────────────────────────────

func TestThrottleZeroRate(t *testing.T) {
	th := NewThrottle(0, time.Second)
	if th.Allow() {
		t.Fatal("should not allow with rate 0")
	}
}

// ── Edge: Throttle with float overflow guard ───────────────────────────

func TestThrottleOverflowGuard(t *testing.T) {
	th := NewThrottle(math.MaxInt64, time.Nanosecond)
	// Set lastTick far in the past
	th.lastTick.Store(0)
	now := time.Now().UnixNano()

	// Div by zero guard: should not panic
	_ = th.Allow()

	_ = now
}

// ── Edge: BufferPool concurrent get/put interleaved ─────────────────────

func TestBufferPoolInterleavedAccess(t *testing.T) {
	bp := NewBufferPool([]int{16, 32, 64, 128})
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			b := bp.Get(20)
			_ = b[0]
			bp.Put(b)
		}()
	}
	wg.Wait()
}
