package performance

import (
	"testing"
	"time"
)

// ── Coverage: Mode.Int(), QueueType.String(), Queue.TryReceive(),
//    Queue.Close(), Ticker.C(), Ticker.Reset, MemoryPool without reset ──

func TestModeInt(t *testing.T) {
	if ModeMaximum.Int() != 0 {
		t.Errorf("ModeMaximum.Int() = %d", ModeMaximum.Int())
	}
	if ModeSafe.Int() != 3 {
		t.Errorf("ModeSafe.Int() = %d", ModeSafe.Int())
	}
}

func TestQueueTypeStringAllBranches(t *testing.T) {
	tests := []struct {
		qt   QueueType
		want string
	}{
		{QueueNetwork, "network"},
		{QueueCompression, "compression"},
		{QueueStorage, "storage"},
		{QueueTelemetry, "telemetry"},
		{QueueRecovery, "recovery"},
		{QueuePriority, "priority"},
		{QueueType(99), "unknown"},
	}
	for _, tc := range tests {
		got := tc.qt.String()
		if got != tc.want {
			t.Errorf("QueueType(%d).String() = %q, want %q", tc.qt, got, tc.want)
		}
	}
}

func TestQueueCap(t *testing.T) {
	q := NewQueue[int]("test", 5)
	if q.Cap() != 5 {
		t.Errorf("Cap = %d, want 5", q.Cap())
	}
}


func TestMemoryPoolWithoutReset(t *testing.T) {
	pool := NewMemoryPool(
		func() *int { i := 7; return &i },
		nil,
	)
	v := pool.Acquire()
	if *v != 7 {
		t.Errorf("Acquire = %d", *v)
	}
	pool.Release(v) // no reset — should not panic
}

func TestTickerC(t *testing.T) {
	tk := NewTicker(ModeMaximum)
	ch := tk.C()
	if ch == nil {
		t.Error("C() returned nil")
	}
	tk.Reset(ModePowerSaving)
	time.Sleep(5 * time.Millisecond)
	tk.Stop()
}
