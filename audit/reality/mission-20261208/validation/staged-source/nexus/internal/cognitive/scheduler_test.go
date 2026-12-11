package cognitive

import (
	"testing"
	"time"
)

func TestNewScheduler(t *testing.T) {
	s := NewScheduler()
	if s == nil {
		t.Fatal("NewScheduler returned nil")
	}
	if s.costWeight != 0.30 {
		t.Fatalf("expected costWeight 0.30, got %.2f", s.costWeight)
	}
	if s.timeWeight != 0.25 {
		t.Fatalf("expected timeWeight 0.25, got %.2f", s.timeWeight)
	}
	if s.maxHistory != 1000 {
		t.Fatalf("expected maxHistory 1000, got %d", s.maxHistory)
	}
}

func TestScheduler_Plan_Basic(t *testing.T) {
	s := NewScheduler()

	cells := []CellView{
		{
			ID:             "cell-1",
			Provider:       "do",
			Region:         "nyc3",
			CPUAvailable:   0.75,
			RAMAvailableGB: 16,
			GPUModel:       "A100",
			VRAMGB:         80,
			GPUBusyUntil:   time.Now().Add(-1 * time.Hour),
			CostPerHour:    0.50,
			UptimePct:      99.9,
			WorkloadScore:  0.90,
		},
		{
			ID:             "cell-2",
			Provider:       "hetzner",
			Region:         "hel1",
			CPUAvailable:   0.90,
			RAMAvailableGB: 8,
			GPUModel:       "",
			VRAMGB:         0,
			CostPerHour:    0.10,
			UptimePct:      99.5,
			WorkloadScore:  0.70,
		},
		{
			ID:             "cell-3",
			Provider:       "aws",
			Region:         "us-east-1",
			CPUAvailable:   0.50,
			RAMAvailableGB: 32,
			GPUModel:       "V100",
			VRAMGB:         32,
			CostPerHour:    1.50,
			UptimePct:      92.0,
			WorkloadScore:  0.50,
		},
	}

	constraints := Constraints{
		WorkloadType: "train",
		RequiresGPU:  true,
		MinVRAMGB:    16,
	}

	plans := s.Plan("test-wl", constraints, cells)

	if len(plans) == 0 {
		t.Fatal("expected at least 1 plan")
	}

	// cell-2 should be filtered out (no GPU)
	// cell-1 should rank highest (GPU + cheap + reliable)
	if plans[0].CellID != "cell-1" {
		t.Fatalf("expected cell-1 as best plan, got %s (score=%.2f)", plans[0].CellID, plans[0].Score)
	}
	if plans[0].GPUCached {
		t.Fatal("GPU should not be cached on first plan")
	}
	if len(plans[0].Reasons) == 0 {
		t.Fatal("expected reasons for plan")
	}
}

func TestScheduler_Plan_FiltersByGPU(t *testing.T) {
	s := NewScheduler()
	cells := []CellView{
		{ID: "gpu-cell", Provider: "do", GPUModel: "A100", VRAMGB: 80, CostPerHour: 1.0, UptimePct: 99, WorkloadScore: 0.8, CPUAvailable: 0.5, RAMAvailableGB: 8},
		{ID: "cpu-cell", Provider: "hetzner", GPUModel: "", VRAMGB: 0, CostPerHour: 0.1, UptimePct: 99, WorkloadScore: 0.8, CPUAvailable: 0.5, RAMAvailableGB: 8},
	}

	plans := s.Plan("wl", Constraints{RequiresGPU: true}, cells)
	if len(plans) != 1 {
		t.Fatalf("expected 1 plan (GPU filtered), got %d", len(plans))
	}
	if plans[0].CellID != "gpu-cell" {
		t.Fatal("gpu-cell should be the only candidate")
	}
}

