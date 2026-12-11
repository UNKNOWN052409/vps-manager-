package knowledgefabric

import (
	"fmt"
	"testing"
)

func TestNewKnowledgeStore(t *testing.T) {
	ks := NewKnowledgeStore()
	if ks == nil {
		t.Fatal("NewKnowledgeStore returned nil")
	}
	if ks.records == nil {
		t.Fatal("expected non-nil records map")
	}
	if ks.maxTotal != 10000 {
		t.Fatalf("expected maxTotal 10000, got %d", ks.maxTotal)
	}
	if ks.Size() != 0 {
		t.Fatalf("expected empty store, got %d", ks.Size())
	}
}

func TestKnowledgeStore_Observe_New(t *testing.T) {
	ks := NewKnowledgeStore()
	rec := ks.Observe(KindProviderBehavior, "core-1", "do", "reliability", 0.95, ConfidenceHigh)

	if rec == nil {
		t.Fatal("Observe returned nil")
	}
	if rec.Kind != KindProviderBehavior {
		t.Fatalf("expected kind provider_behavior, got %s", rec.Kind)
	}
	if rec.Target != "do" {
		t.Fatalf("expected target do, got %s", rec.Target)
	}
	if rec.Value != 0.95 {
		t.Fatalf("expected value 0.95, got %.2f", rec.Value)
	}
	if rec.Confidence != ConfidenceHigh {
		t.Fatalf("expected confidence high, got %d", rec.Confidence)
	}
	if rec.Observations != 1 {
		t.Fatalf("expected 1 observation, got %d", rec.Observations)
	}
}

func TestKnowledgeStore_Observe_Update(t *testing.T) {
	ks := NewKnowledgeStore()
	ks.Observe(KindProviderBehavior, "core-1", "do", "reliability", 0.95, ConfidenceHigh)

	// Update with lower confidence - should EMA slowly
	rec := ks.Observe(KindProviderBehavior, "core-2", "do", "reliability", 0.50, ConfidenceLow)

	if rec.Observations != 2 {
		t.Fatalf("expected 2 observations, got %d", rec.Observations)
	}
	// With ConfidenceHigh existing (3) and ConfidenceLow incoming (1):
	// incoming >= existing? No, 1 >= 3 is false.
	// So alpha = 0.1 / 3 = 0.033
	// Value = 0.033*0.5 + 0.967*0.95 = 0.0165 + 0.9187 = 0.935
	if rec.Value < 0.90 || rec.Value > 0.96 {
		t.Fatalf("expected value ~0.935, got %.4f", rec.Value)
	}
}

func TestKnowledgeStore_Observe_ConfidenceBoost(t *testing.T) {
	ks := NewKnowledgeStore()
	rec := ks.Observe(KindPerformanceProfile, "core-1", "app", "latency", 10.0, ConfidenceLow)

	// Record many observations to trigger confidence boost
	for i := 0; i < 20; i++ {
		rec = ks.Observe(KindPerformanceProfile, "core-1", "app", "latency", 10.0, ConfidenceLow)
	}

	if rec.Observations != 21 {
		t.Fatalf("expected 21 observations, got %d", rec.Observations)
	}
	if rec.Confidence < ConfidenceMedium {
		t.Fatal("expected confidence to be boosted after 20+ observations")
	}

	// 50+ observations should reach verified
	for i := 0; i < 30; i++ {
		rec = ks.Observe(KindPerformanceProfile, "core-1", "app", "latency", 10.0, ConfidenceLow)
	}
	if rec.Confidence != ConfidenceVerified {
		t.Fatalf("expected verified confidence after 50+ observations, got %d", rec.Confidence)
	}
}

func TestKnowledgeStore_Query(t *testing.T) {
	ks := NewKnowledgeStore()
	ks.Observe(KindProviderBehavior, "core-1", "do", "reliability", 0.95, ConfidenceHigh)

	rec := ks.Query(KindProviderBehavior, "do", "reliability")
	if rec == nil {
		t.Fatal("Query returned nil for existing record")
	}
	if rec.Value != 0.95 {
		t.Fatalf("expected value 0.95, got %.2f", rec.Value)
	}

	// Query non-existent
	rec = ks.Query(KindProviderBehavior, "aws", "reliability")
	if rec != nil {
		t.Fatal("expected nil for non-existent record")
	}
}

