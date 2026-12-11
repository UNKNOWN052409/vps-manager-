package executor

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/omega-vps/protocol"
)

type propertyCommandRegistry struct {
	mu       sync.Mutex
	results  map[string]protocol.CommandResult
	commands map[string]protocol.Command
	onSend   func()
	closed   bool
}

func (r *propertyCommandRegistry) SendCommandMultiplexed(nodeID string, cmd protocol.Command) <-chan protocol.CommandResult {
	r.mu.Lock()
	if r.commands == nil {
		r.commands = make(map[string]protocol.Command)
	}
	r.commands[nodeID] = cmd
	result, ready := r.results[nodeID]
	onSend, closed := r.onSend, r.closed
	r.mu.Unlock()
	if onSend != nil {
		onSend()
	}
	ch := make(chan protocol.CommandResult, 1)
	if closed {
		close(ch)
	} else if ready {
		result.CmdID = cmd.CmdID
		ch <- result
	}
	return ch
}

func (r *propertyCommandRegistry) recorded() map[string]protocol.Command {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make(map[string]protocol.Command, len(r.commands))
	for nodeID, cmd := range r.commands {
		out[nodeID] = cmd
	}
	return out
}

func runPropertyDistributed(de *DistributedExecutor, ctx context.Context, withInput bool, reducer string, timeout time.Duration) (string, error) {
	if withInput {
		return de.RunDistributedWithInput(ctx, map[string]string{"n0": "input-0", "n1": "input-1", "n2": "input-2"}, "work", reducer, timeout)
	}
	return de.RunDistributed(ctx, []string{"n0", "n1", "n2"}, "work", SplitByCount, reducer, timeout)
}

// Every subset of failed chunks must survive every reducer as an API error.
// In particular, a successful first result or custom reducer cannot hide a
// failure elsewhere, and all-failed collection cannot become empty success.
func TestDistributedFailureMatrixProperty(t *testing.T) {
	for _, withInput := range []bool{false, true} {
		for _, reducer := range []string{"concat", "first", "jsonlist", "unknown", "custom"} {
			for mask := 0; mask < 8; mask++ {
				r := &propertyCommandRegistry{results: make(map[string]protocol.CommandResult)}
				for i, nodeID := range []string{"n0", "n1", "n2"} {
					ok := mask&(1<<i) == 0
					output := "output-" + nodeID
					if !ok {
						output = "failure-" + nodeID
					}
					r.results[nodeID] = protocol.CommandResult{Success: ok, Output: output}
				}
				de := New(nil, nil)
				de.registry = r
				de.RegisterMergeFunc("custom", func(results []ChunkResult) string {
					for i := range results {
						results[i].Success = true
						results[i].Error = ""
						results[i].Output = "reduced"
					}
					return "custom-output"
				})
				out, err := runPropertyDistributed(de, context.Background(), withInput, reducer, time.Second)
				if (err != nil) != (mask != 0) {
					t.Fatalf("input=%v reducer=%s failures=%03b: output=%q error=%v", withInput, reducer, mask, out, err)
				}
				for i, nodeID := range []string{"n0", "n1", "n2"} {
					if mask&(1<<i) != 0 {
						if !strings.Contains(err.Error(), "node "+nodeID+" chunk "+strconv.Itoa(i)) || !strings.Contains(err.Error(), "failure-"+nodeID) {
							t.Fatalf("missing failed chunk diagnostics for %s: %v", nodeID, err)
						}
						if (reducer == "concat" || reducer == "unknown") && !strings.Contains(out, "["+nodeID+"] FAILED: failure-"+nodeID) {
							t.Fatalf("concat hid a failed chunk: %q", out)
						}
					} else if (reducer == "concat" || reducer == "unknown") && !strings.Contains(out, "["+nodeID+"] output-"+nodeID) {
						t.Fatalf("successful partial output was lost: %q", out)
					}
				}
				if reducer == "jsonlist" {
					var entries []struct{ Success bool }
					if err := json.Unmarshal([]byte(out), &entries); err != nil || len(entries) != 3 {
						t.Fatalf("invalid JSON result list: %q, %v", out, err)
					}
					for i, entry := range entries {
						if entry.Success != (mask&(1<<i) == 0) {
							t.Fatalf("JSON success changed for chunk %d: %s", i, out)
						}
					}
				}
			}
		}
	}
}

