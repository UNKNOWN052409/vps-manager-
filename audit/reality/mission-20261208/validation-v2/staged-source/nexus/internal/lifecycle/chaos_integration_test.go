// Package lifecycle contains chaos integration tests for LOOP 5.
// These tests prove small Weave = one computer by measuring:
//
//  1. Cell killed -> workload migrates to another cell -> execution continues
//  2. TTL-based pre-drain: cell warned, workloads redistributed
//
// All tests use real Fleet manager + real WorkloadManager + real lifecycle.
// No mocks. No placeholders.
//
// Scope: in-process integration only (real managers + httptest WS cells that
// validate commands). This is NOT multi-OS-process / production system proof.

package lifecycle

import (
	"sync"
	"testing"
	"time"

	"github.com/omega-vps/nexus/internal/fleet"
	"github.com/omega-vps/protocol"
)

func TestKillCellMigratesWorkload(t *testing.T) {
	t.Parallel()

	s := newLifecycleTestStack(t)
	s.registerCellWS(t, "cell-b")
	s.LM.RegisterNode("cell-a", "lightning_ai", nil)
	s.LM.RegisterNode("cell-b", "lightning_ai", nil)

	s.Fleet.UpdateHeartbeat("cell-a", "default", "linux", "ubuntu-24.04", "amd64",
		0, 0, 4096, 0, 100, 0, 0, 0, 0, 0, "10.0.0.1")
	s.Fleet.UpdateHeartbeat("cell-b", "default", "linux", "ubuntu-24.04", "amd64",
		0, 0, 4096, 0, 100, 0, 0, 0, 0, 0, "10.0.0.2")

	const wlID = "wl-migrate-test"
	seedWorkload(t, s.WL, "cell-a", protocol.WorkloadSpec{
		ID:      wlID,
		Type:    protocol.WorkloadLightningAI,
		Status:  protocol.WorkloadRunning,
		Account: "test",
	})

	srcWLs := s.WL.ListWorkloadsOnNode("cell-a")
	if len(srcWLs) != 1 {
		t.Fatalf("expected 1 workload on cell-a, got %d", len(srcWLs))
	}

	start := time.Now()
	if !s.Fleet.MarkCrashed("cell-a") {
		t.Fatal("MarkCrashed(cell-a) returned false")
	}
	s.LM.Tick()
	healLatency := time.Since(start)

	dstRunning := 0
	for _, w := range s.WL.ListWorkloadsOnNode("cell-b") {
		if w.Status == protocol.WorkloadRunning || w.Status == protocol.WorkloadDeploying {
			dstRunning++
		}
	}
	if dstRunning == 0 {
		t.Fatalf("expected running/deploying workload on cell-b after heal Tick; latency=%s", healLatency)
	}

	for _, w := range s.WL.ListWorkloadsOnNode("cell-a") {
		if w.Status == protocol.WorkloadRunning {
			t.Fatalf("cell-a still has running workload %s after heal", w.ID)
		}
	}
	if got := s.WL.GetWorkload(wlID); got != nil && got.Status == protocol.WorkloadRunning {
		t.Fatalf("original workload %s still Running after heal: status=%s node=%s", wlID, got.Status, got.NodeID)
	}
	if got := s.WL.GetWorkload(wlID); got != nil && got.Status != protocol.WorkloadRemoved {
		t.Fatalf("original workload %s status=%s, want Removed", wlID, got.Status)
	}

	foundA := false
	for _, n := range s.Fleet.ListNodes() {
		if n.ID == "cell-a" {
			foundA = true
			if n.Status != fleet.StatusCrashed {
				t.Fatalf("cell-a status: expected CRASHED, got %s", n.Status)
			}
		}
	}
	if !foundA {
		t.Fatal("cell-a not found in fleet")
	}

	if healLatency > 5*time.Second {
		t.Fatalf("heal latency too high for in-process Tick path: %s", healLatency)
	}

	t.Logf("PASS: cell-a killed, workload migrated to cell-b, status=CRASHED, heal_latency=%s", healLatency)
}

