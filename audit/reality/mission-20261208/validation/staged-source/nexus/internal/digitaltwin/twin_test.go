package digitaltwin

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/omega-vps/protocol"
)

func newTwinCapacityFixture() *Twin {
	return NewTwinWithClock(func() time.Time { return time.UnixMilli(1700000000000) })
}

func twinCapacityFixture(cpu, total, available int64, hidden bool) *protocol.CapacityEnvelope {
	bound := func(value int64) protocol.CapacityBound {
		b := protocol.CapacityBound{State: protocol.CapacityMeasured, UpperBound: &value, Sources: []string{"visible fixture"}}
		if hidden {
			b.State = protocol.CapacityUnknown
			b.Uncertainty = []protocol.CapacityUncertainty{protocol.CapacityHiddenAncestors}
		}
		return b
	}
	return &protocol.CapacityEnvelope{AtUnixMS: 1700000000000, Scope: protocol.CapacityScopeVisible, CPUMillicores: bound(cpu), MemoryTotalBytes: bound(total), MemoryAvailableBytes: bound(available)}
}

func TestTwinUnknownResourcesHaveNoPositiveFloor(t *testing.T) {
	for _, missing := range []string{"CPU", "RAM", "Disk"} {
		t.Run(missing, func(t *testing.T) {
			tw := NewTwin()
			node := TwinNode{ID: "n", CPUCores: 2, RAMMB: 2048, DiskMB: 4096}
			switch missing {
			case "CPU":
				node.CPUCores = 0
			case "RAM":
				node.RAMMB = 0
			case "Disk":
				node.DiskMB = 0
			}
			tw.UpdateNodeFromReal(node)
			got := tw.nodes["n"]
			if got.CPUCores != node.CPUCores || got.RAMMB != node.RAMMB || got.DiskMB != node.DiskMB {
				t.Fatal("unknown resource replaced by a positive floor")
			}
			tw.workloads["w"] = &TwinWorkload{ID: "w", CPUReq: 0.25, RAMReq: 1, DiskReq: 1}
			for _, result := range []*SimulationResult{tw.SimulatePlacement("w", "n"), tw.simulatePlacementLocked("w", "n", map[string]interface{}{"cpu_req": 0.25, "ram_req": 1, "disk_mb": 1})} {
				if result.Feasible || result.Score != 0 || !strings.Contains(strings.Join(result.Issues, " "), missing+" capacity") {
					t.Fatalf("positive request admitted on unknown %s: %+v", missing, result)
				}
				if _, err := json.Marshal(result); err != nil {
					t.Fatalf("non-finite result: %v", err)
				}
			}
		})
	}
}

func TestTwinVisibleCeilingSupportsBoundedBestEffort(t *testing.T) {
	tw := newTwinCapacityFixture()
	capacity := twinCapacityFixture(500, 512<<20, 128<<20, true)
	tw.UpdateNodeFromReal(TwinNode{ID: "n", CPUCores: 64, RAMMB: 65536, Capacity: capacity, SampleAtUnixMS: 1700000000000})
	if tw.nodes["n"].CPUCores != 0 || tw.nodes["n"].RAMMB != 0 {
		t.Fatal("unknown effective envelope preserved legacy host guarantees")
	}
	*capacity.CPUMillicores.UpperBound = 64000
	capacity.CPUMillicores.Uncertainty[0] = protocol.CapacityIncompleteSample
	for _, tt := range []struct {
		cpu      float64
		ram      int
		feasible bool
	}{
		{0.25, 64, true}, {0.5, 128, true}, {0.501, 64, false}, {0.25, 129, false},
	} {
		feasible, score, issues, err := tw.SimulateChange("placement", map[string]interface{}{"node_id": "n", "cpu_req": tt.cpu, "ram_req": tt.ram, "disk_mb": 0})
		if err != nil || feasible != tt.feasible || math.IsNaN(score) || math.IsInf(score, 0) {
			t.Fatalf("visible ceiling fit cpu=%g RAM=%d: feasible=%v score=%g issues=%v err=%v", tt.cpu, tt.ram, feasible, score, issues, err)
		}
	}
}