func TestDistributedCanceledBeforeDispatchProperty(t *testing.T) {
	for _, withInput := range []bool{false, true} {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		r := &propertyCommandRegistry{}
		de := New(nil, nil)
		de.registry = r
		out, err := runPropertyDistributed(de, ctx, withInput, "concat", time.Second)
		if !errors.Is(err, context.Canceled) || out != "" || len(r.recorded()) != 0 {
			t.Fatalf("canceled work was dispatched or masked: input=%v output=%q error=%v calls=%d", withInput, out, err, len(r.recorded()))
		}
	}
}

func TestDistributedCancellationDuringWaitProperty(t *testing.T) {
	for _, withInput := range []bool{false, true} {
		ctx, cancel := context.WithCancel(context.Background())
		r := &propertyCommandRegistry{onSend: cancel}
		de := New(nil, nil)
		de.registry = r
		out, err := runPropertyDistributed(de, ctx, withInput, "concat", time.Second)
		cancel()
		if !errors.Is(err, context.Canceled) || !strings.Contains(out, "FAILED") {
			t.Fatalf("wait cancellation was not a visible failure: input=%v output=%q error=%v", withInput, out, err)
		}
		if len(r.recorded()) == 0 {
			t.Fatal("cancellation fixture never reached dispatch")
		}
	}
}

func TestDistributedDeadlineAndClosedResultsProperty(t *testing.T) {
	for _, withInput := range []bool{false, true} {
		de := New(nil, nil)
		de.registry = &propertyCommandRegistry{}
		out, err := runPropertyDistributed(de, context.Background(), withInput, "concat", 10*time.Millisecond)
		if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(out, "deadline exceeded") {
			t.Fatalf("timeout was masked: input=%v output=%q error=%v", withInput, out, err)
		}
		de.registry = &propertyCommandRegistry{closed: true}
		out, err = runPropertyDistributed(de, context.Background(), withInput, "concat", time.Second)
		if err == nil || !strings.Contains(err.Error(), "closed without a result") || !strings.Contains(out, "FAILED") {
			t.Fatalf("closed result channel became success: input=%v output=%q error=%v", withInput, out, err)
		}
	}
}

func TestDistributedInputAndLimitParametersProperty(t *testing.T) {
	inputs := map[string]string{"n2": "Unicode: λ\n$HOME; &", "n0": "", "n1": "line one\nline two"}
	var first string
	for repeat := 0; repeat < 20; repeat++ {
		r := &propertyCommandRegistry{results: map[string]protocol.CommandResult{
			"n0": {Success: true, Output: "zero"}, "n1": {Success: true, Output: "one"}, "n2": {Success: true, Output: "two"},
		}}
		de := New(nil, nil)
		de.registry = r
		out, err := de.RunDistributedWithInput(context.Background(), inputs, "unchanged script", "concat", time.Second)
		if err != nil {
			t.Fatal(err)
		}
		if repeat == 0 {
			first = out
		} else if out != first {
			t.Fatalf("input-map order changed output: %q != %q", out, first)
		}
		commands := r.recorded()
		for index, nodeID := range []string{"n0", "n1", "n2"} {
			cmd := commands[nodeID]
			ms, parseErr := strconv.ParseInt(cmd.Params["timeout_ms"], 10, 64)
			if cmd.Action != "exec" || cmd.CmdID == "" || cmd.Params["cmd"] != "unchanged script" || cmd.Params["input"] != inputs[nodeID] || cmd.Params["chunk_index"] != strconv.Itoa(index) || cmd.Params["total_chunks"] != "3" || parseErr != nil || ms <= 0 || ms > 1000 {
				t.Fatalf("task data/limit changed for %s: %#v", nodeID, cmd)
			}
		}
	}
}

func TestMergeFailureDiagnosticProperty(t *testing.T) {
	results := []ChunkResult{
		{NodeID: "ok", Success: true, Output: "partial output"},
		{NodeID: "bad", Error: "exit status 7", Output: "stderr details"},
		{NodeID: "silent"},
	}
	out := mergeConcat(results)
	for _, want := range []string{"[ok] partial output", "[bad] FAILED: exit status 7", "stderr details", "[silent] FAILED: execution failed without diagnostics"} {
		if !strings.Contains(out, want) {
			t.Fatalf("lost %q in %q", want, out)
		}
	}
	var entries []map[string]interface{}
	if err := json.Unmarshal([]byte(mergeJSONList(results)), &entries); err != nil || len(entries) != 3 || entries[1]["error"] != "exit status 7" {
		t.Fatalf("JSON list lost local failure diagnostics: %#v, %v", entries, err)
	}
}
