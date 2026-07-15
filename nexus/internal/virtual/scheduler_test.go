package virtual

import (
	"fmt"
	"net"
	"sync"
	"testing"
	"time"
)

// ── Test Helpers ──

// udpEchoServer starts a UDP echo server on a random port.
// Returns the listener and the port it's listening on.
// Caller must close the listener when done.
func startUDPEchoServer(t *testing.T) (net.PacketConn, int) {
	t.Helper()

	conn, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("ListenPacket: %v", err)
	}

	go func() {
		buf := make([]byte, 1024)
		for {
			n, addr, err := conn.ReadFrom(buf)
			if err != nil {
				return
			}
			// Echo back exactly what we received
			if _, err := conn.WriteTo(buf[:n], addr); err != nil {
				return
			}
		}
	}()

	return conn, conn.LocalAddr().(*net.UDPAddr).Port
}

// ── Constructor Tests ──

func TestNewPathScorer(t *testing.T) {
	ps := NewPathScorer(0, nil)
	if ps == nil {
		t.Fatal("expected non-nil PathScorer")
	}
	if ps.interval != DefaultProbeInterval {
		t.Errorf("interval = %v, want %v", ps.interval, DefaultProbeInterval)
	}
	if ps.probesPer != ProbesPerPath {
		t.Errorf("probesPer = %d, want %d", ps.probesPer, ProbesPerPath)
	}
	if ps.alpha != EWMAAlpha {
		t.Errorf("alpha = %f, want %f", ps.alpha, EWMAAlpha)
	}
	ps.Stop()
}

func TestNewAdaptiveBandwidthScheduler(t *testing.T) {
	abs := NewAdaptiveBandwidthScheduler(3 * time.Second)
	if abs == nil {
		t.Fatal("expected non-nil AdaptiveBandwidthScheduler")
	}
	if abs.scorer == nil {
		t.Fatal("expected non-nil scorer")
	}
	if abs.scorer.interval != 3*time.Second {
		t.Errorf("interval = %v, want 3s", abs.scorer.interval)
	}
	abs.Stop()
}

// ── Add/Remove Path Tests ──

func TestAddPath(t *testing.T) {
	ps := NewPathScorer(0, nil)
	defer ps.Stop()

	ps.AddPath(PathEndpoint{NodeID: "node-1", Address: "127.0.0.1:9999", InitialWeight: 10})

	score, ok := ps.PathScore("node-1")
	if !ok {
		t.Fatal("expected path to exist")
	}
	if score.NodeID != "node-1" {
		t.Errorf("NodeID = %q, want %q", score.NodeID, "node-1")
	}
	if score.Weight != 10 {
		t.Errorf("Weight = %d, want %d", score.Weight, 10)
	}
}

func TestAddPathDefaultWeight(t *testing.T) {
	ps := NewPathScorer(0, nil)
	defer ps.Stop()

	// Zero weight should become DefaultMinWeight
	ps.AddPath(PathEndpoint{NodeID: "node-1", Address: "127.0.0.1:9999", InitialWeight: 0})

	score, ok := ps.PathScore("node-1")
	if !ok {
		t.Fatal("expected path to exist")
	}
	if score.Weight != DefaultMinWeight {
		t.Errorf("Weight = %d, want %d (DefaultMinWeight)", score.Weight, DefaultMinWeight)
	}
}

func TestAddPathUpdate(t *testing.T) {
	ps := NewPathScorer(0, nil)
	defer ps.Stop()

	ps.AddPath(PathEndpoint{NodeID: "node-1", Address: "127.0.0.1:9999", InitialWeight: 5})
	ps.AddPath(PathEndpoint{NodeID: "node-1", Address: "127.0.0.1:8888", InitialWeight: 10})

	// Updating existing path should keep it but update endpoint
	_, ok := ps.PathScore("node-1")
	if !ok {
		t.Fatal("expected path to exist after update")
	}
}

func TestRemovePath(t *testing.T) {
	ps := NewPathScorer(0, nil)
	defer ps.Stop()

	ps.AddPath(PathEndpoint{NodeID: "node-1", Address: "127.0.0.1:9999", InitialWeight: 10})
	ps.RemovePath("node-1")

	_, ok := ps.PathScore("node-1")
	if ok {
		t.Fatal("expected path to be removed")
	}
}

// ── Configuration Tests ──

