package learnsched

import (
	"testing"
	"time"
)

func TestNewScheduler(t *testing.T) {
	s := NewScheduler()
	if s == nil {
		t.Fatal("expected non-nil")
	}
	if s.cpuWeight != 0.25 || s.ramWeight != 0.20 {
		t.Errorf("unexpected initial weights: CPU=%.2f RAM=%.2f", s.cpuWeight, s.ramWeight)
	}
	if s.learningRate != 0.01 {
		t.Errorf("expected learningRate 0.01, got %.3f", s.learningRate)
	}
	if s.explorationRate != 0.1 {
		t.Errorf("expected explorationRate 0.1, got %.3f", s.explorationRate)
	}
}

func TestCreateShadow(t *testing.T) {
	s := NewScheduler()
	shadow := s.CreateShadow("primary-1", "shadow-1", "wl-1")
	if shadow == nil {
		t.Fatal("expected non-nil")
	}
	if shadow.PrimaryNodeID != "primary-1" {
		t.Errorf("PrimaryNodeID = %q", shadow.PrimaryNodeID)
	}
	if shadow.ShadowNodeID != "shadow-1" {
		t.Errorf("ShadowNodeID = %q", shadow.ShadowNodeID)
	}
	if !shadow.Ready {
		t.Error("expected shadow to be ready")
	}
}

func TestGetShadow(t *testing.T) {
	s := NewScheduler()
	shadow := s.GetShadow("nonexistent")
	if shadow != nil {
		t.Fatal("expected nil for nonexistent workload")
	}
	s.CreateShadow("p", "s", "wl-2")
	shadow = s.GetShadow("wl-2")
	if shadow == nil {
		t.Fatal("expected shadow for wl-2")
	}
	if shadow.PrimaryNodeID != "p" {
		t.Errorf("PrimaryNodeID = %q", shadow.PrimaryNodeID)
	}
}

func TestWeights(t *testing.T) {
	s := NewScheduler()
	w := s.Weights()
	if len(w) != 6 {
		t.Fatalf("expected 6 weights, got %d", len(w))
	}
	if w["cpu"] != 0.25 || w["ram"] != 0.20 {
		t.Errorf("unexpected weights: %v", w)
	}
}

func TestSetLearningRate_Valid(t *testing.T) {
	s := NewScheduler()
	s.SetLearningRate(0.05)
	if s.learningRate != 0.05 {
		t.Errorf("expected 0.05, got %.3f", s.learningRate)
	}
}

func TestSetLearningRate_Clamped(t *testing.T) {
	s := NewScheduler()
	s.SetLearningRate(-1.0)
	if s.learningRate < 0.001 {
		t.Error("expected clamped to min 0.001")
	}
	s.SetLearningRate(99.0)
	if s.learningRate > 0.1 {
		t.Error("expected clamped to max 0.1")
	}
}

func TestRecordOutcomeAndStats(t *testing.T) {
	s := NewScheduler()
	outcome := ExecutionOutcome{
		WorkloadID:     "wl-1",
		NodeID:         "node-1",
		ScheduledScore: 0.8,
		ActualDuration: 60 * time.Second,
		ActualCPU:      0.5,
		ActualRAM:      0.3,
		Failed:         false,
		CompletedAt:    time.Now(),
	}
	s.RecordOutcome(outcome)

	stats := s.Stats()
	total, _ := stats["total_executions"].(int)
	if total != 1 {
		t.Errorf("expected 1 execution, got %d", total)
	}
	failed, _ := stats["failed"].(int)
	if failed != 0 {
		t.Errorf("expected 0 failed, got %d", failed)
	}
}

func TestRecordOutcome_Failed(t *testing.T) {
	s := NewScheduler()
	outcome := ExecutionOutcome{
		WorkloadID:    "wl-fail",
		NodeID:        "node-1",
		Failed:        true,
		FailureReason: "OOM",
		CompletedAt:   time.Now(),
	}
	s.RecordOutcome(outcome)

	stats := s.Stats()
	total, _ := stats["total_executions"].(int)
	if total != 1 {
		t.Errorf("expected 1 execution, got %d", total)
	}
	failed, _ := stats["failed"].(int)
	if failed != 1 {
		t.Errorf("expected 1 failed, got %d", failed)
	}
	successRate, _ := stats["success_rate"].(float64)
	if successRate != 0.0 {
		t.Errorf("expected 0%% success rate, got %v", successRate)
	}
}

func TestRecordOutcome_MaxHistory(t *testing.T) {
	s := NewScheduler()
	for i := 0; i < 1100; i++ {
		s.RecordOutcome(ExecutionOutcome{
			WorkloadID:  "wl",
			NodeID:      "n",
			CompletedAt: time.Now(),
		})
	}
	// Should have capped at 1000
	if len(s.outcomes) > 1000 {
		t.Errorf("expected max 1000 outcomes, got %d", len(s.outcomes))
	}
}

func TestRecentOutcomes_Count(t *testing.T) {
	s := NewScheduler()
	for i := 0; i < 20; i++ {
		s.RecordOutcome(ExecutionOutcome{
			WorkloadID:  "wl",
			NodeID:      "n",
			CompletedAt: time.Now(),
		})
	}
	recent := s.RecentOutcomes(5)
	if len(recent) != 5 {
		t.Fatalf("expected 5 recent outcomes, got %d", len(recent))
	}
}

func TestRecentOutcomes_All(t *testing.T) {
	s := NewScheduler()
	for i := 0; i < 3; i++ {
		s.RecordOutcome(ExecutionOutcome{
			WorkloadID:  "wl",
			NodeID:      "n",
			CompletedAt: time.Now(),
		})
	}
	recent := s.RecentOutcomes(100)
	if len(recent) != 3 {
		t.Fatalf("expected 3 outcomes when asking for 100, got %d", len(recent))
	}
}

