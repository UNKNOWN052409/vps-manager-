package executor

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/omega-vps/nexus/internal/fleet"
	"github.com/omega-vps/protocol"
)

// ── Task Generation Tests ──

func TestGenerateTasks_SplitByCount(t *testing.T) {
	de := New(nil, nil)
	nodeIDs := []string{"node-a", "node-b", "node-c"}
	tasks := de.generateTasks(nodeIDs, "process data", SplitByCount)

	if len(tasks) != 3 {
		t.Fatalf("expected 3 tasks, got %d", len(tasks))
	}
	for i, task := range tasks {
		if task.NodeID != nodeIDs[i] {
			t.Fatalf("task[%d]: expected NodeID %s, got %s", i, nodeIDs[i], task.NodeID)
		}
		if task.TotalChunks != 3 {
			t.Fatalf("task[%d]: expected TotalChunks=3, got %d", i, task.TotalChunks)
		}
		_ = task.Params["chunk_index"]
		_ = task.Params["total_chunks"]
	}
}

func TestGenerateTasks_SplitByNode(t *testing.T) {
	de := New(nil, nil)
	tasks := de.generateTasks([]string{"n1", "n2"}, "idempotent-job", SplitByNode)
	if len(tasks) != 2 {
		t.Fatalf("expected 2 tasks, got %d", len(tasks))
	}
	for _, task := range tasks {
		if task.Command != "idempotent-job" {
			t.Fatalf("expected command 'idempotent-job', got %s", task.Command)
		}
	}
}

func TestGenerateTasks_SplitByInput(t *testing.T) {
	de := New(nil, nil)
	tasks := de.generateTasks([]string{"n1"}, "process", SplitByInput)
	if len(tasks) != 1 {
		t.Fatalf("expected 1 task, got %d", len(tasks))
	}
	if tasks[0].Params["node_id"] != "n1" {
		t.Fatalf("expected node_id param, got %v", tasks[0].Params)
	}
}

func TestGenerateTasks_EmptyNodes(t *testing.T) {
	de := New(nil, nil)
	tasks := de.generateTasks([]string{}, "cmd", SplitByCount)
	if len(tasks) != 0 {
		t.Fatalf("expected 0 tasks, got %d", len(tasks))
	}
}

// ── Merge Function Tests ──

func TestMergeConcat(t *testing.T) {
	results := []ChunkResult{
		{NodeID: "n1", Success: true, Output: "hello"},
		{NodeID: "n2", Success: true, Output: "world"},
	}
	out := mergeConcat(results)
	if !strings.Contains(out, "hello") || !strings.Contains(out, "world") {
		t.Fatalf("expected both outputs, got: %s", out)
	}
}

func TestMergeConcat_Empty(t *testing.T) {
	if mergeConcat(nil) != "" {
		t.Fatal("expected empty result")
	}
}

func TestMergeConcat_ReportsFailures(t *testing.T) {
	results := []ChunkResult{
		{NodeID: "n1", Success: true, Output: "ok"},
		{NodeID: "n2", Success: false, Output: "error"},
	}
	out := mergeConcat(results)
	for _, want := range []string{"[n1] ok", "[n2] FAILED: error"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in merged diagnostics: %s", want, out)
		}
	}
}

func TestMergeConcat_SingleResult(t *testing.T) {
	out := mergeConcat([]ChunkResult{{NodeID: "n1", Success: true, Output: "single"}})
	if !strings.Contains(out, "single") {
		t.Fatalf("expected 'single', got %s", out)
	}
}

func TestMergeFirst(t *testing.T) {
	results := []ChunkResult{
		{NodeID: "n1", Success: true, Output: "first-result"},
		{NodeID: "n2", Success: true, Output: "second-result"},
	}
	out := mergeFirst(results)
	if out != "first-result" {
		t.Fatalf("expected first-result, got %s", out)
	}
}

func TestMergeFirst_FailureFirst(t *testing.T) {
	results := []ChunkResult{
		{NodeID: "n1", Success: false, Output: "fail"},
		{NodeID: "n2", Success: true, Output: "second-result"},
	}
	out := mergeFirst(results)
	if out != "second-result" {
		t.Fatalf("expected second-result (skip failure), got %s", out)
	}
}

