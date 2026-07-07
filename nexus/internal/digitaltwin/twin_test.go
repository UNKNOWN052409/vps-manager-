package digitaltwin

import (
	"testing"
)

func TestNewTwin(t *testing.T) {
	twin := NewTwin()
	if twin == nil {
		t.Fatal("NewTwin returned nil")
	}
}

func TestAddNode(t *testing.T) {
	twin := NewTwin()
	n := &TwinNode{ID: "node-1", CPUCores: 8, RAMMB: 32000, DiskMB: 500000}
	twin.mu.Lock()
	twin.nodes["node-1"] = n
	twin.mu.Unlock()

	if twin.nodes["node-1"] == nil {
		t.Fatal("node not stored")
	}
}

func TestAddWorkload(t *testing.T) {
	twin := NewTwin()
	w := &TwinWorkload{ID: "wl-1", Label: "training-job", CPUReq: 2, RAMReq: 4096, DiskReq: 10000}
	twin.mu.Lock()
	twin.workloads["wl-1"] = w
	twin.mu.Unlock()

	if twin.workloads["wl-1"] == nil {
		t.Fatal("workload not stored")
	}
}

func TestSimulatePlacement_Feasible(t *testing.T) {
	twin := NewTwin()
	twin.mu.Lock()
	twin.nodes["node-1"] = &TwinNode{ID: "node-1", CPUCores: 8, RAMMB: 32000, DiskMB: 500000, CPULoad: 0.2, RAMUsed: 0.3, DiskUsed: 0.1, Reliable: true}
	twin.workloads["wl-1"] = &TwinWorkload{ID: "wl-1", Label: "train", CPUReq: 2, RAMReq: 4096, DiskReq: 5000}
	twin.mu.Unlock()

	result := twin.SimulatePlacement("wl-1", "node-1")
	if !result.Feasible {
		t.Fatalf("expected feasible placement, got issues: %v", result.Issues)
	}
	if result.Score <= 0 {
		t.Fatalf("expected positive score, got %.2f", result.Score)
	}
}

func TestSimulatePlacement_CPUOverload(t *testing.T) {
	twin := NewTwin()
	twin.mu.Lock()
	twin.nodes["node-1"] = &TwinNode{ID: "node-1", CPUCores: 2, RAMMB: 8000, DiskMB: 50000, CPULoad: 0.9, RAMUsed: 0.3, DiskUsed: 0.1}
	twin.workloads["wl-1"] = &TwinWorkload{ID: "wl-1", Label: "train", CPUReq: 2, RAMReq: 1024, DiskReq: 1000}
	twin.mu.Unlock()

	result := twin.SimulatePlacement("wl-1", "node-1")
	if result.Feasible {
		t.Fatal("expected infeasible (CPU overload)")
	}
	if len(result.Issues) == 0 {
		t.Fatal("expected at least one issue")
	}
}

func TestSimulatePlacement_RAMOverload(t *testing.T) {
	twin := NewTwin()
	twin.mu.Lock()
	twin.nodes["node-1"] = &TwinNode{ID: "node-1", CPUCores: 8, RAMMB: 8000, DiskMB: 50000, CPULoad: 0.2, RAMUsed: 0.9, DiskUsed: 0.1}
	twin.workloads["wl-1"] = &TwinWorkload{ID: "wl-1", Label: "train", RAMReq: 2048}
	twin.mu.Unlock()

	result := twin.SimulatePlacement("wl-1", "node-1")
	if result.Feasible {
		t.Fatal("expected infeasible (RAM overload)")
	}
}

func TestSimulatePlacement_WorkloadNotFound(t *testing.T) {
	twin := NewTwin()
	twin.mu.Lock()
	twin.nodes["node-1"] = &TwinNode{ID: "node-1", CPUCores: 8, RAMMB: 32000, DiskMB: 500000}
	twin.mu.Unlock()

	result := twin.SimulatePlacement("unknown-wl", "node-1")
	if result.Feasible {
		t.Fatal("expected infeasible for unknown workload")
	}
}

