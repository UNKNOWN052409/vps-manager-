package digitaltwin

import (
	"strings"
	"testing"
)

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
		"node_id":   "n1",
		"cpu_req":   float64(100),
		"ram_req":   float64(32),
		"disk_mb":   float64(32),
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