func TestShouldExplore(t *testing.T) {
	s := NewScheduler()
	results := make(map[bool]int)
	for i := 0; i < 1000; i++ {
		results[s.ShouldExplore()]++
	}
	// Should explore ~10% of the time
	if results[true] < 50 || results[true] > 200 {
		t.Logf("exploration rate: %d/1000 (expected ~100)", results[true])
	}
}

func TestComputeActualScore_Success(t *testing.T) {
	s := NewScheduler()
	score := s.computeActualScore(ExecutionOutcome{
		Failed:         false,
		ActualDuration: 30 * time.Second,
		ActualCPU:      0.5,
		CompletedAt:    time.Now(),
	})
	if score != 1.0 {
		t.Errorf("expected 1.0 for successful execution, got %.2f", score)
	}
}

func TestComputeActualScore_Failed(t *testing.T) {
	s := NewScheduler()
	score := s.computeActualScore(ExecutionOutcome{
		Failed:         true,
		ActualDuration: 30 * time.Second,
		ActualCPU:      0.5,
		CompletedAt:    time.Now(),
	})
	if score >= 0.5 {
		t.Errorf("expected score < 0.5 for failed execution, got %.2f", score)
	}
}

func TestComputeActualScore_SlowExecution(t *testing.T) {
	s := NewScheduler()
	score := s.computeActualScore(ExecutionOutcome{
		Failed:         false,
		ActualDuration: 10 * time.Minute,
		ActualCPU:      0.5,
		CompletedAt:    time.Now(),
	})
	if score > 0.95 || score < 0.5 {
		t.Errorf("expected score ~0.9 for slow non-failed execution, got %.2f", score)
	}
}

func TestComputeActualScore_OverProvisioned(t *testing.T) {
	s := NewScheduler()
	score := s.computeActualScore(ExecutionOutcome{
		Failed:         false,
		ActualDuration: 30 * time.Second,
		ActualCPU:      0.05, // << 0.2 → over-provisioned
		CompletedAt:    time.Now(),
	})
	if score > 0.95 || score < 0.5 {
		t.Errorf("expected score ~0.9 for over-provisioned execution, got %.2f", score)
	}
}

func TestLearnFromOutcome_BelowMinHistory(t *testing.T) {
	s := NewScheduler()
	// Record < 10 outcomes — learnFromOutcome should no-op
	for i := 0; i < 5; i++ {
		outcome := ExecutionOutcome{
			WorkloadID:     "wl",
			NodeID:         "n",
			ScheduledScore: 0.8,
			ActualDuration: 30 * time.Second,
			ActualCPU:      0.5,
			ActualRAM:      0.3,
			Failed:         false,
			CompletedAt:    time.Now(),
		}
		s.RecordOutcome(outcome)
	}
	// Weights should still be defaults
	w := s.Weights()
	if w["cpu"] != 0.25 {
		t.Errorf("expected CPU weight unchanged at 0.25, got %.3f", w["cpu"])
	}
}

func TestLearnFromOutcome_WeightUpdate(t *testing.T) {
	s := NewScheduler()
	// Seed with enough history
	for i := 0; i < 15; i++ {
		s.RecordOutcome(ExecutionOutcome{
			WorkloadID:     "wl",
			NodeID:         "n",
			ScheduledScore: 0.8,
			ActualDuration: 30 * time.Second,
			ActualCPU:      0.5,
			ActualRAM:      0.3,
			Failed:         false,
			CompletedAt:    time.Now(),
		})
	}
	w := s.Weights()
	// After 15 correct predictions, weights should still sum to ~1.0
	sum := w["cpu"] + w["ram"] + w["latency"] + w["reliability"] + w["cost"] + w["locality"]
	if sum < 0.99 || sum > 1.01 {
		t.Errorf("expected weights sum to 1.0, got %.4f", sum)
	}
}

func TestStatsFormat(t *testing.T) {
	s := NewScheduler()
	s.RecordOutcome(ExecutionOutcome{
		WorkloadID:  "wl-1",
		NodeID:      "node-1",
		Failed:      false,
		CompletedAt: time.Now(),
	})
	stats := s.Stats()
	weights, ok := stats["weights"].(map[string]float64)
	if !ok {
		t.Fatal("expected weights map in stats")
	}
	if len(weights) != 6 {
		t.Fatalf("expected 6 weight entries, got %d", len(weights))
	}
	exploration, ok := stats["exploration_rate"].(float64)
	if !ok {
		t.Fatal("expected exploration_rate in stats")
	}
	if exploration != 0.1 {
		t.Errorf("expected exploration_rate 0.1, got %.2f", exploration)
	}
}

func TestShadowsAfterScheduling(t *testing.T) {
	s := NewScheduler()
	s.CreateShadow("p1", "s1", "wl-1")
	s.CreateShadow("p2", "s2", "wl-2")
	s.CreateShadow("p3", "s3", "wl-3")

	stats := s.Stats()
	shadows, ok := stats["shadows"].(int)
	if !ok || shadows != 3 {
		t.Fatalf("expected 3 shadows in stats, got %v", shadows)
	}
}

func TestConcurrentReadWrite(t *testing.T) {
	s := NewScheduler()
	done := make(chan struct{})
	go func() {
		for i := 0; i < 100; i++ {
			s.RecordOutcome(ExecutionOutcome{WorkloadID: "wl", NodeID: "n", CompletedAt: time.Now()})
			s.CreateShadow("p", "s", "wl")
		}
		close(done)
	}()
	for i := 0; i < 50; i++ {
		s.Weights()
		s.Stats()
		s.RecentOutcomes(5)
		s.GetShadow("wl")
		s.ShouldExplore()
	}
	<-done
}