func TestKnowledgeStore_QueryAll(t *testing.T) {
	ks := NewKnowledgeStore()
	ks.Observe(KindProviderBehavior, "core-1", "do", "reliability", 0.95, ConfidenceHigh)
	ks.Observe(KindProviderBehavior, "core-1", "aws", "reliability", 0.85, ConfidenceMedium)
	ks.Observe(KindFailurePattern, "core-1", "do", "recovery_time", 120.0, ConfidenceMedium)

	// Query all provider behavior records
	results := ks.QueryAll(KindProviderBehavior, "")
	if len(results) != 2 {
		t.Fatalf("expected 2 provider_behavior records, got %d", len(results))
	}

	// Query with specific target
	results = ks.QueryAll(KindProviderBehavior, "do")
	if len(results) != 1 {
		t.Fatalf("expected 1 do record, got %d", len(results))
	}

	// Query non-existent
	results = ks.QueryAll(KindSecurityThreat, "")
	if len(results) != 0 {
		t.Fatalf("expected 0 security records, got %d", len(results))
	}
}

func TestKnowledgeStore_GetSnapshot(t *testing.T) {
	ks := NewKnowledgeStore()
	ks.Observe(KindProviderBehavior, "core-1", "do", "reliability", 0.95, ConfidenceHigh)
	ks.Observe(KindFailurePattern, "core-1", "aws", "recovery_time", 60.0, ConfidenceMedium)

	snapshot := ks.GetSnapshot()
	if len(snapshot) != 2 {
		t.Fatalf("expected 2 records in snapshot, got %d", len(snapshot))
	}
}

func TestKnowledgeStore_MergeFromFederation_LowTrust(t *testing.T) {
	ks := NewKnowledgeStore()
	peerRecords := []*KnowledgeRecord{
		{Kind: KindProviderBehavior, Source: "peer-1", Target: "do", Key: "reliability", Value: 0.10, Confidence: ConfidenceHigh},
	}

	merged := ks.MergeFromFederation(peerRecords, 0.3)
	if merged != 0 {
		t.Fatalf("expected 0 merged (trust too low), got %d", merged)
	}
}

func TestKnowledgeStore_MergeFromFederation_HighTrust(t *testing.T) {
	ks := NewKnowledgeStore()
	peerRecords := []*KnowledgeRecord{
		{Kind: KindProviderBehavior, Source: "peer-1", Target: "do", Key: "reliability", Value: 0.90, Confidence: ConfidenceHigh},
	}

	merged := ks.MergeFromFederation(peerRecords, 0.9)
	if merged != 1 {
		t.Fatalf("expected 1 merged, got %d", merged)
	}

	rec := ks.Query(KindProviderBehavior, "do", "reliability")
	if rec == nil {
		t.Fatal("expected merged record to be observable")
	}
	if rec.Value < 0.85 || rec.Value > 0.95 {
		t.Fatalf("expected value ~0.90, got %.2f", rec.Value)
	}
}

func TestNewEngine(t *testing.T) {
	e := NewEngine("core-1")
	if e == nil {
		t.Fatal("NewEngine returned nil")
	}
	if e.localID != "core-1" {
		t.Fatalf("expected localID core-1, got %s", e.localID)
	}
	if e.PeerCount() != 0 {
		t.Fatalf("expected 0 peers, got %d", e.PeerCount())
	}
}

func TestEngine_Observe(t *testing.T) {
	e := NewEngine("core-1")
	e.Observe(KindProviderBehavior, "do", "reliability", 0.95)

	rec := e.Store().Query(KindProviderBehavior, "do", "reliability")
	if rec == nil {
		t.Fatal("expected record after Engine.Observe")
	}
	if rec.Source != "core-1" {
		t.Fatalf("expected source core-1, got %s", rec.Source)
	}
}

func TestEngine_AddPeer_RemovePeer(t *testing.T) {
	e := NewEngine("core-1")
	e.AddPeer("peer-1", 0.8)
	e.AddPeer("peer-2", 0.5)

	if e.PeerCount() != 2 {
		t.Fatalf("expected 2 peers, got %d", e.PeerCount())
	}

	e.RemovePeer("peer-1")
	if e.PeerCount() != 1 {
		t.Fatalf("expected 1 peer after removal, got %d", e.PeerCount())
	}

	peers := e.GetPeers()
	if len(peers) != 1 {
		t.Fatalf("expected 1 peer from GetPeers, got %d", len(peers))
	}
	if _, ok := peers["peer-2"]; !ok {
		t.Fatal("expected peer-2 to remain")
	}
}

