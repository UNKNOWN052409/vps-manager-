package deca

import (
	"context"
	"errors"
	"testing"
	"time"
)

// These tests exercise adapter/executor behavior without external providers.
// They establish fail-closed contracts, not a live Colab integration.
type realityEngine struct {
	Engine
	kind        EngineType
	nodes       []*NodeInfo
	listErr     error
	connectNode *NodeInfo
	connectErr  error
	execCalls   int
	list        func()
}

func (e *realityEngine) Type() EngineType { return e.kind }
func (e *realityEngine) ListNodes(context.Context) ([]*NodeInfo, error) {
	if e.list != nil {
		e.list()
	}
	return e.nodes, e.listErr
}
func (e *realityEngine) Connect(context.Context, Credentials) (*NodeInfo, error) {
	return e.connectNode, e.connectErr
}
func (e *realityEngine) Exec(context.Context, string, string, time.Duration) (*ExecResult, error) {
	e.execCalls++
	return &ExecResult{Stdout: "observed-test-output", ExitCode: 0}, nil
}

func realityExecutor() *Executor { return NewExecutor(NewSlotManager(), nil) }

func TestRealityColabRejectsUnverifiedCredentials(t *testing.T) {
	for name, creds := range map[string]Credentials{
		"runtime-id-only": {ColabRuntimeID: "nonexistent-runtime"},
		"cookie-only":     {ColabCookie: "ephemeral-test-cookie"},
		"both":            {ColabCookie: "ephemeral-test-cookie", ColabRuntimeID: "runtime"},
	} {
		t.Run(name, func(t *testing.T) {
			e := NewColabEngine()
			exec := realityExecutor()
			exec.RegisterEngine(e)
			for attempt := 0; attempt < 4; attempt++ {
				node, err := exec.Connect(context.Background(), EngineColab, creds)
				var unavailable *CapabilityUnavailableError
				if node != nil || !errors.As(err, &unavailable) || unavailable.Status != StatusUnknown {
					t.Fatalf("unverified connect = %#v, %v", node, err)
				}
			}
			if len(e.nodes) != 0 || exec.SlotManager().Available("colab") != 2 {
				t.Fatal("blocked connection left inventory or consumed slots")
			}
		})
	}
}

func TestRealityColabCapabilitiesRemainUnavailable(t *testing.T) {
	caps := NewColabEngine().Capabilities()
	if caps.SupportsGPU || caps.SupportsExec || caps.SupportsFiles || caps.SupportsTunnel || caps.SupportsPersistent {
		t.Fatalf("unobserved capability advertised: %+v", caps)
	}
}

func TestRealityColabNeverPublishesHistoricalPlaceholders(t *testing.T) {
	e := NewColabEngine()
	e.nodes["old"] = &colabNode{info: &NodeInfo{
		ID: "old", Name: "old", Engine: EngineColab, Status: StatusConnected,
		GPUs: 1, GPUModel: "T4", VRAMGB: 16, CPUCores: 2, RAMGB: 12,
		ConnectedSince: time.Now(), LastHeartbeat: time.Now(),
	}, status: StatusConnected}
	nodes, err := e.ListNodes(context.Background())
	var unavailable *CapabilityUnavailableError
	if !errors.As(err, &unavailable) || len(nodes) != 1 {
		t.Fatalf("inventory = %v, %v", nodes, err)
	}
	node, err := e.GetNode(context.Background(), "old")
	if err != nil {
		t.Fatal(err)
	}
	for _, info := range []*NodeInfo{node, nodes[0]} {
		if info.Status != StatusUnknown || info.GPUs != 0 || info.GPUModel != "" || info.VRAMGB != 0 || info.CPUCores != 0 || info.RAMGB != 0 || !info.LastHeartbeat.IsZero() || !info.ConnectedSince.IsZero() || info.Metadata["hardware_status"] != "unknown" {
			t.Fatalf("placeholder republished: %+v", info)
		}
	}
	status, err := e.Status(context.Background(), "old")
	if status != StatusUnknown || !errors.As(err, &unavailable) {
		t.Fatalf("status = %s, %v", status, err)
	}
	result, err := e.Exec(context.Background(), "old", "true", time.Second)
	if result != nil || !errors.As(err, &unavailable) {
		t.Fatalf("exec = %v, %v", result, err)
	}
}

func TestRealityColabHonorsCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	e := NewColabEngine()
	if _, err := e.Connect(ctx, Credentials{ColabRuntimeID: "id"}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := e.Exec(ctx, "id", "true", time.Second); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := e.ListNodes(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := e.GetNode(ctx, "id"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := e.Status(ctx, "id"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := e.Disconnect(ctx, "id"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestRealityEnumerationPreservesPartialDataAndErrors(t *testing.T) {
	exec := realityExecutor()
	exec.RegisterEngine(&realityEngine{kind: EngineSSH, nodes: []*NodeInfo{{ID: "good", Engine: EngineSSH, Status: StatusConnected}}})
	exec.RegisterEngine(&realityEngine{kind: EngineColab, nodes: []*NodeInfo{{ID: "partial", Engine: EngineColab, Status: StatusUnknown}}, listErr: errors.New("provider unavailable")})
	report := exec.EnumerateNodes(context.Background())
	if len(report.Nodes) != 2 || report.RegisteredEngines != 2 || report.ObservedEngines != 1 || len(report.Errors) != 1 || report.Errors[0].Engine != EngineColab || len(report.UnregisteredEngines) != len(AllEngines)-2 {
		t.Fatalf("wrong partial coverage: %+v", report)
	}
	nodes, err := exec.ListAllNodes(context.Background())
	var incomplete *EnumerationError
	if len(nodes) != 2 || !errors.As(err, &incomplete) || len(incomplete.Failures) != 1 {
		t.Fatalf("partial error lost: %v, %v", nodes, err)
	}
}

func TestRealityEnumerationDistinguishesEmptyAndUnavailable(t *testing.T) {
	exec := realityExecutor()
	empty := exec.EnumerateNodes(context.Background())
	if empty.RegisteredEngines != 0 || empty.ObservedEngines != 0 || len(empty.UnregisteredEngines) != len(AllEngines) {
		t.Fatalf("empty = %+v", empty)
	}
	exec.RegisterEngine(&realityEngine{kind: EngineSSH})
	observed := exec.EnumerateNodes(context.Background())
	if observed.ObservedEngines != 1 || len(observed.Errors) != 0 || len(observed.Nodes) != 0 {
		t.Fatalf("observed empty = %+v", observed)
	}
	exec.RegisterEngine(NewColabEngine())
	partial := exec.EnumerateNodes(context.Background())
	if partial.ObservedEngines != 1 || len(partial.Errors) != 1 {
		t.Fatalf("unavailable = %+v", partial)
	}
}

func TestRealityEnumerationRejectsInvalidInventory(t *testing.T) {
	valid := &NodeInfo{ID: "valid", Engine: EngineSSH}
	for name, nodes := range map[string][]*NodeInfo{
		"nil": {nil}, "empty-id": {{Engine: EngineSSH}},
		"wrong-owner": {{ID: "x", Engine: EngineColab}}, "duplicate": {valid, valid},
	} {
		t.Run(name, func(t *testing.T) {
			exec := realityExecutor()
			exec.RegisterEngine(&realityEngine{kind: EngineSSH, nodes: nodes})
			report := exec.EnumerateNodes(context.Background())
			if len(report.Errors) != 1 || report.ObservedEngines != 0 {
				t.Fatalf("invalid inventory accepted: %+v", report)
			}
		})
	}
}

func TestRealityEnumerationCancellationDoesNotCallProvider(t *testing.T) {
	exec := realityExecutor()
	exec.RegisterEngine(&realityEngine{kind: EngineSSH, list: func() { t.Fatal("provider called after cancellation") }})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	report := exec.EnumerateNodes(ctx)
	if report.ObservedEngines != 0 || len(report.Errors) != 1 {
		t.Fatalf("cancellation lost: %+v", report)
	}
}

func TestRealityConnectRejectsUnobservedResultAndReleasesSlot(t *testing.T) {
	for name, node := range map[string]*NodeInfo{
		"nil": nil, "no-id": {Engine: EngineSSH, Status: StatusConnected},
		"unknown":      {ID: "x", Engine: EngineSSH, Status: StatusUnknown},
		"wrong-engine": {ID: "x", Engine: EngineColab, Status: StatusConnected},
	} {
		t.Run(name, func(t *testing.T) {
			exec := realityExecutor()
			exec.RegisterEngine(&realityEngine{kind: EngineSSH, connectNode: node})
			got, err := exec.Connect(context.Background(), EngineSSH, Credentials{})
			if got != nil || err == nil || exec.SlotManager().Available("ssh") != 10 {
				t.Fatalf("bad connect accepted: %v, %v", got, err)
			}
		})
	}
	exec := realityExecutor()
	exec.RegisterEngine(&realityEngine{kind: EngineSSH, connectNode: &NodeInfo{ID: "good", Engine: EngineSSH, Status: StatusConnected}})
	if _, err := exec.Connect(context.Background(), EngineSSH, Credentials{}); err != nil {
		t.Fatal(err)
	}
	if exec.SlotManager().Available("ssh") != 9 {
		t.Fatal("successful slot not retained")
	}
}

func TestRealityExecUsesOnlySuccessfullyEnumeratedOwner(t *testing.T) {
	exec := realityExecutor()
	good := &realityEngine{kind: EngineSSH, nodes: []*NodeInfo{{ID: "good", Engine: EngineSSH, Status: StatusConnected}}}
	bad := &realityEngine{kind: EngineColab, nodes: []*NodeInfo{{ID: "bad", Engine: EngineColab, Status: StatusConnected}}, listErr: errors.New("partial inventory")}
	exec.RegisterEngine(good)
	exec.RegisterEngine(bad)
	if _, err := exec.Exec(context.Background(), "good", "true", time.Second); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"bad", "missing"} {
		_, err := exec.Exec(context.Background(), id, "true", time.Second)
		var incomplete *EnumerationError
		if !errors.As(err, &incomplete) {
			t.Fatalf("%s hid enumeration failure: %v", id, err)
		}
	}
	if good.execCalls != 1 || bad.execCalls != 0 {
		t.Fatalf("execution crossed failed owner: %d, %d", good.execCalls, bad.execCalls)
	}
}

func TestRealityRegistrationIsSnapshottedWithoutHoldingProviderLock(t *testing.T) {
	exec := realityExecutor()
	exec.RegisterEngine(&realityEngine{kind: EngineSSH, list: func() {
		exec.RegisterEngine(&realityEngine{kind: EngineDocker})
		if _, err := exec.GetEngine(EngineDocker); err != nil {
			t.Fatal(err)
		}
	}})
	first := exec.EnumerateNodes(context.Background())
	second := exec.EnumerateNodes(context.Background())
	if first.RegisteredEngines != 1 || second.RegisteredEngines != 2 || second.ObservedEngines != 2 {
		t.Fatalf("registration snapshot = %+v / %+v", first, second)
	}
}
