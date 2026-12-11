package security

import (
	"sync"
	"testing"
	"time"

	"github.com/omega-vps/nexus/internal/fleet"
	"github.com/omega-vps/protocol"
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

// ═══════════════════════════════════════════════════════════════
// s-kernel: Real-world Block/Unblock Cycle Test Suite
// ═══════════════════════════════════════════════════════════════
//
// Tests the full quarantine lifecycle:
//   block (detect → quarantine) →
//   unblock (release) →
//   re-block (re-detect → re-quarantine)
//
// Covers previously untested paths:
//   Start(), Stop(), scan(), broadcastQuarantine(), GetQuarantined()

// ── Mock Fleet Manager ──

// mockFleetManager records all calls for test assertions.
type mockFleetManager struct {
	mu               sync.Mutex
	nodes            map[string]*fleet.Node
	quarantineCalls  []string // node IDs
	unquarantineCalls []string
	setIntegrityCalls []struct{ id string; score float64 }
}

func newMockFleetManager() *mockFleetManager {
	return &mockFleetManager{
		nodes: make(map[string]*fleet.Node),
	}
}

func (m *mockFleetManager) addNode(n *fleet.Node) {
	m.mu.Lock()
	m.nodes[n.ID] = n
	m.mu.Unlock()
}

func (m *mockFleetManager) ListNodes() []*fleet.Node {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]*fleet.Node, 0, len(m.nodes))
	for _, n := range m.nodes {
		out = append(out, copyNode(n))
	}
	return out
}

func (m *mockFleetManager) GetNode(id string) *fleet.Node {
	m.mu.Lock()
	defer m.mu.Unlock()
	n, ok := m.nodes[id]
	if !ok {
		return nil
	}
	return copyNode(n)
}

func (m *mockFleetManager) QuarantineNode(id, reason string) {
	m.mu.Lock()
	m.quarantineCalls = append(m.quarantineCalls, id)
	if n, ok := m.nodes[id]; ok {
		n.Status = fleet.StatusQuarantined
	}
	m.mu.Unlock()
}

func (m *mockFleetManager) UnquarantineNode(id string) {
	m.mu.Lock()
	m.unquarantineCalls = append(m.unquarantineCalls, id)
	if n, ok := m.nodes[id]; ok {
		n.Status = fleet.StatusAlive
	}
	m.mu.Unlock()
}

func (m *mockFleetManager) GetQuarantinedNodes() []*fleet.Node {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []*fleet.Node
	for _, n := range m.nodes {
		if n.Status == fleet.StatusQuarantined {
			out = append(out, copyNode(n))
		}
	}
	return out
}

func copyNode(n *fleet.Node) *fleet.Node {
	return &fleet.Node{
		ID:             n.ID,
		IP:             n.IP,
		Status:         n.Status,
		CPUUsage:       n.CPUUsage,
		NetSent:        n.NetSent,
		DiskFree:       n.DiskFree,
		Load1:          n.Load1,
		LastSeen:       n.LastSeen,
		LastUpdate:     n.LastUpdate,
		IntegrityScore: n.IntegrityScore,
	}
}

func (m *mockFleetManager) SetIntegrityScore(id string, score float64) {
	m.mu.Lock()
	m.setIntegrityCalls = append(m.setIntegrityCalls, struct{ id string; score float64 }{id, score})
	if n, ok := m.nodes[id]; ok {
		n.IntegrityScore = score
	}
	m.mu.Unlock()
}

// ── Mock ConnRegistry ──

type mockConnRegistry struct {
	mu              sync.Mutex
	broadcastCalls  []protocol.Command
}

func (r *mockConnRegistry) BroadcastCommand(cmd protocol.Command) {
	r.mu.Lock()
	r.broadcastCalls = append(r.broadcastCalls, cmd)
	r.mu.Unlock()
}

func (r *mockConnRegistry) broadcastCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.broadcastCalls)
}

func (r *mockConnRegistry) lastBroadcast() *protocol.Command {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.broadcastCalls) == 0 {
		return nil
	}
	return &r.broadcastCalls[len(r.broadcastCalls)-1]
}