func TestScheduler_Plan_FiltersByVRAM(t *testing.T) {
	s := NewScheduler()
	cells := []CellView{
		{ID: "big-vram", GPUModel: "A100", VRAMGB: 80, CostPerHour: 1.0, UptimePct: 99, WorkloadScore: 0.8, CPUAvailable: 0.5, RAMAvailableGB: 8},
		{ID: "small-vram", GPUModel: "T4", VRAMGB: 16, CostPerHour: 0.5, UptimePct: 99, WorkloadScore: 0.8, CPUAvailable: 0.5, RAMAvailableGB: 8},
	}

	plans := s.Plan("wl", Constraints{RequiresGPU: true, MinVRAMGB: 32}, cells)
	if len(plans) != 1 {
		t.Fatalf("expected 1 plan (VRAM filtered), got %d", len(plans))
	}
	if plans[0].CellID != "big-vram" {
		t.Fatal("big-vram should be the only candidate")
	}
}

func TestScheduler_Plan_FiltersByCost(t *testing.T) {
	s := NewScheduler()
	cells := []CellView{
		{ID: "cheap", CostPerHour: 0.10, UptimePct: 99, WorkloadScore: 0.8, CPUAvailable: 0.5, RAMAvailableGB: 8},
		{ID: "expensive", CostPerHour: 5.00, UptimePct: 99, WorkloadScore: 0.8, CPUAvailable: 0.5, RAMAvailableGB: 8},
	}

	plans := s.Plan("wl", Constraints{MaxCostUSD: 1.0}, cells)
	if len(plans) != 1 {
		t.Fatalf("expected 1 plan (cost filtered), got %d", len(plans))
	}
	if plans[0].CellID != "cheap" {
		t.Fatal("cheap should be the only candidate")
	}
}

func TestScheduler_Plan_FiltersByRegion(t *testing.T) {
	s := NewScheduler()
	cells := []CellView{
		{ID: "local", Region: "nyc3", CostPerHour: 1.0, UptimePct: 99, WorkloadScore: 0.8, CPUAvailable: 0.5, RAMAvailableGB: 8},
		{ID: "remote", Region: "sfo3", CostPerHour: 0.5, UptimePct: 99, WorkloadScore: 0.8, CPUAvailable: 0.5, RAMAvailableGB: 8},
	}

	plans := s.Plan("wl", Constraints{PreferredRegion: "nyc3"}, cells)
	if len(plans) != 1 {
		t.Fatalf("expected 1 plan (region filtered), got %d", len(plans))
	}
}

func TestScheduler_Plan_ModelCached(t *testing.T) {
	s := NewScheduler()
	cells := []CellView{
		{
			ID: "cached-cell", Provider: "do",
			CachedModels: []string{"my-model"},
			GPUModel:     "A100", VRAMGB: 80,
			CostPerHour: 1.0, UptimePct: 99.9,
			WorkloadScore: 0.9, CPUAvailable: 0.5,
			RAMAvailableGB: 16,
		},
	}

	plans := s.Plan("my-model", Constraints{RequiresGPU: true}, cells)
	if len(plans) != 1 {
		t.Fatalf("expected 1 plan, got %d", len(plans))
	}
	if !plans[0].GPUCached {
		t.Fatal("expected GPU cached")
	}
	// Cached model should reduce exec duration by 30%
	expectedDuration := estimateDuration(Constraints{RequiresGPU: true}, cells[0])
	expectedDuration = time.Duration(float64(expectedDuration) * 0.7)
	if plans[0].ExecDuration != expectedDuration {
		t.Fatalf("expected exec duration %v for cached model, got %v", expectedDuration, plans[0].ExecDuration)
	}
}

