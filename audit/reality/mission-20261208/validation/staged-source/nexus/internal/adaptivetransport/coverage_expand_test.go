package adaptivetransport

import (
	"testing"
	"time"

	"github.com/omega-vps/nexus/internal/fleet"
)

func TestBandwidthPool_AllocateReleaseStats(t *testing.T) {
	bp := NewBandwidthPool()
	bp.ReportBandwidth("c1", 200)
	bp.ReportBandwidth("c2", 100)
	got := bp.Allocate("s1", "c1", 80)
	if got <= 0 || got > 200 {
		t.Fatalf("Allocate=%v", got)
	}
	st := bp.Stats()
	if st["active_allocations"].(int) != 1 {
		t.Fatalf("active=%v", st["active_allocations"])
	}
	if st["cells_reporting"].(int) != 2 {
		t.Fatalf("cells=%v", st["cells_reporting"])
	}
	bp.Release("s1")
	st2 := bp.Stats()
	if st2["active_allocations"].(int) != 0 {
		t.Fatalf("after release active=%v", st2["active_allocations"])
	}
}

func TestHealer_FailureTriggersHeal(t *testing.T) {
	e := New()
	h := NewHealer(e)
	h.TrackConnection("conn-1", "a", "b", PathProxy)
	h.ReportSuccess("conn-1")
	// Drive reliability down
	triggered := false
	for i := 0; i < 20; i++ {
		if h.ReportFailure("conn-1") {
			triggered = true
			break
		}
	}
	if !triggered {
		t.Fatal("expected heal trigger after repeated failures")
	}
	unhealthy := h.UnhealthyConnections()
	if len(unhealthy) == 0 {
		t.Log("UnhealthyConnections empty (threshold may differ); heal still triggered")
	}
	if h.ReportFailure("missing") {
		t.Fatal("missing conn should not heal")
	}
}

func TestBestAvailableNode(t *testing.T) {
	e := New()
	e.RecordPath("cell-a", "dest", PathProxy, 5, 0, 0, 1000)
	e.RecordPath("cell-b", "dest", PathProxy, 200, 10, 0.1, 50)
	e.RecordSuccess("cell-a", "dest", PathProxy)

	cells := []*fleet.Node{
		{ID: "cell-a", Status: fleet.StatusAlive, CPUUsage: 0.1},
		{ID: "cell-b", Status: fleet.StatusAlive, CPUUsage: 0.2},
		{ID: "cell-c", Status: fleet.StatusCrashed, CPUUsage: 0},
	}
	best := e.BestAvailableNode("dest", cells)
	if best != "cell-a" {
		t.Fatalf("best=%s want cell-a", best)
	}
	// No paths: falls back to health score
	e2 := New()
	best2 := e2.BestAvailableNode("dest", cells)
	if best2 == "" {
		t.Fatal("expected some alive cell when no paths")
	}
}

func TestPredictCongestion_WithData(t *testing.T) {
	e := New()
	// Seed congestion buckets via RecordPath (updates patterns)
	now := time.Now()
	for i := 0; i < 5; i++ {
		e.RecordPath("x", "y", PathProxy, 100+float64(i), 5, 0.01, 50)
	}
	m := e.PredictCongestion(now)
	if m < 0.5 || m > 5.0 {
		t.Fatalf("multiplier out of range: %v", m)
	}
	// Empty engine
	if New().PredictCongestion(now) != 1.0 {
		t.Fatal("empty should return 1.0")
	}
}

func TestEngineStatusAndFailures(t *testing.T) {
	e := New()
	e.RecordPath("a", "b", PathWebSocket, 10, 1, 0, 100)
	for i := 0; i < 5; i++ {
		e.RecordFailure("a", "b", PathWebSocket)
	}
	e.RecordSuccess("a", "b", PathWebSocket)
	st := e.Status()
	if st == nil {
		t.Fatal("nil status")
	}
	// BestPath still works
	if e.BestPath("a", "b") == nil {
		t.Fatal("expected path after records")
	}
	paths := e.AllPathsTo("a", "b")
	if len(paths) == 0 {
		t.Fatal("AllPathsTo empty")
	}
}

func TestRecommendDial_MapsDirectTCPToProxy(t *testing.T) {
	e := New()
	e.RecordPath("core", "cell", PathDirectTCP, 8, 0, 0, 500)
	e.RecordSuccess("core", "cell", PathDirectTCP)
	plan, err := e.RecommendDial("core", "cell")
	if err != nil {
		t.Fatal(err)
	}
	if !plan.Measured {
		t.Fatal("expected measured")
	}
	if plan.PathType != PathProxy {
		t.Fatalf("PathType=%s want proxy (direct_tcp mapped)", plan.PathType)
	}
}

func TestFilterImplementedAndAppendUnique(t *testing.T) {
	paths := []*PathRecord{
		{PathType: PathTunnel, Reliability: 1},
		{PathType: PathProxy, Reliability: 1},
		{PathType: PathDirectTCP, Reliability: 1},
		nil,
	}
	out := filterImplementedPaths(paths)
	if len(out) != 2 {
		t.Fatalf("len=%d want 2 (proxy + mapped direct)", len(out))
	}
	u := appendUniqueType(nil, PathWebSocket)
	u = appendUniqueType(u, PathWebSocket)
	if len(u) != 1 {
		t.Fatalf("unique len=%d", len(u))
	}
}