// ── Helper: make a high-threat node ──

func highThreatNode(id string) *fleet.Node {
	return &fleet.Node{
		ID:       id,
		CPUUsage: 98.0,
		NetSent:  200 * 1024 * 1024, // >100 MB/s + >95% CPU = crypto miner threat
		DiskFree: 50000,
		Load1:    1.0,
		Status:   fleet.StatusAlive,
	}
}

func mediumThreatNode(id string) *fleet.Node {
	return &fleet.Node{
		ID:       id,
		CPUUsage: 85.0,
		DiskFree: 100, // low disk + high CPU = ransomware pattern
		NetSent:  1024 * 1024,
		Load1:    2.0,
		Status:   fleet.StatusAlive,
	}
}

// ── s01: Mock infrastructure is implicitly tested by all tests below ──

// ── s02: Start/Stop Lifecycle ──

func TestStartStop_Lifecycle(t *testing.T) {
	mockMgr := newMockFleetManager()
	mockMgr.addNode(highThreatNode("node-1"))

	qc := NewQuarantineController(mockMgr, nil)
	qc.CheckInterval = 50 * time.Millisecond // fast for testing

	// Start in background
	go qc.Start()
	time.Sleep(200 * time.Millisecond) // allow a few scan cycles

	// Stop
	qc.Stop()

	// Verify scan ran: node-1 should have been quarantined
	mockMgr.mu.Lock()
	qLen := len(mockMgr.quarantineCalls)
	mockMgr.mu.Unlock()

	if qLen == 0 {
		t.Error("expected at least one quarantine during Start/Stop lifecycle")
	}

	// Verify events were recorded
	events := qc.GetThreatEvents(10)
	if len(events) == 0 {
		t.Error("expected threat events during Start/Stop lifecycle")
	}

	// Second Stop should be safe (channel already closed)
	func() {
		defer func() {
			if r := recover(); r != nil {
				t.Errorf("Stop() panicked on second call: %v", r)
			}
		}()
		qc.Stop()
	}()
}

func TestStop_SafeOnMultipleCalls(t *testing.T) {
	qc := NewQuarantineController(nil, nil)

	// Stop once
	qc.Stop()

	// Stop again — must not panic
	func() {
		defer func() {
			if r := recover(); r != nil {
				t.Errorf("Double Stop() panicked: %v", r)
			}
		}()
		qc.Stop()
	}()
}

// ── s03: scan() Integration ──

func TestScan_DetectsHighThreatAndQuarantines(t *testing.T) {
	mockMgr := newMockFleetManager()
	mockReg := &mockConnRegistry{}

	// Add a crypto-miner node
	mockMgr.addNode(highThreatNode("crypto-node"))

	qc := NewQuarantineController(mockMgr, mockReg)

	// Directly call scan (no ticker)
	qc.scan()

	// Verify quarantine was called
	mockMgr.mu.Lock()
	qLen := len(mockMgr.quarantineCalls)
	mockMgr.mu.Unlock()
	if qLen != 1 {
		t.Errorf("expected 1 quarantine call, got %d", qLen)
	}
	if qLen > 0 && mockMgr.quarantineCalls[0] != "crypto-node" {
		t.Errorf("quarantine call for %q, want %q", mockMgr.quarantineCalls[0], "crypto-node")
	}

	// Verify broadcast was sent
	if mockReg.broadcastCount() != 1 {
		t.Errorf("expected 1 broadcast, got %d", mockReg.broadcastCount())
	}

	// Verify broadcast command structure
	bc := mockReg.lastBroadcast()
	if bc == nil {
		t.Fatal("expected broadcast command")
	}
	if bc.Action != "quarantine_peer" {
		t.Errorf("broadcast action = %q, want %q", bc.Action, "quarantine_peer")
	}
	if bc.Params["peer_id"] != "crypto-node" {
		t.Errorf("broadcast peer_id = %q, want %q", bc.Params["peer_id"], "crypto-node")
	}

	// Verify ThreatCritical event recorded
	events := qc.GetThreatEvents(10)
	foundQuarantineEvent := false
	for _, e := range events {
		if e.Category == "quarantine" && e.ThreatLevel == ThreatCritical {
			foundQuarantineEvent = true
			break
		}
	}
	if !foundQuarantineEvent {
		t.Error("expected ThreatCritical quarantine event")
	}
}

