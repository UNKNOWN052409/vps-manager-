package scheduler

import (
	"testing"
)

func TestDefaultWeights(t *testing.T) {
	w := DefaultWeights()
	if w.CPU != 0.25 {
		t.Fatalf("expected CPU weight 0.25, got %.2f", w.CPU)
	}
}

func TestNewScorer(t *testing.T) {
	s := NewScorer()
	if s == nil {
		t.Fatal("NewScorer returned nil")
	}
	if s.weights.CPU != 0.25 {
		t.Fatalf("expected default CPU weight 0.25, got %.2f", s.weights.CPU)
	}
}

func TestScorer_Score_ZeroForDead(t *testing.T) {
	s := NewScorer()
	node := NodeSnapshot{ID: "dead-node"}
	score := s.Score(node)
	if score != 0.0 {
		t.Fatalf("expected score 0 for dead node, got %.4f", score)
	}
}

func TestScorer_Score_PositiveForAlive(t *testing.T) {
	s := NewScorer()
	node := NodeSnapshot{
		ID: "alive-node", CPUAvailable: 0.8, RAMAvailable: 0.7,
		DiskAvailable: 0.6, Alive: true, UptimeHours: 100,
		ProviderScore: 0.9, CostPerHour: 0.05,
	}
	score := s.Score(node)
	if score <= 0 || score > 1.0 {
		t.Fatalf("expected score in (0, 1], got %.4f", score)
	}
}

func TestScorer_Score_HigherForBetterNode(t *testing.T) {
	s := NewScorer()
	goodNode := NodeSnapshot{
		ID: "good", CPUAvailable: 0.95, RAMAvailable: 0.9,
		DiskAvailable: 0.85, Alive: true, UptimeHours: 9999,
		ProviderScore: 1.0, CostPerHour: 0.01, CacheKeys: 10,
		PredictedLoad: 0.1,
	}
	badNode := NodeSnapshot{
		ID: "bad", CPUAvailable: 0.1, RAMAvailable: 0.05,
		DiskAvailable: 0.01, Alive: true, UptimeHours: 0.1,
		ProviderScore: 0.1, CostPerHour: 1.0, CacheKeys: 0,
		PredictedLoad: 0.95,
	}
	if s.Score(goodNode) <= s.Score(badNode) {
		t.Fatalf("expected good node to outscore bad node")
	}
}

func TestScorer_RecordObservation(t *testing.T) {
	s := NewScorer()
	s.RecordObservation("node-1", true, 10.0)
	rel := s.ReliabilityScore("node-1")
	if rel <= 0 {
		t.Fatalf("expected positive reliability after observation, got %.4f", rel)
	}
}

func TestScorer_RecordObservation_Failure(t *testing.T) {
	s := NewScorer()
	s.RecordObservation("node-1", true, 10.0)
	s.RecordObservation("node-1", false, 0.0)
	rel := s.ReliabilityScore("node-1")
	if rel >= 1.0 {
		t.Fatalf("expected degraded reliability after failure, got %.4f", rel)
	}
}

func TestScorer_SetWeights(t *testing.T) {
	s := NewScorer()
	s.SetWeights(ScoreWeights{CPU: 0.5, RAM: 0.3, Disk: 0.1, Latency: 0.05, Network: 0.05})
	if s.weights.CPU != 0.5 {
		t.Fatalf("expected CPU weight 0.5, got %.2f", s.weights.CPU)
	}
	if s.Weights().CPU != 0.5 {
		t.Fatalf("Weights() returned wrong CPU")
	}
}

func TestDimensionScores(t *testing.T) {
	tests := []struct {
		name string
		fn   func(n NodeSnapshot) float64
		node NodeSnapshot
		min  float64
		max  float64
	}{
		{"cpuScore", cpuScore, NodeSnapshot{CPUAvailable: 0.5}, 0, 1},
		{"ramScore", ramScore, NodeSnapshot{RAMAvailable: 0.5}, 0, 1},
		{"diskScore", diskScore, NodeSnapshot{DiskAvailable: 0.5}, 0, 1},
		{"latencyScore", latencyScore, NodeSnapshot{LatencyMs: 10}, 0.5, 1},
		{"networkScore", networkScore, NodeSnapshot{BandwidthMbps: 500}, 0, 1},
		{"providerScore", providerScore, NodeSnapshot{ProviderScore: 0.9}, 0.5, 1},
		{"costScore", costScore, NodeSnapshot{CostPerHour: 0.05}, 0.5, 1},
		{"cacheScore", cacheScore, NodeSnapshot{CacheKeys: 3}, 0, 1},
		{"predictedLoadScore", predictedLoadScore, NodeSnapshot{PredictedLoad: 0.3}, 0.5, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			score := tt.fn(tt.node)
			if score < tt.min || score > tt.max {
				t.Fatalf("score %.4f not in [%.2f, %.2f]", score, tt.min, tt.max)
			}
		})
	}
}

