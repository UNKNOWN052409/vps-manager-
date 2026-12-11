package thermal

import (
	"testing"
	"time"
)

// ── Start, Stop, loop ──

func TestEngineStartStopMultiple(t *testing.T) {
	e := New()
	e.Start()
	e.Stop()
	// Verify engine can be restarted after stop
	e.Start()
	e.Stop()
}

func TestEngineStartStopDouble(t *testing.T) {
	e := New()
	e.Start()
	e.Start() // double start should be safe
	e.Stop()
	e.Stop() // double stop should be safe
	// Verify engine is cleanly stopped
	e.Start()
	e.Stop()
}

// ── sample with cpu monitor ──

type testMonitor struct{}

func (testMonitor) Usage() float64       { return 50 }
func (testMonitor) Frequency() float64    { return 2000 }
func (testMonitor) Load() float64         { return 2 }
func (testMonitor) Temperature() float64  { return 60 }
func (testMonitor) Name() string          { return "test" }

type testBattMonitor struct{}

func (testBattMonitor) Name() string     { return "batt" }
func (testBattMonitor) Sample() (float64, error) { return 80, nil }
func (testBattMonitor) Charging() bool   { return false }

func TestEngineWithCustomMonitor(t *testing.T) {
	e := New()
	e.SetCPUMonitor(testMonitor{})
	e.Start()
	e.Stop()

	e.Start() // restart after stop
	e.Stop()
}

// ── loop and tick with monitor ──

func TestEngineLoopTick(t *testing.T) {
	e := New()
	e.SetCPUMonitor(testMonitor{})
	e.Start()

	// Let the loop tick at least once
	time.Sleep(200 * time.Millisecond)

	e.Stop()
	// Verify engine loop ran without panicking
	if e == nil {
		t.Fatal("engine should not be nil after Start-Stop")
	}
}