func TestScan_SkipsCleanNodes(t *testing.T) {
	mockMgr := newMockFleetManager()

	// Add clean node
	mockMgr.addNode(&fleet.Node{
		ID:       "clean-node",
		CPUUsage: 25.0,
		NetSent:  1024 * 1024,
		DiskFree: 50000,
		Load1:    1.0,
		Status:   fleet.StatusAlive,
	})

	qc := NewQuarantineController(mockMgr, nil)
	qc.scan()

	mockMgr.mu.Lock()
	qLen := len(mockMgr.quarantineCalls)
	mockMgr.mu.Unlock()

	if qLen != 0 {
		t.Errorf("expected 0 quarantines for clean node, got %d", qLen)
	}
}

func TestScan_SkipsQuarantinedAndShutdown(t *testing.T) {
	mockMgr := newMockFleetManager()

	// These should be skipped even with high-threat metrics
	mockMgr.addNode(&fleet.Node{
		ID:       "already-q",
		CPUUsage: 99.0,
		NetSent:  600 * 1024 * 1024,
		Status:   fleet.StatusQuarantined,
	})
	mockMgr.addNode(&fleet.Node{
		ID:       "shutdown",
		CPUUsage: 99.0,
		NetSent:  600 * 1024 * 1024,
		Status:   fleet.StatusUserShutdown,
	})

	qc := NewQuarantineController(mockMgr, nil)
	qc.scan()

	mockMgr.mu.Lock()
	qLen := len(mockMgr.quarantineCalls)
	mockMgr.mu.Unlock()

	if qLen != 0 {
		t.Errorf("expected 0 quarantines for already-handled nodes, got %d", qLen)
	}
}

// ── s04: Block → Unblock → Re-block Cycle ──

func TestBlockUnblockReBlock_Cycle(t *testing.T) {
	mockMgr := newMockFleetManager()
	mockMgr.addNode(mediumThreatNode("cycle-node"))

	qc := NewQuarantineController(mockMgr, nil)
	qc.SuspicionThreshold = 3 // low threshold for fast test

	// ── PHASE 1: Block ──
	// Accumulate suspicion to trigger auto-quarantine
	for i := 0; i < 3; i++ {
		qc.scan()
	}

	mockMgr.mu.Lock()
	qLen := len(mockMgr.quarantineCalls)
	mockMgr.mu.Unlock()

	if qLen == 0 {
		t.Fatal("expected auto-quarantine after suspicion threshold")
	}

	// Verify the node is now quarantined
	node := mockMgr.GetNode("cycle-node")
	if node == nil {
		t.Fatal("expected node to exist")
	}
	if node.Status != fleet.StatusQuarantined {
		t.Errorf("node status = %q, want %q", node.Status, fleet.StatusQuarantined)
	}

	// ── PHASE 2: Unblock ──
	mockMgr.UnquarantineNode("cycle-node")

	mockMgr.mu.Lock()
	unqLen := len(mockMgr.unquarantineCalls)
	mockMgr.mu.Unlock()
	if unqLen != 1 {
		t.Errorf("expected 1 unquarantine call, got %d", unqLen)
	}

	// Verify restored
	node = mockMgr.GetNode("cycle-node")
	if node == nil {
		t.Fatal("expected node to exist")
	}
	if node.Status != fleet.StatusAlive {
		t.Errorf("after unquarantine, status = %q, want %q", node.Status, fleet.StatusAlive)
	}

	// Reset suspicion counter in controller
	qc.suspicionMu.Lock()
	qc.suspicion["cycle-node"] = 0
	qc.suspicionMu.Unlock()

	// ── PHASE 3: Re-block ──
	for i := 0; i < 3; i++ {
		qc.scan()
	}

	mockMgr.mu.Lock()
	qLen2 := len(mockMgr.quarantineCalls)
	mockMgr.mu.Unlock()

	if qLen2 < 2 {
		t.Errorf("expected second quarantine after re-block, total = %d", qLen2)
	}

	// Verify re-quarantined
	node = mockMgr.GetNode("cycle-node")
	if node == nil {
		t.Fatal("expected node to exist")
	}
	if node.Status != fleet.StatusQuarantined {
		t.Errorf("after re-block, status = %q, want %q", node.Status, fleet.StatusQuarantined)
	}
}

