package main

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/omega-vps/nexus/internal/capability"
	"github.com/omega-vps/nexus/internal/fleet"
	"github.com/omega-vps/nexus/internal/intent"
	"github.com/omega-vps/protocol"
)

type deploymentTestFleet struct {
	listed  []*fleet.Node
	current map[string]*fleet.Node
	onGet   func(string)
}

func (f *deploymentTestFleet) ListNodes() []*fleet.Node { return f.listed }
func (f *deploymentTestFleet) GetNode(id string) *fleet.Node {
	if f.onGet != nil {
		f.onGet(id)
	}
	return f.current[id]
}

// Use the real compiler and lifecycle engine. Only provision/monitor and the
// distributed-executor boundary are stubs; this is not an HTTP/socket smoke test.
func TestDeploymentLifecycleRejectsAllIneligibleTargets(t *testing.T) {
	for _, goal := range []string{"serve", "deploy", "host"} {
		t.Run(goal, func(t *testing.T) {
			now := time.Unix(1800000000, 0)
			unknown := admissionTestNode(now, "unknown", 8000, 8<<30, 8<<30, 0, 0)
			unknown.Offering.Capacity = nil
			unknown.Offering.CPUCores, unknown.Offering.RAMGB = 128, 1024
			zero := admissionTestNode(now, "zero", 0, 8<<30, 8<<30, 0, 0)
			stale := admissionTestNode(now.Add(-capability.ObservationMaxAge-time.Second), "stale", 8000, 8<<30, 8<<30, 0, 0)
			stale.LastSeen = now // receipt cannot refresh the original capacity sample
			overloaded := admissionTestNode(now, "overloaded", 8000, 8<<30, 8<<30, 0, 0)
			overloaded.Status = fleet.StatusOverloaded
			nodes := &deploymentTestFleet{listed: []*fleet.Node{unknown, zero, stale, overloaded}, current: map[string]*fleet.Node{unknown.ID: unknown, zero.ID: zero, stale.ID: stale, overloaded.ID: overloaded}}
			runs, provisions, monitors := 0, 0, 0
			engine := intent.NewEngine()
			engine.RegisterHandler("provision", func(context.Context, *intent.ExecutionStep, *intent.Intent) error { provisions++; return nil })
			engine.RegisterHandler("monitor", func(context.Context, *intent.ExecutionStep, *intent.Intent) error { monitors++; return nil })
			engine.RegisterHandler("deploy", newAdmittedDeploymentHandler(nodes, func(context.Context, []string, string) (string, error) { runs++; return "unexpected", nil }, nil, func() time.Time { return now }))
			it := &intent.Intent{ID: "denied-" + goal, Goal: goal, Payload: "image:app"}
			if err := engine.SubmitIntent(it); err != nil {
				t.Fatal(err)
			}
			plan, err := engine.Compile(it.ID)
			if err != nil {
				t.Fatal(err)
			}
			if err := engine.Execute(context.Background(), it.ID); err == nil {
				t.Fatal("ineligible deployment completed")
			}
			if runs != 0 || provisions != 1 || monitors != 0 || it.Status != intent.StatusFailed {
				t.Fatalf("lifecycle escaped admission: runs=%d provision=%d monitor=%d status=%s", runs, provisions, monitors, it.Status)
			}
			found := false
			for _, step := range plan.Steps {
				if step.Action == "deploy" {
					found = true
					if step.Status != intent.StatusFailed || strings.Contains(step.Result, "deployed to") {
						t.Fatalf("false deployment success: %+v", step)
					}
				}
			}
			if !found {
				t.Fatal("compiler no longer reaches deploy callback")
			}
		})
	}
}