func TestEngine_ExchangeWithPeer(t *testing.T) {
	e := NewEngine("core-1")
	e.AddPeer("peer-1", 0.8)

	e.Observe(KindProviderBehavior, "do", "reliability", 0.95)

	// Set up exchange callback
	e.OnExchange(func(records []*KnowledgeRecord) ([]*KnowledgeRecord, error) {
		// Return some peer knowledge
		return []*KnowledgeRecord{
			{Kind: KindProviderBehavior, Source: "peer-1", Target: "aws", Key: "reliability", Value: 0.85, Confidence: ConfidenceHigh},
		}, nil
	})

	merged, err := e.ExchangeWithPeer("peer-1")
	if err != nil {
		t.Fatalf("ExchangeWithPeer failed: %v", err)
	}
	if merged != 1 {
		t.Fatalf("expected 1 merged record, got %d", merged)
	}
}

func TestEngine_ExchangeWithPeer_NotFound(t *testing.T) {
	e := NewEngine("core-1")
	_, err := e.ExchangeWithPeer("unknown-peer")
	if err == nil {
		t.Fatal("expected error for unknown peer")
	}
}

func TestEngine_ExchangeWithPeer_EmptyResponse(t *testing.T) {
	e := NewEngine("core-1")
	e.AddPeer("peer-1", 0.8)
	e.OnExchange(func(records []*KnowledgeRecord) ([]*KnowledgeRecord, error) {
		return nil, nil
	})

	merged, err := e.ExchangeWithPeer("peer-1")
	if err != nil {
		t.Fatalf("ExchangeWithPeer failed: %v", err)
	}
	if merged != 0 {
		t.Fatalf("expected 0 merged for empty response, got %d", merged)
	}
}

func TestEngine_Stats(t *testing.T) {
	e := NewEngine("core-1")
	e.Observe(KindProviderBehavior, "do", "reliability", 0.95)
	e.Observe(KindFailurePattern, "aws", "recovery", 60.0)

	stats := e.Stats()
	if stats["local_id"] != "core-1" {
		t.Fatalf("expected local_id core-1, got %v", stats["local_id"])
	}
	if stats["total_knowledge_records"] != 2 {
		t.Fatalf("expected 2 records, got %v", stats["total_knowledge_records"])
	}
	if stats["peers"] != 0 {
		t.Fatalf("expected 0 peers, got %v", stats["peers"])
	}
}

func TestKnowledgeStore_ConcurrentAccess(t *testing.T) {
	ks := NewKnowledgeStore()
	done := make(chan bool)

	go func() {
		for i := 0; i < 100; i++ {
			ks.Observe(KindProviderBehavior, "core-1", "do", "reliability", 0.95, ConfidenceHigh)
		}
		done <- true
	}()
	go func() {
		for i := 0; i < 100; i++ {
			ks.Query(KindProviderBehavior, "do", "reliability")
			ks.GetSnapshot()
		}
		done <- true
	}()
	go func() {
		for i := 0; i < 100; i++ {
			ks.Size()
			ks.QueryAll(KindProviderBehavior, "")
		}
		done <- true
	}()

	<-done
	<-done
	<-done
}

func TestKnowledgeStore_Prune(t *testing.T) {
	ks := NewKnowledgeStore()
	ks.maxTotal = 5

	// Add 6 records
	for i := 0; i < 6; i++ {
		ks.Observe(KindProviderBehavior, "core-1", "do", fmt.Sprintf("key-%d", i), float64(i), ConfidenceLow)
	}

	// Should have pruned to 5
	if ks.Size() > 5 {
		t.Fatalf("expected <=5 records after prune, got %d", ks.Size())
	}
}

func TestLearningRate(t *testing.T) {
	ks := NewKnowledgeStore()
	alpha := ks.learningRate(ConfidenceHigh, ConfidenceLow)
	if alpha != 0.1/3.0 {
		t.Fatalf("expected alpha 0.033, got %.4f", alpha)
	}

	alpha = ks.learningRate(ConfidenceLow, ConfidenceHigh)
	if alpha != 0.5 {
		t.Fatalf("expected alpha 0.5 for high incoming confidence, got %.4f", alpha)
	}
}