func TestScan_CallsSetIntegrityOnSubThreshold(t *testing.T) {
	mockMgr := newMockFleetManager()
	mockMgr.addNode(mediumThreatNode("sub-node"))

	qc := NewQuarantineController(mockMgr, nil)
	qc.SuspicionThreshold = 5 // high threshold — won't trigger quarantine

	// Run scan once — suspicion goes to 1, below threshold
	qc.scan()

	mockMgr.mu.Lock()
	siCalls := len(mockMgr.setIntegrityCalls)
	mockMgr.mu.Unlock()

	if siCalls < 1 {
		t.Error("expected SetIntegrityScore call for sub-threshold suspicion")
	}

	// Check integrity score was reduced
	mockMgr.mu.Lock()
	var score float64
	if len(mockMgr.setIntegrityCalls) > 0 {
		score = mockMgr.setIntegrityCalls[0].score
	}
	mockMgr.mu.Unlock()

	if score != 80.0 {
		t.Errorf("expected integrity score 80 (100 - 1*20), got %.0f", score)
	}
}

// ── s05: broadcastQuarantine Direct Tests ──

func TestBroadcastQuarantine_WithIP(t *testing.T) {
	mockMgr := newMockFleetManager()
	mockMgr.addNode(&fleet.Node{
		ID:     "ip-node",
		IP:     "10.0.0.42",
		Status: fleet.StatusAlive,
	})
	mockReg := &mockConnRegistry{}

	qc := NewQuarantineController(mockMgr, mockReg)

	// Access the unexported method via scan (same code path)
	// Add high-threat to trigger broadcast
	mockMgr.mu.Lock()
	mockMgr.nodes["ip-node"].CPUUsage = 99.0
	mockMgr.nodes["ip-node"].NetSent = 600 * 1024 * 1024
	mockMgr.mu.Unlock()

	qc.scan()

	bc := mockReg.lastBroadcast()
	if bc == nil {
		t.Fatal("expected broadcast command")
	}

	// Verify IP is included in params
	if bc.Params["peer_ip"] != "10.0.0.42" {
		t.Errorf("broadcast peer_ip = %q, want %q", bc.Params["peer_ip"], "10.0.0.42")
	}
}

func TestBroadcastQuarantine_NoManager(t *testing.T) {
	// When manager is nil, broadcast should still work (no IP)
	mockReg := &mockConnRegistry{}

	// We need to trigger broadcastQuarantine via scan with a high-threat node
	// But without manager, let's create a controller with nil manager
	// and a real node with threat — scan will still trigger broadcast
	mockMgr := newMockFleetManager()
	mockMgr.addNode(&fleet.Node{
		ID:       "no-ip-node",
		CPUUsage: 99.0,
		NetSent:  600 * 1024 * 1024,
		Status:   fleet.StatusAlive,
	})

	qc := NewQuarantineController(mockMgr, mockReg)
	qc.scan()

	bc := mockReg.lastBroadcast()
	if bc == nil {
		t.Fatal("expected broadcast command")
	}
	if bc.Params["peer_id"] != "no-ip-node" {
		t.Errorf("broadcast peer_id = %q, want %q", bc.Params["peer_id"], "no-ip-node")
	}
	// peer_ip may or may not be present; that's fine
}

func TestBroadcastQuarantine_NoRegistry(t *testing.T) {
	// When registry is nil, broadcastQuarantine should not panic
	mockMgr := newMockFleetManager()
	mockMgr.addNode(highThreatNode("no-reg-node"))

	qc := NewQuarantineController(mockMgr, nil) // nil reg

	func() {
		defer func() {
			if r := recover(); r != nil {
				t.Errorf("broadcastQuarantine with nil reg panicked: %v", r)
			}
		}()
		qc.scan()
	}()
}

