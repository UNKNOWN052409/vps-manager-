package main

import (
	"errors"
	"math"
	"reflect"
	"testing"
	"testing/quick"
	"time"

	"github.com/omega-vps/nexus/internal/capability"
	"github.com/omega-vps/nexus/internal/execintelligence"
	"github.com/omega-vps/nexus/internal/fleet"
	"github.com/omega-vps/protocol"
)

func admissionTestCapacity(at time.Time, cpu, total, available int64) *protocol.CapacityEnvelope {
	bound := func(value int64) protocol.CapacityBound {
		return protocol.CapacityBound{State: protocol.CapacityMeasured, UpperBound: &value, Sources: []string{"test_probe"}}
	}
	return &protocol.CapacityEnvelope{AtUnixMS: at.UnixMilli(), Scope: protocol.CapacityScopeVisible,
		CPUMillicores: bound(cpu), MemoryTotalBytes: bound(total), MemoryAvailableBytes: bound(available)}
}

func admissionTestNode(at time.Time, id string, cpu, total, available int64, gpus int, vram float64) *fleet.Node {
	return &fleet.Node{ID: id, Status: fleet.StatusAlive, LastSeen: at,
		Offering: fleet.Offering{Type: fleet.OfferingFull, GPUs: gpus, VRAMGB: vram,
			Capacity: admissionTestCapacity(at, cpu, total, available)}}
}

func admissionTestRegister(graph *capability.Graph, node *fleet.Node) *capability.CapabilitySet {
	cs := capability.NewCapabilitySet(node.ID)
	// Positive legacy CPU/RAM must not rescue absent or invalid typed evidence.
	cs.Set(capability.CapCPUCores, capability.TypeCompute, 1000, "cores", "legacy")
	cs.Set(capability.CapRAMGB, capability.TypeMemory, 1000, "GiB", "legacy")
	cs.SetObserved(capability.CapGPUCount, capability.TypeCompute, float64(node.Offering.GPUs), "count", "declared", node.LastSeen)
	cs.SetObserved(capability.CapVRAMGB, capability.TypeMemory, node.Offering.VRAMGB, "GB", "declared", node.LastSeen)
	cs.SetCapacityEnvelope(node.Offering.Capacity)
	graph.RegisterNode(cs)
	return cs
}

func TestPlannerAdmissionGPUIsRequestLocalAndKeepsPolicyFloors(t *testing.T) {
	now := time.Now()
	graph := capability.NewGraph()
	admissionTestRegister(graph, admissionTestNode(now, "cpu", 500, 1<<30, 1<<29, 0, 0))
	admissionTestRegister(graph, admissionTestNode(now, "gpu", 500, 1<<30, 1<<29, 1, 8))
	for _, tc := range []struct {
		name string
		gpu  bool
		vram float64
		want map[string]bool
	}{
		{"goal-text-is-not-demand", false, 0, map[string]bool{"cpu": true, "gpu": true}},
		{"explicit-gpu", true, 0, map[string]bool{"gpu": true}},
		{"vram-implies-gpu", false, 8, map[string]bool{"gpu": true}},
		{"insufficient-vram", true, 9, map[string]bool{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			policy, err := newPlannerAdmissionPolicy("GPU training", tc.gpu, tc.vram)
			if err != nil {
				t.Fatal(err)
			}
			if got := policy.eligibleCells(graph, now); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("request demand lost or invented: got %v, want %v", got, tc.want)
			}
		})
	}
	// A GPU request cannot alter the CPU-only request's shared scorer/requirements.
	cpuPolicy, _ := newPlannerAdmissionPolicy("same-goal", false, 0)
	gpuPolicy, _ := newPlannerAdmissionPolicy("same-goal", true, 8)
	gpuPolicy.requirements.Requirements[0].MinValue = 999
	if got := cpuPolicy.eligibleCells(graph, now); len(got) != 2 {
		t.Fatalf("request policies shared mutable requirements: %v", got)
	}
}

func TestPlannerAdmissionInvalidVRAMRejected(t *testing.T) {
	for _, value := range []float64{-1, math.NaN(), math.Inf(1), math.Inf(-1)} {
		if _, err := newPlannerAdmissionPolicy("test", false, value); err == nil {
			t.Fatalf("invalid requested VRAM admitted: %v", value)
		}
	}
}

