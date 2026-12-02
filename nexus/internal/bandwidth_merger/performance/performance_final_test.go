package performance

import (
	"testing"
	"time"
)

func TestBufferPool_GetSizeZero(t *testing.T) {
	bp := NewBufferPool()
	buf := bp.Get(0)
	if len(buf) == 0 {
		t.Fatal("expected non-zero buffer")
	}
}

func TestBufferPool_GetSizeExact(t *testing.T) {
	bp := NewBufferPool()
	buf := bp.Get(512)
	if cap(buf) < 512 {
		t.Fatalf("expected cap >= 512, got %d", cap(buf))
	}
	bp.Put(buf)
}

func TestBufferPool_PutNil(t *testing.T) {
	bp := NewBufferPool()
	bp.Put(nil) // should not panic
	// Verify pool still functional after nil put
	buf := bp.Get(64)
	if buf == nil {
		t.Fatal("Get returned nil after Put(nil)")
	}
	if cap(buf) < 64 {
		t.Errorf("expected cap >= 64, got %d", cap(buf))
	}
}

func TestBufferPool_PutSmallNil(t *testing.T) {
	bp := NewBufferPool()
	bp.PutSmall(nil) // should not panic
	// Verify pool still functional after nil put
	buf := bp.Get(64)
	if buf == nil {
		t.Fatal("Get returned nil after PutSmall(nil)")
	}
}

func TestBufferPool_PutSmallSmallBuf(t *testing.T) {
	bp := NewBufferPool()
	buf := make([]byte, 10)
	bp.PutSmall(buf) // clearLen = 10
}

func TestBufferPool_PutLargeBuf(t *testing.T) {
	bp := NewBufferPool()
	buf := make([]byte, 10000)
	bp.Put(buf) // no matching pool, skip
}

func TestBufferPool_Stats(t *testing.T) {
	bp := NewBufferPool()
	buf := bp.Get(1024)
	bp.Put(buf)
	stats := bp.Stats()
	if len(stats) == 0 {
		t.Fatal("expected non-empty stats")
	}
}

func TestQueue_Dropped(t *testing.T) {
	q := NewQueue[[]byte]("test", 1)
	q.TrySend([]byte{1})
	q.TrySend([]byte{2}) // should be dropped
	if q.Dropped() <= 0 {
		t.Fatal("expected dropped > 0")
	}
	q.Close()
}

func TestQueue_Receive_Empty(t *testing.T) {
	q := NewQueue[[]byte]("test-rx", 1)
	// This would block forever, so test with TryReceive
	_, ok := q.TryReceive()
	if ok {
		t.Fatal("expected no item in empty queue")
	}
	q.Close()
}

func TestQueue_SendAndReceive(t *testing.T) {
	q := NewQueue[[]byte]("test-sr", 5)
	go func() {
		q.Send([]byte("hello"))
	}()
	time.Sleep(10 * time.Millisecond)
	data := q.Receive()
	if string(data) != "hello" {
		t.Fatalf("expected hello, got %s", string(data))
	}
	q.Close()
}

func TestQueue_Close(t *testing.T) {
	q := NewQueue[[]byte]("test-close", 5)
	q.Close()
	// Close only once — second close panics since Queue.Close calls close(ch) directly
}

func TestTicker_IntervalForMode(t *testing.T) {
	if intervalForMode(ModeMaximum) != 10*time.Millisecond {
		t.Fatal("wrong ModeMaximum interval")
	}
	if intervalForMode(ModeBalanced) != 50*time.Millisecond {
		t.Fatal("wrong ModeBalanced interval")
	}
	if intervalForMode(ModePowerSaving) != 200*time.Millisecond {
		t.Fatal("wrong ModePowerSaving interval")
	}
	if intervalForMode(ModeSafe) != 500*time.Millisecond {
		t.Fatal("wrong ModeSafe interval")
	}
	if intervalForMode(Mode(999)) != 50*time.Millisecond {
		t.Fatal("unknown mode should default to 50ms")
	}
}

func TestTicker_Reset(t *testing.T) {
	tkr := NewTicker(ModeBalanced)
	tkr.Reset(ModeMaximum)
	tkr.Stop()
}

func TestQueueManager_GetUnknown(t *testing.T) {
	qm := NewQueueManager()
	if qm.Get(QueueType(999)) != nil {
		t.Fatal("expected nil for unknown queue type")
	}
}
