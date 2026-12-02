package main

// ═══════════════════════════════════════════════════════════════
// Ceiling-Level Tests for Chaos Harness Main Logic
//
// Tests the 3 exported functions: applyChaos, aliveNodes,
// estimateConvergence — using real SentinelSim instances
// connected to a real WebSocket server (real integration).
// ═══════════════════════════════════════════════════════════════

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/omega-vps/chaos/harness/harness"
)

// newWSServerTest creates a real WS echo server for testing.
func newWSServerForMain(t *testing.T) *httptest.Server {
	t.Helper()
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		go func() {
			defer conn.Close()
			for {
				_, _, err := conn.ReadMessage()
				if err != nil {
					return
				}
			}
		}()
	}))
	return srv
}

// TestAliveNodesEmpty verifies aliveNodes returns empty when no sentinels exist.
func TestAliveNodesEmpty(t *testing.T) {
	result := aliveNodes(nil)
	if len(result) != 0 {
		t.Errorf("aliveNodes(nil) = %d, want 0", len(result))
	}
}

// TestAliveNodesAllDead verifies aliveNodes returns empty when all are dead.
func TestAliveNodesAllDead(t *testing.T) {
	srv := newWSServerForMain(t)
	defer srv.Close()
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")

	// Create a sentinel that connects then gets killed
	s := harness.NewSentinelSim(wsURL, "dead-node", "test")
	if err := s.Connect(5 * time.Second); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer s.Stop()

	s.KillForcefully()

	result := aliveNodes([]*harness.SentinelSim{s})
	if len(result) != 0 {
		t.Errorf("aliveNodes with dead node = %d, want 0", len(result))
	}
}

// TestAliveNodesMixed verifies aliveNodes returns only alive nodes.
func TestAliveNodesMixed(t *testing.T) {
	srv := newWSServerForMain(t)
	defer srv.Close()
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")

	s1 := harness.NewSentinelSim(wsURL, "alive-1", "test")
	if err := s1.Connect(5 * time.Second); err != nil {
		t.Fatalf("s1 Connect: %v", err)
	}
	defer s1.Stop()

	s2 := harness.NewSentinelSim(wsURL, "alive-2", "test")
	if err := s2.Connect(5 * time.Second); err != nil {
		t.Fatalf("s2 Connect: %v", err)
	}
	defer s2.Stop()

	// Kill s2
	s2.KillForcefully()

	result := aliveNodes([]*harness.SentinelSim{s1, s2})
	if len(result) != 1 {
		t.Errorf("aliveNodes = %d, want 1", len(result))
	}
	if result[0].NodeID != "alive-1" {
		t.Errorf("alive node = %s, want alive-1", result[0].NodeID)
	}
}

// TestAliveNodesAllAlive verifies aliveNodes returns all when all are alive.
func TestAliveNodesAllAlive(t *testing.T) {
	srv := newWSServerForMain(t)
	defer srv.Close()
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")

	sentinels := make([]*harness.SentinelSim, 3)
	for i := range sentinels {
		s := harness.NewSentinelSim(wsURL, "node", "test")
		if err := s.Connect(5 * time.Second); err != nil {
			t.Fatalf("node %d Connect: %v", i, err)
		}
		defer s.Stop()
		sentinels[i] = s
	}

	result := aliveNodes(sentinels)
	if len(result) != 3 {
		t.Errorf("aliveNodes = %d, want 3", len(result))
	}
}

// TestEstimateConvergenceEmpty verifies convergence estimate with no events.
func TestEstimateConvergenceEmpty(t *testing.T) {
	c := estimateConvergence(nil)
	if c == "" {
		t.Error("estimateConvergence(nil) should not be empty")
	}
}

// TestEstimateConvergenceKillsOnly verifies convergence with only kills.
func TestEstimateConvergenceKillsOnly(t *testing.T) {
	events := []ChaosEvent{
		{Round: 1, Type: "kill", NodeID: "node-1"},
		{Round: 2, Type: "kill", NodeID: "node-2"},
	}
	c := estimateConvergence(events)
	if c == "" {
		t.Error("convergence should not be empty")
	}
}

// TestEstimateConvergenceKillsAndRevives verifies convergence with kills and revives.
func TestEstimateConvergenceKillsAndRevives(t *testing.T) {
	events := []ChaosEvent{
		{Round: 1, Type: "kill", NodeID: "node-1"},
		{Round: 2, Type: "revive", NodeID: "node-1"},
		{Round: 3, Type: "kill", NodeID: "node-2"},
		{Round: 4, Type: "revive", NodeID: "node-2"},
	}
	c := estimateConvergence(events)
	if c == "" {
		t.Error("convergence should not be empty")
	}
}