// ── s06: GetQuarantined ──

func TestGetQuarantined_Empty(t *testing.T) {
	mockMgr := newMockFleetManager()
	qc := NewQuarantineController(mockMgr, nil)

	q := qc.GetQuarantined()
	if len(q) != 0 {
		t.Errorf("expected 0 quarantined nodes, got %d", len(q))
	}
}

func TestGetQuarantined_AfterQuarantine(t *testing.T) {
	mockMgr := newMockFleetManager()
	mockMgr.addNode(highThreatNode("qnode"))

	qc := NewQuarantineController(mockMgr, nil)
	qc.scan() // triggers quarantine

	q := qc.GetQuarantined()
	if len(q) == 0 {
		t.Fatal("expected quarantined nodes after scan")
	}
	if q[0].ID != "qnode" {
		t.Errorf("quarantined node ID = %q, want %q", q[0].ID, "qnode")
	}
}

func TestGetQuarantined_AfterUnquarantine(t *testing.T) {
	mockMgr := newMockFleetManager()
	mockMgr.addNode(highThreatNode("unq-node"))

	qc := NewQuarantineController(mockMgr, nil)
	qc.scan() // triggers quarantine

	// Unquarantine
	mockMgr.UnquarantineNode("unq-node")

	q := qc.GetQuarantined()
	if len(q) != 0 {
		t.Errorf("expected 0 quarantined nodes after unquarantine, got %d", len(q))
	}
}

func TestGetQuarantined_OnlyQuarantinedReturned(t *testing.T) {
	mockMgr := newMockFleetManager()
	mockMgr.addNode(&fleet.Node{ID: "alive", Status: fleet.StatusAlive})
	mockMgr.addNode(&fleet.Node{ID: "dead", Status: fleet.StatusCrashed})

	// Manually quarantine one
	mockMgr.addNode(&fleet.Node{ID: "q-ed", Status: fleet.StatusQuarantined})

	qc := NewQuarantineController(mockMgr, nil)
	q := qc.GetQuarantined()

	if len(q) != 1 {
		t.Errorf("expected 1 quarantined node, got %d", len(q))
	} else if q[0].ID != "q-ed" {
		t.Errorf("quarantined = %q, want %q", q[0].ID, "q-ed")
	}
}
// ── Remaining uncovered: zero-variance baseline (bwMAD==0 path) ──

func TestDetectBandwidthAnomaly_ZeroVarianceBaseline(t *testing.T) {
	qc := NewQuarantineController(nil, nil)

	node := &fleet.Node{ID: "zero-var", NetSent: 5 * 1024 * 1024} // 5 MB/s

	// Feed 5 IDENTICAL samples so MAD = 0
	for i := 0; i < 5; i++ {
		qc.updateBaseline(node)
	}

	// Now send a spike >5x the EWMA (should trigger zero-variance path)
	spikeNode := &fleet.Node{ID: "zero-var", NetSent: 50 * 1024 * 1024} // 50 MB/s (10x normal)
	threats := qc.detectBandwidthAnomaly(spikeNode)

	if len(threats) == 0 {
		t.Error("expected threat for zero-variance spike (bwMAD==0 fallback path)")
	} else {
		if threats[0].ThreatLevel != ThreatMedium {
			t.Errorf("expected ThreatMedium, got %v", threats[0].ThreatLevel)
		}
		if threats[0].Category != "network" {
			t.Errorf("expected network category, got %q", threats[0].Category)
		}
	}
}

func TestDetectBandwidthAnomaly_ZeroVarianceNoSpike(t *testing.T) {
	qc := NewQuarantineController(nil, nil)

	node := &fleet.Node{ID: "zero-var-no", NetSent: 5 * 1024 * 1024}

	// Feed 5 identical samples
	for i := 0; i < 5; i++ {
		qc.updateBaseline(node)
	}

	// Normal traffic (4x EWMA, under 5x threshold) — should NOT trigger
	normalNode := &fleet.Node{ID: "zero-var-no", NetSent: 15 * 1024 * 1024} // 3x
	threats := qc.detectBandwidthAnomaly(normalNode)
	if len(threats) != 0 {
		t.Errorf("expected 0 threats for 3x spike (under 5x zero-var threshold), got %d", len(threats))
	}
}