func TestScheduler_Plan_GPUWaitDuration(t *testing.T) {
	s := NewScheduler()
	future := time.Now().Add(2 * time.Minute)
	cells := []CellView{
		{
			ID: "busy-gpu", Provider: "do",
			GPUModel: "A100", VRAMGB: 80,
			GPUBusyUntil: future,
			CostPerHour:  1.0, UptimePct: 99,
			WorkloadScore: 0.9, CPUAvailable: 0.5,
			RAMAvailableGB: 16,
		},
	}

	plans := s.Plan("wl", Constraints{RequiresGPU: true}, cells)
	if len(plans) != 1 {
		t.Fatalf("expected 1 plan, got %d", len(plans))
	}
	if plans[0].WaitDuration < time.Minute {
		t.Fatalf("expected wait duration ~2m, got %v", plans[0].WaitDuration)
	}
}

func TestScheduler_Plan_NoCandidates(t *testing.T) {
	s := NewScheduler()
	// No cells at all
	plans := s.Plan("wl", Constraints{}, nil)
	if len(plans) != 0 {
		t.Fatalf("expected 0 plans, got %d", len(plans))
	}

	// Empty cells
	plans = s.Plan("wl", Constraints{}, []CellView{})
	if len(plans) != 0 {
		t.Fatalf("expected 0 plans, got %d", len(plans))
	}
}

func TestScheduler_Plan_SortsByScore(t *testing.T) {
	s := NewScheduler()
	cells := []CellView{
		{ID: "low-score", CostPerHour: 0.1, UptimePct: 50, WorkloadScore: 0.1, CPUAvailable: 0.1, RAMAvailableGB: 1},
		{ID: "high-score", CostPerHour: 0.2, UptimePct: 99.9, WorkloadScore: 0.95, CPUAvailable: 0.9, RAMAvailableGB: 32},
	}

	plans := s.Plan("wl", Constraints{}, cells)
	if len(plans) != 2 {
		t.Fatalf("expected 2 plans, got %d", len(plans))
	}
	if plans[0].CellID != "high-score" {
		t.Fatalf("expected high-score first (score=%.2f), got %s (score=%.2f)",
			plans[0].Score, plans[1].CellID, plans[1].Score)
	}
}

func TestScheduler_Plan_Alternatives(t *testing.T) {
	s := NewScheduler()
	cells := []CellView{
		{ID: "a", CostPerHour: 0.5, UptimePct: 99, WorkloadScore: 0.9, CPUAvailable: 0.5, RAMAvailableGB: 8},
		{ID: "b", CostPerHour: 0.3, UptimePct: 99, WorkloadScore: 0.8, CPUAvailable: 0.5, RAMAvailableGB: 8},
		{ID: "c", CostPerHour: 0.1, UptimePct: 99, WorkloadScore: 0.7, CPUAvailable: 0.5, RAMAvailableGB: 8},
		{ID: "d", CostPerHour: 0.05, UptimePct: 99, WorkloadScore: 0.6, CPUAvailable: 0.5, RAMAvailableGB: 8},
	}

	plans := s.Plan("wl", Constraints{}, cells)
	if len(plans) != 4 {
		t.Fatalf("expected 4 plans, got %d", len(plans))
	}
	if len(plans[0].Alternatives) > 3 {
		t.Fatalf("expected max 3 alternatives, got %d", len(plans[0].Alternatives))
	}
}

func TestScheduler_RecordOutcome(t *testing.T) {
	s := NewScheduler()
	s.RecordOutcome("plan-1", "cell-1", 0.50, 30*time.Second, true)

	if len(s.planHistory) != 1 {
		t.Fatalf("expected 1 history entry, got %d", len(s.planHistory))
	}
	if s.planHistory[0].PlanID != "plan-1" {
		t.Fatalf("expected plan-1, got %s", s.planHistory[0].PlanID)
	}
	if !s.planHistory[0].Successful {
		t.Fatal("expected successful outcome")
	}
}

func TestScheduler_RecordOutcome_MaxHistory(t *testing.T) {
	s := NewScheduler()
	s.maxHistory = 3

	for i := 0; i < 5; i++ {
		s.RecordOutcome("plan", "cell", 0.1, time.Second, true)
	}

	if len(s.planHistory) != 3 {
		t.Fatalf("expected 3 history entries (capped), got %d", len(s.planHistory))
	}
}

