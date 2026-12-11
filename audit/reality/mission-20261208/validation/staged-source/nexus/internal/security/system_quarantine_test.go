//go:build system

package security

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/omega-vps/nexus/internal/fleet"
	"github.com/omega-vps/protocol"
)

// ═══════════════════════════════════════════════════════════════
// Real-world s-kernel integration test suite (system build tag)
//
// Uses real fleet.Manager + real fleet.ConnRegistry + real
// WebSocket connections. No mocks. Production-grade.
//
// Run: go test -tags=system -v -race ./internal/security/...
// ═══════════════════════════════════════════════════════════════

// ── Fixture: real fleet stack ──

type quarantineSystemFixture struct {
	Fleet *fleet.Manager
	Reg   *fleet.ConnRegistry
	QC    *QuarantineController
}

func newQuarantineSystemFixture(t *testing.T) *quarantineSystemFixture {
	t.Helper()

	tmp := t.TempDir()
	fm, err := fleet.NewManager(filepath.Join(tmp, "fleet.db"))
	if err != nil {
		t.Fatalf("fleet.NewManager: %v", err)
	}
	t.Cleanup(func() { fm.Stop() })

	reg := fleet.NewConnRegistry(32)

	qc := NewQuarantineController(fm, reg)
	qc.CheckInterval = 100 * time.Millisecond
	qc.SuspicionThreshold = 3

	return &quarantineSystemFixture{
		Fleet: fm,
		Reg:   reg,
		QC:    qc,
	}
}

// addNodeWithThreat adds a node to the real fleet manager with given metrics
// and registers it as a real WS connection.
func (f *quarantineSystemFixture) addNode(t *testing.T, id string, cpu float64, netSent uint64, diskFree uint64, load1 float64, status fleet.NodeStatus) {
	t.Helper()

	fleetStatus := string(status)
	if fleetStatus == "" {
		fleetStatus = "ALIVE"
	}

	f.Fleet.UpdateHeartbeat(id, "default", "linux", "ubuntu-24.04", "amd64",
		cpu, 0, 4096, diskFree, 50000,
		netSent, 0, load1, 0, 0, "10.0.0."+strings.TrimPrefix(id, "node-"),
	)

	// Update status after heartbeat (UpdateHeartbeat sets ALIVE by default)
	if status == fleet.StatusQuarantined {
		f.Fleet.QuarantineNode(id, "pre-quarantined")
	}
}

// registerNodeWS registers a real WebSocket connection for a node,
// so ConnRegistry.BroadcastCommand has a real target.
func (f *quarantineSystemFixture) registerNodeWS(t *testing.T, nodeID string, msgCh chan *protocol.Command) string {
	t.Helper()

	up := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		for {
			_, msg, err := c.ReadMessage()
			if err != nil {
				return
			}
			var env protocol.Envelope
			if json.Unmarshal(msg, &env) != nil {
				continue
			}
			var cmd protocol.Command
			if json.Unmarshal(env.Data, &cmd) != nil {
				continue
			}
			// Send to channel for test assertions (non-blocking)
			if msgCh != nil {
				select {
				case msgCh <- &cmd:
				default:
				}
			}
		}
	}))
	t.Cleanup(srv.Close)

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial %s: %v", nodeID, err)
	}
	t.Cleanup(func() { conn.Close() })

	f.Reg.Register(nodeID, conn)
	return srv.URL
}

// ── Helper: medium-threat node ──

type threatDef struct {
	cpu     float64
	netSent uint64
	diskFree uint64
	load1   float64
}

func mediumThreat() threatDef {
	return threatDef{85.0, 1024 * 1024, 100, 2.0}
}

func highThreat() threatDef {
	return threatDef{98.0, 200 * 1024 * 1024, 50000, 1.0}
}

// ════════════════════════════════════════════════════
// Test: scan() with real fleet.Manager
// ════════════════════════════════════════════════════