func TestTwinMeasuredZeroAndPartialEnvelope(t *testing.T) {
	for _, tt := range []struct {
		name     string
		capacity *protocol.CapacityEnvelope
	}{
		{"known zero", twinCapacityFixture(0, 512<<20, 128<<20, false)},
		{"unknown", &protocol.CapacityEnvelope{AtUnixMS: 1700000000000, Scope: protocol.CapacityScopeVisible}},
		{"partial", twinCapacityFixture(2000, 512<<20, 128<<20, true)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if tt.name == "partial" {
				tt.capacity.CPUMillicores.Uncertainty = append(tt.capacity.CPUMillicores.Uncertainty, protocol.CapacityIncompleteSample)
			}
			tw := newTwinCapacityFixture()
			tw.UpdateNodeFromReal(TwinNode{ID: "n", CPUCores: 64, RAMMB: 65536, Capacity: tt.capacity, SampleAtUnixMS: 1700000000000})
			feasible, score, _, _ := tw.SimulateChange("placement", map[string]interface{}{"node_id": "n", "cpu_req": 0.001, "ram_req": 0, "disk_mb": 0})
			if feasible || score != 0 {
				t.Fatalf("positive request admitted through %s envelope: %v %g", tt.name, feasible, score)
			}
		})
	}
	tw := newTwinCapacityFixture()
	tw.UpdateNodeFromReal(TwinNode{ID: "n", Capacity: twinCapacityFixture(0, 0, 0, false), SampleAtUnixMS: 1700000000000})
	feasible, score, issues, _ := tw.SimulateChange("placement", map[string]interface{}{"node_id": "n", "cpu_req": 0, "ram_req": 0, "disk_mb": 0})
	if !feasible || math.IsNaN(score) || math.IsInf(score, 0) {
		t.Fatalf("zero requests divided by zero: %v %g %v", feasible, score, issues)
	}
}

func TestTwinNonfiniteRequestsAndLoadsRefused(t *testing.T) {
	for _, invalid := range []float64{math.NaN(), math.Inf(1), math.Inf(-1), -1, math.MaxFloat64} {
		for _, field := range []string{"cpu_req", "ram_req", "disk_mb"} {
			tw := NewTwin()
			tw.UpdateNodeFromReal(TwinNode{ID: "n", CPUCores: 2, RAMMB: 2048, DiskMB: 4096})
			params := map[string]interface{}{"node_id": "n", "cpu_req": 0.25, "ram_req": 1, "disk_mb": 1}
			params[field] = invalid
			feasible, score, _, _ := tw.SimulateChange("placement", params)
			if feasible || math.IsNaN(score) || math.IsInf(score, 0) {
				t.Fatalf("invalid %s=%g produced feasible/nonfinite result: %v %g", field, invalid, feasible, score)
			}
		}
	}
}

func TestTwinIdleFailureResultIsFinite(t *testing.T) {
	tw := NewTwin()
	tw.UpdateNodeFromReal(TwinNode{ID: "idle", CPUCores: 2})
	for _, result := range []*SimulationResult{tw.SimulateFailure("idle"), tw.simulateFailureLocked("idle")} {
		if !result.Feasible || math.IsNaN(result.Score) || math.IsInf(result.Score, 0) || strings.Contains(result.AfterState, "NaN") || strings.Contains(result.AfterState, "Inf") {
			t.Fatalf("idle failure produced invalid arithmetic: %+v", result)
		}
	}
	tw.UpdateNodeFromReal(TwinNode{ID: "unknown"})
	if result := tw.SimulateFailure("unknown"); result.Feasible || result.Score != 0 {
		t.Fatalf("unknown failed-node demand became zero measured demand: %+v", result)
	}
}

func TestTwinVisibleMemoryUsesByteHeadroom(t *testing.T) {
	tw := newTwinCapacityFixture()
	capacity := twinCapacityFixture(2000, 512<<20, 128<<20, true)
	tw.UpdateNodeFromReal(TwinNode{ID: "n", Capacity: capacity, SampleAtUnixMS: 1700000000000, RAMUsed: 0.99})
	feasible, _, issues, _ := tw.SimulateChange("placement", map[string]interface{}{"node_id": "n", "cpu_req": 0, "ram_req": 128, "disk_mb": 0})
	if !feasible {
		t.Fatalf("host RAM percentage overrode measured byte headroom: %v", issues)
	}
	capacity.MemoryAvailableBytes.UpperBound = nil
	tw.UpdateNodeFromReal(TwinNode{ID: "n", Capacity: capacity, SampleAtUnixMS: 1700000000000})
	feasible, score, issues, _ := tw.SimulateChange("placement", map[string]interface{}{"node_id": "n", "cpu_req": 0, "ram_req": 1, "disk_mb": 0})
	if feasible || score != 0 || !strings.Contains(strings.Join(issues, " "), "headroom is unknown") {
		t.Fatalf("unknown headroom admitted RAM request: %v %g %v", feasible, score, issues)
	}
}

