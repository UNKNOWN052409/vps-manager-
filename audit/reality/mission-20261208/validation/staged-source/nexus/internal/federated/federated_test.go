package federated

import (
	"testing"
	"time"
)

func TestNewEngine(t *testing.T) {
	e := NewEngine("cluster-test", "default")
	if e == nil {
		t.Fatal("expected engine to be non-nil")
	}
	// Should have 1 self peer for single-node operation
	if len(e.ListPeers()) != 1 {
		t.Fatalf("expected 1 self peer, got %d", len(e.ListPeers()))
	}
}

func TestEngine_AddPeer(t *testing.T) {
	e := NewEngine("cluster-a", "default")
	e.AddPeer("peer-1", "http://10.0.0.1:9092", "", "default", 1.0)

	peers := e.ListPeers()
	// 1 self + 1 added = 2
	if len(peers) != 2 {
		t.Fatalf("expected 2 peers (self + peer-1), got %d", len(peers))
	}
}

func TestEngine_RemovePeer(t *testing.T) {
	e := NewEngine("cluster-a", "default")
	e.AddPeer("peer-1", "", "", "default", 1.0)
	e.RemovePeer("peer-1")
	// Should only have self peer left
	if len(e.ListPeers()) != 1 {
		t.Fatalf("expected 1 peer (self) after removal, got %d", len(e.ListPeers()))
	}
}

func TestEngine_ListPeers(t *testing.T) {
	e := NewEngine("cluster-a", "default")
	e.AddPeer("peer-1", "", "", "default", 0.5)
	e.AddPeer("peer-2", "", "", "default", 1.0)

	peers := e.ListPeers()
	// 1 self + 2 added = 3
	if len(peers) != 3 {
		t.Fatalf("expected 3 peers (self + peer-1 + peer-2), got %d", len(peers))
	}
}

func TestEngine_Stats(t *testing.T) {
	e := NewEngine("cluster-test", "default")
	e.AddPeer("peer-1", "", "", "default", 1.0)

	stats := e.Stats()
	if stats == nil {
		t.Fatal("expected stats to be non-nil")
	}
}

func TestEngine_UpdateSnapshot(t *testing.T) {
	e := NewEngine("cluster-test", "default")
	e.UpdateSnapshot(
		map[string]float64{"latency": 0.4, "cost": 0.3},
		[]FailurePattern{},
		map[string]float64{"cpu": 0.5},
		&PlacementStats{TotalPlacements: 50, AvgScore: 0.88},
		100, 0.95, 250,
	)

	snap := e.GetSnapshot()
	if snap == nil {
		t.Fatal("expected snapshot to be non-nil")
	}
	if snap.TotalExecutions != 100 {
		t.Fatalf("expected 100 executions, got %d", snap.TotalExecutions)
	}
	if snap.SuccessRate != 0.95 {
		t.Fatalf("expected 0.95 success rate, got %.2f", snap.SuccessRate)
	}
}

func TestEngine_GetSnapshot(t *testing.T) {
	e := NewEngine("cluster-test", "default")
	snap := e.GetSnapshot()
	if snap != nil {
		t.Fatal("expected nil snapshot before first UpdateSnapshot")
	}
}

func TestEngine_GlobalModel(t *testing.T) {
	e := NewEngine("cluster-test", "default")
	gm := e.GlobalModel()
	if gm == nil {
		t.Fatal("expected global model to be non-nil")
	}
}

func TestEngine_LatestRound(t *testing.T) {
	e := NewEngine("cluster-test", "default")
	round := e.LatestRound()
	if round != 0 {
		t.Fatalf("expected round 0, got %d", round)
	}
}

func TestModelSnapshot_Timestamp(t *testing.T) {
	snap := &ModelSnapshot{
		ClusterID:   "cluster-test",
		GeneratedAt: time.Now(),
		SequenceNum: 1,
	}
	if snap.GeneratedAt.IsZero() {
		t.Fatal("expected GeneratedAt to be set")
	}
	if snap.SequenceNum != 1 {
		t.Fatalf("expected sequence 1, got %d", snap.SequenceNum)
	}
}

func TestModelSnapshot_Weights(t *testing.T) {
	snap := &ModelSnapshot{
		ClusterID: "cluster-test",
		SchedWeights: map[string]float64{
			"latency":     0.4,
			"cost":        0.3,
			"reliability": 0.2,
			"bandwidth":   0.1,
		},
	}
	if len(snap.SchedWeights) != 4 {
		t.Fatalf("expected 4 weights, got %d", len(snap.SchedWeights))
	}
}

func TestPeerStructure(t *testing.T) {
	p := &Peer{
		ID:       "peer-x",
		Address:  "http://192.168.1.1:9092",
		Weight:   0.9,
		Group:    "prod",
		LastSeen: time.Now(),
		Healthy:  true,
	}
	if !p.Healthy {
		t.Fatal("expected healthy peer")
	}
}

func TestPlacementStats(t *testing.T) {
	ps := &PlacementStats{
		TotalPlacements: 100,
		ByProvider:      map[string]int{"do": 40, "aws": 30, "gcp": 30},
		AvgScore:        0.85,
		MigrationRate:   0.05,
		AvgCostPerExec:  0.42,
	}
	if ps.TotalPlacements != 100 {
		t.Fatalf("expected 100, got %d", ps.TotalPlacements)
	}
	if ps.AvgScore != 0.85 {
		t.Fatalf("expected 0.85, got %.2f", ps.AvgScore)
	}
}

func TestFailurePattern(t *testing.T) {
	fp := FailurePattern{
		Pattern:   "oom_at_80pct_ram",
		Frequency: 0.15,
		Severity:  0.7,
		Features:  map[string]string{"node_type": "gpu", "workload": "training"},
	}
	if fp.Pattern != "oom_at_80pct_ram" {
		t.Fatalf("expected oom pattern, got %s", fp.Pattern)
	}
	if fp.Frequency != 0.15 {
		t.Fatalf("expected 0.15 frequency, got %.2f", fp.Frequency)
	}
}

func TestEngine_AddPeerDuplicate(t *testing.T) {
	e := NewEngine("cluster-test", "default")
	e.AddPeer("unique-peer", "", "", "default", 1.0)
	e.AddPeer("unique-peer", "", "", "default", 2.0)

	peers := e.ListPeers()
	// 1 self + 1 added unique = 2
	if len(peers) != 2 {
		t.Fatalf("expected 2 peers (self + unique-peer), got %d", len(peers))
	}
}

func TestEngine_RemoveNonexistentPeer(t *testing.T) {
	e := NewEngine("cluster-test", "default")
	e.RemovePeer("nonexistent")
}

func TestEngine_StatsNilSnapshot(t *testing.T) {
	e := NewEngine("cluster-test", "default")
	stats := e.Stats()
	// Stats should not panic even without a snapshot
	if stats["cluster_id"] != "cluster-test" {
		t.Fatalf("expected cluster-test, got %v", stats["cluster_id"])
	}
}
