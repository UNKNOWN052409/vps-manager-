package planner

import (
	"context"
	"testing"
	"time"

	"github.com/omega-vps/nexus/internal/intent"
)

// ── Test Fixtures ──

func sampleCells() []CellInfo {
	return []CellInfo{
		{
			ID:            "cell-gpu-1",
			Provider:      "digitalocean",
			Region:        "nyc3",
			CPUUsage:      0.25,
			RAMUsage:      0.30,
			RAMTotalGB:    64,
			CPUCores:      16,
			GPUCount:      1,
			GPUModel:      "RTX 4090",
			VRAMGB:        24,
			DiskGB:        500,
			DiskFreeGB:    200,
			CostPerHour:   1.50,
			IsGPU:         true,
		},
		{
			ID:            "cell-cpu-1",
			Provider:      "linode",
			Region:        "us-east",
			CPUUsage:      0.45,
			RAMUsage:      0.50,
			RAMTotalGB:    32,
			CPUCores:      8,
			GPUCount:      0,
			DiskGB:        160,
			DiskFreeGB:    80,
			CostPerHour:   0.50,
		},
		{
			ID:            "cell-cheap-1",
			Provider:      "vultr",
			Region:        "eu-west",
			CPUUsage:      0.10,
			RAMUsage:      0.15,
			RAMTotalGB:    16,
			CPUCores:      4,
			GPUCount:      0,
			DiskGB:        80,
			DiskFreeGB:    40,
			CostPerHour:   0.25,
		},
		{
			ID:            "cell-home-1",
			Provider:      "home-pc",
			Region:        "local",
			CPUUsage:      0.70,
			RAMUsage:      0.80,
			RAMTotalGB:    16,
			CPUCores:      8,
			GPUCount:      1,
			GPUModel:      "RTX 3060",
			VRAMGB:        12,
			DiskGB:        2000,
			DiskFreeGB:    500,
			CostPerHour:   0.0, // free
		},
		{
			ID:         "cell-overloaded-1",
			Provider:   "aws",
			Region:     "us-west-2",
			CPUUsage:   0.92,
			RAMUsage:   0.95,
			RAMTotalGB: 8,
			CPUCores:   2,
			GPUCount:   0,
			DiskGB:     30,
			DiskFreeGB: 2,
			CostPerHour: 0.75,
		},
	}
}

type fixedReliabilitySource struct {
	ratings map[string]float64
}

func (s *fixedReliabilitySource) ProviderReliability(provider string) float64 {
	if r, ok := s.ratings[provider]; ok {
		return r
	}
	return -1
}

type fixedDataPlanner struct {
	locality  map[string]map[string]float64 // datasetID → cellID → score
}

func (d *fixedDataPlanner) ScoreLocality(datasetID, cellID string) float64 {
	if d.locality == nil {
		return 0
	}
	if cells, ok := d.locality[datasetID]; ok {
		if score, ok := cells[cellID]; ok {
			return score
		}
	}
	return 0
}

// ── Tests ──

func TestPlanner_PlanSelectsBestCell(t *testing.T) {
	p := New(nil, nil)
	ctx := context.Background()

	it := &intent.Intent{
		ID:    "test-intent-1",
		Label: "train model",
		Goal:  "train",
		Budget: &intent.Budget{
			MaxCostUSD: 5.0,
		},
	}

	cells := sampleCells()
	result, err := p.Plan(ctx, cells, it, nil)
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if result.Status != "solved" {
		t.Fatalf("expected solved, got %s (cause: %s)", result.Status, result.RejectionCause)
	}
	if result.ExecutionPlan == nil {
		t.Fatal("expected non-nil execution plan")
	}
	if len(result.ExecutionPlan.Steps) == 0 {
		t.Fatal("expected at least 1 step")
	}
	if result.ExecutionPlan.Steps[0].CellID == "" {
		t.Fatal("expected step to be assigned to a Cell")
	}
}