func TestPlannerAdmissionTypedUnknownAndZeroCannotBeRescued(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		name   string
		mutate func(*protocol.CapacityEnvelope)
	}{
		{"zero-cpu", func(e *protocol.CapacityEnvelope) { *e.CPUMillicores.UpperBound = 0 }},
		{"zero-headroom", func(e *protocol.CapacityEnvelope) { *e.MemoryAvailableBytes.UpperBound = 0 }},
		{"missing-cpu", func(e *protocol.CapacityEnvelope) { e.CPUMillicores.UpperBound = nil }},
		{"missing-headroom", func(e *protocol.CapacityEnvelope) { e.MemoryAvailableBytes.UpperBound = nil }},
		{"incomplete-cpu", func(e *protocol.CapacityEnvelope) {
			e.CPUMillicores.State = protocol.CapacityUnknown
			e.CPUMillicores.Uncertainty = []protocol.CapacityUncertainty{protocol.CapacityIncompleteSample}
		}},
		{"stale-original-time", func(e *protocol.CapacityEnvelope) {
			e.AtUnixMS = now.Add(-capability.ObservationMaxAge - time.Second).UnixMilli()
		}},
		{"future-original-time", func(e *protocol.CapacityEnvelope) {
			e.AtUnixMS = now.Add(capability.ObservationFutureSkew + time.Second).UnixMilli()
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			node := admissionTestNode(now, "cell", 8000, 64<<30, 64<<30, 8, 80)
			tc.mutate(node.Offering.Capacity)
			graph := capability.NewGraph()
			cs := admissionTestRegister(graph, node)
			if tc.name == "zero-cpu" {
				value, ok := cs.Get(capability.CapCPUCores)
				if !ok || value.Value != 0 {
					t.Fatal("known zero must remain distinct from missing")
				}
			}
			for _, gpu := range []bool{false, true} {
				policy, err := newPlannerAdmissionPolicy("test", gpu, 0)
				if err != nil {
					t.Fatal(err)
				}
				if got := policy.eligibleCells(graph, now); len(got) != 0 {
					t.Fatalf("legacy positives/GPU rescued typed failure: %v", got)
				}
			}
		})
	}
}

func TestPlannerAdmissionGPUUnknownInvalidOrStaleCannotFit(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		name    string
		key     string
		value   float64
		missing bool
		at      time.Time
	}{
		{"zero-gpu", capability.CapGPUCount, 0, false, now},
		{"missing-gpu", capability.CapGPUCount, 1, true, now},
		{"nan-gpu", capability.CapGPUCount, math.NaN(), false, now},
		{"infinite-gpu", capability.CapGPUCount, math.Inf(1), false, now},
		{"missing-vram", capability.CapVRAMGB, 80, true, now},
		{"nan-vram", capability.CapVRAMGB, math.NaN(), false, now},
		{"infinite-vram", capability.CapVRAMGB, math.Inf(1), false, now},
		{"insufficient-vram", capability.CapVRAMGB, 7, false, now},
		{"stale-gpu", capability.CapGPUCount, 1, false, now.Add(-capability.ObservationMaxAge - time.Second)},
		{"future-gpu", capability.CapGPUCount, 1, false, now.Add(capability.ObservationFutureSkew + time.Second)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			graph := capability.NewGraph()
			node := admissionTestNode(now, "cell", 8000, 64<<30, 64<<30, 1, 80)
			cs := admissionTestRegister(graph, node)
			if tc.missing {
				cs.Remove(tc.key)
			} else {
				cs.SetObserved(tc.key, capability.TypeCompute, tc.value, "test", "declared", tc.at)
			}
			cs.SetCapacityEnvelope(node.Offering.Capacity) // fresh CPU/RAM cannot refresh old GPU evidence
			graph.UpdateNode(cs)
			policy, _ := newPlannerAdmissionPolicy("test", true, 8)
			if got := policy.eligibleCells(graph, now); len(got) != 0 {
				t.Fatalf("unusable GPU evidence admitted: %v", got)
			}
		})
	}
}

func TestDispatchAdmittedPlanPlanningFailureNeverDispatches(t *testing.T) {
	for _, tc := range []struct {
		name string
		plan *execintelligence.Plan
		err  error
	}{
		{"error-even-with-selection", &execintelligence.Plan{WorkloadID: "w", SelectedCellID: "cell"}, errors.New("no eligible placement")},
		{"nil-plan", nil, nil},
		{"empty-cell", &execintelligence.Plan{WorkloadID: "w"}, nil},
		{"auto", &execintelligence.Plan{WorkloadID: "w", SelectedCellID: "auto"}, nil},
		{"case-auto", &execintelligence.Plan{WorkloadID: "w", SelectedCellID: "AUTO"}, nil},
		{"space-auto", &execintelligence.Plan{WorkloadID: "w", SelectedCellID: " auto "}, nil},
		{"space-cell", &execintelligence.Plan{WorkloadID: "w", SelectedCellID: " cell "}, nil},
		{"other-workload", &execintelligence.Plan{WorkloadID: "other", SelectedCellID: "cell"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lookups, calls := 0, 0
			output, ids, err := dispatchAdmittedPlan(tc.plan, tc.err, execintelligence.Request{WorkloadID: "w"}, nil,
				func(string) *fleet.Node { lookups++; return nil }, time.Now(),
				func([]string) (string, error) { calls++; return "false success", nil })
			if err == nil || output != "" || len(ids) != 0 || calls != 0 || lookups != 0 {
				t.Fatalf("failed/nonconcrete plan escaped admission: output=%q ids=%v err=%v dispatch=%d lookup=%d", output, ids, err, calls, lookups)
			}
		})
	}
}

