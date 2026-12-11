package main

import (
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/omega-vps/nexus/internal/planner"
	"github.com/omega-vps/nexus/internal/traceui"
)

func TestPlannerTraceAdapterDoesNotInventOutcomes(t *testing.T) {
	for steps := 0; steps < 8; steps++ {
		for _, cost := range []float64{0, 0.25, 1000} {
			t.Run(fmt.Sprintf("steps_%d_cost_%g", steps, cost), func(t *testing.T) {
				store := traceui.NewStore()
				adapter := &traceRecorderAdapter{store: store}
				plan := &planner.ExecutionPlan{TotalCost: cost, TotalTime: time.Duration(steps) * time.Second}
				for i := 0; i < steps; i++ {
					plan.Steps = append(plan.Steps, planner.AssignedStep{CellID: fmt.Sprintf("cell-%d", i)})
				}
				adapter.RecordTrace("planned", plan, nil)
				trace := store.Get("planned")
				if trace == nil || trace.Status != "planned" || len(trace.Decisions) != steps {
					t.Fatalf("plan evidence lost: %#v", trace)
				}
				if trace.Outcome != nil || trace.CompletedAt != nil || trace.UnverifiedReport != nil {
					t.Fatalf("planner invented an execution outcome: %#v", trace)
				}
				if trace.Estimate == nil || trace.Estimate.CostUSD == nil || *trace.Estimate.CostUSD != cost ||
					trace.Estimate.DurationMs == nil || *trace.Estimate.DurationMs != plan.TotalTime.Milliseconds() {
					t.Fatalf("estimate lost: %#v", trace.Estimate)
				}
				stats := store.Stats()
				if stats["completed"] != 0 || stats["cost_samples"] != 0 || stats["time_samples"] != 0 {
					t.Fatalf("estimates polluted measured totals: %#v", stats)
				}
			})
		}
	}
}

func TestPlannerTraceAdapterRejectsInvalidEstimates(t *testing.T) {
	store := traceui.NewStore()
	adapter := &traceRecorderAdapter{store: store}
	adapter.RecordTrace("nil", nil, nil)
	for i, cost := range []float64{-1, math.NaN(), math.Inf(1)} {
		adapter.RecordTrace(fmt.Sprintf("bad-%d", i), &planner.ExecutionPlan{TotalCost: cost}, nil)
	}
	adapter.RecordTrace("negative-time", &planner.ExecutionPlan{TotalTime: -time.Second}, nil)
	if got := len(store.List()); got != 0 {
		t.Fatalf("invalid planning evidence recorded: %d traces", got)
	}
}
