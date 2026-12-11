package executioncognition

import (
	"math"
	"testing"
	"testing/quick"
	"time"

	"github.com/omega-vps/nexus/internal/capability"
	"github.com/omega-vps/nexus/internal/fleet"
	"github.com/omega-vps/protocol"
)

func executionCapacity(cpu, memory, available int64) *protocol.CapacityEnvelope {
	bound := func(value int64) protocol.CapacityBound {
		return protocol.CapacityBound{State: protocol.CapacityMeasured, UpperBound: &value, Sources: []string{"test_probe"}}
	}
	return &protocol.CapacityEnvelope{AtUnixMS: time.Now().UnixMilli(), Scope: protocol.CapacityScopeVisible,
		CPUMillicores: bound(cpu), MemoryTotalBytes: bound(memory), MemoryAvailableBytes: bound(available)}
}

func TestExecutionHardRequirementsBeforeReliability(t *testing.T) {
	for _, tc := range []struct {
		name     string
		envelope *protocol.CapacityEnvelope
		req      ResourceReqs
		want     bool
	}{
		{"known_zero", executionCapacity(0, 0, 0), ResourceReqs{MinCPUCores: 1}, false},
		{"missing", nil, ResourceReqs{MinRAMGB: 1}, false},
		{"CPU_short", executionCapacity(999, 8<<30, 8<<30), ResourceReqs{MinCPUCores: 1}, false},
		{"RAM_headroom_short", executionCapacity(2000, 8<<30, 1<<30), ResourceReqs{MinRAMGB: 2}, false},
		{"sufficient", executionCapacity(1000, 4<<30, 2<<30), ResourceReqs{MinCPUCores: 1, MinRAMGB: 2}, true},
		{"NaN", executionCapacity(1000, 4<<30, 4<<30), ResourceReqs{MinRAMGB: math.NaN()}, false},
		{"infinity", executionCapacity(1000, 4<<30, 4<<30), ResourceReqs{MinRAMGB: math.Inf(1)}, false},
		{"negative", executionCapacity(1000, 4<<30, 4<<30), ResourceReqs{MinCPUCores: -1}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cell := &fleet.Node{ID: "n", Status: fleet.StatusAlive, LastSeen: time.Now(), Offering: fleet.Offering{Type: fleet.OfferingCPU, CPUCores: 999, RAMGB: 999, Capacity: tc.envelope}}
			e := New(&testCapSource{nodes: []*fleet.Node{cell}}, nil)
			for i := 0; i < 20; i++ {
				e.genome.RecordOutcome("execute", "cpu", true, time.Second, 0, "")
			}
			score, _, _ := e.scoreCellForReqs(cell, &tc.req)
			if (score > 0) != tc.want {
				t.Fatalf("score=%v eligible=%v want=%v", score, score > 0, tc.want)
			}
		})
	}
}

func TestExecutionNoCrossStepFallbackOrForgedMatch(t *testing.T) {
	cell := &fleet.Node{ID: "n", Status: fleet.StatusAlive, LastSeen: time.Now(), Offering: fleet.Offering{Capacity: executionCapacity(1000, 1<<30, 1<<30)}}
	e := New(&testCapSource{nodes: []*fleet.Node{cell}}, nil)
	graph := &ExecutionGraph{IntentID: "reject", Nodes: []*ExecutionNode{
		{ID: "provision", Action: "provision"},
		{ID: "execute", Action: "execute", Requirements: &ResourceReqs{MinCPUCores: 4}},
	}}
	matches := map[string][]CellMatch{"provision": {{CellID: "n", NodeID: "provision", Score: 1}}}
	if plan, err := e.PlanExecution(graph, matches); err == nil || plan != nil {
		t.Fatal("cross-step fallback rescued an unmatched positive requirement")
	}
	matches["execute"] = []CellMatch{{CellID: "n", NodeID: "execute", Score: 1}}
	if plan, err := e.PlanExecution(graph, matches); err == nil || plan != nil {
		t.Fatal("caller score bypassed current hard requirements")
	}
	if e.totalPlans != 0 || e.plans[graph.IntentID] != nil {
		t.Fatal("rejected plan counted/stored as success")
	}
}