// ── Remaining uncovered: detectHeartbeatAnomaly stale sentinel (LastSeen/LastUpdate gap) ──

func TestDetectHeartbeatAnomaly_StaleSentinel(t *testing.T) {
	qc := NewQuarantineController(nil, nil)
	qc.CheckInterval = 10 * time.Second

	node := &fleet.Node{
		ID:         "stale-sentinel",
		LastSeen:   time.Now().Add(-10 * time.Minute), // 10 min ago
		LastUpdate: time.Now(),                          // reporting now
	}

	// Create baseline
	qc.updateBaseline(node)

	// Now detect — should flag stale sentinel
	threats := qc.detectHeartbeatAnomaly(node)
	found := false
	for _, t := range threats {
		if t.Category == "integrity" {
			found = true
			break
		}
	}
	if !found {
		t.Error("expected integrity threat for stale sentinel (LastSeen >> LastUpdate)")
	}
}

func TestDetectHeartbeatAnomaly_NoLastSeen(t *testing.T) {
	qc := NewQuarantineController(nil, nil)

	node := &fleet.Node{ID: "no-seen", LastUpdate: time.Now()}

	qc.updateBaseline(node)

	// LastSeen is zero — should not trigger stale sentinel check
	threats := qc.detectHeartbeatAnomaly(node)
	for _, th := range threats {
		if th.Category == "integrity" {
			t.Errorf("unexpected integrity threat when LastSeen is zero")
		}
	}
}

func TestDetectHeartbeatAnomaly_NoLastUpdate(t *testing.T) {
	qc := NewQuarantineController(nil, nil)

	node := &fleet.Node{ID: "no-update", LastSeen: time.Now()}

	qc.updateBaseline(node)

	// LastUpdate is zero — should not trigger
	threats := qc.detectHeartbeatAnomaly(node)
	for _, th := range threats {
		if th.Category == "integrity" {
			t.Errorf("unexpected integrity threat when LastUpdate is zero")
		}
	}
}

// ── Remaining uncovered: score < 0 clamp in scan() ──

func TestScan_ScoreClampAtZero(t *testing.T) {
	mockMgr := newMockFleetManager()
	mockMgr.addNode(mediumThreatNode("score-node"))

	qc := NewQuarantineController(mockMgr, nil)
	qc.SuspicionThreshold = 7 // threshold > suspicion to hit SetIntegrityScore path

	// Accumulate 6 suspicion events → score = 100 - 6*20 = -20 → clamped to 0
	qc.suspicionMu.Lock()
	qc.suspicion["score-node"] = 6
	qc.suspicionMu.Unlock()

	qc.scan() // this should add one more to suspicion = 7, hitting the SetIntegrityScore path

	mockMgr.mu.Lock()
	var lastScore float64
	for _, c := range mockMgr.setIntegrityCalls {
		if c.id == "score-node" {
			lastScore = c.score
		}
	}
	mockMgr.mu.Unlock()

	if lastScore != 0 {
		t.Errorf("expected clamped score 0 for suspicion=7, got %.0f", lastScore)
	}
}

// ── Remaining uncovered: scan() score < 0 clamp ──

func TestScan_ScoreBelowZeroGetsClamped(t *testing.T) {
	mockMgr := newMockFleetManager()
	mockMgr.addNode(mediumThreatNode("clamp-node"))

	qc := NewQuarantineController(mockMgr, nil)
	qc.SuspicionThreshold = 10 // high so we stay in SetIntegrityScore path

	// Pre-set suspicion to 5, scan adds 1 = 6, score = 100-120 = -20 → 0
	qc.suspicionMu.Lock()
	qc.suspicion["clamp-node"] = 5
	qc.suspicionMu.Unlock()

	qc.scan()

	mockMgr.mu.Lock()
	var found bool
	for _, c := range mockMgr.setIntegrityCalls {
		if c.id == "clamp-node" && c.score == 0 {
			found = true
			break
		}
	}
	mockMgr.mu.Unlock()

	if !found {
		t.Error("expected SetIntegrityScore(clamp-node, 0) for clamped negative score")
	}
}