func TestSimulatePlacement_NodeNotFound(t *testing.T) {
	twin := NewTwin()
	twin.mu.Lock()
	twin.workloads["wl-1"] = &TwinWorkload{ID: "wl-1", Label: "train"}
	twin.mu.Unlock()

	result := twin.SimulatePlacement("wl-1", "unknown-node")
	if result.Feasible {
		t.Fatal("expected infeasible for unknown node")
	}
}

func TestSimulatePlacement_UnreliableNode(t *testing.T) {
	twin := NewTwin()
	twin.mu.Lock()
	twin.nodes["node-1"] = &TwinNode{ID: "node-1", CPUCores: 8, RAMMB: 32000, DiskMB: 500000, CPULoad: 0.1, RAMUsed: 0.1, DiskUsed: 0.1, Reliable: false}
	twin.workloads["wl-1"] = &TwinWorkload{ID: "wl-1", Label: "train", CPUReq: 1, RAMReq: 1024}
	twin.mu.Unlock()

	result := twin.SimulatePlacement("wl-1", "node-1")
	if !result.Feasible {
		t.Fatalf("expected feasible (resources OK), issues: %v", result.Issues)
	}
	if result.Score >= 1.0 {
		t.Fatal("expected score < 1.0 due to reliability penalty")
	}
}

func TestSimulatePlacement_WarningAtHighLoad(t *testing.T) {
	twin := NewTwin()
	twin.mu.Lock()
	twin.nodes["node-1"] = &TwinNode{ID: "node-1", CPUCores: 4, RAMMB: 16000, DiskMB: 100000, CPULoad: 0.75, RAMUsed: 0.1, DiskUsed: 0.1}
	twin.workloads["wl-1"] = &TwinWorkload{ID: "wl-1", Label: "cpu-heavy", CPUReq: 2}
	twin.mu.Unlock()

	result := twin.SimulatePlacement("wl-1", "node-1")
	// CPU would be newCPULoad = 0.75 + 2/4 = 1.25 → overloaded, not just warning
	if result.Feasible {
		t.Fatal("expected infeasible (CPU overload)")
	}
}

func TestSimulateFailure_Survivable(t *testing.T) {
	twin := NewTwin()
	twin.mu.Lock()
	twin.nodes["node-1"] = &TwinNode{ID: "node-1", CPUCores: 8, RAMMB: 32000, CPULoad: 0.5, Workloads: []string{"wl-1"}}
	twin.nodes["node-2"] = &TwinNode{ID: "node-2", CPUCores: 8, RAMMB: 32000, CPULoad: 0.2}
	twin.mu.Unlock()

	result := twin.SimulateFailure("node-1")
	if !result.Feasible {
		t.Fatalf("expected survivable failure, issues: %v", result.Issues)
	}
}

func TestSimulateFailure_NotSurvivable(t *testing.T) {
	twin := NewTwin()
	twin.mu.Lock()
	twin.nodes["node-1"] = &TwinNode{ID: "node-1", CPUCores: 16, RAMMB: 64000, CPULoad: 0.9, Workloads: []string{"wl-1", "wl-2"}}
	twin.nodes["node-2"] = &TwinNode{ID: "node-2", CPUCores: 4, RAMMB: 16000, CPULoad: 0.1}
	twin.mu.Unlock()

	result := twin.SimulateFailure("node-1")
	if result.Feasible {
		t.Fatal("expected failure not survivable (insufficient capacity)")
	}
}

func TestSimulateFailure_NodeNotFound(t *testing.T) {
	twin := NewTwin()
	result := twin.SimulateFailure("unknown")
	if result.Feasible {
		t.Fatal("expected infeasible for unknown node")
	}
}

func TestSnapshot(t *testing.T) {
	twin := NewTwin()
	twin.mu.Lock()
	twin.nodes["n1"] = &TwinNode{ID: "n1"}
	twin.workloads["w1"] = &TwinWorkload{ID: "w1"}
	twin.mu.Unlock()

	summary := twin.Snapshot()
	if summary == "" {
		t.Fatal("expected non-empty snapshot summary")
	}
}