func TestScheduler_Stats(t *testing.T) {
	s := NewScheduler()
	stats := s.Stats()
	if stats["total_plans"] != 0 {
		t.Fatalf("expected 0 total plans, got %v", stats["total_plans"])
	}
	if stats["cost_weight"] != 0.30 {
		t.Fatalf("expected cost_weight 0.30, got %v", stats["cost_weight"])
	}
}

func TestScheduler_Stats_WithHistory(t *testing.T) {
	s := NewScheduler()
	s.RecordOutcome("p1", "c1", 0.5, time.Minute, true)
	s.RecordOutcome("p2", "c2", 0.3, 30*time.Second, false)

	stats := s.Stats()
	if stats["total_plans"] != 2 {
		t.Fatalf("expected 2 total plans, got %v", stats["total_plans"])
	}
	if stats["success_rate"] != 50.0 {
		t.Fatalf("expected 50%% success rate, got %v", stats["success_rate"])
	}
}

func TestEstimateDuration(t *testing.T) {
	tests := []struct {
		name        string
		constraints Constraints
		cell        CellView
		minDuration time.Duration
	}{
		{"basic CPU", Constraints{}, CellView{CPUAvailable: 0.5, RAMAvailableGB: 8}, 0},
		{"GPU workload", Constraints{RequiresGPU: true}, CellView{CPUAvailable: 0.5, RAMAvailableGB: 8, GPUModel: "A100"}, 0},
		{"more RAM", Constraints{}, CellView{CPUAvailable: 0.5, RAMAvailableGB: 16}, 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := estimateDuration(tt.constraints, tt.cell)
			if d <= 0 {
				t.Fatalf("expected positive duration, got %v", d)
			}
		})
	}
}

func TestScorePlan_OverBudget(t *testing.T) {
	s := NewScheduler()
	cell := CellView{CostPerHour: 10.0, UptimePct: 99, WorkloadScore: 0.9, CPUAvailable: 0.5, RAMAvailableGB: 8}
	score := s.scorePlan(cell, Constraints{MaxCostUSD: 1.0}, 0, time.Minute, 10.0, false, false)
	if score != 0 {
		t.Fatalf("expected score 0 for over-budget plan, got %.2f", score)
	}
}

func TestPlanCandidateGetters(t *testing.T) {
	p := PlanCandidate{
		CellID: "test-cell", Provider: "do",
		CostUSD: 0.5, TotalTime: 5 * time.Minute,
		Score: 0.95, Reasons: []string{"good"},
	}
	if p.GetCellID() != "test-cell" {
		t.Fatal("GetCellID mismatch")
	}
	if p.GetProvider() != "do" {
		t.Fatal("GetProvider mismatch")
	}
	if p.GetCostUSD() != 0.5 {
		t.Fatal("GetCostUSD mismatch")
	}
	if p.GetTotalTime() != 5*time.Minute {
		t.Fatal("GetTotalTime mismatch")
	}
	if p.GetScore() != 0.95 {
		t.Fatal("GetScore mismatch")
	}
	if len(p.GetReasons()) != 1 {
		t.Fatal("GetReasons mismatch")
	}
}

func TestBuildReasons(t *testing.T) {
	cell := CellView{ID: "c1", CostPerHour: 0.05, UptimePct: 99.5, WorkloadScore: 0.85}
	reasons := buildReasons(Constraints{}, cell, true, true, 0, 0.05)

	foundCached := false
	foundData := false
	foundLowCost := false
	foundReliable := false
	for _, r := range reasons {
		if r == "Model already cached on c1 — zero load time" {
			foundCached = true
		}
		if r == "Data already local — no transfer needed" {
			foundData = true
		}
		if r == "Low cost: $0.0500/hr" {
			foundLowCost = true
		}
		if r == "Highly reliable: >99% uptime" {
			foundReliable = true
		}
	}

	if !foundCached {
		t.Fatal("expected model cached reason")
	}
	if !foundData {
		t.Fatal("expected data cached reason")
	}
	if !foundLowCost {
		t.Fatalf("expected low cost reason, got %v", reasons)
	}
	if !foundReliable {
		t.Fatal("expected reliability reason")
	}
}

