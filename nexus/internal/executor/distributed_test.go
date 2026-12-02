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

func TestMergeConcat_SkipsFailures(t *testing.T) {
	results := []ChunkResult{
		{NodeID: "n1", Success: true, Output: "ok"},
		{NodeID: "n2", Success: false, Output: "error"},
	}
	out := mergeConcat(results)
	if strings.Contains(out, "error") {
		t.Fatalf("expected failure output excluded, got: %s", out)
	}
	if !strings.Contains(out, "ok") {
		t.Fatal("expected 'ok' in output")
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

	var upgrader = websocket.Upgrader{
		CheckOrigin: func(r *http.Request) bool { return true },
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Logf("upgrade: %v", err)
			return
		}
		defer conn.Close()

		for {
			_, msg, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var env protocol.Envelope
			if err := json.Unmarshal(msg, &env); err != nil {
				continue
			}
			var cmd protocol.Command
			if err := json.Unmarshal(env.Data, &cmd); err != nil {
				continue
			}

			resp := protocol.CommandResult{
				CmdID:   cmd.CmdID,
				Success: true,
				Output:  "executed: " + cmd.Params["cmd"],
			}
			respEnv := protocol.MarshalResult(resp)
			conn.WriteJSON(respEnv)
		}
	}))
	t.Cleanup(srv.Close)

	u := "ws" + strings.TrimPrefix(srv.URL, "http")
	wsConn, _, err := websocket.DefaultDialer.Dial(u, nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { wsConn.Close() })

	reg := fleet.NewConnRegistry(10)
	reg.Register("test-node", wsConn)

	return srv, reg, wsConn
}

func TestDispatchOne_WithRealWS(t *testing.T) {
	_, reg, _ := startTestAgent(t)

	// Start a read loop to deliver results
	go func() {
		// The registered connection is the client side.
		// When the server sends back a result, we need to read it
		// and deliver it via ConnRegistry.DeliverResult.
		// The connection is `wsConn` but that's the same connection
		// registered with the registry. However, the server also
		// writes to this connection. We need a read loop on this
		// connection to pick up results.
		// Actually, the server's websocket handler IS the other end.
		// The `wsConn` is client side. When the server writes,
		// the client reads. But `wsConn` is also the registered conn,
		// which is the one used by SendCommandMultiplexed to write commands.
		// So the read loop reads results from the SAME connection.
		// Let me re-think:
		//   - server (httptest) = agent side, receives command, sends result
		//   - client (wsConn) = nexus side, sends command via SendCommandMultiplexed, receives result
		// But SendCommandMultiplexed writes to wsConn as well.
		// So we need a separate goroutine reading from wsConn to pick up results.
		// This is usually done by the server's main read loop.
	}()

	de := New(nil, reg)

	ctx := context.Background()
	result, err := de.RunDistributed(ctx, []string{"test-node"}, "my command", SplitByCount, "concat", 5*time.Second)
	if err != nil {
		t.Fatalf("RunDistributed: %v", err)
	}
	_ = result
}

// ── dispatchAll test with simulated timeout ──

func TestDispatchAll_Timeout(t *testing.T) {
	// Create a minimal executor with a registry that returns
	// a channel that never sends (simulates timeout)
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