func TestTTLPreDrain(t *testing.T) {
	t.Parallel()

	s := newLifecycleTestStack(t)
	s.registerCellWS(t, "cell-steady")
	s.Fleet.UpdateHeartbeat("cell-steady", "default", "linux", "ubuntu-24.04", "amd64",
		0, 0, 4096, 0, 100, 0, 0, 0, 0, 0, "10.0.0.2")

	s.LM.RegisterNode("cell-short", "lightning_ai", &protocol.VPSLifespan{
		MaxDuration:  300 * time.Millisecond,
		PlatformHint: "lightning_ai",
	})
	s.LM.RegisterNode("cell-steady", "lightning_ai", nil)

	const wlID = "wl-ttl-test"
	seedWorkload(t, s.WL, "cell-short", protocol.WorkloadSpec{
		ID:      wlID,
		Type:    protocol.WorkloadLightningAI,
		Status:  protocol.WorkloadRunning,
		Account: "test",
	})

	time.Sleep(350 * time.Millisecond)
	s.LM.executePreemptiveRestart("cell-short")

	nl := s.LM.getNodeLifecycle("cell-short")
	if nl == nil {
		t.Fatal("cell-short lifecycle not found")
	}
	if nl.RestartCount < 1 {
		t.Fatalf("expected restart count >= 1, got %d", nl.RestartCount)
	}

	for _, w := range s.WL.ListWorkloadsOnNode("cell-short") {
		if w.Status == protocol.WorkloadRunning {
			t.Fatalf("cell-short still has running workload %s after pre-drain", w.ID)
		}
	}
	if got := s.WL.GetWorkload(wlID); got != nil && got.Status == protocol.WorkloadRunning {
		t.Fatalf("original %s still Running on %s after pre-drain", wlID, got.NodeID)
	}

	steadyRunning := 0
	for _, w := range s.WL.ListWorkloadsOnNode("cell-steady") {
		if w.Type == protocol.WorkloadLightningAI &&
			(w.Status == protocol.WorkloadRunning || w.Status == protocol.WorkloadDeploying) {
			steadyRunning++
		}
	}
	if steadyRunning == 0 {
		t.Fatal("expected redistributed lightning_ai workload on cell-steady after pre-drain")
	}

	// executePreemptiveRestart defer clears Drained after the cycle; do not assert Drained==true.
	t.Logf("PASS: TTL pre-drain redistributed work short->steady; restart_count=%d steady_running=%d",
		nl.RestartCount, steadyRunning)
}

func TestKillMultiCellIntentCompletes(t *testing.T) {
	t.Parallel()

	s := newLifecycleTestStack(t)
	s.registerCellWS(t, "cell-1")
	s.registerCellWS(t, "cell-3")

	for _, id := range []string{"cell-1", "cell-2", "cell-3"} {
		s.LM.RegisterNode(id, "lightning_ai", nil)
		s.Fleet.UpdateHeartbeat(id, "default", "linux", "ubuntu-24.04", "amd64",
			0, 0, 4096, 0, 100, 0, 0, 0, 0, 0, "10.0.0."+id[len(id)-1:])
	}

	for i, id := range []string{"cell-1", "cell-2", "cell-3"} {
		seedWorkload(t, s.WL, id, protocol.WorkloadSpec{
			ID:      "wl-mc-" + string(rune('a'+i)),
			Type:    protocol.WorkloadLightningAI,
			Status:  protocol.WorkloadRunning,
			Account: "test",
		})
	}

	if !s.Fleet.MarkCrashed("cell-2") {
		t.Fatal("MarkCrashed(cell-2) returned false")
	}
	s.LM.Tick()

	for _, w := range s.WL.ListWorkloadsOnNode("cell-2") {
		if w.Status == protocol.WorkloadRunning {
			t.Fatalf("cell-2 still running workload %s after heal", w.ID)
		}
	}
	if got := s.WL.GetWorkload("wl-mc-b"); got != nil && got.Status == protocol.WorkloadRunning {
		t.Fatalf("crashed-cell workload wl-mc-b still Running: node=%s", got.NodeID)
	}

	aliveRunning := 0
	for _, id := range []string{"cell-1", "cell-3"} {
		for _, w := range s.WL.ListWorkloadsOnNode(id) {
			if w.Status == protocol.WorkloadRunning || w.Status == protocol.WorkloadDeploying {
				aliveRunning++
			}
		}
	}
	if aliveRunning < 3 {
		t.Fatalf("expected >=3 active workloads on live cells after heal (2 survivors + 1 migrated), got %d", aliveRunning)
	}

	for _, n := range s.Fleet.ListNodes() {
		if n.ID == "cell-2" && n.Status != fleet.StatusCrashed {
			t.Fatalf("cell-2 status=%s want CRASHED", n.Status)
		}
	}

	t.Logf("PASS: cell-2 crashed, Tick healed; alive_running=%d", aliveRunning)
}