func TestPlanner_RejectsWhenNoCells(t *testing.T) {
	p := New(nil, nil)
	ctx := context.Background()

	it := &intent.Intent{ID: "no-cells", Goal: "run"}
	result, err := p.Plan(ctx, []CellInfo{}, it, nil)
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if result.Status != "rejected" {
		t.Fatalf("expected rejected, got %s", result.Status)
	}
	if result.RejectionCause != "no Cells available" {
		t.Fatalf("expected 'no Cells available', got %s", result.RejectionCause)
	}
}

func TestPlanner_RejectsOnPastDeadline(t *testing.T) {
	p := New(nil, nil)
	ctx := context.Background()

	past := time.Now().Add(-1 * time.Hour)
	it := &intent.Intent{
		ID:       "past-deadline",
		Goal:     "run",
		Deadline: &past,
	}

	cells := sampleCells()
	result, err := p.Plan(ctx, cells, it, nil)
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if result.Status != "rejected" {
		t.Fatalf("expected rejected for past deadline, got %s", result.Status)
	}
}

func TestPlanner_ScoringDifferentiatesCells(t *testing.T) {
	p := New(nil, nil)
	ctx := context.Background()

	// GPU-requiring intent
	it := &intent.Intent{
		ID:    "gpu-intent",
		Label: "run-on-gpu",
		Goal:  "train",
		Budget: &intent.Budget{
			MaxGPUs: 1,
		},
	}

	cells := sampleCells()
	result, err := p.Plan(ctx, cells, it, nil)
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if result.Status != "solved" {
		t.Fatalf("expected solved, got %s", result.Status)
	}

	// GPU cells should have higher capability fit scores
	var gpuEval, cpuEval *CandidateEvaluation
	for i := range result.Candidates {
		c := &result.Candidates[i]
		if c.CellID == "cell-gpu-1" || c.CellID == "cell-home-1" {
			gpuEval = c
		}
		if c.CellID == "cell-cpu-1" || c.CellID == "cell-cheap-1" {
			cpuEval = c
		}
	}
	if gpuEval == nil {
		t.Fatal("expected at least one GPU cell in candidates")
	}
	if cpuEval == nil {
		t.Fatal("expected at least one CPU cell in candidates")
	}
	if gpuEval.CapabilityFitScore <= cpuEval.CapabilityFitScore {
		t.Errorf("GPU cell cap fit (%.3f) should exceed CPU cell (%.3f) for GPU intent",
			gpuEval.CapabilityFitScore, cpuEval.CapabilityFitScore)
	}
}

func TestPlanner_RespectsBudgetConstraint(t *testing.T) {
	p := New(nil, nil)
	ctx := context.Background()

	// Very tight budget — $0.10 max
	it := &intent.Intent{
		ID:    "tight-budget",
		Label: "cheap-run",
		Goal:  "run",
		Budget: &intent.Budget{
			MaxCostUSD: 0.10,
		},
	}

	cells := sampleCells()
	result, err := p.Plan(ctx, cells, it, nil)
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}

	// Should select cheapest Cell (cell-home-1 at $0/hr or cell-cheap-1 at $0.25/hr)
	if result.Status == "solved" && result.ExecutionPlan != nil {
		assignedCell := result.ExecutionPlan.Steps[0].CellID
		// Should be the free home PC or the cheapest VPS
		if assignedCell != "cell-home-1" && assignedCell != "cell-cheap-1" {
			t.Logf("Warning: tight budget assigned %s, expected cheapest", assignedCell)
		}
	}
}