func TestDeploymentLifecycleBroadcastsOnlyAdmittedTargets(t *testing.T) {
	for _, goal := range []string{"serve", "deploy", "host"} {
		t.Run(goal, func(t *testing.T) {
			now := time.Unix(1800000000, 0)
			cpu := admissionTestNode(now, "cpu-only", 500, 1<<30, 1<<29, 0, 0)
			cpu.Offering.Type = fleet.OfferingCPU
			hidden := admissionTestNode(now, "visible-best-effort", 1500, 2<<30, 1<<30, 0, 0)
			hidden.Offering.Capacity.CPUMillicores.State = protocol.CapacityUnknown
			hidden.Offering.Capacity.CPUMillicores.Uncertainty = []protocol.CapacityUncertainty{protocol.CapacityHiddenAncestors}
			overloaded := admissionTestNode(now, "overloaded", 8000, 8<<30, 8<<30, 8, 80)
			overloaded.Status = fleet.StatusOverloaded
			nodes := &deploymentTestFleet{listed: []*fleet.Node{nil, cpu, cpu, overloaded, {}, hidden}, current: map[string]*fleet.Node{cpu.ID: cpu, hidden.ID: hidden, overloaded.ID: overloaded}}
			original := protocol.CloneCapacityEnvelope(cpu.Offering.Capacity)
			var got []string
			var command string
			runs, monitors := 0, 0
			engine := intent.NewEngine()
			engine.RegisterHandler("provision", func(context.Context, *intent.ExecutionStep, *intent.Intent) error { return nil })
			engine.RegisterHandler("monitor", func(context.Context, *intent.ExecutionStep, *intent.Intent) error { monitors++; return nil })
			engine.RegisterHandler("deploy", newAdmittedDeploymentHandler(nodes, func(_ context.Context, ids []string, cmd string) (string, error) {
				runs++
				got = append([]string(nil), ids...)
				command = cmd
				return "executor-result", nil
			}, nil, func() time.Time { return now }))
			// Neither GPU words nor a budget maximum are a typed minimum demand.
			it := &intent.Intent{ID: "allowed-" + goal, Goal: goal, Payload: "GPU model image:app", Budget: &intent.Budget{MaxGPUs: 1}}
			if err := engine.SubmitIntent(it); err != nil {
				t.Fatal(err)
			}
			plan, err := engine.Compile(it.ID)
			if err != nil {
				t.Fatal(err)
			}
			if err := engine.Execute(context.Background(), it.ID); err != nil {
				t.Fatal(err)
			}
			if runs != 1 || monitors != 1 || it.Status != intent.StatusCompleted || !reflect.DeepEqual(got, []string{cpu.ID, hidden.ID}) || command != "deploy:"+it.Payload {
				t.Fatalf("broadcast changed: runs=%d monitor=%d status=%s ids=%v command=%q", runs, monitors, it.Status, got, command)
			}
			if !reflect.DeepEqual(original, cpu.Offering.Capacity) {
				t.Fatal("admission mutated owned capacity evidence")
			}
			for _, step := range plan.Steps {
				if step.Action == "deploy" && (step.Status != intent.StatusCompleted || step.Result != "deployed to 2 Cells: executor-result") {
					t.Fatalf("unexpected deployment result: %+v", step)
				}
			}
		})
	}
}

