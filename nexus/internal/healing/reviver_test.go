package healing

import (
	"context"
	"sync"
	"testing"
	"time"
)

// ── REAL REVIVER TEST ──

// testReviver records calls to Revive for verification.
type testReviver struct {
	mu       sync.Mutex
	calls    []string
	resets   []string
	callCh   chan string
}

func newTestReviver() *testReviver {
	return &testReviver{
		callCh: make(chan string, 10),
	}
}

func (t *testReviver) Name() string { return "test" }

func (t *testReviver) Revive(ctx context.Context, nodeID string) error {
	t.mu.Lock()
	t.calls = append(t.calls, nodeID)
	t.mu.Unlock()
	t.callCh <- nodeID
	return nil
}

func (t *testReviver) ResetBackoff(nodeID string) {
	t.mu.Lock()
	t.resets = append(t.resets, nodeID)
	t.mu.Unlock()
}

func (t *testReviver) CallCount() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.calls)
}

// ── KEY INSIGHT ──
// Healing engine's diagnose() only returns "restart_or_reprovision" when
// CPU < 95 AND RAM < 95 AND Disk < 95 AND LastSeen > 30s ago.
// Tests must use long-ago LastSeen with low resources to trigger Revive.

// ── TEST: HealEngine calls Revive when node is unreachable ──

func TestHealingCallsReviverOnUnhealthyNode(t *testing.T) {
	e := NewEngine()
	rev := newTestReviver()
	e.SetReviver(rev)

	// Report an unreachable node — low resources but LastSeen > 30s
	e.ReportHealth(NodeHealth{
		NodeID:      "test-node-1",
		Status:      HealthUnhealthy,
		CPUPercent:  50.0,
		RAMPercent:  40.0,
		DiskPercent: 30.0,
		Uptime:      5 * time.Minute,
		LastSeen:    time.Now().Add(-2 * time.Minute), // >30s ago → node_unreachable
	})

	// Wait for healNode to trigger Revive
	select {
	case nodeID := <-rev.callCh:
		if nodeID != "test-node-1" {
			t.Errorf("Expected revive for test-node-1, got %s", nodeID)
		}
		t.Log("Revive called correctly!")
	case <-time.After(2 * time.Second):
		t.Fatal("Expected Revive to be called within 2s for unreachable node")
	}

	// Verify repair was recorded
	repairs := e.GetRepairs("test-node-1")
	if len(repairs) == 0 {
		t.Fatal("Expected at least 1 repair record")
	}
	t.Logf("Repair: %s → %s", repairs[0].Action, repairs[0].Result)
}

// ── TEST: HealEngine does NOT call Revive for healthy node ──

func TestHealingDoesNotReviveHealthyNode(t *testing.T) {
	e := NewEngine()
	rev := newTestReviver()
	e.SetReviver(rev)

	e.ReportHealth(NodeHealth{
		NodeID:      "test-node-healthy",
		Status:      HealthHealthy,
		CPUPercent:  25.0,
		RAMPercent:  40.0,
		DiskPercent: 50.0,
		Uptime:      24 * time.Hour,
		LastSeen:    time.Now(),
	})

	time.Sleep(300 * time.Millisecond)

	if rev.CallCount() != 0 {
		t.Errorf("Expected 0 Revive calls for healthy node, got %d", rev.CallCount())
	}
}

// ── TEST: Degraded → unhealthy (unreachable) → revive ──

func TestDegradedToUnhealthyFlow(t *testing.T) {
	e := NewEngine()
	rev := newTestReviver()
	e.SetReviver(rev)

	// First report degraded with recent LastSeen — no revive
	e.ReportHealth(NodeHealth{
		NodeID:      "test-node-flow",
		Status:      HealthDegraded,
		CPUPercent:  88.0,
		RAMPercent:  60.0,
		DiskPercent: 50.0,
		Uptime:      10 * time.Minute,
		LastSeen:    time.Now(),
	})

	time.Sleep(200 * time.Millisecond)
	if rev.CallCount() != 0 {
		t.Fatal("Should not revive degraded node with recent LastSeen")
	}

	// Now node is unreachable — LastSeen > 30s
	e.ReportHealth(NodeHealth{
		NodeID:      "test-node-flow",
		Status:      HealthUnhealthy,
		CPUPercent:  50,
		RAMPercent:  50,
		DiskPercent: 50,
		Uptime:      0,
		LastSeen:    time.Now().Add(-2 * time.Minute),
	})

	select {
	case nodeID := <-rev.callCh:
		if nodeID != "test-node-flow" {
			t.Errorf("Expected revive for test-node-flow, got %s", nodeID)
		}
		t.Log("Degraded → Unreachable → Revive triggered correctly")
	case <-time.After(2 * time.Second):
		t.Fatal("Expected Revive within 2s after unreachable report")
	}
}

// ── TEST: Multiple nodes get independent revives ──

func TestMultipleNodeRevives(t *testing.T) {
	e := NewEngine()
	rev := newTestReviver()
	e.SetReviver(rev)

	// Report 3 unreachable nodes (low resources, old LastSeen)
	for i := 0; i < 3; i++ {
		nodeID := "multi-node-" + string(rune('1'+i))
		e.ReportHealth(NodeHealth{
			NodeID:      nodeID,
			Status:      HealthUnhealthy,
			CPUPercent:  50,
			RAMPercent:  50,
			DiskPercent: 50,
			Uptime:      0,
			LastSeen:    time.Now().Add(-5 * time.Minute),
		})
	}

	// Wait for all 3 revives
	received := make(map[string]bool)
	for i := 0; i < 3; i++ {
		select {
		case nodeID := <-rev.callCh:
			received[nodeID] = true
			t.Logf("Revived: %s", nodeID)
		case <-time.After(3 * time.Second):
			t.Fatalf("Expected %d revives, got %d", 3, i)
		}
	}

	for i := 0; i < 3; i++ {
		nodeID := "multi-node-" + string(rune('1'+i))
		if !received[nodeID] {
			t.Errorf("Missing revive for %s", nodeID)
		}
	}
}

// ── TEST: onRepair callback is called ──

func TestOnRepairCallbackCalled(t *testing.T) {
	e := NewEngine()
	rev := newTestReviver()
	e.SetReviver(rev)

	repairCalled := make(chan string, 5)
	e.OnRepair(func(action RepairAction) {
		repairCalled <- action.NodeID
	})

	e.ReportHealth(NodeHealth{
		NodeID:      "callback-test",
		Status:      HealthUnhealthy,
		CPUPercent:  50,
		RAMPercent:  50,
		DiskPercent: 50,
		Uptime:      0,
		LastSeen:    time.Now().Add(-5 * time.Minute),
	})

	select {
	case nodeID := <-repairCalled:
		if nodeID != "callback-test" {
			t.Errorf("Expected callback-test, got %s", nodeID)
		}
		t.Log("onRepair callback triggered correctly")
	case <-time.After(2 * time.Second):
		t.Fatal("Expected OnRepair callback within 2s")
	}
}