func TestConcurrentCrashStormHeals(t *testing.T) {
	t.Parallel()

	// 5 cells, crash 4 concurrently, leave cell-0 alive as the only placement target.
	// Real fleet + workload + lifecycle managers; httptest WS only on survivors needed for deploy.
	s := newLifecycleTestStack(t)
	const n = 5
	ids := make([]string, n)
	for i := 0; i < n; i++ {
		ids[i] = "storm-" + string(rune('0'+i))
	}

	// Survivor must accept redeploys over WS.
	s.registerCellWS(t, ids[0])
	for _, id := range ids {
		s.LM.RegisterNode(id, "lightning_ai", nil)
		s.Fleet.UpdateHeartbeat(id, "default", "linux", "ubuntu-24.04", "amd64",
			0, 0, 4096, 0, 100, 0, 0, 0, 0, 0, "10.0.0.10")
	}

	for i, id := range ids {
		seedWorkload(t, s.WL, id, protocol.WorkloadSpec{
			ID:      "wl-storm-" + string(rune('a'+i)),
			Type:    protocol.WorkloadLightningAI,
			Status:  protocol.WorkloadRunning,
			Account: "storm",
		})
	}

	var wg sync.WaitGroup
	// Concurrent MarkCrashed on all but survivor, plus concurrent Tick storms.
	for i := 1; i < n; i++ {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			_ = s.Fleet.MarkCrashed(id)
			s.LM.Tick()
		}(ids[i])
	}
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.LM.Tick()
		}()
	}
	wg.Wait()
	// Final deterministic heal pass.
	s.LM.Tick()

	// Crashed cells must not host Running work.
	for i := 1; i < n; i++ {
		for _, w := range s.WL.ListWorkloadsOnNode(ids[i]) {
			if w.Status == protocol.WorkloadRunning {
				t.Fatalf("%s still running %s after crash storm", ids[i], w.ID)
			}
		}
		nnode := s.Fleet.GetNode(ids[i])
		if nnode == nil || nnode.Status != fleet.StatusCrashed {
			st := "<nil>"
			if nnode != nil {
				st = string(nnode.Status)
			}
			t.Fatalf("%s status=%s want CRASHED", ids[i], st)
		}
	}

	// Survivor holds original + healed work (at least original 1; ideally n active).
	alive := 0
	for _, w := range s.WL.ListWorkloadsOnNode(ids[0]) {
		if w.Status == protocol.WorkloadRunning || w.Status == protocol.WorkloadDeploying {
			alive++
		}
	}
	if alive < 1 {
		t.Fatalf("survivor %s has no active workloads after storm", ids[0])
	}
	// Across all non-crashed nodes, expect total active work >= n (each original intent continues).
	totalActive := 0
	for _, nnode := range s.Fleet.ListNodes() {
		if nnode.Status == fleet.StatusCrashed {
			continue
		}
		for _, w := range s.WL.ListWorkloadsOnNode(nnode.ID) {
			if w.Status == protocol.WorkloadRunning || w.Status == protocol.WorkloadDeploying {
				totalActive++
			}
		}
	}
	if totalActive < n {
		t.Fatalf("expected >=%d active workloads after storm heal, got %d (survivor_local=%d)", n, totalActive, alive)
	}

	t.Logf("PASS concurrent crash storm: crashed=%d survivor_active=%d total_active=%d", n-1, alive, totalActive)
}

