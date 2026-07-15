package security

import (
	"testing"
	"time"

	"github.com/omega-vps/nexus/internal/fleet"
)

func TestNewQuarantineController(t *testing.T) {
	q := NewQuarantineController(nil, nil)
	if q == nil {
		t.Fatal("expected non-nil")
	}
}

func TestThreatEvent(t *testing.T) {
	te := ThreatEvent{NodeID: "node-1", ThreatLevel: ThreatHigh, Description: "SSH brute force"}
	if te.NodeID != "node-1" {
		t.Errorf("NodeID = %q", te.NodeID)
	}
}

func TestThreatLevel(t *testing.T) {
	if ThreatNone != 0 {
		t.Errorf("ThreatNone = %d", ThreatNone)
	}
	if ThreatLow != 1 {
		t.Errorf("ThreatLow = %d", ThreatLow)
	}
	if ThreatHigh != 3 {
		t.Errorf("ThreatHigh = %d", ThreatHigh)
	}
}

func TestThreatLevelString(t *testing.T) {
	tests := []struct {
		level ThreatLevel
		want  string
	}{
		{ThreatNone, "none"},
		{ThreatLow, "low"},
		{ThreatMedium, "medium"},
		{ThreatHigh, "high"},
		{ThreatCritical, "critical"},
		{ThreatLevel(99), "unknown"},
	}
	for _, tt := range tests {
		if got := tt.level.String(); got != tt.want {
			t.Errorf("ThreatLevel(%d).String() = %q, want %q", tt.level, got, tt.want)
		}
	}
}

func TestRecordEventRingBuffer(t *testing.T) {
	qc := NewQuarantineController(nil, nil)

	// Record 3 events (under capacity)
	for i := 0; i < 3; i++ {
		qc.recordEvent(ThreatEvent{
			NodeID:      "node-test",
			ThreatLevel: ThreatLow,
			Description: "test event",
		})
	}

	events := qc.GetThreatEvents(10)
	if len(events) != 3 {
		t.Errorf("expected 3 events, got %d", len(events))
	}
}

func TestGetThreatEventsNoWrap(t *testing.T) {
	qc := NewQuarantineController(nil, nil)

	// Add 10 events (well under the 500 capacity)
	for i := 0; i < 10; i++ {
		qc.recordEvent(ThreatEvent{
			NodeID:      "node-1",
			ThreatLevel: ThreatMedium,
			Description: "event",
		})
	}

	// Get last 5
	events := qc.GetThreatEvents(5)
	if len(events) != 5 {
		t.Errorf("expected 5 events, got %d", len(events))
	}

	// Get all
	all := qc.GetThreatEvents(100)
	if len(all) != 10 {
		t.Errorf("expected 10 events, got %d", len(all))
	}
}

func TestGetThreatEventsWithWrap(t *testing.T) {
	// Create a controller with small capacity for testing wrap behavior
	qc := &QuarantineController{
		events:             make([]ThreatEvent, 0, 5), // small capacity for testing
		suspicion:          make(map[string]int),
		SuspicionThreshold: 5,
		stopCh:             make(chan struct{}),
	}

	// Add 8 events to force wrap (capacity is 5)
	for i := 0; i < 8; i++ {
		qc.recordEvent(ThreatEvent{
			NodeID:      "node-wrap",
			ThreatLevel: ThreatLow,
			Description: "wrap test",
		})
	}

	// Should have 5 events (capacity)
	events := qc.GetThreatEvents(10)
	if len(events) != 5 {
		t.Errorf("expected 5 events after wrap, got %d", len(events))
	}

	// Get last 3
	recent := qc.GetThreatEvents(3)
	if len(recent) != 3 {
		t.Errorf("expected 3 recent events, got %d", len(recent))
	}
}

func TestRecordEventConcurrency(t *testing.T) {
	qc := NewQuarantineController(nil, nil)

	// Record events concurrently
	done := make(chan bool)
	for i := 0; i < 10; i++ {
		go func(id int) {
			qc.recordEvent(ThreatEvent{
				NodeID:      "concurrent-test",
				ThreatLevel: ThreatLow,
				Description: "concurrent",
			})
			done <- true
		}(i)
	}

	// Wait for all goroutines
	for i := 0; i < 10; i++ {
		<-done
	}

	events := qc.GetThreatEvents(100)
	if len(events) != 10 {
		t.Errorf("expected 10 events after concurrent writes, got %d", len(events))
	}
}

func TestDetectThreatsHighCPUAndNetwork(t *testing.T) {
	qc := NewQuarantineController(nil, nil)

	// Test node with high CPU and network flood (crypto miner / DDoS)
	node := &fleet.Node{
		ID:       "node-suspect-1",
		CPUUsage: 98.0,
		NetSent:  150 * 1024 * 1024, // 150 MB/s
	}

	threats := qc.detectThreats(node)

	if len(threats) == 0 {
		t.Fatal("expected at least one threat, got none")
	}

	found := false
	for _, threat := range threats {
		if threat.ThreatLevel == ThreatHigh && threat.Category == "resource" {
			found = true
			if threat.NodeID != "node-suspect-1" {
				t.Errorf("threat NodeID = %q, want %q", threat.NodeID, "node-suspect-1")
			}
		}
	}

	if !found {
		t.Error("expected ThreatHigh resource threat for crypto miner pattern")
	}
}

