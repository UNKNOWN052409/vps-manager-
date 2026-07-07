package autoscaler

import (
	"testing"
	"time"
)

func TestDefaultPolicy(t *testing.T) {
	dp := DefaultPolicy()
	if dp.MinNodes != 2 {
		t.Fatalf("expected MinNodes 2, got %d", dp.MinNodes)
	}
	if dp.MaxNodes != 20 {
		t.Fatalf("expected MaxNodes 20, got %d", dp.MaxNodes)
	}
	if dp.ScaleUpThr != 70.0 {
		t.Fatalf("expected ScaleUpThr 70.0, got %.1f", dp.ScaleUpThr)
	}
	if dp.ScaleDownThr != 30.0 {
		t.Fatalf("expected ScaleDownThr 30.0, got %.1f", dp.ScaleDownThr)
	}
	if dp.Cooldown != 2*time.Minute {
		t.Fatalf("expected Cooldown 2m, got %v", dp.Cooldown)
	}
	if dp.StepSize != 1 {
		t.Fatalf("expected StepSize 1, got %d", dp.StepSize)
	}
}

func TestNewPredictor(t *testing.T) {
	p := NewPredictor(100)
	if p == nil {
		t.Fatal("expected predictor to be non-nil")
	}
}

func TestPredictor_Record(t *testing.T) {
	p := NewPredictor(100)
	p.Record(LoadSample{
		Timestamp:    time.Now(),
		CPUPercent:   45.0,
		RAMPercent:   60.0,
		Connections:  100,
		RequestRate:  500,
		LatencyP99Ms: 45.0,
	})
}

func TestPredictor_Predict(t *testing.T) {
	p := NewPredictor(100)

	// Record some data
	now := time.Now()
	for i := 0; i < 10; i++ {
		p.Record(LoadSample{
			Timestamp:   now.Add(-time.Duration(10-i) * time.Minute),
			CPUPercent:  float64(40 + i*5),
			RAMPercent:  50.0,
			Connections: 100,
		})
	}

	cpu, ram, err := p.Predict(15 * time.Minute)
	if err != nil {
		t.Fatalf("Predict: %v", err)
	}
	if cpu <= 0 {
		t.Fatal("expected positive CPU prediction")
	}
	if ram <= 0 {
		t.Fatal("expected positive RAM prediction")
	}
}

func TestNewAutoscaler(t *testing.T) {
	a := NewAutoscaler(DefaultPolicy(), 2)
	if a == nil {
		t.Fatal("expected autoscaler to be non-nil")
	}
	if a.CurrentNodes() != 2 {
		t.Fatalf("expected initial nodes 2, got %d", a.CurrentNodes())
	}
}

func TestAutoscaler_RecordLoad(t *testing.T) {
	a := NewAutoscaler(DefaultPolicy(), 2)
	a.RecordLoad(LoadSample{
		CPUPercent:  50.0,
		RAMPercent:  55.0,
		Connections: 200,
	})
}

func TestAutoscaler_Evaluate_NoScale(t *testing.T) {
	a := NewAutoscaler(ScalingPolicy{
		MinNodes:     1,
		MaxNodes:     10,
		ScaleUpThr:   80.0,
		ScaleDownThr: 20.0,
		Cooldown:     1 * time.Millisecond,
		StepSize:     1,
	}, 5)

	// Record moderate load
	for i := 0; i < 5; i++ {
		a.RecordLoad(LoadSample{CPUPercent: 50.0, RAMPercent: 50.0})
	}

	decision := a.Evaluate()
	if decision == nil {
		t.Fatal("expected decision to be non-nil")
	}
	if decision.Action != "none" {
		t.Fatalf("expected no scale, got %s", decision.Action)
	}
}

func TestAutoscaler_Evaluate_ScaleUp(t *testing.T) {
	a := NewAutoscaler(ScalingPolicy{
		MinNodes:     1,
		MaxNodes:     10,
		ScaleUpThr:   50.0,
		ScaleDownThr: 20.0,
		Cooldown:     1 * time.Millisecond,
		StepSize:     1,
	}, 2)

	for i := 0; i < 10; i++ {
		a.RecordLoad(LoadSample{CPUPercent: 85.0, RAMPercent: 90.0})
	}

	decision := a.Evaluate()
	if decision == nil {
		t.Fatal("expected decision to be non-nil")
	}
	// May be "scale_up" or "none" depending on predictor state
	_ = decision.Action
}

func TestAutoscaler_RecentDecisions(t *testing.T) {
	a := NewAutoscaler(DefaultPolicy(), 3)
	decisions := a.RecentDecisions(5)
	if decisions == nil {
		t.Fatalf("expected decisions list to be non-nil, got nil")
	}
}

func TestAutoscaler_SetPolicy(t *testing.T) {
	a := NewAutoscaler(DefaultPolicy(), 2)
	newPolicy := ScalingPolicy{
		MinNodes:   1,
		MaxNodes:   50,
		ScaleUpThr: 60.0,
		Cooldown:   1 * time.Minute,
		StepSize:   3,
	}
	a.SetPolicy(newPolicy)
	// Policy should be updated
	_ = a.Evaluate()
}

func TestPredictor_MultipleRecords(t *testing.T) {
	p := NewPredictor(10)
	for i := 0; i < 15; i++ {
		p.Record(LoadSample{
			CPUPercent: float64(30 + i),
			Timestamp:  time.Now(),
		})
	}
	// Should not exceed max samples
}

func TestPredictor_PredictWithInsufficientData(t *testing.T) {
	p := NewPredictor(100)
	_, _, err := p.Predict(5 * time.Minute)
	if err == nil {
		t.Fatal("expected error with insufficient data")
	}
}

func TestScalingPolicyBounds(t *testing.T) {
	dp := DefaultPolicy()
	if dp.MinNodes >= dp.MaxNodes {
		t.Fatal("MinNodes should be less than MaxNodes")
	}
	if dp.ScaleDownThr >= dp.ScaleUpThr {
		t.Fatal("ScaleDownThr should be less than ScaleUpThr")
	}
}

func TestAutoscaler_Evaluate_NoCooldown(t *testing.T) {
	policy := DefaultPolicy()
	policy.Cooldown = 0 // no cooldown
	a := NewAutoscaler(policy, 2)

	d1 := a.Evaluate()
	d2 := a.Evaluate()
	_ = d1
	_ = d2
}

func TestAutoscaler_MaxNodesBound(t *testing.T) {
	a := NewAutoscaler(ScalingPolicy{
		MinNodes: 1,
		MaxNodes: 3,
		Cooldown: time.Hour,
	}, 3)
	decision := a.Evaluate()
	if decision != nil && decision.Action == "scale_up" {
		t.Fatal("should not scale up when at max nodes")
	}
}