func TestRegisterNode_DefaultConfig(t *testing.T) {
	t.Parallel()

	s := newLifecycleTestStack(t)
	s.LM.RegisterNode("node-1", "lightning_ai", nil)

	nl := s.LM.getNodeLifecycle("node-1")
	if nl == nil {
		t.Fatal("expected node lifecycle")
	}
	if nl.NodeID != "node-1" {
		t.Fatalf("expected node-1, got %s", nl.NodeID)
	}
	if nl.Lifespan.MaxDuration != 4*time.Hour {
		t.Fatalf("expected 4h lifespan for lightning_ai, got %v", nl.Lifespan.MaxDuration)
	}
}

func TestRegisterNode_CustomConfig(t *testing.T) {
	t.Parallel()

	s := newLifecycleTestStack(t)
	s.LM.RegisterNode("node-custom", "custom", &protocol.VPSLifespan{
		MaxDuration:  1 * time.Hour,
		PlatformHint: "custom",
	})

	nl := s.LM.getNodeLifecycle("node-custom")
	if nl == nil {
		t.Fatal("expected node lifecycle")
	}
	if nl.Lifespan.MaxDuration != 1*time.Hour {
		t.Fatalf("expected 1h lifespan, got %v", nl.Lifespan.MaxDuration)
	}
	t.Logf("Config pre-warn: %d min", nl.Config.PreWarnMinutes)
}

func TestPickAlternativeNode_ExcludesSource(t *testing.T) {
	t.Parallel()

	s := newLifecycleTestStack(t)
	s.LM.RegisterNode("cell-src", "lightning_ai", nil)
	s.LM.RegisterNode("cell-dst", "lightning_ai", nil)

	s.Fleet.UpdateHeartbeat("cell-dst", "default", "linux", "ubuntu-24.04", "amd64",
		10, 5, 8192, 50000, 200000, 100, 50, 0.5, 0.3, 3600, "10.0.0.2")

	nl := s.LM.pickAlternativeNode("cell-src", protocol.WorkloadSpec{})
	if nl == "" {
		t.Fatal("expected alternative node, got empty")
	}
	if nl == "cell-src" {
		t.Fatal("pickAlternativeNode returned source node")
	}
}

func TestPickAlternativeNode_NoAlternatives(t *testing.T) {
	t.Parallel()

	s := newLifecycleTestStack(t)
	s.LM.RegisterNode("only-node", "lightning_ai", nil)

	nl := s.LM.pickAlternativeNode("only-node", protocol.WorkloadSpec{})
	if nl != "" {
		t.Fatalf("expected empty alternative, got '%s'", nl)
	}
}

func TestLifecycle_ConcurrentRestarts(t *testing.T) {
	t.Parallel()

	s := newLifecycleTestStack(t)
	for i := 0; i < 10; i++ {
		nodeID := "conc-node-" + string(rune('0'+i))
		s.LM.RegisterNode(nodeID, "lightning_ai", nil)
	}

	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			s.LM.RestartNode(id)
		}("conc-node-" + string(rune('0'+i)))
	}
	wg.Wait()

	statuses := s.LM.ListLifecycles()
	if len(statuses) != 10 {
		t.Fatalf("expected 10 lifecycle statuses, got %d", len(statuses))
	}

	for _, st := range statuses {
		if st.RestartCount == 0 {
			t.Fatalf("node %s had 0 restarts after RestartNode call", st.NodeID)
		}
	}
	t.Logf("All %d concurrent restarts completed", len(statuses))
}