func TestReliabilityScore_NoObservations(t *testing.T) {
	s := NewScorer()
	rel := s.ReliabilityScore("unknown-node")
	if rel != 0.5 {
		t.Fatalf("expected default 0.5, got %.4f", rel)
	}
}

func TestRank(t *testing.T) {
	s := NewScorer()
	nodes := []NodeSnapshot{
		{ID: "a", Alive: true, CPUAvailable: 0.9, RAMAvailable: 0.9, UptimeHours: 100},
		{ID: "b", Alive: true, CPUAvailable: 0.5, RAMAvailable: 0.5, UptimeHours: 50},
		{ID: "c", Alive: true, CPUAvailable: 0.1, RAMAvailable: 0.1, UptimeHours: 1},
	}
	ranked := s.Rank(nodes)
	if len(ranked) != 3 || ranked[0].NodeID != "a" {
		t.Fatalf("expected 'a' first, got %s (len=%d)", ranked[0].NodeID, len(ranked))
	}
}

func TestRank_Empty(t *testing.T) {
	s := NewScorer()
	if len(s.Rank(nil)) != 0 {
		t.Fatal("expected empty result")
	}
}

func TestScoreWithTrace(t *testing.T) {
	s := NewScorer()
	node := NodeSnapshot{
		ID: "test", Alive: true, CPUAvailable: 0.9, RAMAvailable: 0.8,
		UptimeHours: 100, ProviderScore: 1.0,
	}
	score, traces := s.ScoreWithTrace(node)
	if score <= 0 {
		t.Fatalf("expected positive score, got %.4f", score)
	}
	if len(traces) == 0 {
		t.Fatal("expected non-empty traces")
	}
	hasCPU := false
	for _, tr := range traces {
		if tr.Dimension == "cpu" {
			hasCPU = true
			if tr.Reason == "" {
				t.Fatal("expected non-empty reason for cpu")
			}
		}
	}
	if !hasCPU {
		t.Fatal("expected cpu in traces")
	}
}

func TestScoreWithTrace_Dead(t *testing.T) {
	s := NewScorer()
	node := NodeSnapshot{ID: "dead"}
	score, traces := s.ScoreWithTrace(node)
	if score != 0 {
		t.Fatalf("expected 0 for dead node, got %.4f", score)
	}
	if len(traces) != 1 || traces[0].Reason != "node is not alive" {
		t.Fatalf("expected dead trace, got %+v", traces)
	}
}

func TestBreakdown_WithReasons(t *testing.T) {
	s := NewScorer()
	node := NodeSnapshot{ID: "b1", Alive: true, CPUAvailable: 0.5, RAMAvailable: 0.5, UptimeHours: 10}
	b := s.Breakdown(node)
	if _, ok := b["cpu"]; !ok {
		t.Fatal("expected cpu in breakdown")
	}
	if _, ok := b["cpu_reason"]; !ok {
		t.Fatal("expected cpu_reason in breakdown")
	}
	if b["composite"].(float64) <= 0 {
		t.Fatal("expected positive composite")
	}
}

func TestBest(t *testing.T) {
	s := NewScorer()
	nodes := []NodeSnapshot{
		{ID: "low", Alive: true, CPUAvailable: 0.1},
		{ID: "high", Alive: true, CPUAvailable: 0.9, RAMAvailable: 0.9, UptimeHours: 100},
	}
	best := s.Best(nodes)
	if best == nil || best.NodeID != "high" {
		t.Fatalf("expected 'high', got %v", best)
	}
}

func TestBest_Empty(t *testing.T) {
	s := NewScorer()
	if s.Best(nil) != nil {
		t.Fatal("expected nil for empty input")
	}
}

func TestTopN(t *testing.T) {
	s := NewScorer()
	nodes := []NodeSnapshot{
		{ID: "a", Alive: true, CPUAvailable: 0.9, RAMAvailable: 0.9, UptimeHours: 100},
		{ID: "b", Alive: true, CPUAvailable: 0.5, RAMAvailable: 0.5, UptimeHours: 50},
		{ID: "c", Alive: true, CPUAvailable: 0.1, RAMAvailable: 0.1, UptimeHours: 1},
	}
	top2 := s.TopN(nodes, 2)
	if len(top2) != 2 {
		t.Fatalf("expected 2, got %d", len(top2))
	}
}

func TestTopN_Cap(t *testing.T) {
	s := NewScorer()
	nodes := []NodeSnapshot{{ID: "a", Alive: true, CPUAvailable: 0.5, RAMAvailable: 0.5, UptimeHours: 1}}
	top := s.TopN(nodes, 99)
	if len(top) != 1 {
		t.Fatalf("expected 1, got %d", len(top))
	}
}