func TestDeploymentRechecksCurrentSnapshotAndOriginalTimes(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*fleet.Node, time.Time) *fleet.Node
	}{
		{"removed", func(*fleet.Node, time.Time) *fleet.Node { return nil }},
		{"identity-mismatch", func(n *fleet.Node, _ time.Time) *fleet.Node { n.ID = "other"; return n }},
		{"overloaded", func(n *fleet.Node, _ time.Time) *fleet.Node { n.Status = fleet.StatusOverloaded; return n }},
		{"crashed", func(n *fleet.Node, _ time.Time) *fleet.Node { n.Status = fleet.StatusCrashed; return n }},
		{"old-last-seen", func(n *fleet.Node, at time.Time) *fleet.Node {
			n.LastSeen = at.Add(-capability.ObservationMaxAge - time.Millisecond)
			return n
		}},
		{"future-last-seen", func(n *fleet.Node, at time.Time) *fleet.Node {
			n.LastSeen = at.Add(capability.ObservationFutureSkew + time.Millisecond)
			return n
		}},
		{"missing-capacity", func(n *fleet.Node, _ time.Time) *fleet.Node { n.Offering.Capacity = nil; return n }},
		{"missing-original-time", func(n *fleet.Node, _ time.Time) *fleet.Node { n.Offering.Capacity.AtUnixMS = 0; return n }},
		{"stale-capacity", func(n *fleet.Node, at time.Time) *fleet.Node {
			n.Offering.Capacity.AtUnixMS = at.Add(-capability.ObservationMaxAge - time.Millisecond).UnixMilli()
			return n
		}},
		{"future-capacity", func(n *fleet.Node, at time.Time) *fleet.Node {
			n.Offering.Capacity.AtUnixMS = at.Add(capability.ObservationFutureSkew + time.Millisecond).UnixMilli()
			return n
		}},
		{"zero-cpu", func(n *fleet.Node, _ time.Time) *fleet.Node {
			*n.Offering.Capacity.CPUMillicores.UpperBound = 0
			return n
		}},
		{"insufficient-cpu", func(n *fleet.Node, _ time.Time) *fleet.Node {
			*n.Offering.Capacity.CPUMillicores.UpperBound = 499
			return n
		}},
		{"zero-headroom", func(n *fleet.Node, _ time.Time) *fleet.Node {
			*n.Offering.Capacity.MemoryAvailableBytes.UpperBound = 0
			return n
		}},
		{"insufficient-headroom", func(n *fleet.Node, _ time.Time) *fleet.Node {
			*n.Offering.Capacity.MemoryAvailableBytes.UpperBound = (1 << 29) - 1
			return n
		}},
		{"missing-total", func(n *fleet.Node, _ time.Time) *fleet.Node {
			n.Offering.Capacity.MemoryTotalBytes.UpperBound = nil
			return n
		}},
		{"insufficient-total", func(n *fleet.Node, _ time.Time) *fleet.Node {
			*n.Offering.Capacity.MemoryTotalBytes.UpperBound = (1 << 29) - 1
			return n
		}},
		{"incomplete", func(n *fleet.Node, _ time.Time) *fleet.Node {
			n.Offering.Capacity.CPUMillicores.State = protocol.CapacityUnknown
			n.Offering.Capacity.CPUMillicores.Uncertainty = []protocol.CapacityUncertainty{protocol.CapacityIncompleteSample}
			return n
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Unix(1800000000, 0)
			listed := admissionTestNode(now, "cell", 8000, 8<<30, 8<<30, 0, 0)
			current := tc.mutate(admissionTestNode(now, "cell", 8000, 8<<30, 8<<30, 0, 0), now)
			if current != nil {
				current.Offering.CPUCores, current.Offering.RAMGB = 128, 1024
			}
			nodes := &deploymentTestFleet{listed: []*fleet.Node{listed}, current: map[string]*fleet.Node{listed.ID: current}}
			runs := 0
			step := &intent.ExecutionStep{ID: "deploy"}
			handler := newAdmittedDeploymentHandler(nodes, func(context.Context, []string, string) (string, error) { runs++; return "unexpected", nil }, nil, func() time.Time { return now })
			if err := handler(context.Background(), step, &intent.Intent{ID: "w", Payload: "app"}); err == nil || runs != 0 || !strings.HasPrefix(step.Result, "deploy failed:") {
				t.Fatalf("old list/legacy fields rescued current failure: err=%v runs=%d result=%q", err, runs, step.Result)
			}
		})
	}
}

