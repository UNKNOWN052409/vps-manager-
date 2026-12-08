package executor

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/omega-vps/nexus/internal/fleet"
	"github.com/omega-vps/protocol"
)

type contextDispatchRegistryAPI interface {
	SendCommandMultiplexedContext(context.Context, string, protocol.Command) <-chan protocol.CommandResult
}

// The production registry must retain this exact optional API.
var _ contextDispatchRegistryAPI = (*fleet.ConnRegistry)(nil)

type contextDispatchInvocation struct {
	ctx          context.Context
	nodeID       string
	command      protocol.Command
	contextAware bool
}

type contextDispatchSpy struct {
	mu           sync.Mutex
	contextCalls int
	legacyCalls  int
	calls        chan contextDispatchInvocation
	results      chan protocol.CommandResult
}

func newContextDispatchSpy() *contextDispatchSpy {
	return &contextDispatchSpy{
		calls:   make(chan contextDispatchInvocation, 1),
		results: make(chan protocol.CommandResult, 1),
	}
}

func (s *contextDispatchSpy) record(call contextDispatchInvocation) <-chan protocol.CommandResult {
	s.mu.Lock()
	if call.contextAware {
		s.contextCalls++
	} else {
		s.legacyCalls++
	}
	s.mu.Unlock()
	select {
	case s.calls <- call:
	default:
	}
	return s.results
}

func (s *contextDispatchSpy) SendCommandMultiplexed(nodeID string, cmd protocol.Command) <-chan protocol.CommandResult {
	return s.record(contextDispatchInvocation{nodeID: nodeID, command: cmd})
}

func (s *contextDispatchSpy) SendCommandMultiplexedContext(ctx context.Context, nodeID string, cmd protocol.Command) <-chan protocol.CommandResult {
	return s.record(contextDispatchInvocation{ctx: ctx, nodeID: nodeID, command: cmd, contextAware: true})
}

func (s *contextDispatchSpy) counts() (int, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.contextCalls, s.legacyCalls
}

func TestDistributedDispatchContextCancellationProperty(t *testing.T) {
	for _, withInput := range []bool{false, true} {
		name := "command"
		if withInput {
			name = "input"
		}
		t.Run(name, func(t *testing.T) {
			type contextKey struct{}
			parent, cancel := context.WithCancel(context.WithValue(context.Background(), contextKey{}, "caller-value"))
			defer cancel()
			spy := newContextDispatchSpy()
			de := New(nil, nil)
			de.registry = spy
			const taskTimeout = time.Minute
			started := time.Now()
			done := make(chan struct{})
			var runErr error
			go func() {
				defer close(done)
				if withInput {
					_, runErr = de.RunDistributedWithInput(parent, map[string]string{"node": "final-input"}, "work", "concat", taskTimeout)
				} else {
					_, runErr = de.RunDistributed(parent, []string{"node"}, "work", SplitByNode, "concat", taskTimeout)
				}
			}()
			defer func() {
				cancel()
				select {
				case <-done:
				case <-time.After(5 * time.Second):
					t.Error("dispatch did not join after cancellation")
				}
			}()

			var call contextDispatchInvocation
			select {
			case call = <-spy.calls:
			case <-time.After(5 * time.Second):
				t.Fatal("registry did not receive dispatch")
			}
			if !call.contextAware || call.ctx == nil {
				t.Fatal("context-capable registry was dispatched through the legacy method")
			}
			if call.ctx == parent || call.ctx.Value(contextKey{}) != "caller-value" {
				t.Fatal("registry did not receive the derived task context with caller values")
			}
			deadline, ok := call.ctx.Deadline()
			if !ok || deadline.Before(started.Add(taskTimeout)) || deadline.After(time.Now().Add(taskTimeout)) {
				t.Fatalf("task deadline missing or changed: deadline=%v present=%v", deadline, ok)
			}
			limitMS, err := strconv.ParseInt(call.command.Params["timeout_ms"], 10, 64)
			if err != nil || limitMS <= 0 || limitMS > taskTimeout.Milliseconds() {
				t.Fatalf("remote timeout changed: value=%q error=%v", call.command.Params["timeout_ms"], err)
			}
			if call.nodeID != "node" || call.command.Action != "exec" || call.command.CmdID == "" || call.command.Params["cmd"] != "work" {
				t.Fatalf("command contract changed: %+v", call)
			}
			if withInput && call.command.Params["input"] != "final-input" {
				t.Fatalf("input parameter lost: %+v", call.command.Params)
			}

			cancel()
			select {
			case <-call.ctx.Done():
			case <-time.After(5 * time.Second):
				t.Fatal("caller cancellation did not reach context-aware dispatch")
			}
			if !errors.Is(call.ctx.Err(), context.Canceled) {
				t.Fatalf("registry context error = %v, want cancellation", call.ctx.Err())
			}
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("executor did not return cancellation")
			}
			if !errors.Is(runErr, context.Canceled) {
				t.Fatalf("executor cancellation masked: %v", runErr)
			}
			if aware, legacy := spy.counts(); aware != 1 || legacy != 0 {
				t.Fatalf("dispatch counts: context=%d legacy=%d", aware, legacy)
			}
		})
	}
}