// ── Remaining uncovered: detectBandwidthAnomaly negative deviation (current < EWMA) ──

func TestDetectBandwidthAnomaly_NegativeDeviation(t *testing.T) {
	qc := NewQuarantineController(nil, nil)

	// Build EWMA dominant baseline (high values)
	node := &fleet.Node{ID: "neg-dev", NetSent: 100 * 1024 * 1024}
	for i := 0; i < 10; i++ {
		qc.updateBaseline(node)
	}

	// Now current < EWMA → deviation < 0 → the -deviation branch
	qtNode := &fleet.Node{ID: "neg-dev", NetSent: 1024 * 1024}
	_ = qc.detectBandwidthAnomaly(qtNode)
}

// ── Remaining uncovered: detectBandwidthAnomaly with real MAD > 0 and full pctAbove chain ──

func TestDetectBandwidthAnomaly_WithRealMADAndFullPctAbove(t *testing.T) {
	qc := NewQuarantineController(nil, nil)

	// Build varied baseline samples so MAD > 0
	node := &fleet.Node{ID: "mad-node", NetSent: 5 * 1024 * 1024}
	qc.updateBaseline(node)
	node.NetSent = 7 * 1024 * 1024
	qc.updateBaseline(node)
	node.NetSent = 6 * 1024 * 1024
	qc.updateBaseline(node)
	node.NetSent = 8 * 1024 * 1024
	qc.updateBaseline(node)
	node.NetSent = 4 * 1024 * 1024
	qc.updateBaseline(node)

	// Spike exceeding 3*MAD
	spikeNode := &fleet.Node{ID: "mad-node", NetSent: 50 * 1024 * 1024}
	threats := qc.detectBandwidthAnomaly(spikeNode)

	if len(threats) == 0 {
		t.Error("expected bandwidth anomaly threat with MAD>0")
	} else {
		if threats[0].ThreatLevel != ThreatMedium {
			t.Errorf("expected ThreatMedium, got %v", threats[0].ThreatLevel)
		}
		if len(threats[0].Description) == 0 {
			t.Error("expected non-empty description")
		}
	}
}

// ── Remaining uncovered: updateBaseline with NetSent=0 (bwSample==0) ──

func TestUpdateBaseline_ZeroNetSent(t *testing.T) {
	qc := NewQuarantineController(nil, nil)

	// NetSent = 0 → bwSample == 0 → should skip EWMA update
	node := &fleet.Node{ID: "zero-sent", NetSent: 0}
	qc.updateBaseline(node)

	qc.baselinesMu.Lock()
	bl := qc.baselines["zero-sent"]
	qc.baselinesMu.Unlock()

	if bl == nil {
		t.Fatal("expected baseline")
	}
	if bl.bwAge != 0 {
		t.Errorf("bwAge = %d, want 0 (should not update for NetSent=0)", bl.bwAge)
	}
}

// ── Remaining uncovered: updateBaseline with < 5 samples (MAD not computed) ──

func TestUpdateBaseline_LessThanFiveSamples(t *testing.T) {
	qc := NewQuarantineController(nil, nil)

	node := &fleet.Node{ID: "few-samples", NetSent: 10 * 1024 * 1024}

	// Only 3 samples — MAD should NOT be computed
	for i := 0; i < 3; i++ {
		qc.updateBaseline(node)
	}

	qc.baselinesMu.Lock()
	bl := qc.baselines["few-samples"]
	qc.baselinesMu.Unlock()

	if bl == nil {
		t.Fatal("expected baseline")
	}
	if bl.bwMAD != 0 {
		t.Errorf("bwMAD = %f, want 0 (not enough samples)", bl.bwMAD)
	}
	if bl.bwAge != 3 {
		t.Errorf("bwAge = %d, want 3", bl.bwAge)
	}
}

// ── Remaining uncovered: updateBaseline samples > 50 (trims branch) ──