func TestDispatchAdmittedPlanRechecksCurrentFleetSnapshot(t *testing.T) {
	now := time.Now()
	graph := capability.NewGraph()
	admissionTestRegister(graph, admissionTestNode(now, "cell", 4000, 16<<30, 16<<30, 1, 8))
	for _, tc := range []struct {
		name   string
		mutate func(*fleet.Node) *fleet.Node
	}{
		{"removed", func(n *fleet.Node) *fleet.Node { return nil }},
		{"wrong-node", func(n *fleet.Node) *fleet.Node { n.ID = "other"; return n }},
		{"crashed", func(n *fleet.Node) *fleet.Node { n.Status = fleet.StatusCrashed; return n }},
		{"overloaded", func(n *fleet.Node) *fleet.Node { n.Status = fleet.StatusOverloaded; return n }},
		{"old-last-seen", func(n *fleet.Node) *fleet.Node {
			n.LastSeen = now.Add(-capability.ObservationMaxAge - time.Second)
			return n
		}},
		{"future-last-seen", func(n *fleet.Node) *fleet.Node {
			n.LastSeen = now.Add(capability.ObservationFutureSkew + time.Second)
			return n
		}},
		{"no-capacity", func(n *fleet.Node) *fleet.Node {
			n.Offering.CPUCores = 1000
			n.Offering.RAMGB = 1000
			n.Offering.Capacity = nil
			return n
		}},
		{"zero-cpu", func(n *fleet.Node) *fleet.Node { *n.Offering.Capacity.CPUMillicores.UpperBound = 0; return n }},
		{"zero-headroom", func(n *fleet.Node) *fleet.Node { *n.Offering.Capacity.MemoryAvailableBytes.UpperBound = 0; return n }},
		{"stale-capacity", func(n *fleet.Node) *fleet.Node {
			n.Offering.Capacity.AtUnixMS = now.Add(-capability.ObservationMaxAge - time.Second).UnixMilli()
			return n
		}},
		{"missing-gpu", func(n *fleet.Node) *fleet.Node { n.Offering.GPUs = 0; return n }},
		{"wrong-offering", func(n *fleet.Node) *fleet.Node { n.Offering.Type = fleet.OfferingCPU; return n }},
		{"insufficient-vram", func(n *fleet.Node) *fleet.Node { n.Offering.VRAMGB = 7; return n }},
		{"nan-vram", func(n *fleet.Node) *fleet.Node { n.Offering.VRAMGB = math.NaN(); return n }},
		{"infinite-vram", func(n *fleet.Node) *fleet.Node { n.Offering.VRAMGB = math.Inf(1); return n }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			current := tc.mutate(admissionTestNode(now, "cell", 4000, 16<<30, 16<<30, 1, 8))
			calls := 0
			output, ids, err := dispatchAdmittedPlan(&execintelligence.Plan{WorkloadID: "w", SelectedCellID: "cell"}, nil,
				execintelligence.Request{WorkloadID: "w", RequiresGPU: true, MinVRAMGB: 8}, graph,
				func(string) *fleet.Node { return current }, now,
				func([]string) (string, error) { calls++; return "false success", nil })
			if err == nil || output != "" || len(ids) != 0 || calls != 0 {
				t.Fatalf("current fleet withdrawal was rescued: ids=%v err=%v dispatch=%d", ids, err, calls)
			}
		})
	}
}