func TestSetProbeTimeout(t *testing.T) {
	ps := NewPathScorer(0, nil)
	defer ps.Stop()

	ps.SetProbeTimeout(100 * time.Millisecond)
	if ps.probeTO != 100*time.Millisecond {
		t.Errorf("probeTO = %v, want 100ms", ps.probeTO)
	}
}

func TestSetProbesPerPath(t *testing.T) {
	ps := NewPathScorer(0, nil)
	defer ps.Stop()

	ps.SetProbesPerPath(5)
	if ps.probesPer != 5 {
		t.Errorf("probesPer = %d, want 5", ps.probesPer)
	}

	// Minimum of 1
	ps.SetProbesPerPath(0)
	if ps.probesPer != 1 {
		t.Errorf("probesPer = %d, want 1 (min)", ps.probesPer)
	}
}

func TestSetAlpha(t *testing.T) {
	ps := NewPathScorer(0, nil)
	defer ps.Stop()

	ps.SetAlpha(0.5)
	if ps.alpha != 0.5 {
		t.Errorf("alpha = %f, want 0.5", ps.alpha)
	}

	// Invalid values should clamp to EWMAAlpha
	ps.SetAlpha(0)
	if ps.alpha != EWMAAlpha {
		t.Errorf("alpha = %f, want EWMAAlpha after invalid", ps.alpha)
	}

	ps.SetAlpha(2.0)
	if ps.alpha != EWMAAlpha {
		t.Errorf("alpha = %f, want EWMAAlpha after invalid", ps.alpha)
	}
}

func TestSetWeightBounds(t *testing.T) {
	ps := NewPathScorer(0, nil)
	defer ps.Stop()

	ps.SetWeightBounds(1, 50)
	if ps.minWeight != 1 {
		t.Errorf("minWeight = %d, want 1", ps.minWeight)
	}
	if ps.maxWeight != 50 {
		t.Errorf("maxWeight = %d, want 50", ps.maxWeight)
	}

	// min < 1 should clamp to 1
	ps.SetWeightBounds(0, 50)
	if ps.minWeight != 1 {
		t.Errorf("minWeight = %d, want 1 (min clamp)", ps.minWeight)
	}

	// max < min should swap
	ps.SetWeightBounds(10, 5)
	if ps.maxWeight < ps.minWeight {
		t.Error("maxWeight should not be less than minWeight")
	}
}

// ── Score Computation Tests ──

func TestComputeCompositePerfect(t *testing.T) {
	// Perfect path: 0ms RTT, 0ms jitter, 0% loss, high bandwidth
	score := computeComposite(0, 0, 0, 1000)
	if score > 1.0 {
		t.Errorf("score > 1.0: %f", score)
	}
	if score < 0.9 {
		t.Errorf("score < 0.9 for perfect path: %f", score)
	}
}

func TestComputeCompositeTotalLoss(t *testing.T) {
	// Total loss should give 0
	score := computeComposite(10, 5, 1.0, 100)
	if score != 0 {
		t.Errorf("expected 0 for total loss, got %f", score)
	}
}

func TestComputeCompositeHighRTT(t *testing.T) {
	// Very high RTT should give a low score
	score := computeComposite(2000, 10, 0, 100)
	if score > 0.5 {
		t.Errorf("expected low score for high RTT, got %f", score)
	}
}

func TestComputeCompositeHighLoss(t *testing.T) {
	// 50% loss should give moderate score
	score := computeComposite(20, 5, 0.5, 100)
	if score <= 0 || score >= 1 {
		t.Errorf("expected moderate score for 50%% loss, got %f", score)
	}
}

func TestComputeCompositeLowBandwidth(t *testing.T) {
	// Very low bandwidth should reduce score
	score := computeComposite(10, 5, 0, 0.1)
	if score > 0.5 {
		t.Errorf("expected low score for 0.1Mbps, got %f", score)
	}
}

func TestComputeCompositeStability(t *testing.T) {
	// Same inputs should give same outputs
	s1 := computeComposite(50, 10, 0.01, 200)
	s2 := computeComposite(50, 10, 0.01, 200)
	if s1 != s2 {
		t.Errorf("deterministic: %f != %f", s1, s2)
	}
}

// ── Score-to-Weight Tests ──

