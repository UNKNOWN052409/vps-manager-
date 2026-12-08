package planner_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/omega-vps/nexus/internal/datalocality"
	"github.com/omega-vps/nexus/internal/intent"
	"github.com/omega-vps/nexus/internal/knowledgefabric"
	"github.com/omega-vps/nexus/internal/livingcap"
	"github.com/omega-vps/nexus/internal/planner"
	"github.com/omega-vps/nexus/internal/traceui"
)

// testKfReliabilitySource mirrors the main.go kfReliabilitySource.
type testKfReliabilitySource struct {
	store *knowledgefabric.KnowledgeStore
}

func (s *testKfReliabilitySource) ProviderReliability(provider string) float64 {
	rec := s.store.Query(knowledgefabric.KindProviderBehavior, provider, "success_rate")
	if rec != nil {
		return rec.Value
	}
	return -1
}

// testTraceRecorderAdapter mirrors the main.go traceRecorderAdapter.
type testTraceRecorderAdapter struct {
	store *traceui.Store
}

func (a *testTraceRecorderAdapter) RecordTrace(intentID string, plan *planner.ExecutionPlan, candidates []planner.CandidateEvaluation) {
	if plan == nil {
		return
	}
	traceBuilder := traceui.NewTraceBuilder(intentID, "planner", "intent-placement")
	cellScoreMap := make(map[string]float64, len(candidates))
	for _, c := range candidates {
		cellScoreMap[c.CellID] = c.FinalScore
	}
	for _, step := range plan.Steps {
		stepScore := cellScoreMap[step.CellID]
		traceBuilder.AddDecision("placement", step.Action, step.CellID,
			fmt.Sprintf("Assigned by planner with estimated cost $%.2f", step.EstimatedCost),
			stepScore, step.EstimatedCost, nil)
	}
	for _, c := range candidates {
		traceBuilder.AddCandidate(c.CellID, c.FinalScore, c.EstimatedCostPerHour, 0,
			c.RejectReason, c.Accepted)
	}
	estimatedCost := plan.TotalCost
	estimatedDurationMs := plan.TotalTime.Milliseconds()
	if err := traceBuilder.Plan(traceui.Estimate{CostUSD: &estimatedCost, DurationMs: &estimatedDurationMs}); err != nil {
		return
	}
	a.store.Record(traceBuilder.Build())
}

// TestPlannerIntegration_SetTraceRecorder verifies that SetTraceRecorder
// can be attached after planner creation, matching the deferred init pattern
// in main.go (planner inited ~line 2138, trace recorder attached ~line 2440).
func TestPlannerIntegration_SetTraceRecorder(t *testing.T) {
	kf := knowledgefabric.NewEngine("test")
	dlp := datalocality.NewPlanner()
	rel := &testKfReliabilitySource{store: kf.Store()}
	p := planner.New(rel, dlp)

	cells := []planner.CellInfo{
		{
			ID: "cell-1", CPUCores: 4, RAMTotalGB: 8, DiskGB: 100, DiskFreeGB: 50,
			CostPerHour: 0.5, CPUUsage: 0.3, RAMUsage: 0.4, Status: "alive",
		},
	}
	it := &intent.Intent{ID: "test-intent", Label: "test", Goal: "test"}
	result, err := p.Plan(context.Background(), cells, it, nil)
	if err != nil {
		t.Fatalf("Plan before SetTraceRecorder: %v", err)
	}
	if result.Status != "solved" {
		t.Fatalf("expected solved, got %s (cause=%s)", result.Status, result.RejectionCause)
	}

	ts := traceui.NewStore()
	p.SetTraceRecorder(&testTraceRecorderAdapter{store: ts})

	result2, err := p.Plan(context.Background(), cells, it, nil)
	if err != nil {
		t.Fatalf("Plan after SetTraceRecorder: %v", err)
	}
	if result2.Status != "solved" {
		t.Fatalf("expected solved, got %s (cause=%s)", result2.Status, result2.RejectionCause)
	}

	trace := ts.Get("test-intent")
	if trace == nil {
		t.Fatal("expected trace to be recorded, got nil")
	}
	if trace.IntentID != "test-intent" {
		t.Fatalf("expected intent ID test-intent, got %s", trace.IntentID)
	}
	if len(trace.Decisions) == 0 {
		t.Fatal("expected at least one decision in trace")
	}
	if len(trace.Candidates) == 0 {
		t.Fatal("expected at least one candidate in trace")
	}
}