func TestDispatchAdmittedPlanExpiresAfterScoring(t *testing.T) {
	now := time.Now().Truncate(time.Millisecond)
	node := admissionTestNode(now, "cell", 500, 1<<30, 1<<29, 1, 8)
	graph := capability.NewGraph()
	admissionTestRegister(graph, node)
	policy, _ := newPlannerAdmissionPolicy("test", true, 8)
	if !policy.eligibleCells(graph, now)["cell"] {
		t.Fatal("fresh boundary sample must qualify before expiry")
	}
	later := now.Add(capability.ObservationMaxAge + time.Millisecond)
	// A new receipt/liveness timestamp cannot refresh the original resource sample.
	node.LastSeen = later
	calls := 0
	_, ids, err := dispatchAdmittedPlan(&execintelligence.Plan{WorkloadID: "w", SelectedCellID: "cell"}, nil,
		execintelligence.Request{WorkloadID: "w", RequiresGPU: true, MinVRAMGB: 8}, graph,
		func(string) *fleet.Node { return node }, later, func([]string) (string, error) { calls++; return "", nil })
	if err == nil || len(ids) != 0 || calls != 0 {
		t.Fatalf("cached score or receipt rescued expired observation: ids=%v err=%v calls=%d", ids, err, calls)
	}
}

func TestDispatchAdmittedPlanPreservesDispatcherResult(t *testing.T) {
	now := time.Now()
	node := admissionTestNode(now, "cell", 500, 1<<30, 1<<29, 1, 8)
	graph := capability.NewGraph()
	admissionTestRegister(graph, node)
	for _, dispatchErr := range []error{nil, errors.New("executor failed")} {
		calls := 0
		output, ids, err := dispatchAdmittedPlan(&execintelligence.Plan{WorkloadID: "w", SelectedCellID: "cell"}, nil,
			execintelligence.Request{WorkloadID: "w", RequiresGPU: true, MinVRAMGB: 8}, graph,
			func(string) *fleet.Node { return node }, now, func(ids []string) (string, error) {
				calls++
				if !reflect.DeepEqual(ids, []string{"cell"}) {
					t.Fatalf("fan-out invented: %v", ids)
				}
				return "partial-or-complete-output", dispatchErr
			})
		if calls != 1 || !reflect.DeepEqual(ids, []string{"cell"}) || output != "partial-or-complete-output" || !errors.Is(err, dispatchErr) {
			t.Fatalf("dispatcher outcome changed: output=%q ids=%v err=%v calls=%d", output, ids, err, calls)
		}
	}
}

func TestDispatchAdmittedPlanMissingDependenciesNeverDispatches(t *testing.T) {
	now := time.Now()
	node := admissionTestNode(now, "cell", 4000, 16<<30, 16<<30, 0, 0)
	graph := capability.NewGraph()
	admissionTestRegister(graph, node)
	plan := &execintelligence.Plan{WorkloadID: "w", SelectedCellID: "cell"}
	request := execintelligence.Request{WorkloadID: "w"}
	lookup := func(string) *fleet.Node { return node }
	calls := 0
	dispatch := func([]string) (string, error) { calls++; return "false success", nil }
	for _, tc := range []struct {
		graph    *capability.Graph
		lookup   func(string) *fleet.Node
		dispatch func([]string) (string, error)
	}{
		{nil, lookup, dispatch}, {graph, nil, dispatch}, {graph, lookup, nil},
	} {
		_, ids, err := dispatchAdmittedPlan(plan, nil, request, tc.graph, tc.lookup, now, tc.dispatch)
		if err == nil || len(ids) != 0 || calls != 0 {
			t.Fatal("missing admission dependency permitted dispatch")
		}
	}
}

func TestDispatchAdmittedPlanPositiveFloorsAndGPUProperty(t *testing.T) {
	now := time.Now()
	property := func(cpuSeed, memoryMiB uint16, hasGPU, requiresGPU bool, vramSeed uint8) bool {
		cpu := int64(cpuSeed % 1001)
		available := int64(memoryMiB%1025) << 20
		gpus := 0
		if hasGPU {
			gpus = 1
		}
		minVRAM := float64(vramSeed % 17)
		node := admissionTestNode(now, "cell", cpu, 2<<30, available, gpus, 8)
		graph := capability.NewGraph()
		admissionTestRegister(graph, node)
		calls := 0
		output, ids, err := dispatchAdmittedPlan(&execintelligence.Plan{WorkloadID: "w", SelectedCellID: "cell"}, nil,
			execintelligence.Request{WorkloadID: "w", RequiresGPU: requiresGPU, MinVRAMGB: minVRAM}, graph,
			func(string) *fleet.Node { return node }, now, func(ids []string) (string, error) { calls++; return "executed", nil })
		want := cpu >= 500 && available >= 1<<29 && (!(requiresGPU || minVRAM > 0) || (hasGPU && minVRAM <= 8))
		if want {
			return err == nil && calls == 1 && output == "executed" && reflect.DeepEqual(ids, []string{"cell"})
		}
		return err != nil && calls == 0 && output == "" && len(ids) == 0
	}
	if err := quick.Check(property, &quick.Config{MaxCount: 500}); err != nil {
		t.Fatal(err)
	}
}