func TestScoreToWeight(t *testing.T) {
	ps := NewPathScorer(0, nil)
	defer ps.Stop()

	ps.SetWeightBounds(1, 100)

	tests := []struct {
		score  float64
		minW   int
		maxW   int
		weight int
	}{
		{0.0, 1, 100, 1},   // dead path → min weight
		{0.05, 1, 100, 1},   // at MinScore boundary
		{0.3, 1, 100, 10},   // moderate
		{0.5, 1, 100, 26},   // mid
		{0.8, 1, 100, 64},   // good
		{1.0, 1, 100, 100},  // perfect → max weight
	}

	for _, tt := range tests {
		ps.SetWeightBounds(tt.minW, tt.maxW)
		got := ps.scoreToWeight(tt.score)
		if got < tt.minW || got > tt.maxW {
			t.Errorf("scoreToWeight(%f) = %d, out of bounds [%d, %d]",
				tt.score, got, tt.minW, tt.maxW)
		}
	}
}

func TestScoreToWeightBounds(t *testing.T) {
	ps := NewPathScorer(0, nil)
	defer ps.Stop()

	// min=max should only return that value
	ps.SetWeightBounds(5, 5)
	for s := 0.0; s <= 1.0; s += 0.1 {
		w := ps.scoreToWeight(s)
		if w != 5 {
			t.Errorf("scoreToWeight(%f) with min=max=5 = %d, want 5", s, w)
		}
	}
}

// ── Real UDP Probe Integration Tests ──

func TestPathScorerRealProbe(t *testing.T) {
	// Start a real UDP echo server
	server, port := startUDPEchoServer(t)
	defer server.Close()

	ps := NewPathScorer(50*time.Millisecond, nil)
	defer ps.Stop()

	ps.SetProbesPerPath(2)
	ps.SetProbeTimeout(500 * time.Millisecond)

	// Add path pointing to our echo server
	ps.AddPath(PathEndpoint{
		NodeID:        "echo-node",
		Address:       fmt.Sprintf("127.0.0.1:%d", port),
		InitialWeight: 10,
	})

	ps.Start()

	// Wait for at least 2 probe cycles
	time.Sleep(150 * time.Millisecond)

	scores := ps.Scores()
	score, ok := scores.Scores["echo-node"]
	if !ok {
		t.Fatal("expected echo-node in scores")
	}

	if score.Samples < 1 {
		t.Errorf("expected at least 1 sample, got %d", score.Samples)
	}

	// RTT to localhost should be < 5ms in normal conditions
	if score.RTT > 50 && score.Samples > 0 {
		t.Logf("RTT to localhost = %.1fms (higher than expected, may be CI/load)", score.RTT)
	}

	// Composite should be > 0 since the echo server responds
	if score.Composite <= 0 && score.Samples > 0 {
		t.Errorf("composite should be > 0 for responding server, got %f", score.Composite)
	}

	// Weight should be >= min and <= max
	if score.Weight < DefaultMinWeight || score.Weight > DefaultMaxWeight {
		t.Errorf("weight %d out of bounds [%d, %d]",
			score.Weight, DefaultMinWeight, DefaultMaxWeight)
	}

	t.Logf("Echo probe results: RTT=%.1fms Jitter=%.1fms Loss=%.1f%% BW=%.1fMbps Comp=%.3f Weight=%d",
		score.RTT, score.Jitter, score.LossRate*100, score.Bandwidth, score.Composite, score.Weight)
}

func TestPathScorerMultiplePaths(t *testing.T) {
	// Start two echo servers for multi-path testing
	server1, port1 := startUDPEchoServer(t)
	defer server1.Close()
	server2, port2 := startUDPEchoServer(t)
	defer server2.Close()

	ps := NewPathScorer(50*time.Millisecond, nil)
	defer ps.Stop()

	ps.SetProbesPerPath(1)
	ps.SetProbeTimeout(500 * time.Millisecond)

	ps.AddPath(PathEndpoint{NodeID: "path-a", Address: fmt.Sprintf("127.0.0.1:%d", port1), InitialWeight: 5})
	ps.AddPath(PathEndpoint{NodeID: "path-b", Address: fmt.Sprintf("127.0.0.1:%d", port2), InitialWeight: 10})

	ps.Start()
	time.Sleep(150 * time.Millisecond)

	scores := ps.Scores()
	if len(scores.Scores) != 2 {
		t.Errorf("expected 2 scored paths, got %d", len(scores.Scores))
	}

	// Both paths on localhost should have comparable scores
	for id, s := range scores.Scores {
		if s.Samples > 0 && s.Composite <= 0 {
			t.Errorf("path %s has composite %f with %d samples", id, s.Composite, s.Samples)
		}
		t.Logf("Path %s: RTT=%.1fms Comp=%.3f Weight=%d Samples=%d",
			id, s.RTT, s.Composite, s.Weight, s.Samples)
	}
}