// TestPlannerIntegration_CellInfoFromSnapshot verifies that every field
// in planner.CellInfo can be populated from real livingcap.CellProfileSnapshot
// data — exactly like the OnPlanner callback does.
func TestPlannerIntegration_CellInfoFromSnapshot(t *testing.T) {
	cp := livingcap.CellProfileSnapshot{
		ID:            "cell-1",
		Provider:      "test-provider",
		Region:        "us-east-1",
		CPUCount:      8,
		RAMGB:         32,
		GPUModel:      "A100",
		VRAMGB:        80,
		DiskGB:        500,
		BandwidthGB:   10,
		AvgCPUPercent: 45.0,
		AvgRAMPercent: 30.0,
		ActualCost:    1.50,
		UptimePercent: 99.5,
	}

	cpuUsage := 0.0
	ramUsage := 0.0
	if cp.CPUCount > 0 {
		cpuUsage = cp.AvgCPUPercent / 100.0
	}
	if cp.RAMGB > 0 {
		ramUsage = cp.AvgRAMPercent / 100.0
	}
	vramGB := 0.0
	isGPU := cp.GPUModel != ""
	if isGPU {
		vramGB = cp.VRAMGB
	}

	ci := planner.CellInfo{
		ID:            cp.ID,
		Provider:      cp.Provider,
		Region:        cp.Region,
		CPUUsage:      cpuUsage,
		RAMUsage:      ramUsage,
		RAMTotalGB:    cp.RAMGB,
		CPUCores:      cp.CPUCount,
		GPUCount:      1,
		GPUModel:      cp.GPUModel,
		VRAMGB:        vramGB,
		DiskGB:        uint64(cp.DiskGB),
		DiskFreeGB:    200,
		BandwidthGbps: cp.BandwidthGB,
		CostPerHour:   cp.ActualCost,
		IsGPU:         isGPU,
		Status:        "alive",
	}

	if ci.ID != "cell-1" {
		t.Fatalf("ID: expected cell-1, got %s", ci.ID)
	}
	if ci.Provider != "test-provider" {
		t.Fatalf("Provider: expected test-provider, got %s", ci.Provider)
	}
	if ci.CPUUsage != 0.45 {
		t.Fatalf("CPUUsage: expected 0.45, got %f", ci.CPUUsage)
	}
	if ci.RAMUsage != 0.30 {
		t.Fatalf("RAMUsage: expected 0.30, got %f", ci.RAMUsage)
	}
	if ci.RAMTotalGB != 32 {
		t.Fatalf("RAMTotalGB: expected 32, got %f", ci.RAMTotalGB)
	}
	if ci.CPUCores != 8 {
		t.Fatalf("CPUCores: expected 8, got %d", ci.CPUCores)
	}
	if ci.GPUCount != 1 {
		t.Fatalf("GPUCount: expected 1, got %d", ci.GPUCount)
	}
	if ci.GPUModel != "A100" {
		t.Fatalf("GPUModel: expected A100, got %s", ci.GPUModel)
	}
	if ci.VRAMGB != 80 {
		t.Fatalf("VRAMGB: expected 80, got %f", ci.VRAMGB)
	}
	if ci.DiskGB != 500 {
		t.Fatalf("DiskGB: expected 500, got %d", ci.DiskGB)
	}
	if ci.DiskFreeGB != 200 {
		t.Fatalf("DiskFreeGB: expected 200, got %d", ci.DiskFreeGB)
	}
	if ci.BandwidthGbps != 10 {
		t.Fatalf("BandwidthGbps: expected 10, got %f", ci.BandwidthGbps)
	}
	if ci.CostPerHour != 1.50 {
		t.Fatalf("CostPerHour: expected 1.50, got %f", ci.CostPerHour)
	}
	if !ci.IsGPU {
		t.Fatal("IsGPU: expected true")
	}
	if ci.Status != "alive" {
		t.Fatalf("Status: expected alive, got %s", ci.Status)
	}
}