func TestExecutionAssignmentRechecksAgeLivenessAndScore(t *testing.T) {
	for _, mode := range []string{"stale_capacity", "future_capacity", "stale_liveness", "dead", "missing", "wrong_step", "NaN", "infinity", "zero"} {
		t.Run(mode, func(t *testing.T) {
			cell := &fleet.Node{ID: "n", Status: fleet.StatusAlive, LastSeen: time.Now(), Offering: fleet.Offering{Capacity: executionCapacity(2000, 4<<30, 4<<30)}}
			source := &testCapSource{nodes: []*fleet.Node{cell}}
			e := New(source, nil)
			graph := &ExecutionGraph{IntentID: "recheck", Nodes: []*ExecutionNode{{ID: "execute", Action: "execute", Requirements: &ResourceReqs{MinCPUCores: 1}}}}
			matches, err := e.ReasonCapabilities(graph)
			if err != nil || len(matches["execute"]) != 1 {
				t.Fatalf("fresh candidate missing: %v %+v", err, matches)
			}
			switch mode {
			case "stale_capacity":
				cell.Offering.Capacity.AtUnixMS = time.Now().Add(-capability.ObservationMaxAge - time.Second).UnixMilli()
			case "future_capacity":
				cell.Offering.Capacity.AtUnixMS = time.Now().Add(capability.ObservationFutureSkew + time.Second).UnixMilli()
			case "stale_liveness":
				cell.LastSeen = time.Now().Add(-capability.ObservationMaxAge - time.Second)
			case "dead":
				cell.Status = fleet.StatusCrashed
			case "missing":
				source.nodes = nil
			case "wrong_step":
				matches["execute"][0].NodeID = "provision"
			case "NaN":
				matches["execute"][0].Score = math.NaN()
			case "infinity":
				matches["execute"][0].Score = math.Inf(1)
			case "zero":
				matches["execute"][0].Score = 0
			}
			if plan, err := e.PlanExecution(graph, matches); err == nil || plan != nil {
				t.Fatalf("%s bypassed assignment recheck", mode)
			}
		})
	}
}

func TestExecutionPositiveMinimumProperty(t *testing.T) {
	property := func(cpu uint8, memory uint16) bool {
		cell := &fleet.Node{ID: "n", Status: fleet.StatusAlive, LastSeen: time.Now(), Offering: fleet.Offering{CPUCores: 999, RAMGB: 999, Capacity: executionCapacity(int64(cpu)*1000, int64(memory)<<20, int64(memory)<<20)}}
		e := New(nil, nil)
		score, _, _ := e.scoreCellForReqs(cell, &ResourceReqs{MinCPUCores: int(cpu) + 1})
		if score != 0 {
			return false
		}
		score, _, _ = e.scoreCellForReqs(cell, &ResourceReqs{MinRAMGB: float64(memory)/1024 + 1.0/1024})
		return score == 0
	}
	if err := quick.Check(property, &quick.Config{MaxCount: 300}); err != nil {
		t.Fatal(err)
	}
}

func TestExecutionDiskHeadroomUsesHeartbeatMiB(t *testing.T) {
	now := time.Now()
	cell := &fleet.Node{ID: "n", Status: fleet.StatusAlive, LastSeen: now, DiskFree: 1024, DiskTotal: 8192,
		Sample: &protocol.HeartbeatSample{AtUnixMS: now.UnixMilli(), Source: protocol.HeartbeatSourceHostOS, Valid: map[string]bool{"disk": true}}}
	if err := checkCellRequirements(cell, &ResourceReqs{MinDiskGB: 1}, now); err != nil {
		t.Fatalf("1024 MiB should satisfy 1 GiB: %v", err)
	}
	if err := checkCellRequirements(cell, &ResourceReqs{MinDiskGB: 2}, now); err == nil {
		t.Fatal("insufficient disk admitted")
	}
	cell.Sample = nil
	if err := checkCellRequirements(cell, &ResourceReqs{MinDiskGB: 1}, now); err == nil {
		t.Fatal("unknown disk headroom admitted")
	}
}

func TestExecutionGPUDeclarationCannotRescueMissingOrInsufficientGPU(t *testing.T) {
	now := time.Now()
	cell := &fleet.Node{ID: "n", Status: fleet.StatusAlive, LastSeen: now, Offering: fleet.Offering{Type: fleet.OfferingGPU, GPUModel: "A100", VRAMGB: 80}}
	if err := checkCellRequirements(cell, &ResourceReqs{RequiresGPU: true}, now); err == nil {
		t.Fatal("type label invented a GPU count")
	}
	cell.Offering.GPUs = 1
	if err := checkCellRequirements(cell, &ResourceReqs{RequiresGPU: true, MinVRAMGB: 81}, now); err == nil {
		t.Fatal("VRAM minimum softened to a ranking penalty")
	}
	if err := checkCellRequirements(cell, &ResourceReqs{RequiresGPU: true, MinVRAMGB: 16}, now); err != nil {
		t.Fatal(err)
	}
}