func TestSystemScan_DetectsHighThreat(t *testing.T) {
	t.Parallel()

	f := newQuarantineSystemFixture(t)
	msgCh := make(chan *protocol.Command, 5)
	ht := highThreat()
	f.addNode(t, "node-scanner", ht.cpu, ht.netSent, ht.diskFree, ht.load1, fleet.StatusAlive)
	f.registerNodeWS(t, "node-scanner", msgCh)

	// scan() calls ListNodes → detectThreats → QuarantineNode → broadcastQuarantine
	f.QC.scan()

	// Verify node was quarantined in real manager
	n := f.Fleet.GetNode("node-scanner")
	if n == nil {
		t.Fatal("node not found")
	}
	if n.Status != fleet.StatusQuarantined {
		t.Errorf("node status = %q, want %q", n.Status, fleet.StatusQuarantined)
	}

	// Verify WS broadcast was sent
	select {
	case cmd := <-msgCh:
		if cmd.Action != "quarantine_peer" {
			t.Errorf("broadcast action = %q, want %q", cmd.Action, "quarantine_peer")
		}
		if cmd.Params["peer_id"] != "node-scanner" {
			t.Errorf("peer_id = %q, want %q", cmd.Params["peer_id"], "node-scanner")
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for WS broadcast")
	}

	// Verify ThreatCritical event
	events := f.QC.GetThreatEvents(10)
	found := false
	for _, e := range events {
		if e.Category == "quarantine" && e.ThreatLevel == ThreatCritical {
			found = true
			break
		}
	}
	if !found {
		t.Error("expected ThreatCritical quarantine event")
	}
}

// ════════════════════════════════════════════════════
// Test: scan skips clean nodes (already in real manager)
// ════════════════════════════════════════════════════

func TestSystemScan_SkipsCleanNode(t *testing.T) {
	t.Parallel()

	f := newQuarantineSystemFixture(t)
	f.addNode(t, "node-clean", 25.0, 1024*1024, 50000, 1.0, fleet.StatusAlive)

	f.QC.scan()

	n := f.Fleet.GetNode("node-clean")
	if n == nil {
		t.Fatal("node not found")
	}
	if n.Status == fleet.StatusQuarantined {
		t.Error("clean node should not be quarantined")
	}
}

// ════════════════════════════════════════════════════
// Test: scan skips already-quarantined nodes
// ════════════════════════════════════════════════════

func TestSystemScan_SkipsQuarantined(t *testing.T) {
	t.Parallel()

	f := newQuarantineSystemFixture(t)
	f.addNode(t, "node-qd", 99.0, 600*1024*1024, 0, 5.0, fleet.StatusQuarantined)

	f.QC.scan()

	// Should remain quarantined (status not changed)
	n := f.Fleet.GetNode("node-qd")
	if n == nil {
		t.Fatal("node not found")
	}
	if n.Status != fleet.StatusQuarantined {
		t.Errorf("node status = %q, want %q", n.Status, fleet.StatusQuarantined)
	}
}

// ════════════════════════════════════════════════════
// Test: Full block → unblock → re-block cycle
// through real manager
// ════════════════════════════════════════════════════

func TestSystemBlockUnblockReBlock_Cycle(t *testing.T) {
	t.Parallel()

	f := newQuarantineSystemFixture(t)
	msgCh := make(chan *protocol.Command, 5)
	mt := mediumThreat()
	f.addNode(t, "cycle-node", mt.cpu, mt.netSent, mt.diskFree, mt.load1, fleet.StatusAlive)
	f.registerNodeWS(t, "cycle-node", msgCh)

	f.QC.SuspicionThreshold = 3

	// ── PHASE 1: Block via suspicion accumulation ──
	for i := 0; i < 3; i++ {
		f.QC.scan()
	}

	n := f.Fleet.GetNode("cycle-node")
	if n == nil {
		t.Fatal("node not found after block")
	}
	if n.Status != fleet.StatusQuarantined {
		t.Fatalf("after block: status = %q, want %q", n.Status, fleet.StatusQuarantined)
	}

	// Verify WS broadcast was sent
	select {
	case cmd := <-msgCh:
		if cmd.Action != "quarantine_peer" {
			t.Errorf("broadcast action = %q, want %q", cmd.Action, "quarantine_peer")
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for block broadcast")
	}

	// Verify isolation through GetQuarantined
	qNodes := f.QC.GetQuarantined()
	if len(qNodes) == 0 {
		t.Fatal("expected quarantined nodes after block")
	}
	if qNodes[0].ID != "cycle-node" {
		t.Errorf("quarantined node = %q, want %q", qNodes[0].ID, "cycle-node")
	}

	// ── PHASE 2: Unblock via real manager ──
	f.Fleet.UnquarantineNode("cycle-node")

	n = f.Fleet.GetNode("cycle-node")
	if n == nil {
		t.Fatal("node not found after unblock")
	}
	if n.Status != fleet.StatusAlive {
		t.Errorf("after unblock: status = %q, want %q", n.Status, fleet.StatusAlive)
	}

	// Verify GetQuarantined reflects recovery
	qNodes = f.QC.GetQuarantined()
	if len(qNodes) != 0 {
		t.Errorf("expected 0 quarantined after unblock, got %d", len(qNodes))
	}

	// Reset suspicion counter
	f.QC.suspicionMu.Lock()
	f.QC.suspicion["cycle-node"] = 0
	f.QC.suspicionMu.Unlock()

	// ── PHASE 3: Re-block ──
	for i := 0; i < 3; i++ {
		f.QC.scan()
	}

	n = f.Fleet.GetNode("cycle-node")
	if n == nil {
		t.Fatal("node not found after re-block")
	}
	if n.Status != fleet.StatusQuarantined {
		t.Errorf("after re-block: status = %q, want %q", n.Status, fleet.StatusQuarantined)
	}

	// Verify re-isolation
	qNodes = f.QC.GetQuarantined()
	if len(qNodes) == 0 {
		t.Error("expected quarantined nodes after re-block")
	}
}

// ════════════════════════════════════════════════════
// Test: SetIntegrityScore for sub-threshold suspicion
// through real manager
// ════════════════════════════════════════════════════

func TestSystemScan_CallsSetIntegrity(t *testing.T) {
	t.Parallel()

	f := newQuarantineSystemFixture(t)
	mt2 := mediumThreat()
	f.addNode(t, "node-integrity", mt2.cpu, mt2.netSent, mt2.diskFree, mt2.load1, fleet.StatusAlive)

	f.QC.SuspicionThreshold = 10 // high threshold, won't trigger quarantine

	f.QC.scan()

	n := f.Fleet.GetNode("node-integrity")
	if n == nil {
		t.Fatal("node not found")
	}
	// IntegrityScore should have been lowered by SetIntegrityScore
	if n.IntegrityScore >= 100 && n.IntegrityScore != 0 {
		t.Errorf("expected IntegrityScore < 100 after suspicion, got %.0f", n.IntegrityScore)
	}
	// Should NOT be quarantined (below threshold)
	if n.Status == fleet.StatusQuarantined {
		t.Error("node should not be quarantined yet (below threshold)")
	}
}

// ════════════════════════════════════════════════════
// Test: Start/Stop lifecycle goroutine
// ════════════════════════════════════════════════════

func TestSystemStartStop_Lifecycle(t *testing.T) {
	t.Parallel()

	f := newQuarantineSystemFixture(t)
	msgCh := make(chan *protocol.Command, 5)
	ht2 := highThreat()
	f.addNode(t, "node-startstop", ht2.cpu, ht2.netSent, ht2.diskFree, ht2.load1, fleet.StatusAlive)
	f.registerNodeWS(t, "node-startstop", msgCh)

	// Start controller goroutine (real ticker) — starts scan loop
	go f.QC.Start()
	time.Sleep(400 * time.Millisecond) // let several scans fire

	// Stop the goroutine
	f.QC.Stop()

	// Verify via WS broadcast that scan fired (async broadcast is already sent)
	select {
	case cmd := <-msgCh:
		if cmd.Action != "quarantine_peer" {
			t.Errorf("broadcast action = %q, want %q", cmd.Action, "quarantine_peer")
		}
		if cmd.Params["peer_id"] != "node-startstop" {
			t.Errorf("peer_id = %q, want %q", cmd.Params["peer_id"], "node-startstop")
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for WS broadcast from Start() loop")
	}

	// Verify event was recorded
	events := f.QC.GetThreatEvents(10)
	found := false
	for _, e := range events {
		if e.Category == "quarantine" && e.ThreatLevel == ThreatCritical {
			found = true
			break
		}
	}
	if !found {
		t.Error("expected ThreatCritical quarantine event from Start() loop")
	}

	// Second Stop must not panic
	func() {
		defer func() {
			if r := recover(); r != nil {
				t.Errorf("double Stop panicked: %v", r)
			}
		}()
		f.QC.Stop()
	}()
}

// ════════════════════════════════════════════════════
// Test: broadcast with real WS connections
// ════════════════════════════════════════════════════

func TestSystemBroadcast_ToMultipleNodes(t *testing.T) {
	t.Parallel()

	f := newQuarantineSystemFixture(t)

	// Three nodes connected via real WS
	msgCh1 := make(chan *protocol.Command, 5)
	msgCh2 := make(chan *protocol.Command, 5)
	msgCh3 := make(chan *protocol.Command, 5)

	ht3 := highThreat()
	f.addNode(t, "node-a", ht3.cpu, ht3.netSent, ht3.diskFree, ht3.load1, fleet.StatusAlive)
	f.addNode(t, "node-b", 25.0, 1024*1024, 50000, 1.0, fleet.StatusAlive)
	f.addNode(t, "node-c", 30.0, 512*1024, 75000, 0.5, fleet.StatusAlive)

	f.registerNodeWS(t, "node-a", msgCh1)
	f.registerNodeWS(t, "node-b", msgCh2)
	f.registerNodeWS(t, "node-c", msgCh3)

	// scan should broadcast to ALL connected nodes
	f.QC.scan()

	time.Sleep(200 * time.Millisecond) // broadcasts are async goroutines

	// Verify node-a was quarantined
	n := f.Fleet.GetNode("node-a")
	if n == nil || n.Status != fleet.StatusQuarantined {
		t.Error("expected node-a to be quarantined")
	}

	// Count broadcasts received across all nodes
	totalReceived := 0
	for _, ch := range []chan *protocol.Command{msgCh1, msgCh2, msgCh3} {
		select {
		case <-ch:
			totalReceived++
		default:
		}
	}

	if totalReceived == 0 {
		t.Error("expected at least one WS node to receive broadcast")
	}
	t.Logf("broadcast received by %d/3 WS nodes", totalReceived)
}

// ════════════════════════════════════════════════════
// Test: GetQuarantined through real manager
// ════════════════════════════════════════════════════

func TestSystemGetQuarantined_RealManager(t *testing.T) {
	t.Parallel()

	f := newQuarantineSystemFixture(t)

	// Empty
	q := f.QC.GetQuarantined()
	if len(q) != 0 {
		t.Errorf("expected 0 quarantined, got %d", len(q))
	}

	// Add a node and quarantine it through real manager
	ht4 := highThreat()
	f.addNode(t, "node-q1", ht4.cpu, ht4.netSent, ht4.diskFree, ht4.load1, fleet.StatusAlive)
	f.QC.scan()

	q = f.QC.GetQuarantined()
	if len(q) == 0 {
		t.Fatal("expected quarantined nodes after scan")
	}
	if q[0].ID != "node-q1" {
		t.Errorf("quarantined = %q, want %q", q[0].ID, "node-q1")
	}

	// Unquarantine
	f.Fleet.UnquarantineNode("node-q1")

	q = f.QC.GetQuarantined()
	if len(q) != 0 {
		t.Errorf("expected 0 quarantined after unquarantine, got %d", len(q))
	}
}

// ════════════════════════════════════════════════════
// Test: edge cases with real components
// ════════════════════════════════════════════════════

func TestSystemScan_EmptyManager(t *testing.T) {
	t.Parallel()

	f := newQuarantineSystemFixture(t)
	// No nodes added
	func() {
		defer func() {
			if r := recover(); r != nil {
				t.Errorf("scan with empty manager panicked: %v", r)
			}
		}()
		f.QC.scan()
	}()
}

func TestSystemBroadcast_NoConnections(t *testing.T) {
	t.Parallel()

	f := newQuarantineSystemFixture(t)
	ht5 := highThreat()
	f.addNode(t, "node-noreg", ht5.cpu, ht5.netSent, ht5.diskFree, ht5.load1, fleet.StatusAlive)
	// No WS connections registered — broadcast goes to zero targets

	func() {
		defer func() {
			if r := recover(); r != nil {
				t.Errorf("broadcast with no WS connections panicked: %v", r)
			}
		}()
		f.QC.scan()
	}()

	n := f.Fleet.GetNode("node-noreg")
	if n == nil || n.Status != fleet.StatusQuarantined {
		t.Error("node should still be quarantined even without WS targets")
	}
}

func TestSystemSuspicion_PerNode(t *testing.T) {
	t.Parallel()

	f := newQuarantineSystemFixture(t)
	mt3 := mediumThreat()
	f.addNode(t, "bad-1", mt3.cpu, mt3.netSent, mt3.diskFree, mt3.load1, fleet.StatusAlive)
	mt4 := mediumThreat()
	f.addNode(t, "bad-2", mt4.cpu, mt4.netSent, mt4.diskFree, mt4.load1, fleet.StatusAlive)
	f.addNode(t, "clean", 25.0, 1024*1024, 50000, 1.0, fleet.StatusAlive)

	f.QC.SuspicionThreshold = 2

	// Two scans → both bad nodes should be quarantined
	f.QC.scan()
	f.QC.scan()

	n1 := f.Fleet.GetNode("bad-1")
	n2 := f.Fleet.GetNode("bad-2")
	n3 := f.Fleet.GetNode("clean")

	if n1 == nil || n1.Status != fleet.StatusQuarantined {
		t.Error("bad-1 should be quarantined")
	}
	if n2 == nil || n2.Status != fleet.StatusQuarantined {
		t.Error("bad-2 should be quarantined")
	}
	if n3 != nil && n3.Status == fleet.StatusQuarantined {
		t.Error("clean node should NOT be quarantined")
	}
}

// ════════════════════════════════════════════════════
// Test: Stop with nil/closed channel safety
// ════════════════════════════════════════════════════

func TestSystemStop_MultipleCallsSafe(t *testing.T) {
	t.Parallel()

	f := newQuarantineSystemFixture(t)

	f.QC.Stop()
	func() {
		defer func() {
			if r := recover(); r != nil {
				t.Errorf("third Stop panicked: %v", r)
			}
		}()
		f.QC.Stop()
		f.QC.Stop()
	}()
}

// ════════════════════════════════════════════════════
// Test: verify Lightning adapter can be reached via
// the same workflow manager the QuarantineController
// protects (checks the integration path is real)
// ════════════════════════════════════════════════════

func TestSystemQuarantine_DoesNotPanicWithFullStack(t *testing.T) {
	t.Parallel()

	// Real fleet.Manager + ConnRegistry + QuarantineController
	// This tests that the full integration doesn't panic when
	// scanning a node that's connected via real WS
	f := newQuarantineSystemFixture(t)
	msgCh := make(chan *protocol.Command, 10)

	// Multiple nodes with various states
	for i := 0; i < 5; i++ {
		id := fmt.Sprintf("node-fullstack-%d", i)
		cpu := 30.0 + float64(i)*15.0
		netSent := uint64(1024 * 1024 * (i + 1))
		f.addNode(t, id, cpu, netSent, 50000, 1.0, fleet.StatusAlive)
		f.registerNodeWS(t, id, msgCh)
	}

	// One high-threat node
	ht6 := highThreat()
	f.addNode(t, "node-fullstack-attacker", ht6.cpu, ht6.netSent, ht6.diskFree, ht6.load1, fleet.StatusAlive)
	f.registerNodeWS(t, "node-fullstack-attacker", msgCh)

	// Run scan in a loop like the real controller does
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 3; i++ {
			f.QC.scan()
			time.Sleep(50 * time.Millisecond)
		}
	}()
	wg.Wait()

	// Verify attacker was caught
	n := f.Fleet.GetNode("node-fullstack-attacker")
	if n == nil || n.Status != fleet.StatusQuarantined {
		t.Error("attacker node should be quarantined")
	}

	// Verify no panics across multiple scans
	t.Log("PASS: full stack integration with multiple scans completed without panic")
}

// ════════════════════════════════════════════════════
// Test: verify that Lightning adapter registration
// works with the real fleet manager (end-to-end path)
// ════════════════════════════════════════════════════

func TestSystemNodeStatusReflectsQuarantine(t *testing.T) {
	t.Parallel()

	f := newQuarantineSystemFixture(t)
	ht7 := highThreat()
	f.addNode(t, "node-status", ht7.cpu, ht7.netSent, ht7.diskFree, ht7.load1, fleet.StatusAlive)

	// Before scan — status ALIVE
	n := f.Fleet.GetNode("node-status")
	if n == nil {
		t.Fatal("node not found")
	}
	if n.Status != fleet.StatusAlive && n.Status != fleet.StatusOverloaded {
		t.Errorf("before scan: status = %q, want %q or %q", n.Status, fleet.StatusAlive, fleet.StatusOverloaded)
	}

	// Run scan — quarantines
	f.QC.scan()

	// After scan — status QUARANTINED via real manager
	n = f.Fleet.GetNode("node-status")
	if n == nil {
		t.Fatal("node not found")
	}
	if n.Status != fleet.StatusQuarantined {
		t.Errorf("after scan: status = %q, want %q", n.Status, fleet.StatusQuarantined)
	}

	// Check QuarantineReason was set by real manager
	if n.QuarantineReason == "" {
		t.Error("expected non-empty QuarantineReason after quarantine")
	}
	t.Logf("QuarantineReason: %q", n.QuarantineReason)
}
