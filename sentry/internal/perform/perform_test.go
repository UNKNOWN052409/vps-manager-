package perform

import (
	"sync"
	"testing"
	"time"
)

func TestObjectPool_Basic(t *testing.T) {
	pool := NewObjectPool(func() *int { v := new(int); *v = 42; return v })
	v1 := pool.Get()
	if *v1 != 42 {
		t.Errorf("expected 42, got %d", *v1)
	}
	pool.Put(v1)
	v2 := pool.Get()
	if *v2 != 42 {
		t.Errorf("expected 42 after reuse, got %d", *v2)
	}
}

func TestObjectPool_Concurrent(t *testing.T) {
	pool := NewObjectPool(func() *int { return new(int) })
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			obj := pool.Get()
			*obj = 42
			pool.Put(obj)
		}()
	}
	wg.Wait()
}

func TestBufferPool_Basic(t *testing.T) {
	bp := NewBufferPool([]int{64, 256, 1024, 4096})
	for _, size := range []int{32, 64, 128, 256, 1000, 4096} {
		buf := bp.Get(size)
		if len(buf) < size || cap(buf) < size {
			t.Errorf("Get(%d) returned len=%d cap=%d", size, len(buf), cap(buf))
		}
		bp.Put(buf)
	}
}

func TestBufferPool_LargeAlloc(t *testing.T) {
	bp := NewBufferPool([]int{64, 256})
	buf := bp.Get(10000)
	if len(buf) != 10000 {
		t.Errorf("expected len 10000, got %d", len(buf))
	}
	// Putting a non-pool-size buffer should not panic
	bp.Put(buf)
}

func TestBufferPool_Concurrent(t *testing.T) {
	bp := NewBufferPool([]int{64, 256, 1024, 4096})
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			buf := bp.Get(256)
			buf[0] = 1
			bp.Put(buf)
		}()
	}
	wg.Wait()
}

func TestRingBuffer_WriteRead(t *testing.T) {
	rb := NewRingBuffer[int](4)
	if rb.Cap() < 4 {
		t.Errorf("expected cap >=4, got %d", rb.Cap())
	}

	// Write until full
	if !rb.Write(1) {
		t.Fatal("expected write to succeed")
	}
	if !rb.Write(2) {
		t.Fatal("expected write to succeed")
	}
	if !rb.Write(3) {
		t.Fatal("expected write to succeed")
	}
	if !rb.Write(4) {
		t.Fatal("expected write to succeed")
	}
	// Should be full now
	if rb.Write(5) {
		t.Error("expected write to fail (full)")
	}

	if rb.Len() != 4 {
		t.Errorf("expected Len=4, got %d", rb.Len())
	}

	// Read all
	v, ok := rb.Read()
	if !ok || v != 1 {
		t.Errorf("expected Read()=1, got %d, %v", v, ok)
	}
	v, ok = rb.Read()
	if !ok || v != 2 {
		t.Errorf("expected Read()=2, got %d, %v", v, ok)
	}
	v, ok = rb.Read()
	if !ok || v != 3 {
		t.Errorf("expected Read()=3, got %d, %v", v, ok)
	}
	v, ok = rb.Read()
	if !ok || v != 4 {
		t.Errorf("expected Read()=4, got %d, %v", v, ok)
	}

	// Should be empty now
	if _, ok := rb.Read(); ok {
		t.Error("expected Read() to fail (empty)")
	}
	if rb.Len() != 0 {
		t.Errorf("expected Len=0, got %d", rb.Len())
	}
}

func TestRingBuffer_WrapAround(t *testing.T) {
	rb := NewRingBuffer[int](4)
	// Fill and drain twice to cause wrap-around
	for round := 0; round < 3; round++ {
		for i := 0; i < 4; i++ {
			rb.Write(round*10 + i)
		}
		for i := 0; i < 4; i++ {
			v, ok := rb.Read()
			if !ok || v != round*10+i {
				t.Errorf("round %d: expected %d, got %d", round, round*10+i, v)
			}
		}
	}
}

func TestRingBuffer_Concurrent(t *testing.T) {
	rb := NewRingBuffer[int](256)
	var wg sync.WaitGroup

	// Producer
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			for !rb.Write(i) {
				time.Sleep(time.Microsecond)
			}
		}
	}()

	// Consumer
	wg.Add(1)
	go func() {
		defer wg.Done()
		consumed := 0
		for consumed < 100 {
			if _, ok := rb.Read(); ok {
				consumed++
			}
		}
	}()

	wg.Wait()
}

func TestBatchCollector_Basic(t *testing.T) {
	var mu sync.Mutex
	var batches [][]int
	bc := NewBatchCollector(10, 100*time.Millisecond, func(batch []int) {
		mu.Lock()
		batches = append(batches, append([]int{}, batch...))
		mu.Unlock()
	})
	defer bc.Close()

	for i := 0; i < 25; i++ {
		bc.Add(i)
	}

	time.Sleep(200 * time.Millisecond)
	bc.Flush()

	mu.Lock()
	total := 0
	for _, b := range batches {
		total += len(b)
	}
	mu.Unlock()

	if total < 25 {
		t.Errorf("expected at least 25 items flushed, got %d", total)
	}
}

func TestBatchCollector_FlushTimer(t *testing.T) {
	done := make(chan struct{})
	bc := NewBatchCollector(100, 50*time.Millisecond, func(batch []int) {
		close(done)
	})
	defer bc.Close()

	bc.Add(1)

	select {
	case <-done:
	case <-time.After(200 * time.Millisecond):
		t.Error("expected flush within 200ms")
	}
}

func TestBatchCollector_CloseFlush(t *testing.T) {
	flushed := make(chan struct{})
	bc := NewBatchCollector(100, time.Hour, func(batch []int) {
		if len(batch) == 1 {
			close(flushed)
		}
	})

	bc.Add(42)
	bc.Close()

	select {
	case <-flushed:
	case <-time.After(100 * time.Millisecond):
		t.Error("expected flush on close")
	}
}









func BenchmarkObjectPool(b *testing.B) {
	pool := NewObjectPool(func() *int { return new(int) })
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		v := pool.Get()
		*v = i
		pool.Put(v)
	}
}

func BenchmarkBufferPool(b *testing.B) {
	bp := NewBufferPool([]int{64, 256, 1024, 4096})
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		buf := bp.Get(256)
		bp.Put(buf)
	}
}

func BenchmarkRingBuffer(b *testing.B) {
	rb := NewRingBuffer[int](1024)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rb.Write(i)
		rb.Read()
	}
}

func BenchmarkCounter(b *testing.B) {
	var c Counter
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		c.Inc()
	}
}

func BenchmarkThrottle(b *testing.B) {
	th := NewThrottle(1e6, time.Second)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		th.Allow()
	}
}

func BenchmarkBatchProcess(b *testing.B) {
	items := make([]int, 1000)
	for i := range items {
		items[i] = i
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		BatchProcess(items, 100, func(batch []int) error { return nil })
	}
}