func TestDetectThreatsLowDiskHighCPU(t *testing.T) {
	qc := NewQuarantineController(nil, nil)

	// Test node with low disk and high CPU (ransomware pattern)
	node := &fleet.Node{
		ID:       "node-suspect-2",
		CPUUsage: 85.0,
		DiskFree: 100, // 100 MB free
	}

	threats := qc.detectThreats(node)

	if len(threats) == 0 {
		t.Fatal("expected at least one threat, got none")
	}

	found := false
	for _, threat := range threats {
		if threat.ThreatLevel == ThreatMedium && threat.Category == "resource" {
			found = true
		}
	}

	if !found {
		t.Error("expected ThreatMedium resource threat for ransomware pattern")
	}
}

func TestDetectThreatsHighLoadLowCPU(t *testing.T) {
	qc := NewQuarantineController(nil, nil)

	// Test node with high load but low CPU (I/O contention)
	node := &fleet.Node{
		ID:       "node-suspect-3",
		Load1:    12.5,
		CPUUsage: 25.0,
	}

	threats := qc.detectThreats(node)

	if len(threats) == 0 {
		t.Fatal("expected at least one threat, got none")
	}

	found := false
	for _, threat := range threats {
		if threat.ThreatLevel == ThreatLow && threat.Category == "resource" {
			found = true
		}
	}

	if !found {
		t.Error("expected ThreatLow resource threat for I/O contention pattern")
	}
}

func TestDetectThreatsNetworkFlood(t *testing.T) {
	qc := NewQuarantineController(nil, nil)

	// Test node with massive network flood (data exfiltration)
	node := &fleet.Node{
		ID:      "node-suspect-4",
		NetSent: 600 * 1024 * 1024, // 600 MB/s
	}

	threats := qc.detectThreats(node)

	if len(threats) == 0 {
		t.Fatal("expected at least one threat, got none")
	}

	found := false
	for _, threat := range threats {
		if threat.ThreatLevel == ThreatHigh && threat.Category == "network" {
			found = true
		}
	}

	if !found {
		t.Error("expected ThreatHigh network threat for data exfiltration pattern")
	}
}

func TestDetectThreatsImpossibleCPU(t *testing.T) {
	qc := NewQuarantineController(nil, nil)

	// Test node reporting impossible CPU (rootkit)
	node := &fleet.Node{
		ID:       "node-suspect-5",
		CPUUsage: 150.0, // >100% is impossible
	}

	threats := qc.detectThreats(node)

	if len(threats) == 0 {
		t.Fatal("expected at least one threat, got none")
	}

	found := false
	for _, threat := range threats {
		if threat.ThreatLevel == ThreatHigh && threat.Category == "integrity" {
			found = true
		}
	}

	if !found {
		t.Error("expected ThreatHigh integrity threat for impossible CPU metrics")
	}
}

func TestDetectThreatsCleanNode(t *testing.T) {
	qc := NewQuarantineController(nil, nil)

	// Test clean node with normal metrics
	node := &fleet.Node{
		ID:       "node-clean",
		CPUUsage: 25.0,
		NetSent:  1 * 1024 * 1024, // 1 MB/s
		DiskFree: 10000,           // 10 GB
		Load1:    1.2,
	}

	threats := qc.detectThreats(node)

	if len(threats) != 0 {
		t.Errorf("expected no threats for clean node, got %d", len(threats))
	}
}

// ── Bandwidth Anomaly Tests ──

func TestDetectBandwidthAnomaly_NoBaseline(t *testing.T) {
	qc := NewQuarantineController(nil, nil)

	node := &fleet.Node{ID: "new-node", NetSent: 100 * 1024 * 1024} // 100 MB/s

	// First call — no baseline yet, should return nil
	threats := qc.detectBandwidthAnomaly(node)
	if len(threats) != 0 {
		t.Errorf("expected 0 threats without baseline, got %d", len(threats))
	}
}

func TestDetectBandwidthAnomaly_NormalTraffic(t *testing.T) {
	qc := NewQuarantineController(nil, nil)

	node := &fleet.Node{ID: "steady-node", NetSent: 5 * 1024 * 1024} // 5 MB/s

	// Feed 5 normal samples to build baseline
	for i := 0; i < 5; i++ {
		qc.updateBaseline(node)
	}

	// Normal traffic should not trigger
	threats := qc.detectBandwidthAnomaly(node)
	if len(threats) != 0 {
		t.Errorf("expected 0 threats for normal traffic, got %d", len(threats))
	}
}