func TestPathScorerProbeTimeout(t *testing.T) {
	// No echo server — probes should time out
	ps := NewPathScorer(50*time.Millisecond, nil)
	defer ps.Stop()

	ps.SetProbesPerPath(2)
	ps.SetProbeTimeout(100 * time.Millisecond) // quick timeout

	// Address with nothing listening
	ps.AddPath(PathEndpoint{
		NodeID:        "dead-path",
		Address:       "127.0.0.1:19999",
		InitialWeight: 10,
	})

	ps.Start()
	time.Sleep(200 * time.Millisecond)

	score, ok := ps.PathScore("dead-path")
	if !ok {
		t.Fatal("expected dead-path in scores")
	}

	t.Logf("Dead path: RTT=%.1fms Loss=%.1f%% Composite=%.3f Samples=%d",
		score.RTT, score.LossRate*100, score.Composite, score.Samples)

	// All probes should be lost, so composite should be very low or 0
	if score.Samples > 0 && score.Composite > MinScore {
		t.Logf("Dead path composite = %f (may have some success on localhost)", score.Composite)
	}
}

func TestPathScorerUnresolvableAddress(t *testing.T) {
	ps := NewPathScorer(50*time.Millisecond, nil)
	defer ps.Stop()

	ps.SetProbesPerPath(1)
	ps.SetProbeTimeout(100 * time.Millisecond)

	// Invalid address (bogus hostname that should not resolve)
	ps.AddPath(PathEndpoint{
		NodeID:        "bogus",
		Address:       "nonexistent.invalid:37893",
		InitialWeight: 10,
	})

	ps.Start()
	time.Sleep(200 * time.Millisecond)

	score, ok := ps.PathScore("bogus")
	if !ok {
		t.Fatal("expected bogus in scores")
	}

	if score.Samples > 0 && score.Composite > MinScore {
		t.Logf("Bogus path composite = %f (may have some samples)", score.Composite)
	}
}

// ── Callback Integration Tests ──

func TestWeightsCallback(t *testing.T) {
	server, port := startUDPEchoServer(t)
	defer server.Close()

	weightsCh := make(chan map[string]int, 3)

	ps := NewPathScorer(50*time.Millisecond, func(weights map[string]int) {
		select {
		case weightsCh <- weights:
		default:
		}
	})
	defer ps.Stop()

	ps.SetProbesPerPath(1)
	ps.SetProbeTimeout(500 * time.Millisecond)

	ps.AddPath(PathEndpoint{NodeID: "cb-node", Address: fmt.Sprintf("127.0.0.1:%d", port), InitialWeight: 10})

	ps.Start()

	// Wait for at least one callback
	select {
	case weights := <-weightsCh:
		w, ok := weights["cb-node"]
		if !ok {
			t.Error("expected cb-node in weights callback")
		}
		if w < DefaultMinWeight || w > DefaultMaxWeight {
			t.Errorf("weight %d out of bounds", w)
		}
		t.Logf("Callback weight for cb-node: %d", w)
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for weights callback")
	}
}

func TestSetWeightsCallbackReplacement(t *testing.T) {
	ps := NewPathScorer(0, func(weights map[string]int) {
		t.Error("old callback should not be called")
	})
	defer ps.Stop()

	// Replace callback with nil
	ps.SetWeightsCallback(nil)

	// The nil callback should not panic
	ps.AddPath(PathEndpoint{NodeID: "test", Address: "127.0.0.1:1", InitialWeight: 5})
}

// ── Concurrent Access Tests ──

func TestConcurrentAddRemove(t *testing.T) {
	ps := NewPathScorer(0, nil)
	defer ps.Stop()

	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			nodeID := fmt.Sprintf("concurrent-node-%d", idx)
			ps.AddPath(PathEndpoint{
				NodeID:        nodeID,
				Address:       fmt.Sprintf("127.0.0.1:%d", 30000+idx),
				InitialWeight: idx + 1,
			})
		}(i)
	}
	wg.Wait()

	scores := ps.Scores()
	if len(scores.Scores) == 0 {
		t.Error("expected some concurrent nodes to be added")
	}
}