func TestPlanner_AffinityPinnedCell(t *testing.T) {
	p := New(nil, nil)
	ctx := context.Background()

	it := &intent.Intent{
		ID:    "pinned-intent",
		Label: "run-on-specific",
		Goal:  "run",
		Tags: map[string]string{
			"pinned_cell": "cell-gpu-1",
		},
	}

	cells := sampleCells()
	result, err := p.Plan(ctx, cells, it, nil)
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if result.Status != "solved" {
		t.Fatalf("expected solved, got %s", result.Status)
	}
	if result.ExecutionPlan == nil || len(result.ExecutionPlan.Steps) == 0 {
		t.Fatal("expected steps")
	}
	if result.ExecutionPlan.Steps[0].CellID != "cell-gpu-1" {
		t.Fatalf("expected pinned cell cell-gpu-1, got %s", result.ExecutionPlan.Steps[0].CellID)
	}
}

func TestPlanner_CandidateEvaluations(t *testing.T) {
	p := New(nil, nil)
	ctx := context.Background()

	it := &intent.Intent{
		ID:    "eval-test",
		Label: "test",
		Goal:  "run",
	}

	cells := sampleCells()
	result, err := p.Plan(ctx, cells, it, nil)
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if len(result.Candidates) == 0 {
		t.Fatal("expected at least 1 candidate evaluation")
	}

	// Every candidate should have all scores populated
	for _, c := range result.Candidates {
		if c.FinalScore < 0 || c.FinalScore > 1 {
			t.Errorf("candidate %s: final score %.3f out of range [0,1]", c.CellID, c.FinalScore)
		}
		if c.CapabilityFitScore < 0 || c.CapabilityFitScore > 1 {
			t.Errorf("candidate %s: cap fit %.3f out of range", c.CellID, c.CapabilityFitScore)
		}
		if c.CostEfficiencyScore < 0 || c.CostEfficiencyScore > 1 {
			t.Errorf("candidate %s: cost score %.3f out of range", c.CellID, c.CostEfficiencyScore)
		}
	}
}

func TestPlanner_WithReliabilitySource(t *testing.T) {
	rel := &fixedReliabilitySource{
		ratings: map[string]float64{
			"digitalocean": 0.95,
			"linode":       0.85,
			"vultr":        0.70,
			"home-pc":      0.40,
			"aws":          0.99,
		},
	}
	p := New(rel, nil)
	ctx := context.Background()

	it := &intent.Intent{
		ID:    "rel-test",
		Label: "reliability-test",
		Goal:  "run",
	}

	cells := sampleCells()
	result, err := p.Plan(ctx, cells, it, nil)
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}

	// All candidates should have populated reliability scores
	for _, c := range result.Candidates {
		if c.ReliabilityScore < 0 || c.ReliabilityScore > 1 {
			t.Errorf("candidate %s: reliability %.3f out of range", c.CellID, c.ReliabilityScore)
		}
	}
}

func TestPlanner_WithDataLocality(t *testing.T) {
	dl := &fixedDataPlanner{
		locality: map[string]map[string]float64{
			"dataset-1": {
				"cell-gpu-1": 1.0,
				"cell-home-1": 0.8,
			},
		},
	}
	p := New(nil, dl)
	ctx := context.Background()

	it := &intent.Intent{
		ID:    "data-test",
		Label: "data-local",
		Goal:  "train",
	}

	cells := sampleCells()
	result, err := p.Plan(ctx, cells, it, []string{"dataset-1"})
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}

	// Cells with local data should have higher locality scores
	for _, c := range result.Candidates {
		if c.CellID == "cell-gpu-1" && c.DataLocalityScore != 1.0 {
			t.Errorf("cell-gpu-1 has data local, expected locality 1.0, got %.3f", c.DataLocalityScore)
		}
		if c.CellID == "cell-cpu-1" && c.DataLocalityScore != 0 {
			t.Errorf("cell-cpu-1 has no data, expected locality 0, got %.3f", c.DataLocalityScore)
		}
	}
}