func TestMergeFirst_AllFail(t *testing.T) {
	results := []ChunkResult{
		{NodeID: "n1", Success: false, Output: "fail1"},
		{NodeID: "n2", Success: false, Output: "fail2"},
	}
	if mergeFirst(results) != "" {
		t.Fatal("expected empty when all fail")
	}
}

func TestMergeJSONList(t *testing.T) {
	results := []ChunkResult{
		{NodeID: "n1", Success: true, Output: "out1"},
		{NodeID: "n2", Success: false, Output: "err"},
	}
	out := mergeJSONList(results)

	var parsed []map[string]interface{}
	if err := json.Unmarshal([]byte(out), &parsed); err != nil {
		t.Fatalf("expected valid JSON, got error: %v", err)
	}
	if len(parsed) != 2 {
		t.Fatalf("expected 2 entries, got %d", len(parsed))
	}
}

func TestMergeJSONList_Empty(t *testing.T) {
	out := mergeJSONList(nil)
	if out != "[]" {
		t.Fatalf("expected '[]', got %s", out)
	}
}

// ── Custom Merge Function ──

func TestRegisterMergeFunc(t *testing.T) {
	de := New(nil, nil)
	called := false
	de.RegisterMergeFunc("custom", func(results []ChunkResult) string {
		called = true
		return "custom-merge"
	})
	if _, ok := de.mergeFns["custom"]; !ok {
		t.Fatal("custom merge function not registered")
	}
	// Can't test end-to-end without registry, but at least it's registered
	_ = called
}

// ── Error Paths ──

func TestRunDistributed_NoNodes(t *testing.T) {
	de := New(nil, nil)
	_, err := de.RunDistributed(context.Background(), nil, "cmd", SplitByCount, "concat", time.Second)
	if err == nil || !strings.Contains(err.Error(), "no nodes") {
		t.Fatalf("expected 'no nodes' error, got %v", err)
	}
}

func TestRunDistributedWithInput_NoInputs(t *testing.T) {
	de := New(nil, nil)
	_, err := de.RunDistributedWithInput(context.Background(), nil, "cmd", "concat", time.Second)
	if err == nil || !strings.Contains(err.Error(), "no inputs") {
		t.Fatalf("expected 'no inputs' error, got %v", err)
	}
}

func TestRunDistributedWithInput_Basic(t *testing.T) {
	// Test that inputs are dispatched correctly (without real WS)
	// We can verify the merge logic at least
	de := New(nil, nil)
	_ = de // would require registry integration
}

// ── WebSocket Integration (End-to-End) ──

// startTestAgent starts a WebSocket server that acts as a test cell agent.
// It reads commands and sends back results.
func startTestAgent(t *testing.T) (*httptest.Server, *fleet.ConnRegistry, *websocket.Conn) {
	t.Helper()
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	handlerDone := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(handlerDone)
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		for {
			var env protocol.Envelope
			if err := conn.ReadJSON(&env); err != nil {
				return
			}
			if env.Type != protocol.TypeCommand {
				continue
			}
			var cmd protocol.Command
			if err := json.Unmarshal(env.Data, &cmd); err != nil {
				return
			}
			_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
			if err := conn.WriteJSON(protocol.MarshalResult(protocol.CommandResult{
				CmdID: cmd.CmdID, Success: true, Output: "executed: " + cmd.Params["cmd"],
			})); err != nil {
				return
			}
		}
	}))
	t.Cleanup(srv.Close)
	wsConn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	reg := fleet.NewConnRegistry(10)
	if !reg.Register("test-node", wsConn) {
		_ = wsConn.Close()
		t.Fatal("register test agent")
	}
	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		_ = wsConn.SetReadDeadline(time.Now().Add(5 * time.Second))
		for {
			var env protocol.Envelope
			if err := wsConn.ReadJSON(&env); err != nil {
				return
			}
			if env.Type != protocol.TypeResult {
				continue
			}
			var result protocol.CommandResult
			if err := json.Unmarshal(env.Data, &result); err != nil {
				return
			}
			reg.DeliverResultFrom("test-node", wsConn, result)
		}
	}()
	t.Cleanup(func() {
		_ = wsConn.Close()
		for _, done := range []<-chan struct{}{readerDone, handlerDone} {
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Error("test WebSocket worker did not stop")
			}
		}
		reg.Unregister(wsConn)
	})
	return srv, reg, wsConn
}