func TestDeploymentClockAfterLookupRejectsExpiredCapacity(t *testing.T) {
	at := time.Unix(1800000000, 0)
	clock := at
	node := admissionTestNode(at, "cell", 500, 1<<30, 1<<29, 0, 0)
	nodes := &deploymentTestFleet{listed: []*fleet.Node{node}, current: map[string]*fleet.Node{node.ID: node}}
	nodes.onGet = func(string) { clock = at.Add(capability.ObservationMaxAge + time.Millisecond); node.LastSeen = clock }
	runs := 0
	handler := newAdmittedDeploymentHandler(nodes, func(context.Context, []string, string) (string, error) { runs++; return "unexpected", nil }, nil, func() time.Time { return clock })
	if err := handler(context.Background(), &intent.ExecutionStep{}, &intent.Intent{}); err == nil || runs != 0 {
		t.Fatalf("lookup delay hid expired original timestamp: err=%v runs=%d", err, runs)
	}
	if node.Offering.Capacity.AtUnixMS != at.UnixMilli() {
		t.Fatal("capacity time was replaced by receipt time")
	}
}

func TestDeploymentFreshnessBoundaryUsesCurrentSnapshot(t *testing.T) {
	for _, offset := range []time.Duration{-capability.ObservationMaxAge, capability.ObservationFutureSkew} {
		t.Run(offset.String(), func(t *testing.T) {
			now := time.Unix(1800000000, 0)
			listed := &fleet.Node{ID: "cell", Status: fleet.StatusCrashed}
			current := admissionTestNode(now.Add(offset), "cell", 500, 1<<30, 1<<29, 0, 0)
			nodes := &deploymentTestFleet{listed: []*fleet.Node{listed}, current: map[string]*fleet.Node{listed.ID: current}}
			runs := 0
			handler := newAdmittedDeploymentHandler(nodes, func(context.Context, []string, string) (string, error) { runs++; return "ok", nil }, nil, func() time.Time { return now })
			if err := handler(context.Background(), &intent.ExecutionStep{}, &intent.Intent{}); err != nil || runs != 1 {
				t.Fatalf("current fresh boundary rejected: err=%v runs=%d", err, runs)
			}
		})
	}
}

func TestDeploymentFailureAndCancellationDoNotReportSuccess(t *testing.T) {
	now := time.Unix(1800000000, 0)
	node := admissionTestNode(now, "cell", 500, 1<<30, 1<<29, 0, 0)
	for _, mode := range []string{"executor-error", "pre-cancel", "lookup-cancel"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			nodes := &deploymentTestFleet{listed: []*fleet.Node{node}, current: map[string]*fleet.Node{node.ID: node}}
			want := errors.New("executor refused deployment")
			if mode == "pre-cancel" {
				cancel()
				want = context.Canceled
			}
			if mode == "lookup-cancel" {
				nodes.onGet = func(string) { cancel() }
				want = context.Canceled
			}
			runs := 0
			var records []string
			handler := newAdmittedDeploymentHandler(nodes, func(context.Context, []string, string) (string, error) { runs++; return "partial", want }, func(_, _ string, message string) { records = append(records, message) }, func() time.Time { return now })
			step := &intent.ExecutionStep{}
			err := handler(ctx, step, &intent.Intent{})
			if !errors.Is(err, want) || !strings.HasPrefix(step.Result, "deploy failed:") {
				t.Fatalf("lost failure: err=%v result=%q", err, step.Result)
			}
			wantRuns := 0
			if mode == "executor-error" {
				wantRuns = 1
			}
			if runs != wantRuns {
				t.Fatalf("dispatch count: got %d want %d", runs, wantRuns)
			}
			for _, message := range records {
				if strings.HasPrefix(message, "deployed to") {
					t.Fatalf("false success record: %q", message)
				}
			}
		})
	}
}