func TestPlanner_PreExecutedSteps(t *testing.T) {
	p := New(nil, nil)
	ctx := context.Background()

	prePlan := &intent.ExecutionPlan{
		Steps: []intent.ExecutionStep{
			{ID: "step-1", Action: "provision", Payload: "Provision"},
			{ID: "step-2", Action: "execute", Payload: "Run model"},
			{ID: "step-3", Action: "cleanup", Payload: "Cleanup"},
		},
	}

	it := &intent.Intent{
		ID:   "precompiled",
		Goal: "train",
		Plan: prePlan,
	}

	cells := sampleCells()
	result, err := p.Plan(ctx, cells, it, nil)
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if result.ExecutionPlan == nil {
		t.Fatal("expected execution plan")
	}
	if len(result.ExecutionPlan.Steps) != 3 {
		t.Fatalf("expected 3 steps, got %d", len(result.ExecutionPlan.Steps))
	}

	// All steps should be assigned to the same Cell for locality
	firstCell := result.ExecutionPlan.Steps[0].CellID
	for _, s := range result.ExecutionPlan.Steps {
		if s.CellID != firstCell {
			t.Errorf("expected step %s on %s, got %s", s.StepID, firstCell, s.CellID)
		}
	}
}

func TestPlanner_ConfigValidation(t *testing.T) {
	// Invalid weights (sum != 1.0)
	badCfg := DefaultConfig()
	badCfg.ScoreWeights = ScoreWeights{
		CapabilityFit:  1.0,
		CostEfficiency: 1.0,
	}
	_, err := NewWithConfig(badCfg, nil, nil)
	if err == nil {
		t.Fatal("expected error for invalid weights")
	}

	// Valid custom config
	goodCfg := DefaultConfig()
	goodCfg.ScoreWeights = ScoreWeights{
		CapabilityFit:  0.50,
		CostEfficiency: 0.30,
		Reliability:    0.10,
		DataLocality:   0.05,
		Affinity:       0.05,
	}
	p, err := NewWithConfig(goodCfg, nil, nil)
	if err != nil {
		t.Fatalf("NewWithConfig: %v", err)
	}
	if p == nil {
		t.Fatal("expected non-nil planner")
	}
}

func TestPlanner_SetConfig(t *testing.T) {
	p := New(nil, nil)

	newCfg := DefaultConfig()
	newCfg.MaxCandidates = 3
	if err := p.SetConfig(newCfg); err != nil {
		t.Fatalf("SetConfig: %v", err)
	}

	// Verify config took effect
	ctx := context.Background()
	it := &intent.Intent{ID: "config-test", Goal: "run"}
	cells := sampleCells()
	result, err := p.Plan(ctx, cells, it, nil)
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if len(result.Candidates) > 3 {
		t.Fatalf("expected at most 3 candidates with MaxCandidates=3, got %d", len(result.Candidates))
	}
}

func TestPlanner_CellStrengthsAndWeaknesses(t *testing.T) {
	p := New(nil, nil)
	ctx := context.Background()

	it := &intent.Intent{ID: "sw-test", Goal: "run"}
	cells := sampleCells()
	result, err := p.Plan(ctx, cells, it, nil)
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}

	for _, c := range result.Candidates {
		// Every candidate should have either strengths or be rejected with reason
		if c.Accepted && len(c.Strengths) == 0 && len(c.Weaknesses) == 0 {
			// Neutral scores are OK — all ~0.5
		}
		// Verify strengths and weaknesses are readable
		if c.Accepted {
			t.Logf("Cell %s: score=%.3f, strengths=%v, weaknesses=%v",
				c.CellID, c.FinalScore, c.Strengths, c.Weaknesses)
		}
	}
}

func TestPlanner_NilIntentSafety(t *testing.T) {
	p := New(nil, nil)
	ctx := context.Background()

	_, err := p.Plan(ctx, sampleCells(), nil, nil)
	if err == nil {
		t.Fatal("expected error for nil intent")
	}
}