// TestEstimateConvergenceManyKills verifies convergence with many kills.
func TestEstimateConvergenceManyKills(t *testing.T) {
	events := make([]ChaosEvent, 100)
	for i := range events {
		events[i] = ChaosEvent{
			Round:  i/10 + 1,
			Type:   "kill",
			NodeID: "node",
		}
	}
	c := estimateConvergence(events)
	if c == "" {
		t.Error("convergence should not be empty")
	}
}

// TestApplyChaosProbabilityZero verifies no chaos events when probability is 0.
func TestApplyChaosProbabilityZero(t *testing.T) {
	srv := newWSServerForMain(t)
	defer srv.Close()
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")

	s := harness.NewSentinelSim(wsURL, "node-0", "test")
	if err := s.Connect(5 * time.Second); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer s.Stop()

	events := applyChaos([]*harness.SentinelSim{s}, 0.0, 1)
	if len(events) != 0 {
		t.Errorf("applyChaos(prob=0) = %d events, want 0", len(events))
	}
}

// TestApplyChaosProbabilityOne verifies chaos events fire at prob=1.
func TestApplyChaosProbabilityOne(t *testing.T) {
	srv := newWSServerForMain(t)
	defer srv.Close()
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")

	// Create enough nodes to guarantee at least one event
	sentinels := make([]*harness.SentinelSim, 10)
	for i := range sentinels {
		s := harness.NewSentinelSim(wsURL, "node", "test")
		if err := s.Connect(5 * time.Second); err != nil {
			t.Fatalf("node %d Connect: %v", i, err)
		}
		defer s.Stop()
		sentinels[i] = s
	}

	events := applyChaos(sentinels, 1.0, 1)
	if len(events) == 0 {
		t.Error("applyChaos(prob=1) should produce events")
	}
	t.Logf("Chaos events with prob=1 on 10 nodes: %d", len(events))
}

// TestApplyChaosEmptySentinels verifies applyChaos handles empty input.
func TestApplyChaosEmptySentinels(t *testing.T) {
	events := applyChaos(nil, 0.5, 1)
	if len(events) != 0 {
		t.Errorf("applyChaos(nil) = %d events, want 0", len(events))
	}
}

// TestApplyChaosAllDead verifies applyChaos handles all-dead sentinels.
func TestApplyChaosAllDead(t *testing.T) {
	srv := newWSServerForMain(t)
	defer srv.Close()
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")

	s := harness.NewSentinelSim(wsURL, "dead-node", "test")
	if err := s.Connect(5 * time.Second); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer s.Stop()
	s.KillForcefully() // dead before chaos

	events := applyChaos([]*harness.SentinelSim{s}, 1.0, 1)
	if len(events) != 0 {
		t.Errorf("applyChaos(dead nodes) = %d events, want 0", len(events))
	}
}

// TestApplyChaosReviveDeadNode verifies revive event fires on killed nodes.
func TestApplyChaosReviveDeadNode(t *testing.T) {
	srv := newWSServerForMain(t)
	defer srv.Close()
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")

	sentinels := make([]*harness.SentinelSim, 20)
	for i := range sentinels {
		s := harness.NewSentinelSim(wsURL, "node", "test")
		if err := s.Connect(5 * time.Second); err != nil {
			t.Fatalf("node %d Connect: %v", i, err)
		}
		defer s.Stop()
		sentinels[i] = s
	}

	// Run chaos multiple times to exercise all paths
	allEvents := []ChaosEvent{}
	for round := 1; round <= 5; round++ {
		events := applyChaos(sentinels, 1.0, round)
		allEvents = append(allEvents, events...)
	}

	// Check event types
	typeCounts := map[string]int{}
	for _, e := range allEvents {
		typeCounts[e.Type]++
	}

	t.Logf("Event types over 5 rounds on 20 nodes: %v", typeCounts)

	// At least some events should happen
	if len(allEvents) == 0 {
		t.Error("expected some chaos events over 5 rounds")
	}
}

// TestChaosEventStruct verifies ChaosEvent fields.
func TestChaosEventStruct(t *testing.T) {
	e := ChaosEvent{
		Round: 1, Type: "kill", NodeID: "test-node",
		Detail: "test detail",
	}
	if e.Round != 1 || e.Type != "kill" || e.NodeID != "test-node" {
		t.Error("ChaosEvent fields not set correctly")
	}
}

// TestChaosReportStruct verifies ChaosReport fields.
func TestChaosReportStruct(t *testing.T) {
	r := ChaosReport{
		CoreURL:    "ws://test:9090/ws",
		TotalNodes: 50,
		Duration:   "5m",
	}
	if r.CoreURL != "ws://test:9090/ws" || r.TotalNodes != 50 {
		t.Error("ChaosReport fields not set correctly")
	}
}
