package autoscaler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/omega-vps/nexus/internal/mlbridge"
)

func TestDefaultPolicy(t *testing.T) {
	dp := DefaultPolicy()
	if dp.MinNodes != 2 {
		t.Fatalf("expected MinNodes 2, got %d", dp.MinNodes)
	}
	if dp.MaxNodes != 20 {
		t.Fatalf("expected MaxNodes 20, got %d", dp.MaxNodes)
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
	a.RecordLoad(LoadSample{CPUPercent: 50.0, RAMPercent: 55.0})
}

func TestAutoscaler_Evaluate_NoScale_ML(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(mlbridge.TrafficResponse{
			Predictions: []float64{50},
			P10:         []float64{40},
			P90:         []float64{60},
			Model:       "tft",
		})
	}))
	defer srv.Close()

	a := NewAutoscaler(ScalingPolicy{
		MinNodes: 1, MaxNodes: 10,
		ScaleUpThr: 80.0, ScaleDownThr: 20.0,
		Cooldown: 1 * time.Millisecond, StepSize: 1,
	}, 5)
	a.SetMLClient(mlbridge.NewClient(&mlbridge.Config{BaseURL: srv.URL, HTTPTimeout: 2 * time.Second}))
	a.RecordLoad(LoadSample{CPUPercent: 50.0, RequestRate: 500})

	decision := a.Evaluate()
	if decision == nil {
		t.Fatal("expected decision")
	}
	if decision.Action != "none" {
		t.Fatalf("expected no scale, got %s", decision.Action)
	}
}

func TestAutoscaler_Evaluate_ScaleUp_ML(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(mlbridge.TrafficResponse{
			Predictions: []float64{85},
			P10:         []float64{75},
			P90:         []float64{95},
			Model:       "tft",
		})
	}))
	defer srv.Close()

	a := NewAutoscaler(ScalingPolicy{
		MinNodes: 1, MaxNodes: 10,
		ScaleUpThr: 50.0, ScaleDownThr: 20.0,
		Cooldown: 1 * time.Millisecond, StepSize: 1,
	}, 2)
	a.SetMLClient(mlbridge.NewClient(&mlbridge.Config{BaseURL: srv.URL, HTTPTimeout: 2 * time.Second}))
	a.RecordLoad(LoadSample{CPUPercent: 50.0, RequestRate: 1000})

	decision := a.Evaluate()
	if decision == nil {
		t.Fatal("expected decision")
	}
	if decision.Action != "scale_up" {
		t.Fatalf("expected scale_up, got %s", decision.Action)
	}
	if decision.TargetNodes != 3 {
		t.Fatalf("expected target 3, got %d", decision.TargetNodes)
	}
}

func TestAutoscaler_Fallback_NoML(t *testing.T) {
	a := NewAutoscaler(ScalingPolicy{
		MinNodes: 1, MaxNodes: 10,
		ScaleUpThr: 50.0, ScaleDownThr: 20.0,
		Cooldown: 1 * time.Millisecond, StepSize: 1,
	}, 3)

	a.RecordLoad(LoadSample{CPUPercent: 45.0, RequestRate: 200})
	a.RecordLoad(LoadSample{CPUPercent: 55.0, RequestRate: 300})

	decision := a.Evaluate()
	if decision == nil {
		t.Fatal("expected decision")
	}
	if decision.PredictedCPU != 55.0 {
		t.Fatalf("expected fallback CPU 55, got %.1f", decision.PredictedCPU)
	}
	if decision.Action != "scale_up" {
		t.Fatalf("expected scale_up, got %s", decision.Action)
	}
}

func TestAutoscaler_Fallback_NoData(t *testing.T) {
	a := NewAutoscaler(DefaultPolicy(), 3)
	decision := a.Evaluate()
	if decision == nil {
		t.Fatal("expected decision")
	}
	if decision.Action != "none" {
		t.Fatalf("expected none, got %s", decision.Action)
	}
	if decision.Reason != "no data and no ML service" {
		t.Fatalf("reason = %q", decision.Reason)
	}
}

func TestAutoscaler_RecentDecisions(t *testing.T) {
	a := NewAutoscaler(DefaultPolicy(), 3)
	decisions := a.RecentDecisions(5)
	if decisions == nil {
		t.Fatalf("expected decisions list, got nil")
	}
}

func TestAutoscaler_SetPolicy(t *testing.T) {
	a := NewAutoscaler(DefaultPolicy(), 2)
	newPolicy := ScalingPolicy{
		MinNodes: 1, MaxNodes: 50, ScaleUpThr: 60.0,
		Cooldown: 1 * time.Minute, StepSize: 3,
	}
	a.SetPolicy(newPolicy)
	_ = a.Evaluate()
}

func TestAutoscaler_CooldownRespected(t *testing.T) {
	policy := DefaultPolicy()
	policy.Cooldown = 1 * time.Hour
	a := NewAutoscaler(policy, 2)
	decision := a.Evaluate()
	if decision.Action != "none" {
		t.Fatalf("expected none due to cooldown, got %s", decision.Action)
	}
}

func TestAutoscaler_MaxNodesBound(t *testing.T) {
	a := NewAutoscaler(ScalingPolicy{
		MinNodes: 1, MaxNodes: 3, Cooldown: time.Hour,
	}, 3)
	decision := a.Evaluate()
	if decision.Action == "scale_up" {
		t.Fatal("should not scale up when at max nodes")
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
	policy.Cooldown = 0
	a := NewAutoscaler(policy, 2)
	_ = a.Evaluate()
	_ = a.Evaluate()
}

func TestSetMLClient(t *testing.T) {
	a := NewAutoscaler(DefaultPolicy(), 2)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(mlbridge.TrafficResponse{Predictions: []float64{50}})
	}))
	defer srv.Close()
	a.SetMLClient(mlbridge.NewClient(&mlbridge.Config{BaseURL: srv.URL, HTTPTimeout: 2 * time.Second}))
	if a.mlClient == nil {
		t.Fatal("expected ml client to be set")
	}
}