func TestDistributedDispatchContextReleasedOnResult(t *testing.T) {
	for _, success := range []bool{false, true} {
		t.Run(strconv.FormatBool(success), func(t *testing.T) {
			spy := newContextDispatchSpy()
			spy.results <- protocol.CommandResult{Success: success, Output: "observed-output"}
			de := New(nil, nil)
			de.registry = spy
			parent := context.Background()
			result := de.dispatchOne(parent, DistributedTask{NodeID: "node", Command: "work", TotalChunks: 1}, time.Minute)
			if result.Success != success || result.Output != "observed-output" || result.NodeID != "node" {
				t.Fatalf("registry result changed: %+v", result)
			}
			var call contextDispatchInvocation
			select {
			case call = <-spy.calls:
			default:
				t.Fatal("completed dispatch did not call the registry")
			}
			if !call.contextAware || call.ctx == nil {
				t.Fatal("result used legacy dispatch despite context capability")
			}
			select {
			case <-call.ctx.Done():
			default:
				t.Fatal("completed task context was not released")
			}
			if parent.Err() != nil || !errors.Is(call.ctx.Err(), context.Canceled) {
				t.Fatalf("task cancellation ownership changed: parent=%v task=%v", parent.Err(), call.ctx.Err())
			}
			if aware, legacy := spy.counts(); aware != 1 || legacy != 0 {
				t.Fatalf("dispatch counts: context=%d legacy=%d", aware, legacy)
			}
		})
	}
}

type contextDispatchLegacyRegistry struct {
	calls int
}

func (s *contextDispatchLegacyRegistry) SendCommandMultiplexed(_ string, cmd protocol.Command) <-chan protocol.CommandResult {
	s.calls++
	results := make(chan protocol.CommandResult, 1)
	results <- protocol.CommandResult{CmdID: cmd.CmdID, Success: true, Output: "legacy-output"}
	return results
}

func TestDistributedDispatchLegacyRegistryCompatibility(t *testing.T) {
	spy := &contextDispatchLegacyRegistry{}
	de := New(nil, nil)
	de.registry = spy
	result := de.dispatchOne(context.Background(), DistributedTask{NodeID: "legacy-node", Command: "work", TotalChunks: 1}, time.Minute)
	if !result.Success || result.Output != "legacy-output" || result.NodeID != "legacy-node" || spy.calls != 1 {
		t.Fatalf("legacy-only registry contract changed: result=%+v calls=%d", result, spy.calls)
	}
}

func TestDistributedProductionRegistryContextCapability(t *testing.T) {
	registry := fleet.NewConnRegistry(1)
	de := New(nil, registry)
	contextRegistry, ok := de.registry.(contextDispatchRegistryAPI)
	if !ok || contextRegistry != registry {
		t.Fatal("production constructor lost concrete context-capable fleet registry")
	}
}