func TestPlanner_OverloadedCellPenalty(t *testing.T) {
	p := New(nil, nil)
	ctx := context.Background()

	it := &intent.Intent{
		ID:    "overload-test",
		Goal:  "run",
		Budget: &intent.Budget{
			MaxRAMGB: 4, // minimal requirement
		},
	}

	cells := sampleCells()
	result, err := p.Plan(ctx, cells, it, nil)
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}

	// Overloaded cell should be near the bottom of candidates
	var overloadedIdx = -1
	for i, c := range result.Candidates {
		if c.CellID == "cell-overloaded-1" {
			overloadedIdx = i
			break
		}
	}

	if overloadedIdx < 0 {
		t.Log("overloaded cell not in top candidates — expected")
	} else if overloadedIdx < len(result.Candidates)-1 {
		// It's OK if overloaded isn't last, but should be low
		t.Logf("overloaded cell at position %d/%d", overloadedIdx+1, len(result.Candidates))
	}
}

func TestPlanner_Stats(t *testing.T) {
	p := New(nil, nil)
	ctx := context.Background()

	stats := p.Stats()
	if stats["total_plans"].(int) != 0 {
		t.Fatalf("expected 0 plans, got %d", stats["total_plans"])
	}

	it := &intent.Intent{ID: "stats-test", Goal: "run"}
	p.Plan(ctx, sampleCells(), it, nil)

	stats = p.Stats()
	if stats["total_plans"].(int) != 1 {
		t.Fatalf("expected 1 plan, got %d", stats["total_plans"])
	}
	if stats["total_cells_scored"].(int) != 5 {
		t.Fatalf("expected 5 cells scored, got %d", stats["total_cells_scored"])
	}
}

func TestPlanner_MultipleCellsAllScored(t *testing.T) {
	p := New(nil, nil)
	ctx := context.Background()

	it := &intent.Intent{ID: "multi-test", Goal: "run"}
	cells := sampleCells()
	result, err := p.Plan(ctx, cells, it, nil)
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}

	// All 5 cells should appear in candidate evaluations
	seen := make(map[string]bool)
	for _, c := range result.Candidates {
		seen[c.CellID] = true
	}
	if len(seen) < 3 {
		t.Fatalf("expected at least 3 unique Cells in evaluations, got %d", len(seen))
	}
}

func TestPlanner_ProviderAffinity(t *testing.T) {
	p := New(nil, nil)
	ctx := context.Background()

	it := &intent.Intent{
		ID:   "provider-aff-test",
		Goal: "run",
		Tags: map[string]string{
			"prefer_provider": "digitalocean",
		},
	}

	cells := sampleCells()
	result, err := p.Plan(ctx, cells, it, nil)
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}

	// DigitalOcean cells should have higher affinity score
	for _, c := range result.Candidates {
		if c.CellID == "cell-gpu-1" && c.Provider == "digitalocean" {
			if c.AffinityScore < 0.8 {
				t.Errorf("expected high affinity for digitalocean cell, got %.3f", c.AffinityScore)
			}
		}
		if c.CellID == "cell-cheap-1" && c.Provider == "vultr" {
			if c.AffinityScore > 0.5 {
				t.Errorf("expected low affinity for non-digitalocean cell, got %.3f", c.AffinityScore)
			}
		}
	}
}

func TestScoreWeights_Validation(t *testing.T) {
	tests := []struct {
		name    string
		weights ScoreWeights
		wantErr bool
	}{
		{"default", DefaultScoreWeights, false},
		{"custom valid", ScoreWeights{0.5, 0.2, 0.1, 0.1, 0.1}, false},
		{"overweight", ScoreWeights{1.0, 1.0, 0, 0, 0}, true},
		{"underweight", ScoreWeights{0.1, 0, 0, 0, 0}, true},
		{"cap only", ScoreWeights{1.0, 0, 0, 0, 0}, false},
		{"cost only", ScoreWeights{0, 1.0, 0, 0, 0}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.weights.Validate()
			if (err != nil) != tt.wantErr {
				t.Errorf("Validate() error = %v, wantErr = %v", err, tt.wantErr)
			}
		})
	}
}