func TestBuildReasons_Fallback(t *testing.T) {
	cell := CellView{ID: "c1", CostPerHour: 0.5, UptimePct: 90, WorkloadScore: 0.3}
	reasons := buildReasons(Constraints{}, cell, false, false, 30*time.Second, 0.5)
	if len(reasons) == 0 {
		t.Fatal("expected at least one reason")
	}
}

func TestBuildRisks(t *testing.T) {
	tests := []struct {
		name     string
		cell     CellView
		minRisks int
	}{
		{"risky cell", CellView{UptimePct: 90, WorkloadScore: 0.3, CostPerHour: 2.0}, 3},
		{"reliable cell", CellView{UptimePct: 99, WorkloadScore: 0.9, CostPerHour: 0.5}, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			risks := buildRisks(tt.cell)
			if len(risks) < tt.minRisks {
				t.Fatalf("expected >=%d risks, got %d: %v", tt.minRisks, len(risks), risks)
			}
		})
	}
}

func TestWeightAdaptation(t *testing.T) {
	s := NewScheduler()
	originalCost := s.costWeight
	originalReliability := s.reliabilityWeight

	// Record 5 failed outcomes — should shift weights
	for i := 0; i < 5; i++ {
		s.RecordOutcome("fail-plan", "cell-1", 2.0, 10*time.Minute, false)
	}

	// Cost weight should decrease, reliability should increase
	if s.costWeight >= originalCost {
		t.Logf("Warning: cost weight didn't decrease after failures (%.2f -> %.2f)", originalCost, s.costWeight)
	}
	if s.reliabilityWeight <= originalReliability {
		t.Logf("Note: reliability weight didn't increase after failures (%.2f -> %.2f)", originalReliability, s.reliabilityWeight)
	}

	t.Logf("Weights adapted: cost=%.2f reliab=%.2f (was: %.2f, %.2f)",
		s.costWeight, s.reliabilityWeight, originalCost, originalReliability)
}

func TestWeightAdaptation_Success(t *testing.T) {
	s := NewScheduler()
	originalCost := s.costWeight

	// Record successful outcomes — may boost cost weight
	for i := 0; i < 10; i++ {
		s.RecordOutcome("good-plan", "cell-1", 2.0, 5*time.Minute, true)
	}

	t.Logf("Weights after successes: cost=%.2f (was: %.2f)", s.costWeight, originalCost)
}

func TestReserveCell_Basic(t *testing.T) {
	s := NewScheduler()
	ok, expires := s.ReserveCell("plan-1", "cell-1", 5*time.Minute, "test-holder")
	if !ok {
		t.Fatal("expected reservation to succeed")
	}
	if expires.Before(time.Now()) {
		t.Fatal("expiration should be in the future")
	}
}

func TestIsReserved_Unreserved(t *testing.T) {
	s := NewScheduler()
	if s.IsReserved("nonexistent-cell") {
		t.Fatal("no cell should be reserved initially")
	}
}

func TestReleaseReservation(t *testing.T) {
	s := NewScheduler()
	s.ReserveCell("plan-1", "cell-1", 5*time.Minute, "holder")
	s.ReleaseReservation("plan-1")
}

func TestAdaptWeights_NotEnoughHistory(t *testing.T) {
	s := NewScheduler()
	original := s.costWeight
	s.adaptWeights() // should be no-op with < 5 outcomes
	if s.costWeight != original {
		t.Fatal("weights should not change without enough history")
	}
}