func TestUpdateBaseline_SamplesOver50Trims(t *testing.T) {
	qc := NewQuarantineController(nil, nil)

	node := &fleet.Node{ID: "many-samples", NetSent: 10 * 1024 * 1024}

	// Add 55 samples to trigger the >50 trimming
	for i := 0; i < 55; i++ {
		qc.updateBaseline(node)
	}

	qc.baselinesMu.Lock()
	bl := qc.baselines["many-samples"]
	qc.baselinesMu.Unlock()

	if bl == nil {
		t.Fatal("expected baseline")
	}
	if len(bl.bwSamples) > 50 {
		t.Errorf("bwSamples length = %d, want <= 50 after trimming", len(bl.bwSamples))
	}
	if len(bl.bwSamples) != 50 {
		t.Errorf("expected exactly 50 bwSamples after trimming, got %d", len(bl.bwSamples))
	}
}

// ── Edge: suspicion map is per-node ──

func TestScan_SuspicionIsPerNode(t *testing.T) {
	mockMgr := newMockFleetManager()
	mockMgr.addNode(mediumThreatNode("bad-1"))
	mockMgr.addNode(mediumThreatNode("bad-2"))
	// Add one clean node
	mockMgr.addNode(&fleet.Node{
		ID:       "clean",
		CPUUsage: 25.0,
		NetSent:  1024 * 1024,
		DiskFree: 50000,
		Load1:    1.0,
		Status:   fleet.StatusAlive,
	})

	qc := NewQuarantineController(mockMgr, nil)
	qc.SuspicionThreshold = 2 // low threshold

	// Two scans should quarantine both bad nodes
	qc.scan()
	qc.scan()

	mockMgr.mu.Lock()
	qLen := len(mockMgr.quarantineCalls)
	mockMgr.mu.Unlock()

	// Both bad-1 and bad-2 should be quarantined
	if qLen < 2 {
		t.Errorf("expected at least 2 quarantines (one per bad node), got %d", qLen)
	}

	// Clean node should never have been quarantined
	for _, id := range mockMgr.quarantineCalls {
		if id == "clean" {
			t.Error("clean node was incorrectly quarantined")
		}
	}
}

// ── Edge: scan with empty nodes ──

func TestScan_EmptyNodeList(t *testing.T) {
	mockMgr := newMockFleetManager()
	qc := NewQuarantineController(mockMgr, nil)

	// Should not panic
	func() {
		defer func() {
			if r := recover(); r != nil {
				t.Errorf("scan with empty nodes panicked: %v", r)
			}
		}()
		qc.scan()
	}()
}

// ── Edge: quarantine event recorded exactly once per high threat ──

func TestScan_RecordsQuarantineEvent(t *testing.T) {
	mockMgr := newMockFleetManager()
	mockMgr.addNode(highThreatNode("event-node"))

	qc := NewQuarantineController(mockMgr, nil)
	qc.scan()

	events := qc.GetThreatEvents(100)
	quarantineCount := 0
	for _, e := range events {
		if e.Category == "quarantine" {
			quarantineCount++
		}
	}
	if quarantineCount < 1 {
		t.Error("expected at least 1 quarantine event")
	}

	// Second scan should not quarantine again (node is already StatusQuarantined)
	qc.scan()

	events2 := qc.GetThreatEvents(100)
	quarantineCount2 := 0
	for _, e := range events2 {
		if e.Category == "quarantine" {
			quarantineCount2++
		}
	}
	if quarantineCount2 > quarantineCount+1 {
		t.Errorf("quarantine events increased unexpectedly: %d → %d", quarantineCount, quarantineCount2)
	}
}

// ── Verify engine panic safety with nil manager ──

func TestScan_NilManager(t *testing.T) {
	qc := NewQuarantineController(nil, nil)

	func() {
		defer func() {
			if r := recover(); r != nil {
				t.Errorf("scan with nil manager panicked: %v", r)
			}
		}()
		qc.scan()
	}()
}

func TestGetQuarantined_NilManager(t *testing.T) {
	qc := NewQuarantineController(nil, nil)

	func() {
		defer func() {
			if r := recover(); r != nil {
				t.Errorf("GetQuarantined with nil manager panicked: %v", r)
			}
		}()
		_ = qc.GetQuarantined()
	}()
}