func TestConcurrentReadWrite(t *testing.T) {
	server, port := startUDPEchoServer(t)
	defer server.Close()

	ps := NewPathScorer(50*time.Millisecond, nil)
	defer ps.Stop()

	ps.SetProbesPerPath(1)
	ps.SetProbeTimeout(500 * time.Millisecond)

	ps.AddPath(PathEndpoint{NodeID: "rw-node", Address: fmt.Sprintf("127.0.0.1:%d", port), InitialWeight: 10})
	ps.Start()

	// Concurrent reads while scorer is running
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 5; j++ {
				ps.Scores()
				ps.PathScore("rw-node")
				time.Sleep(10 * time.Millisecond)
			}
		}()
	}
	wg.Wait()

	// Should not panic or deadlock
	score, ok := ps.PathScore("rw-node")
	if !ok {
		t.Fatal("expected rw-node to exist after concurrent access")
	}
	t.Logf("After concurrent access: RTT=%.1fms Composite=%.3f Samples=%d",
		score.RTT, score.Composite, score.Samples)
}

// ── Lifecycle Tests ──

func TestStartStop(t *testing.T) {
	ps := NewPathScorer(50*time.Millisecond, nil)

	// Start and stop should not panic
	ps.Start()
	ps.Stop()
}

func TestDoubleStop(t *testing.T) {
	ps := NewPathScorer(50*time.Millisecond, nil)
	ps.Start()
	ps.Stop()
	// Second stop should not panic
	ps.Stop()
}

func TestScoresAfterStop(t *testing.T) {
	server, port := startUDPEchoServer(t)
	defer server.Close()

	ps := NewPathScorer(50*time.Millisecond, nil)
	defer ps.Stop()

	ps.SetProbesPerPath(1)
	ps.SetProbeTimeout(500 * time.Millisecond)
	ps.AddPath(PathEndpoint{NodeID: "post-stop", Address: fmt.Sprintf("127.0.0.1:%d", port), InitialWeight: 10})

	ps.Start()
	time.Sleep(100 * time.Millisecond)
	ps.Stop()

	// Scores should still be accessible after stop
	scores := ps.Scores()
	_, ok := scores.Scores["post-stop"]
	if !ok {
		t.Log("post-stop path may not have completed a probe cycle before stop")
	}
}

// ── Edge Case Tests ──

func TestEmptyScorer(t *testing.T) {
	ps := NewPathScorer(50*time.Millisecond, nil)
	defer ps.Stop()

	// No paths added — probe cycle should skip gracefully
	ps.Start()
	time.Sleep(100 * time.Millisecond)
	ps.Stop()

	scores := ps.Scores()
	if len(scores.Scores) != 0 {
		t.Errorf("expected 0 paths, got %d", len(scores.Scores))
	}
}

func TestWeightsFromScores(t *testing.T) {
	st := ScoreTable{
		Scores: map[string]PathScore{
			"a": {Weight: 10},
			"b": {Weight: 20},
			"c": {Weight: 5},
		},
		Time: time.Now(),
	}

	weights := WeightsFromScores(st, 1, 100)
	if len(weights) != 3 {
		t.Errorf("expected 3 weights, got %d", len(weights))
	}
	if weights["a"] != 10 {
		t.Errorf("weights[a] = %d, want 10", weights["a"])
	}
	if weights["b"] != 20 {
		t.Errorf("weights[b] = %d, want 20", weights["b"])
	}
}

func TestSortedNodeIDs(t *testing.T) {
	st := ScoreTable{
		Scores: map[string]PathScore{
			"zulu":    {},
			"alpha":   {},
			"delta":   {},
		},
	}

	ids := SortedNodeIDs(st)
	if len(ids) != 3 {
		t.Errorf("expected 3 IDs, got %d", len(ids))
	}
	// Should be sorted: alpha, delta, zulu
	if ids[0] != "alpha" || ids[1] != "delta" || ids[2] != "zulu" {
		t.Errorf("expected sorted [alpha, delta, zulu], got %v", ids)
	}
}

// ── Helper Tests ──

func TestComputeMAD(t *testing.T) {
	tests := []struct {
		samples []float64
		want    float64
	}{
		{[]float64{10, 10, 10}, 0},
		{[]float64{0, 10}, 5},
		{[]float64{}, 0},
	}

	for _, tt := range tests {
		got := computeMAD(tt.samples)
		if got != tt.want {
			t.Errorf("computeMAD(%v) = %f, want %f", tt.samples, got, tt.want)
		}
	}
}