func TestDeploymentMissingDependenciesFailClosed(t *testing.T) {
	now := time.Unix(1800000000, 0)
	for _, missing := range []string{"fleet", "runner", "clock"} {
		t.Run(missing, func(t *testing.T) {
			var nodes deploymentNodeReader = &deploymentTestFleet{}
			runs := 0
			run := func(context.Context, []string, string) (string, error) { runs++; return "unexpected", nil }
			clock := func() time.Time { return now }
			if missing == "fleet" {
				nodes = nil
			}
			if missing == "runner" {
				run = nil
			}
			if missing == "clock" {
				clock = nil
			}
			if err := newAdmittedDeploymentHandler(nodes, run, nil, clock)(context.Background(), &intent.ExecutionStep{}, &intent.Intent{}); err == nil || runs != 0 {
				t.Fatalf("missing %s dispatched: err=%v runs=%d", missing, err, runs)
			}
		})
	}
}

func TestDeploymentAdmissionBroadcastProperty(t *testing.T) {
	// Fixed seed and independent integer-unit oracle make failures reproducible.
	rng := rand.New(rand.NewSource(5020302))
	now := time.Unix(1800000000, 0)
	for trial := 0; trial < 500; trial++ {
		nodes := &deploymentTestFleet{current: make(map[string]*fleet.Node)}
		want := make([]string, 0)
		for i, count := 0, rng.Intn(9); i < count; i++ {
			cpu := int64(rng.Intn(1201))
			totalMiB, availableMiB := int64(rng.Intn(2049)), int64(rng.Intn(2049))
			node := admissionTestNode(now, fmt.Sprintf("cell-%d", i), cpu, totalMiB<<20, availableMiB<<20, 0, 0)
			node.Offering.CPUCores, node.Offering.RAMGB = 128, 1024
			alive, liveFresh, sampleFresh, known := true, true, true, true
			if rng.Intn(5) == 0 {
				node.Status = fleet.StatusOverloaded
				alive = false
			}
			if rng.Intn(8) == 0 {
				node.LastSeen = now.Add(-capability.ObservationMaxAge - time.Millisecond)
				liveFresh = false
			}
			switch rng.Intn(8) {
			case 0:
				node.Offering.Capacity = nil
				known = false
			case 1:
				node.Offering.Capacity.CPUMillicores.UpperBound = nil
				known = false
			case 2:
				node.Offering.Capacity.AtUnixMS = now.Add(-capability.ObservationMaxAge - time.Millisecond).UnixMilli()
				sampleFresh = false
			case 3:
				node.Offering.Capacity.AtUnixMS = now.Add(capability.ObservationFutureSkew + time.Millisecond).UnixMilli()
				sampleFresh = false
			case 4:
				node.Offering.Capacity.MemoryAvailableBytes.UpperBound = nil
				known = false
			case 5:
				node.Offering.Capacity.CPUMillicores.State = protocol.CapacityUnknown
				node.Offering.Capacity.CPUMillicores.Uncertainty = []protocol.CapacityUncertainty{protocol.CapacityHiddenAncestors}
			}
			nodes.listed = append(nodes.listed, &fleet.Node{ID: node.ID})
			if rng.Intn(2) == 0 {
				nodes.listed = append(nodes.listed, &fleet.Node{ID: node.ID})
			}
			nodes.current[node.ID] = node
			if alive && liveFresh && sampleFresh && known && cpu >= 500 && totalMiB >= 512 && availableMiB >= 512 {
				want = append(want, node.ID)
			}
		}
		runs := 0
		var got []string
		handler := newAdmittedDeploymentHandler(nodes, func(_ context.Context, ids []string, _ string) (string, error) {
			runs++
			got = append([]string(nil), ids...)
			return "ok", nil
		}, nil, func() time.Time { return now })
		err := handler(context.Background(), &intent.ExecutionStep{}, &intent.Intent{})
		if len(want) == 0 {
			if err == nil || runs != 0 {
				t.Fatalf("trial %d: zero eligibility ran: err=%v runs=%d", trial, err, runs)
			}
		} else if err != nil || runs != 1 || !reflect.DeepEqual(got, want) {
			t.Fatalf("trial %d: admitted targets got=%v want=%v runs=%d err=%v", trial, got, want, runs, err)
		}
	}
}