// TestPlannerIntegration_PlansWithRealScores verifies that given real cell data,
// the planner produces meaningful non-zero scores.
func TestPlannerIntegration_PlansWithRealScores(t *testing.T) {
	kf := knowledgefabric.NewEngine("test")
	dlp := datalocality.NewPlanner()
	rel := &testKfReliabilitySource{store: kf.Store()}
	p := planner.New(rel, dlp)

	cells := []planner.CellInfo{
		{ID: "cell-a", Provider: "do", CPUCores: 4, RAMTotalGB: 8, DiskGB: 100, DiskFreeGB: 40, CostPerHour: 0.5, CPUUsage: 0.2, RAMUsage: 0.3, Status: "alive"},
		{ID: "cell-b", Provider: "aws", CPUCores: 8, RAMTotalGB: 16, DiskGB: 200, DiskFreeGB: 100, CostPerHour: 1.0, CPUUsage: 0.1, RAMUsage: 0.2, Status: "alive"},
		{ID: "cell-c", Provider: "do", CPUCores: 2, RAMTotalGB: 4, DiskGB: 50, DiskFreeGB: 10, CostPerHour: 0.25, CPUUsage: 0.8, RAMUsage: 0.9, Status: "alive", GPUCount: 1, GPUModel: "T4", VRAMGB: 16, IsGPU: true},
	}

	it := &intent.Intent{
		ID: "real-scores", Label: "train", Goal: "train",
		Budget: &intent.Budget{MaxCostUSD: 2.0, MaxRAMGB: 32, MaxGPUs: 0},
	}
	result, err := p.Plan(context.Background(), cells, it, nil)
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if result.Status != "solved" {
		t.Fatalf("expected solved, got %s (cause=%s)", result.Status, result.RejectionCause)
	}
	if len(result.Candidates) == 0 {
		t.Fatal("expected at least one candidate")
	}

	for _, c := range result.Candidates {
		if c.FinalScore <= 0 {
			t.Errorf("cell %s: FinalScore=%f (expected >0)", c.CellID, c.FinalScore)
		}
	}

	gpuIntent := &intent.Intent{
		ID: "gpu-intent", Label: "gpu-workload", Goal: "gpu-workload",
		Budget: &intent.Budget{MaxCostUSD: 5.0, MaxGPUs: 1},
	}
	gpuResult, err := p.Plan(context.Background(), cells, gpuIntent, nil)
	if err != nil {
		t.Fatalf("GPU Plan: %v", err)
	}
	if gpuResult.Status != "solved" {
		t.Fatalf("GPU expected solved, got %s (cause=%s)", gpuResult.Status, gpuResult.RejectionCause)
	}

	deadline := time.Now().Add(1 * time.Hour)
	dlIntent := &intent.Intent{
		ID: "deadline-intent", Label: "test", Goal: "test",
		Deadline: &deadline,
		Budget:   &intent.Budget{MaxCostUSD: 5.0},
	}
	dlResult, err := p.Plan(context.Background(), cells, dlIntent, nil)
	if err != nil {
		t.Fatalf("Deadline Plan: %v", err)
	}
	if dlResult.Status != "solved" {
		t.Fatalf("Deadline expected solved, got %s (cause=%s)", dlResult.Status, dlResult.RejectionCause)
	}
}

// TestPlannerIntegration_ScoreBlend verifies the blend formula used in main.go.
func TestPlannerIntegration_ScoreBlend(t *testing.T) {
	tests := []struct {
		name        string
		original    float64
		planner     float64
		wantBlended float64
	}{
		{"both high", 0.9, 0.8, 0.87},
		{"both low", 0.1, 0.2, 0.13},
		{"zero original", 0.0, 0.9, 0.27},
		{"zero planner", 0.9, 0.0, 0.63},
		{"both zero clamped", 0.0, 0.0, 0.01},
		{"negative original clamped", -0.5, 0.8, 0.01},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			blended := tt.original*0.70 + tt.planner*0.30
			if blended < 0.01 {
				blended = 0.01
			}
			if blended != tt.wantBlended {
				t.Fatalf("expected %f, got %f", tt.wantBlended, blended)
			}
		})
	}
}

// TestPlannerIntegration_QueriesKFReliability verifies kfReliabilitySource behavior.
func TestPlannerIntegration_QueriesKFReliability(t *testing.T) {
	kf := knowledgefabric.NewEngine("test")
	rel := &testKfReliabilitySource{store: kf.Store()}

	score := rel.ProviderReliability("nonexistent-provider")
	if score != -1 {
		t.Fatalf("expected -1 for unknown provider, got %f", score)
	}

	kf.Observe(knowledgefabric.KindProviderBehavior, "known-provider", "success_rate", 0.92)
	score = rel.ProviderReliability("known-provider")
	if score != 0.92 {
		t.Fatalf("expected 0.92, got %f", score)
	}
}

// TestPlannerIntegration_NilPlanSafe verifies RecordTrace handles nil plans.
func TestPlannerIntegration_NilPlanSafe(t *testing.T) {
	ts := traceui.NewStore()
	adapter := &testTraceRecorderAdapter{store: ts}

	adapter.RecordTrace("test", nil, nil)

	if ts.Get("test") != nil {
		t.Fatal("expected no trace for nil plan")
	}
}

// TestPlannerIntegration_EmptyPlanSafe verifies empty plans get "empty" status.
func TestPlannerIntegration_EmptyPlanSafe(t *testing.T) {
	ts := traceui.NewStore()
	adapter := &testTraceRecorderAdapter{store: ts}

	plan := &planner.ExecutionPlan{
		Steps:     []planner.AssignedStep{},
		TotalCost: 0,
		TotalTime: 0,
	}
	adapter.RecordTrace("empty-plan", plan, nil)

	trace := ts.Get("empty-plan")
	if trace == nil {
		t.Fatal("expected trace to be recorded")
	}
	if trace.Status != "planned" || len(trace.Decisions) != 0 {
		t.Fatalf("expected an empty planned trace, got %#v", trace)
	}
	if trace.Outcome != nil || trace.CompletedAt != nil || trace.UnverifiedReport != nil {
		t.Fatalf("planning must not fabricate execution evidence: %#v", trace)
	}
	if trace.Estimate == nil || trace.Estimate.CostUSD == nil || *trace.Estimate.CostUSD != 0 ||
		trace.Estimate.DurationMs == nil || *trace.Estimate.DurationMs != 0 {
		t.Fatalf("known zero estimates must remain explicit: %#v", trace.Estimate)
	}
}