func TestTwinSyncPreservesTypedUnknownAndOwnership(t *testing.T) {
	for _, unrecognized := range []bool{false, true} {
		capacity := twinCapacityFixture(500, 512<<20, 128<<20, true)
		var raw interface{} = capacity
		if unrecognized {
			raw = map[string]interface{}{"state": "unknown"}
		}
		tw := newTwinCapacityFixture()
		tw.SyncFromReal(map[string]interface{}{"n": map[string]interface{}{"capacity": raw, "sample_at_unix_ms": int64(1700000000000), "cpu_load": 0.0, "ram_used": 0.0, "disk_used": 0.0, "cpu_cores": 64, "ram_mb": 65536}}, nil)
		if node := tw.nodes["n"]; node.CPUCores != 0 || node.RAMMB != 0 {
			t.Fatal("sync restored legacy host capacity through typed unknown")
		}
		*capacity.CPUMillicores.UpperBound = 64000
		value, known := tw.nodes["n"].Capacity.BestEffortCPU()
		if unrecognized && known || !unrecognized && (!known || value != 500) {
			t.Fatalf("sync aliases/discards envelope: value=%d known=%v", value, known)
		}
	}
}

func TestTwinInvalidObservedLoadsRefused(t *testing.T) {
	for _, invalid := range []float64{math.NaN(), math.Inf(1), math.Inf(-1), -1} {
		for _, field := range []string{"CPU", "RAM", "Disk"} {
			tw := NewTwin()
			node := TwinNode{ID: "n", CPUCores: 2, RAMMB: 2048, DiskMB: 4096}
			switch field {
			case "CPU":
				node.CPULoad = invalid
			case "RAM":
				node.RAMUsed = invalid
			case "Disk":
				node.DiskUsed = invalid
			}
			tw.UpdateNodeFromReal(node)
			feasible, score, issues, _ := tw.SimulateChange("placement", map[string]interface{}{"node_id": "n", "cpu_req": 0.25, "ram_req": 1, "disk_mb": 1})
			if feasible || score != 0 || !strings.Contains(strings.Join(issues, " "), field+" load/request") {
				t.Fatalf("invalid %s load accepted: %v %g %v", field, feasible, score, issues)
			}
		}
	}
}

func TestNewTwin(t *testing.T) {
	tw := NewTwin()
	if tw == nil {
		t.Fatal("expected non-nil twin")
	}
	if tw.OverloadDetected() {
		t.Fatal("fresh twin should not have overload detected")
	}
}

func TestSyncFromReal(t *testing.T) {
	tw := NewTwin()
	tw.SyncFromReal(
		map[string]interface{}{
			"n1": map[string]interface{}{
				"cpu_cores": 4,
				"ram_mb":    8192,
				"disk_mb":   102400,
			},
			"n2": map[string]interface{}{
				"cpu_cores": 8,
				"ram_mb":    16384,
				"disk_mb":   204800,
			},
		},
		map[string]interface{}{
			"wl-1": map[string]interface{}{"label": "test-workload"},
		},
	)
	stats := tw.Stats()
	if stats["nodes"].(int) != 2 {
		t.Fatalf("expected 2 nodes after sync, got %d", stats["nodes"])
	}
	if stats["workloads"].(int) != 1 {
		t.Fatalf("expected 1 workload after sync, got %d", stats["workloads"])
	}
}

func TestSyncFromReal_Empty(t *testing.T) {
	tw := NewTwin()
	tw.SyncFromReal(nil, nil)
	stats := tw.Stats()
	if stats["nodes"].(int) != 0 {
		t.Fatalf("expected 0 nodes, got %d", stats["nodes"])
	}
}