func TestSnapshot_HistoryLimit(t *testing.T) {
	twin := NewTwin()
	for i := 0; i < 15; i++ {
		twin.Snapshot()
	}
	if len(twin.snapshots) > 10 {
		t.Fatalf("expected at most 10 snapshots, got %d", len(twin.snapshots))
	}
}

func TestStats(t *testing.T) {
	twin := NewTwin()
	twin.mu.Lock()
	twin.nodes["n1"] = &TwinNode{ID: "n1", CPULoad: 0.2, RAMUsed: 0.3}
	twin.nodes["n2"] = &TwinNode{ID: "n2", CPULoad: 0.5, RAMUsed: 0.4}
	twin.nodes["n3"] = &TwinNode{ID: "n3", CPULoad: 0.9, RAMUsed: 0.9}
	twin.workloads["w1"] = &TwinWorkload{ID: "w1"}
	twin.mu.Unlock()

	stats := twin.Stats()
	if stats["nodes"] != 3 {
		t.Fatalf("expected 3 nodes, got %v", stats["nodes"])
	}
	if stats["workloads"] != 1 {
		t.Fatalf("expected 1 workload, got %v", stats["workloads"])
	}
	if stats["healthy_nodes"] != 2 {
		t.Fatalf("expected 2 healthy nodes, got %v", stats["healthy_nodes"])
	}
}

func TestSyncFromReal(t *testing.T) {
	twin := NewTwin()
	realNodes := map[string]interface{}{
		"n1": map[string]interface{}{"cpu_cores": 8, "ram_mb": 32000, "disk_mb": 500000},
		"n2": map[string]interface{}{"cpu_cores": 4, "ram_mb": 16000, "disk_mb": 250000},
	}
	realWorkloads := map[string]interface{}{
		"w1": map[string]interface{}{"label": "train-job"},
	}
	twin.SyncFromReal(realNodes, realWorkloads)

	if len(twin.nodes) != 2 {
		t.Fatalf("expected 2 nodes after sync, got %d", len(twin.nodes))
	}
	if len(twin.workloads) != 1 {
		t.Fatalf("expected 1 workload after sync, got %d", len(twin.workloads))
	}
	if twin.nodes["n1"].CPUCores != 8 {
		t.Fatalf("expected n1 cpu_cores=8, got %d", twin.nodes["n1"].CPUCores)
	}
}

func TestHelpers(t *testing.T) {
	tests := []struct {
		input    interface{}
		expected int
	}{
		{int(42), 42},
		{float64(42), 42},
		{"not-a-number", 0},
		{nil, 0},
	}
	for _, tt := range tests {
		if got := toInt(tt.input); got != tt.expected {
			t.Fatalf("toInt(%v) = %d, want %d", tt.input, got, tt.expected)
		}
	}

	if toString("hello") != "hello" {
		t.Fatal("toString failed")
	}
	if toString(nil) != "" {
		t.Fatal("toString(nil) should return empty")
	}
}

func TestConcurrency(t *testing.T) {
	twin := NewTwin()
	done := make(chan bool, 10)

	// Concurrent adds
	for i := 0; i < 5; i++ {
		go func(idx int) {
			twin.mu.Lock()
			id := "node-" + string(rune('a'+idx))
			twin.nodes[id] = &TwinNode{ID: id, CPUCores: 8}
			twin.mu.Unlock()
			done <- true
		}(i)
	}
	for i := 0; i < 5; i++ {
		<-done
	}

	if len(twin.nodes) != 5 {
		t.Fatalf("expected 5 nodes, got %d", len(twin.nodes))
	}

	// Concurrent simulations
	for i := 0; i < 5; i++ {
		go func(idx int) {
			_ = twin.SimulatePlacement("wl-1", "node-a")
			done <- true
		}(i)
	}
	for i := 0; i < 5; i++ {
		<-done
	}
}