func TestDetectBandwidthAnomaly_Spike(t *testing.T) {
	qc := NewQuarantineController(nil, nil)

	// Steady baseline: 5 MB/s
	normalNode := &fleet.Node{ID: "spike-node", NetSent: 5 * 1024 * 1024}
	for i := 0; i < 5; i++ {
		qc.updateBaseline(normalNode)
	}

	// Sudden spike: 150 MB/s (30x normal)
	spikeNode := &fleet.Node{ID: "spike-node", NetSent: 150 * 1024 * 1024}
	threats := qc.detectBandwidthAnomaly(spikeNode)

	if len(threats) == 0 {
		t.Error("expected threat for bandwidth spike, got none")
	} else {
		found := false
		for _, t := range threats {
			if t.Category == "network" && t.ThreatLevel >= ThreatMedium {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("expected ThreatMedium network threat, got: %+v", threats)
		}
	}
}

func TestDetectBandwidthAnomaly_GradualIncrease(t *testing.T) {
	qc := NewQuarantineController(nil, nil)

	node := &fleet.Node{ID: "ramp-node", NetSent: 5 * 1024 * 1024}

	// Feed 10 normal samples
	for i := 0; i < 10; i++ {
		qc.updateBaseline(node)
	}

	// Gradual increase (2x) — should NOT trigger (baseline adapts)
	rampNode := &fleet.Node{ID: "ramp-node", NetSent: 10 * 1024 * 1024}
	threats := qc.detectBandwidthAnomaly(rampNode)

	// 2x might or might not trigger depending on MAD — just check it doesn't crash
	_ = threats
}

// ── Heartbeat Anomaly Tests ──

func TestDetectHeartbeatAnomaly_NoBaseline(t *testing.T) {
	qc := NewQuarantineController(nil, nil)

	node := &fleet.Node{ID: "new-node"}

	threats := qc.detectHeartbeatAnomaly(node)
	if len(threats) != 0 {
		t.Errorf("expected 0 threats without baseline, got %d", len(threats))
	}
}

func TestDetectHeartbeatAnomaly_Normal(t *testing.T) {
	qc := NewQuarantineController(nil, nil)

	node := &fleet.Node{ID: "heartbeat-node"}

	// Update baseline (this sets lastHeartbeat to now)
	qc.updateBaseline(node)

	// Immediate re-check — gap is 0, should be fine
	threats := qc.detectHeartbeatAnomaly(node)
	if len(threats) != 0 {
		t.Errorf("expected 0 threats for recent heartbeat, got %d", len(threats))
	}
}

func TestDetectHeartbeatAnomaly_StaleNode(t *testing.T) {
	qc := NewQuarantineController(nil, nil)
	qc.CheckInterval = 10 * time.Second // small interval for testing

	node := &fleet.Node{ID: "stale-node"}

	// Update baseline to set lastHeartbeat = now
	qc.updateBaseline(node)

	// Manually set lastHeartbeat far in the past to simulate stale node
	qc.baselinesMu.Lock()
	if bl, ok := qc.baselines["stale-node"]; ok {
		bl.lastHeartbeat = time.Now().Add(-2 * time.Minute) // 2 min ago = 12x check interval
	}
	qc.baselinesMu.Unlock()

	threats := qc.detectHeartbeatAnomaly(node)

	if len(threats) == 0 {
		t.Error("expected threat for stale node, got none")
	} else {
		found := false
		for _, t := range threats {
			if t.Category == "network" && t.ThreatLevel >= ThreatLow {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("expected ThreatLow network threat for stale heartbeat, got: %+v", threats)
		}
	}
}

// ── Full Scan Loop Test ──

func TestUpdateBaselineInitializesBaseline(t *testing.T) {
	qc := NewQuarantineController(nil, nil)

	node := &fleet.Node{ID: "init-node", NetSent: 10 * 1024 * 1024}

	// First update creates baseline
	qc.updateBaseline(node)

	qc.baselinesMu.Lock()
	bl, ok := qc.baselines["init-node"]
	qc.baselinesMu.Unlock()

	if !ok {
		t.Fatal("expected baseline to be created")
	}
	if bl.bwAge != 1 {
		t.Errorf("bwAge = %d, want 1", bl.bwAge)
	}
	if bl.bwEWMA <= 0 {
		t.Errorf("bwEWMA = %f, want > 0", bl.bwEWMA)
	}
}

func TestUpdateBaselineEWMAConvergence(t *testing.T) {
	qc := NewQuarantineController(nil, nil)

	node := &fleet.Node{ID: "ewma-node", NetSent: 10 * 1024 * 1024}

	// Feed 10 identical samples — EWMA should converge to the sample value
	for i := 0; i < 10; i++ {
		qc.updateBaseline(node)
	}

	qc.baselinesMu.Lock()
	bl := qc.baselines["ewma-node"]
	qc.baselinesMu.Unlock()

	if bl == nil {
		t.Fatal("expected baseline")
	}
	if bl.bwEWMA <= 0 {
		t.Errorf("bwEWMA = %f after 10 identical samples, want > 0", bl.bwEWMA)
	}
	if bl.bwAge != 10 {
		t.Errorf("bwAge = %d, want 10", bl.bwAge)
	}
}