func TestSimulateChange_Placement(t *testing.T) {
	tw := NewTwin()
	tw.SyncFromReal(
		map[string]interface{}{
			"n1": map[string]interface{}{"cpu_cores": 4, "ram_mb": 8192, "disk_mb": 102400},
		},
		nil,
	)
	feasible, score, issues, err := tw.SimulateChange("placement", map[string]interface{}{
		"cpu_req": float64(1),
		"ram_req": float64(512),
		"disk_mb": float64(1024),
		"node_id": "n1",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !feasible {
		t.Fatalf("expected feasible placement, got issues: %v", issues)
	}
	if score <= 0 {
		t.Fatalf("expected positive score, got %f", score)
	}
}

func TestSimulateChange_PlacementOverload(t *testing.T) {
	tw := NewTwin()
	tw.SyncFromReal(
		map[string]interface{}{
			"n1": map[string]interface{}{"cpu_cores": 1, "ram_mb": 1024, "disk_mb": 1024},
		},
		nil,
	)
	feasible, score, issues, err := tw.SimulateChange("placement", map[string]interface{}{
		"node_id": "n1",
		"cpu_req": float64(100),
		"ram_req": float64(99999),
		"disk_mb": float64(99999),
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if feasible {
		t.Fatal("expected infeasible placement (overload)")
	}
	if len(issues) == 0 {
		t.Fatal("expected issues for overloaded placement")
	}
	_ = score
}

func TestSimulateChange_PlacementNoNodeID(t *testing.T) {
	tw := NewTwin()
	feasible, _, _, err := tw.SimulateChange("placement", map[string]interface{}{
		"node_id": "",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if feasible {
		t.Fatal("expected infeasible with empty node_id")
	}
}

func TestSimulateChange_UnknownNodeRefused(t *testing.T) {
	tw := NewTwin()
	// Simulating against a node the twin never synced must refuse — the
	// old phantom auto-creation (4 cores/8GB defaults) made every result
	// meaningless.
	feasible, score, issues, err := tw.SimulateChange("placement", map[string]interface{}{
		"node_id": "never-synced-node",
		"cpu_req": float64(1),
		"ram_req": float64(512),
		"disk_mb": float64(1024),
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if feasible {
		t.Fatalf("simulation against unsynced node must be infeasible, issues: %v", issues)
	}
	if score != 0 {
		t.Fatalf("expected zero score for unsynced node, got %f", score)
	}
	if len(issues) == 0 || !strings.Contains(issues[0], "not in twin") {
		t.Fatalf("expected an explanatory sync issue, got %v", issues)
	}
}

func TestSimulateChange_Failure(t *testing.T) {
	tw := NewTwin()
	tw.SyncFromReal(
		map[string]interface{}{
			"n1": map[string]interface{}{"cpu_cores": 4, "ram_mb": 8192, "disk_mb": 102400},
		},
		nil,
	)
	feasible, _, _, err := tw.SimulateChange("failure", map[string]interface{}{
		"node_id": "n1",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !feasible {
		t.Fatal("expected failure simulation to be feasible")
	}
}

func TestSimulateChange_FailureNonexistent(t *testing.T) {
	tw := NewTwin()
	feasible, _, _, err := tw.SimulateChange("failure", map[string]interface{}{
		"node_id": "nonexistent",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if feasible {
		t.Fatal("expected infeasible for nonexistent node failure")
	}
}

func TestSimulateChange_PolicyEvolution(t *testing.T) {
	tw := NewTwin()
	// Without synced nodes the twin cannot evaluate impact — must refuse.
	feasible, _, issues, err := tw.SimulateChange("policy_evolution", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if feasible {
		t.Fatalf("policy evolution without synced nodes must be refused, issues: %v", issues)
	}
	_ = issues

	// With healthy synced nodes (10% CPU/RAM), evolution is feasible with a
	// score reflecting real headroom.
	tw.SyncFromReal(
		map[string]interface{}{
			"n1": map[string]interface{}{"cpu_cores": 4, "ram_mb": 8192, "disk_mb": 102400, "cpu_load": 0.1, "ram_used": 0.1},
		},
		nil,
	)
	var score float64
	feasible, score, _, err = tw.SimulateChange("policy_evolution", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !feasible {
		t.Fatal("policy evolution on a healthy fleet should be feasible")
	}
	if score < 0.8 || score > 1.0 {
		t.Fatalf("expected high score for a 10%%-loaded fleet, got %f", score)
	}
}

func TestSimulateChange_PolicyEvolutionBlocked(t *testing.T) {
	tw := NewTwin()
	// Sync a node at 90% CPU — evolution must be blocked by live load.
	tw.SyncFromReal(
		map[string]interface{}{
			"n1": map[string]interface{}{"cpu_cores": 4, "ram_mb": 8192, "disk_mb": 102400, "cpu_load": 0.9, "ram_used": 0.5},
		},
		nil,
	)
	feasible, _, _, err := tw.SimulateChange("policy_evolution", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if feasible {
		t.Fatal("expected policy evolution blocked when fleet is overloaded")
	}
}

func TestSimulateChange_NodeFailure(t *testing.T) {
	tw := NewTwin()
	tw.SyncFromReal(
		map[string]interface{}{
			"n1": map[string]interface{}{"cpu_cores": 4, "ram_mb": 8192, "disk_mb": 102400},
		},
		nil,
	)
	feasible, _, _, err := tw.SimulateChange("node_failure", map[string]interface{}{
		"node_id": "n1",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !feasible {
		t.Fatal("expected node_failure simulation to be feasible")
	}
}

func TestSimulateChange_EvolutionPace(t *testing.T) {
	tw := NewTwin()
	// Unsynced twin refuses; synced healthy twin allows.
	feasible, _, _, err := tw.SimulateChange("evolution_pace", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if feasible {
		t.Fatal("evolution_pace without synced nodes must be refused")
	}
	tw.SyncFromReal(
		map[string]interface{}{
			"n1": map[string]interface{}{"cpu_cores": 4, "ram_mb": 8192, "disk_mb": 102400, "cpu_load": 0.2, "ram_used": 0.3},
		},
		nil,
	)
	feasible, _, _, err = tw.SimulateChange("evolution_pace", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !feasible {
		t.Fatal("evolution_pace on a healthy fleet should be feasible")
	}
}

func TestSimulateChange_UnknownType(t *testing.T) {
	tw := NewTwin()
	feasible, score, issues, err := tw.SimulateChange("unknown_type", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !feasible {
		t.Fatal("expected unknown type to default to feasible")
	}
	if score < 0.4 || score > 0.6 {
		t.Fatalf("expected ~0.5 score for unknown type, got %f", score)
	}
	_ = issues
}

func TestOverloadDetected(t *testing.T) {
	tw := NewTwin()
	if tw.OverloadDetected() {
		t.Fatal("fresh twin has no overload")
	}
	// Sync the node, then simulate a placement that overloads it
	tw.SyncFromReal(
		map[string]interface{}{
			"n1": map[string]interface{}{"cpu_cores": 1, "ram_mb": 64, "disk_mb": 64},
		},
		nil,
	)
	tw.SimulateChange("placement", map[string]interface{}{
		"node_id": "n1",
		"cpu_req": float64(100),
		"ram_req": float64(32),
		"disk_mb": float64(32),
	})
	if !tw.OverloadDetected() {
		t.Fatal("expected overload detected after simulated overload")
	}
}

func TestSnapshot(t *testing.T) {
	tw := NewTwin()
	tw.SyncFromReal(
		map[string]interface{}{
			"n1": map[string]interface{}{"cpu_cores": 4, "ram_mb": 8192},
		},
		nil,
	)
	snap := tw.Snapshot()
	if snap == "" {
		t.Fatal("expected non-empty snapshot")
	}
}

func TestStats(t *testing.T) {
	tw := NewTwin()
	stats := tw.Stats()
	if stats == nil {
		t.Fatal("expected non-nil stats")
	}
	if stats["nodes"].(int) != 0 {
		t.Fatalf("expected 0 nodes, got %d", stats["nodes"])
	}
	tw.SyncFromReal(
		map[string]interface{}{
			"n1": map[string]interface{}{"cpu_cores": 4},
		},
		nil,
	)
	stats = tw.Stats()
	if stats["nodes"].(int) != 1 {
		t.Fatalf("expected 1 node, got %d", stats["nodes"])
	}
}

func TestStats_WithWorkloads(t *testing.T) {
	tw := NewTwin()
	tw.SyncFromReal(
		map[string]interface{}{
			"n1": map[string]interface{}{"cpu_cores": 4, "ram_mb": 8192, "disk_mb": 102400},
		},
		map[string]interface{}{
			"wl-1": map[string]interface{}{"label": "test"},
		},
	)
	stats := tw.Stats()
	if stats["nodes"].(int) != 1 {
		t.Fatalf("expected 1 node, got %d", stats["nodes"])
	}
	if stats["workloads"].(int) != 1 {
		t.Fatalf("expected 1 workload, got %d", stats["workloads"])
	}
}

func TestSimulatePlacement_NoWorkload(t *testing.T) {
	tw := NewTwin()
	result := tw.SimulatePlacement("nonexistent", "n1")
	if result.Feasible {
		t.Fatal("expected infeasible for nonexistent workload")
	}
}

func TestSimulateFailure_Nonexistent(t *testing.T) {
	tw := NewTwin()
	result := tw.SimulateFailure("nonexistent")
	if result.Feasible {
		t.Fatal("expected infeasible for nonexistent node failure")
	}
	if len(result.Issues) == 0 {
		t.Fatal("expected issues for nonexistent node")
	}
}

func TestSimulatePlacement_WithWorkload(t *testing.T) {
	tw := NewTwin()
	tw.SyncFromReal(
		map[string]interface{}{
			"n1": map[string]interface{}{"cpu_cores": 4, "ram_mb": 8192, "disk_mb": 102400},
		},
		map[string]interface{}{
			"wl-1": map[string]interface{}{"label": "test"},
		},
	)
	result := tw.SimulatePlacement("wl-1", "n1")
	if !result.Feasible {
		t.Fatalf("expected feasible placement, got issues: %v", result.Issues)
	}
	if result.Score <= 0 {
		t.Fatalf("expected positive score, got %f", result.Score)
	}
}

func TestConcurrentAccess(t *testing.T) {
	tw := NewTwin()
	done := make(chan bool, 3)
	for i := 0; i < 3; i++ {
		go func(idx int) {
			for j := 0; j < 10; j++ {
				id := string(rune('a' + idx))
				tw.SyncFromReal(
					map[string]interface{}{
						id: map[string]interface{}{"cpu_cores": 4},
					},
					nil,
				)
				tw.Stats()
				tw.OverloadDetected()
			}
			done <- true
		}(i)
	}
	for i := 0; i < 3; i++ {
		<-done
	}
}

func TestSimulateChange_PlacementHighCPU(t *testing.T) {
	tw := NewTwin()
	tw.SyncFromReal(
		map[string]interface{}{
			"n1": map[string]interface{}{"cpu_cores": 2, "ram_mb": 4096, "disk_mb": 51200},
		},
		nil,
	)
	feasible, score, issues, err := tw.SimulateChange("placement", map[string]interface{}{
		"node_id": "n1",
		"cpu_req": float64(1.8),
		"ram_req": float64(512),
		"disk_mb": float64(1024),
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !feasible {
		t.Fatalf("expected feasible (90%% CPU is feasible), issues: %v", issues)
	}
	if score > 0.8 {
		t.Fatalf("expected reduced score for high CPU, got %f", score)
	}
}

func TestSnapshotAndRestore(t *testing.T) {
	tw := NewTwin()
	tw.SyncFromReal(
		map[string]interface{}{
			"n1": map[string]interface{}{"cpu_cores": 4, "ram_mb": 8192},
			"n2": map[string]interface{}{"cpu_cores": 8, "ram_mb": 16384},
		},
		nil,
	)
	snap := tw.Snapshot()
	tw.SyncFromReal(
		map[string]interface{}{
			"n3": map[string]interface{}{"cpu_cores": 16},
		},
		nil,
	)
	stats := tw.Stats()
	if stats["nodes"].(int) != 1 {
		t.Fatalf("expected 1 node after re-sync, got %d", stats["nodes"])
	}
	_ = snap
}

func TestSimulateChange_PlacementIntReqs(t *testing.T) {
	tw := NewTwin()
	tw.SyncFromReal(
		map[string]interface{}{
			"n1": map[string]interface{}{"cpu_cores": 4, "ram_mb": 8192, "disk_mb": 102400},
		},
		nil,
	)
	// Use int params (not float) to test type conversion
	feasible, _, _, err := tw.SimulateChange("placement", map[string]interface{}{
		"node_id": "n1",
		"cpu_req": 1,
		"ram_req": 512,
		"disk_mb": 1024,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !feasible {
		t.Fatal("expected feasible with int params")
	}
}

// These tests exercise consumer time without sleeping or refreshing observations.
func freshnessTwinNode(id string, at int64) TwinNode {
	capacity := twinCapacityFixture(2000, 1024<<20, 512<<20, false)
	capacity.AtUnixMS = at
	return TwinNode{ID: id, Capacity: capacity, SampleAtUnixMS: at, CPULoad: 0.1, RAMUsed: 0.1, DiskMB: 1024, DiskUsed: 0.1}
}

func TestTwinUseTimeTimestampBoundaries(t *testing.T) {
	const at = int64(1700000000000)
	now := time.UnixMilli(at)
	for _, tt := range []struct {
		name      string
		timestamp int64
		usable    bool
	}{
		{"current", at, true}, {"old boundary", at - 120000, true},
		{"expired", at - 120001, false}, {"future boundary", at + 5000, true},
		{"future", at + 5001, false}, {"missing", 0, false},
		{"negative", -1, false}, {"far future", math.MaxInt64, false},
	} {
		for _, field := range []string{"capacity", "load"} {
			t.Run(tt.name+"/"+field, func(t *testing.T) {
				tw := NewTwinWithClock(func() time.Time { return now })
				node := freshnessTwinNode("n", at)
				if field == "capacity" {
					node.Capacity.AtUnixMS = tt.timestamp
				} else {
					node.SampleAtUnixMS = tt.timestamp
				}
				tw.UpdateNodeFromReal(node)
				tw.UpdateNodeFromReal(freshnessTwinNode("spare", at))
				tw.workloads["w"] = &TwinWorkload{ID: "w", CPUReq: 0.25, RAMReq: 64}
				for name, result := range map[string]*SimulationResult{"placement": tw.SimulatePlacement("w", "n"), "failure": tw.SimulateFailure("n")} {
					if result.Feasible != tt.usable || !tt.usable && (result.Score != 0 || len(result.Issues) == 0) {
						t.Fatalf("%s: %+v", name, result)
					}
					if _, err := json.Marshal(result); err != nil {
						t.Fatalf("%s produced nonfinite result: %v", name, err)
					}
				}
				feasible, score, issues, err := tw.SimulateChange("placement", map[string]interface{}{"node_id": "n", "cpu_req": 0.25, "ram_req": 64, "disk_mb": 0})
				if err != nil || feasible != tt.usable || math.IsNaN(score) || math.IsInf(score, 0) {
					t.Fatalf("placement route: %v %g %v %v", feasible, score, issues, err)
				}
				feasible, score, issues, err = tw.SimulateChange("policy_evolution", nil)
				if err != nil || feasible != tt.usable || !tt.usable && score != 0 {
					t.Fatalf("evolution: %v %g %v %v", feasible, score, issues, err)
				}
				wantHealthy := 1
				if tt.usable {
					wantHealthy = 2
				}
				if got := tw.Stats()["healthy_nodes"]; got != wantHealthy {
					t.Fatalf("healthy nodes=%v want %d", got, wantHealthy)
				}
			})
		}
	}
}

func TestTwinExpiresWithoutAnotherHeartbeat(t *testing.T) {
	const at = int64(1700000000000)
	now := time.UnixMilli(at)
	tw := NewTwinWithClock(func() time.Time { return now })
	tw.UpdateNodeFromReal(freshnessTwinNode("n", at))
	tw.UpdateNodeFromReal(freshnessTwinNode("spare", at))
	tw.workloads["w"] = &TwinWorkload{ID: "w", CPUReq: 0.25, RAMReq: 64}
	if result := tw.SimulatePlacement("w", "n"); !result.Feasible {
		t.Fatalf("fresh explicit sample refused: %+v", result)
	}
	now = now.Add(2*time.Minute + time.Millisecond)
	if result := tw.SimulatePlacement("w", "n"); result.Feasible || result.Score != 0 {
		t.Fatalf("stale placement: %+v", result)
	}
	if result := tw.SimulateFailure("n"); result.Feasible || result.Score != 0 {
		t.Fatalf("stale failed-node demand: %+v", result)
	}
	if feasible, score, _, _ := tw.SimulateChange("architecture_evolution", nil); feasible || score != 0 {
		t.Fatalf("stale evolution: %v %g", feasible, score)
	}
	if tw.Stats()["healthy_nodes"] != 0 {
		t.Fatal("stale nodes counted healthy")
	}
	if tw.nodes["n"].Capacity.AtUnixMS != at || tw.nodes["n"].SampleAtUnixMS != at {
		t.Fatal("consumer restamped original observations")
	}
}

func TestTwinFailureExcludesStaleSurvivor(t *testing.T) {
	const at = int64(1700000000000)
	for _, field := range []string{"capacity", "load"} {
		t.Run(field, func(t *testing.T) {
			tw := newTwinCapacityFixture()
			failed := freshnessTwinNode("failed", at)
			failed.CPULoad = 0.75 // 1.5 CPUs of simulated demand
			tw.UpdateNodeFromReal(failed)
			spare := freshnessTwinNode("spare", at)
			spare.CPULoad = 0
			if field == "capacity" {
				spare.Capacity.AtUnixMS -= 120001
			} else {
				spare.SampleAtUnixMS -= 120001
			}
			tw.UpdateNodeFromReal(spare)
			result := tw.SimulateFailure("failed")
			if result.Feasible || len(result.Issues) == 0 || !strings.Contains(result.AfterState, "0%") {
				t.Fatalf("stale survivor supplied absorption: %+v", result)
			}
			if _, err := json.Marshal(result); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestTwinLiveSyncDoesNotInventMissingLoads(t *testing.T) {
	const at = int64(1700000000000)
	for _, field := range []string{"cpu_load", "ram_used", "disk_used"} {
		for _, invalid := range []interface{}{nil, "unknown", math.NaN(), math.Inf(1), -1} {
			tw := newTwinCapacityFixture()
			data := map[string]interface{}{"capacity": twinCapacityFixture(2000, 1024<<20, 512<<20, false), "sample_at_unix_ms": at, "disk_mb": 1024, "cpu_load": 0.1, "ram_used": 0.1, "disk_used": 0.1}
			if invalid == nil {
				delete(data, field)
			} else {
				data[field] = invalid
			}
			tw.SyncFromReal(map[string]interface{}{"n": data}, nil)
			feasible, score, issues, _ := tw.SimulateChange("placement", map[string]interface{}{"node_id": "n", "cpu_req": 0.25, "ram_req": 64, "disk_mb": 1})
			// Typed memory headroom independently supplies RAM usage; test RAM load
			// through evolution, where both CPU and RAM observations are required.
			if field == "ram_used" {
				feasible, score, issues, _ = tw.SimulateChange("evolution_pace", nil)
			}
			if feasible || score != 0 || len(issues) == 0 {
				t.Fatalf("%s=%v invented usable load: %v %g %v", field, invalid, feasible, score, issues)
			}
		}
	}
	for _, timestamp := range []interface{}{nil, 0, -1, 1.5, "1700000000000", math.NaN(), math.Inf(1), float64(math.MaxInt64)} {
		tw := newTwinCapacityFixture()
		tw.SyncFromReal(map[string]interface{}{"n": map[string]interface{}{"cpu_cores": 2, "ram_mb": 1024, "disk_mb": 1024, "sample_at_unix_ms": timestamp}}, nil)
		if feasible, score, _, _ := tw.SimulateChange("placement", map[string]interface{}{"node_id": "n", "cpu_req": 0.25, "ram_req": 1, "disk_mb": 0}); feasible || score != 0 {
			t.Fatalf("invalid timestamp %v became a timeless fixture", timestamp)
		}
	}
	for _, tt := range []struct {
		timestamp interface{}
		want      int64
	}{{at, at}, {int(1234), 1234}, {float64(at), at}} {
		if got := twinSampleTimestamp(tt.timestamp); got != tt.want {
			t.Fatalf("valid timestamp %T: %d want %d", tt.timestamp, got, tt.want)
		}
	}
}

func TestTwinExplicitSimulationDeclarationsRemainUsable(t *testing.T) {
	now := time.UnixMilli(1700000000000)
	tw := NewTwinWithClock(func() time.Time { return now })
	tw.UpdateNodeFromReal(TwinNode{ID: "fixture", CPUCores: 2, RAMMB: 1024, DiskMB: 1024})
	now = now.Add(24 * time.Hour)
	if feasible, _, issues, _ := tw.SimulateChange("placement", map[string]interface{}{"node_id": "fixture", "cpu_req": 0.25, "ram_req": 1, "disk_mb": 1}); !feasible {
		t.Fatalf("explicit simulation fixture expired: %v", issues)
	}
	tw.UpdateNodeFromReal(TwinNode{ID: "live", CPUCores: 2, RAMMB: 1024, DiskMB: 1024, SampleAtUnixMS: now.Add(-3 * time.Minute).UnixMilli()})
	if feasible, score, _, _ := tw.SimulateChange("placement", map[string]interface{}{"node_id": "live", "cpu_req": 0.25, "ram_req": 1, "disk_mb": 0}); feasible || score != 0 {
		t.Fatal("live legacy sample bypassed age policy")
	}
}

func TestTwinRemoveNodeWithdrawsFreshEvidence(t *testing.T) {
	tw := newTwinCapacityFixture()
	tw.UpdateNodeFromReal(freshnessTwinNode("n", 1700000000000))
	tw.RemoveNode("missing")
	tw.RemoveNode("n")
	if tw.Stats()["nodes"] != 0 || tw.Stats()["healthy_nodes"] != 0 {
		t.Fatal("departed node retained")
	}
	if feasible, score, _, _ := tw.SimulateChange("placement", map[string]interface{}{"node_id": "n"}); feasible || score != 0 {
		t.Fatal("departed node admitted")
	}
	if result := tw.SimulateFailure("n"); result.Feasible || len(result.Issues) == 0 {
		t.Fatalf("departed node supplied demand: %+v", result)
	}
}

// Old-source counterexample using existing public APIs: an expired observation
// cannot justify a live decision at the actual consumer clock.
func TestTwinCurrentClockRejectsOldCapacity(t *testing.T) {
	tw := NewTwin()
	capacity := twinCapacityFixture(2000, 1024<<20, 512<<20, false)
	capacity.AtUnixMS = time.Now().Add(-3 * time.Minute).UnixMilli()
	tw.UpdateNodeFromReal(TwinNode{ID: "old", Capacity: capacity})
	feasible, score, issues, _ := tw.SimulateChange("placement", map[string]interface{}{"node_id": "old", "cpu_req": 0.25, "ram_req": 64, "disk_mb": 0})
	if feasible || score != 0 || len(issues) == 0 {
		t.Fatalf("old source kept sample indefinitely: %v %g %v", feasible, score, issues)
	}
}

// Snapshot mutates history and must exclude concurrent snapshots and Stats reads.
func TestConcurrentSnapshotAndStats(t *testing.T) {
	tw := NewTwin()
	tw.UpdateNodeFromReal(TwinNode{ID: "fixture", CPUCores: 4, RAMMB: 8192, DiskMB: 1024})
	const workers = 8
	const iterations = 128
	const summary = "1 nodes, 0 workloads"
	start := make(chan struct{})
	done := make(chan struct{}, workers)
	for worker := 0; worker < workers; worker++ {
		go func() {
			defer func() { done <- struct{}{} }()
			<-start
			for iteration := 0; iteration < iterations; iteration++ {
				if got := tw.Snapshot(); got != summary {
					t.Errorf("snapshot summary = %q, want %q", got, summary)
					return
				}
				stats := tw.Stats()
				if stats["nodes"] != 1 || stats["workloads"] != 0 || stats["healthy_nodes"] != 1 {
					t.Errorf("concurrent stats changed fixture counts: %v", stats)
					return
				}
				if count, ok := stats["snapshots"].(int); !ok || count < 1 || count > 10 {
					t.Errorf("concurrent snapshot history count = %v, want 1..10", stats["snapshots"])
					return
				}
			}
		}()
	}
	close(start)
	for worker := 0; worker < workers; worker++ {
		<-done
	}
	if got := tw.Stats()["snapshots"]; got != 10 {
		t.Fatalf("final snapshot history count = %v, want 10", got)
	}
	// All workers have completed before inspecting the retained history.
	if len(tw.snapshots) != 10 {
		t.Fatalf("retained %d snapshots, want 10", len(tw.snapshots))
	}
	for index, got := range tw.snapshots {
		if got != summary {
			t.Fatalf("history[%d] = %q, want %q", index, got, summary)
		}
	}
}