func TestDispatchOne_WithRealWS(t *testing.T) {
	_, reg, _ := startTestAgent(t)
	de := New(nil, reg)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	result, err := de.RunDistributed(ctx, []string{"test-node"}, "my command", SplitByCount, "concat", time.Second)
	if err != nil {
		t.Fatalf("RunDistributed: %v", err)
	}
	if result != "[test-node] executed: my command" {
		t.Fatalf("actual remote output was not collected: %q", result)
	}
}

// ── Offline registry result ──

func TestDispatchAll_Offline(t *testing.T) {
	// The actual registry immediately returns a failed result for an offline node.
	reg := fleet.NewConnRegistry(10)
	de := New(nil, reg)

	tasks := []DistributedTask{
		{NodeID: "unknown-node", Command: "test", ChunkIndex: 0, TotalChunks: 1},
	}

	results := de.dispatchAll(context.Background(), tasks, 100*time.Millisecond)
	if len(results) != 1 {
		t.Fatalf("expected 1 result, got %d", len(results))
	}
	if results[0].Success {
		t.Fatal("expected failure for unknown node")
	}
}

func TestDispatchAll_ContextCancel(t *testing.T) {
	reg := fleet.NewConnRegistry(10)
	de := New(nil, reg)

	tasks := []DistributedTask{
		{NodeID: "unknown-node", Command: "test", ChunkIndex: 0, TotalChunks: 1},
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // cancel immediately

	results := de.dispatchAll(ctx, tasks, 10*time.Second)
	if len(results) != 1 {
		t.Fatalf("expected 1 result, got %d", len(results))
	}
	if results[0].Success {
		t.Fatal("expected failure for cancelled context")
	}
}

// ── Concurrency ──

func TestDispatchAll_Concurrent(t *testing.T) {
	reg := fleet.NewConnRegistry(10)
	de := New(nil, reg)

	tasks := []DistributedTask{
		{NodeID: "node-a", Command: "a", ChunkIndex: 0, TotalChunks: 3},
		{NodeID: "node-b", Command: "b", ChunkIndex: 1, TotalChunks: 3},
		{NodeID: "node-c", Command: "c", ChunkIndex: 2, TotalChunks: 3},
	}

	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results := de.dispatchAll(context.Background(), tasks, time.Second)
			if len(results) != 3 {
				t.Errorf("expected 3 results, got %d", len(results))
			}
		}()
	}
	wg.Wait()
}

// Uses the production registry and public APIs so the original aggregate-success
// bug can be replayed without the private dispatcher used by matrix properties.
func TestRunDistributed_AllFailuresReturnError(t *testing.T) {
	for _, withInput := range []bool{false, true} {
		for _, reducer := range []string{"concat", "first", "jsonlist", "unknown"} {
			de := New(nil, fleet.NewConnRegistry(1))
			var out string
			var err error
			if withInput {
				out, err = de.RunDistributedWithInput(context.Background(), map[string]string{"offline-node": "payload"}, "echo hello", reducer, time.Second)
			} else {
				out, err = de.RunDistributed(context.Background(), []string{"offline-node"}, "echo hello", SplitByNode, reducer, time.Second)
			}
			if err == nil || !strings.Contains(err.Error(), "offline-node") || !strings.Contains(err.Error(), "offline") {
				t.Fatalf("actual offline failure became success: input=%v reducer=%s output=%q error=%v", withInput, reducer, out, err)
			}
			if (reducer == "concat" || reducer == "unknown") && !strings.Contains(out, "[offline-node] FAILED:") {
				t.Fatalf("offline failure diagnostics disappeared: %q", out)
			}
		}
	}
}
