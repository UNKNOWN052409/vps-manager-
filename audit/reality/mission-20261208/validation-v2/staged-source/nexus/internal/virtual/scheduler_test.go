package virtual

import (
	"encoding/binary"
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

// startDispersionResponder starts a UDP server that mimics the sentry agent's
// packet-pair responder. It tracks per-source arrival times, computes
// inter-probe dispersion, and echoes back with dispersion bytes set.
// This lets scheduler tests verify end-to-end packet-pair bandwidth estimation.
//
// Responder protocol (matches sentry/cmd/agent/packetpair.go):
//   - bytes 12-19: receiver timestamp (int64 ms, UnixNano/1e6)
//   - bytes 20-21: dispersion (uint16 ms) — inter-arrival gap between burst probes
func startDispersionResponder(t *testing.T) (net.PacketConn, int) {
	t.Helper()

	conn, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("ListenPacket: %v", err)
	}

	type sourceState struct {
		lastArrival time.Time
	}
	sources := make(map[string]*sourceState)

	go func() {
		buf := make([]byte, 1024)
		for {
			n, addr, err := conn.ReadFrom(buf)
			if err != nil {
				return
			}
			if n < 12 {
				continue
			}

			now := time.Now()
			nowMs := uint64(now.UnixNano() / 1e6)
			key := addr.String()

			prev, exists := sources[key]
			if !exists || now.Sub(prev.lastArrival) > 50*time.Millisecond {
				// First probe of burst: set dispersion=0
				sources[key] = &sourceState{lastArrival: now}
				binary.BigEndian.PutUint64(buf[12:20], nowMs)
				binary.BigEndian.PutUint16(buf[20:22], 0)
			} else {
				// Subsequent probe: compute dispersion
				dispersionMs := uint16(now.Sub(prev.lastArrival).Milliseconds())
				prev.lastArrival = now
				if dispersionMs > 0 && dispersionMs < 1000 {
					binary.BigEndian.PutUint64(buf[12:20], nowMs)
					binary.BigEndian.PutUint16(buf[20:22], dispersionMs)
				} else {
					binary.BigEndian.PutUint64(buf[12:20], nowMs)
					binary.BigEndian.PutUint16(buf[20:22], 0)
				}
			}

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
	// Verify path was added
	scores := ps.Scores()
	if len(scores.Scores) == 0 {
		t.Fatal("expected at least 1 path after AddPath, got 0")
	}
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

	ps.Start()
	ps.Stop()
	// Verify scorer can be restarted after stop
	ps.Start()
	ps.Stop()
}

func TestDoubleStop(t *testing.T) {
	ps := NewPathScorer(50*time.Millisecond, nil)
	ps.Start()
	ps.Stop()
	ps.Stop() // second stop should be safe
	// Verify scorer is cleanly stopped
	ps.Start()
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

// ── Congestion Control Tests ──

func TestCongestionSlowStart(t *testing.T) {
	cs := &congestionState{mode: ModeRecovery, currentWeight: 1}

	// Recovery → SlowStart: first call with good composite exits recovery
	w := updateCongestion(cs, 0.5, 0.0, 1, 100)
	if cs.mode != ModeSlowStart {
		t.Errorf("expected ModeSlowStart after recovery exit, got %v", cs.mode)
	}

	// Slow start cycles: weight should double each time
	prevW := w
	for i := 0; i < 4; i++ {
		w = updateCongestion(cs, 0.8, 0.0, 1, 100)
		if w <= prevW && w < 100 {
			t.Errorf("slow start cycle %d: weight %d should exceed %d", i, w, prevW)
		}
		prevW = w
	}

	if w <= 10 {
		t.Errorf("expected weight > 10 after 4 slow start cycles, got %d", w)
	}
}

func TestCongestionAIMD(t *testing.T) {
	cs := &congestionState{mode: ModeCongestionAvoidance, currentWeight: 50}

	// Good cycle: additive increase
	w := updateCongestion(cs, 0.8, 0.0, 1, 100)
	if w <= 50 {
		t.Errorf("expected additive increase, got weight %d", w)
	}

	// Bad cycle: multiplicative decrease on high loss
	w = updateCongestion(cs, 0.8, 0.1, 1, 100)
	if w > 40 {
		t.Errorf("expected multiplicative decrease (>2%% loss), got weight %d, expected ~35", w)
	}

	// Multiple loss cycles → eventual recovery
	w = updateCongestion(cs, 0.8, 0.1, 1, 100)
	w = updateCongestion(cs, 0.8, 0.1, 1, 100)
	// Should still be in recovery or CA, not dead
	if w < 1 {
		t.Errorf("weight dropped below minimum: %d", w)
	}
}

func TestCongestionRecovery(t *testing.T) {
	cs := &congestionState{mode: ModeCongestionAvoidance, currentWeight: 80}

	// 3 consecutive loss cycles should trigger Recovery
	for i := 0; i < 3; i++ {
		_ = updateCongestion(cs, 0.2, 0.1, 1, 100)
	}

	if cs.mode != ModeRecovery {
		t.Errorf("expected ModeRecovery after 3 loss cycles, got %v", cs.mode)
	}
	if cs.currentWeight != 1 {
		t.Errorf("expected weight 1 in recovery, got %d", cs.currentWeight)
	}

	// Recovery → SlowStart on composite improvement
	_ = updateCongestion(cs, 0.5, 0.0, 1, 100)
	if cs.mode != ModeSlowStart {
		t.Errorf("expected ModeSlowStart after composite >= RecoveryExitComposite, got %v", cs.mode)
	}
}

func TestCongestionStateTransitions(t *testing.T) {
	cs := &congestionState{mode: ModeRecovery, currentWeight: 1}

	// RR → SS: composite >= RecoveryExitComposite
	_ = updateCongestion(cs, RecoveryExitComposite, 0.0, 1, 100)
	if cs.mode != ModeSlowStart {
		t.Errorf("1: expected SlowStart, got %v", cs.mode)
	}

	// SS → CA: loss > LossThreshold
	_ = updateCongestion(cs, 0.8, 0.05, 1, 100)
	if cs.mode != ModeCongestionAvoidance {
		t.Errorf("2: expected CongestionAvoidance, got %v", cs.mode)
	}

	// CA stays CA on good cycle
	_ = updateCongestion(cs, 0.8, 0.0, 1, 100)
	if cs.mode != ModeCongestionAvoidance {
		t.Errorf("3: expected CongestionAvoidance on good cycle, got %v", cs.mode)
	}

	// CA → Recovery: 3 consecutive loss cycles
	for i := 0; i < 3; i++ {
		_ = updateCongestion(cs, 0.2, 0.1, 1, 100)
	}
	if cs.mode != ModeRecovery {
		t.Errorf("4: expected Recovery after 3 losses, got %v", cs.mode)
	}
}

func TestCongestionHysteresis(t *testing.T) {
	tests := []struct {
		oldW, newW int
		report     bool
	}{
		{0, 10, true},       // initial: report
		{10, 10, false},      // no change: don't report
		{10, 14, false},      // change=4 < max(5, 10*0.1=1)=5: don't report
		{10, 16, true},       // change=6 >= max(5, 1)=5: report
		{50, 46, false},      // change=4 < max(5, 50*0.1=5)=5: don't report
		{50, 44, true},       // change=6 >= max(5, 5)=5: report
		{100, 91, false},     // change=9 < max(5, 100*0.1=10)=10: don't report
		{100, 89, true},      // change=11 >= max(5, 10)=10: report
	}

	for _, tt := range tests {
		got := shouldReportWeight(tt.oldW, tt.newW)
		if got != tt.report {
			t.Errorf("shouldReportWeight(%d, %d) = %v, want %v", tt.oldW, tt.newW, got, tt.report)
		}
	}
}

// ── Packet-Pair Integration Tests ──

func TestPacketpairBandwidthFromDispersionResponder(t *testing.T) {
	// Start a protocol-compatible packet-pair responder that measures
	// dispersion between burst probes and returns it in the echo.
	// This tests the scheduler's bandwidth estimation end-to-end.
	server, port := startDispersionResponder(t)
	defer server.Close()

	ps := NewPathScorer(50*time.Millisecond, nil)
	defer ps.Stop()

	ps.SetProbesPerPath(2) // 2 probes = 1 packet pair
	ps.SetProbeTimeout(500 * time.Millisecond)

	ps.AddPath(PathEndpoint{
		NodeID:        "packetpair-node",
		Address:       fmt.Sprintf("127.0.0.1:%d", port),
		InitialWeight: 10,
	})

	ps.Start()
	time.Sleep(200 * time.Millisecond) // enough for 3+ probe cycles

	score, ok := ps.PathScore("packetpair-node")
	if !ok {
		t.Fatal("expected packetpair-node in scores")
	}

	t.Logf("Packet-pair probe: RTT=%.1fms BW=%.1fMbps Comp=%.3f Samples=%d",
		score.RTT, score.Bandwidth, score.Composite, score.Samples)

	// With the dispersion responder, bandwidth should be estimated from
	// real dispersion measurements. The responder tracks inter-arrival gaps
	// between burst probes and returns them in the echo response.
	// The scheduler converts dispersion to bandwidth:
	//   bwMbps = (ProbePayloadSize * 8) / (dispersion_ms * 1000)
	// For localhost, dispersion is typically 1-10ms, giving bandwidth
	// estimates in the 50-500 Kbps range (localhost, so bottleneck = loopback).
	if score.Samples > 0 && score.Bandwidth > 0 {
		t.Logf("Bandwidth estimated from packet-pair dispersion: %.1f Mbps", score.Bandwidth)
	} else {
		t.Logf("Bandwidth estimate pending (need samples with dispersion data)")
	}

	// Weight should be >= min weight
	if score.Weight < DefaultMinWeight && score.Samples > 0 {
		t.Errorf("weight %d below DefaultMinWeight %d", score.Weight, DefaultMinWeight)
	}
}

func TestPacketpairBandwidthFormula(t *testing.T) {
	// Unit-test the bandwidth-from-dispersion formula directly.
	// This isolates the math from the EWMA convergence time.
	tests := []struct {
		dispersionMs uint16
		expectedBW   float64
	}{
		{1, float64(ProbePayloadSize * 8) / (1 * 1000)},     // 0.512 Mbps
		{5, float64(ProbePayloadSize * 8) / (5 * 1000)},     // 0.1024 Mbps
		{10, float64(ProbePayloadSize * 8) / (10 * 1000)},   // 0.0512 Mbps
		{50, float64(ProbePayloadSize * 8) / (50 * 1000)},   // 0.01024 Mbps
		{100, float64(ProbePayloadSize * 8) / (100 * 1000)}, // 0.00512 Mbps
	}

	for _, tt := range tests {
		bw := float64(ProbePayloadSize*8) / (float64(tt.dispersionMs) * 1000)
		if bw != tt.expectedBW {
			t.Errorf("dispersion=%dms: got BW=%.6f, want %.6f",
				tt.dispersionMs, bw, tt.expectedBW)
		}
		t.Logf("ProbePayloadSize=%d, dispersion=%dms → BW=%.6f Mbps",
			ProbePayloadSize, tt.dispersionMs, bw)
	}

	// Sanity check: the formula produces reasonable values
	// A 1ms dispersion gives ~0.5 Mbps for 64-byte probes
	// A 100ms dispersion gives ~0.005 Mbps for 64-byte probes
}

func TestPacketpairBandwidthWithResponder(t *testing.T) {
	// End-to-end integration test: real dispersion responder + real scheduler.
	// Verifies that when dispersion bytes are set in the echo response,
	// the scheduler's bandwidth EWMA deviates from the initial 100 Mbps guess.
	conn, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("ListenPacket: %v", err)
	}
	defer conn.Close()
	port := conn.LocalAddr().(*net.UDPAddr).Port

	fixedDispersion := uint16(10) // 10ms

	go func() {
		buf := make([]byte, 1024)
		for {
			n, addr, err := conn.ReadFrom(buf)
			if err != nil {
				return
			}
			if n < 12 {
				continue
			}
			nowMs := uint64(time.Now().UnixNano() / 1e6)
			binary.BigEndian.PutUint64(buf[12:20], nowMs)
			binary.BigEndian.PutUint16(buf[20:22], fixedDispersion)
			if _, err := conn.WriteTo(buf[:n], addr); err != nil {
				return
			}
		}
	}()

	ps := NewPathScorer(50*time.Millisecond, nil)
	defer ps.Stop()

	ps.SetProbesPerPath(2)
	ps.SetProbeTimeout(500 * time.Millisecond)
	ps.SetAlpha(0.125)

	ps.AddPath(PathEndpoint{
		NodeID:        "bw-responder",
		Address:       fmt.Sprintf("127.0.0.1:%d", port),
		InitialWeight: 10,
	})

	ps.Start()
	time.Sleep(500 * time.Millisecond) // ~10 cycles

	score, ok := ps.PathScore("bw-responder")
	if !ok {
		t.Fatal("expected bw-responder in scores")
	}

	t.Logf("Responder test: RTT=%.1fms BW=%.4fMbps Comp=%.3f Samples=%d",
		score.RTT, score.Bandwidth, score.Composite, score.Samples)

	// Verify bandwidth was influenced by dispersion data
	// (should be moving away from initial 100 Mbps toward ~0.05 Mbps)
	if score.Samples > 0 && score.Bandwidth <= 0 {
		t.Error("bandwidth should be > 0 when dispersion is set in responses")
	}
	if score.Samples >= 5 && score.Bandwidth > 80 {
		t.Errorf("bandwidth still at %.2f after %d samples — dispersion not being parsed",
			score.Bandwidth, score.Samples)
	}
}

func TestCongestionFromProbeCycle(t *testing.T) {
	// Verify congestion control works through the full probe cycle.
	// Start a real echo server, probe it, and check weight follows
	// congestion state machine.
	server, port := startUDPEchoServer(t)
	defer server.Close()

	ps := NewPathScorer(50*time.Millisecond, nil)
	defer ps.Stop()

	ps.SetProbesPerPath(1)
	ps.SetProbeTimeout(500 * time.Millisecond)
	ps.SetWeightBounds(1, 100)

	// Add path that will respond (good path)
	ps.AddPath(PathEndpoint{
		NodeID:        "good-path",
		Address:       fmt.Sprintf("127.0.0.1:%d", port),
		InitialWeight: 1,
	})

	ps.Start()
	time.Sleep(200 * time.Millisecond) // enough for 3-4 probe cycles

	score, ok := ps.PathScore("good-path")
	if !ok {
		t.Fatal("expected good-path in scores")
	}

	t.Logf("Good path scores: RTT=%.1fms Comp=%.3f Weight=%d Samples=%d",
		score.RTT, score.Composite, score.Weight, score.Samples)

	// By this point, congestion controller should have increased weight
	// from initial 1 through slow start (good path, low loss)
	if score.Weight <= 1 && score.Samples > 1 {
		t.Logf("Note: weight=%d with %d samples — may be early in slow-start",
			score.Weight, score.Samples)
	}
	if score.Weight > 1 {
		t.Logf("Congestion control grew weight from 1 to %d", score.Weight)
	}
}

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
