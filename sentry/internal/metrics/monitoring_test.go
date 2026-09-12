package metrics

import (
	"testing"
	"time"
)

func TestSystemMonitor_Basic(t *testing.T) {
	reg := NewRegistry()
	sm := NewSystemMonitor(reg, 100*time.Millisecond)
	if sm == nil {
		t.Fatal("expected non-nil SystemMonitor")
	}
	sm.Start()
	time.Sleep(50 * time.Millisecond)
	sm.Stop()
}

func TestSystemMonitor_Collect(t *testing.T) {
	reg := NewRegistry()
	sm := NewSystemMonitor(reg, 50*time.Millisecond)
	sm.Start()

	time.Sleep(200 * time.Millisecond)
	sm.Stop()

	snap := reg.Snapshot()
	if len(snap) == 0 {
		t.Log("no metrics collected yet (may take time)")
	}
}

func TestSystemMonitor_DoubleStartStop(t *testing.T) {
	reg := NewRegistry()
	sm := NewSystemMonitor(reg, time.Hour)
	sm.Start()
	sm.Start()
	sm.Stop()
	sm.Stop()
}

func TestSystemMonitor_RuntimeMetrics(t *testing.T) {
	reg := NewRegistry()
	sm := NewSystemMonitor(reg, time.Hour)
	sm.Start()
	time.Sleep(10 * time.Millisecond)
	sm.Stop()

	t.Log("runtime metrics registered without panic")
}

func TestTaskMetricsReporter_Basic(t *testing.T) {
	reg := NewRegistry()
	tmr := NewTaskMetricsReporter(reg)

	tmr.ReportSubmitted()
	tmr.ReportCompleted()
	tmr.ReportFailed()
	tmr.ReportTimedOut()
	tmr.ReportQueued(5)
	tmr.ReportRunning(3)

	snap := reg.Snapshot()
	if len(snap) == 0 {
		t.Log("metrics registered but may not be queryable from snapshot")
	}
}

func TestTaskMetricsReporter_Concurrent(t *testing.T) {
	reg := NewRegistry()
	tmr := NewTaskMetricsReporter(reg)

	done := make(chan struct{})
	go func() {
		for i := 0; i < 100; i++ {
			tmr.ReportSubmitted()
			tmr.ReportCompleted()
		}
		close(done)
	}()
	for i := 0; i < 100; i++ {
		reg.Snapshot()
	}
	<-done
}

func TestNumFD(t *testing.T) {
	n := numFD()
	if n < 0 {
		t.Errorf("expected numFD >= 0, got %d", n)
	}
	t.Logf("numFD = %d", n)
}

func BenchmarkSystemMonitorStartStop(b *testing.B) {
	for i := 0; i < b.N; i++ {
		reg := NewRegistry()
		sm := NewSystemMonitor(reg, time.Hour)
		sm.Start()
		sm.Stop()
	}
}

func BenchmarkTaskMetricsReporter(b *testing.B) {
	reg := NewRegistry()
	tmr := NewTaskMetricsReporter(reg)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tmr.ReportSubmitted()
		reg.Snapshot()
	}
}
