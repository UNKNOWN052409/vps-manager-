package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/omega-vps/protocol"
)

type runtimeExecPropertyPayload struct {
	Input       string
	EnvInput    string
	ChunkIndex  string
	TotalChunks string
}

// A real subprocess of the test binary observes exactly what the shell passes.
// Without the explicit PARAM_ opt-in it is an ordinary, harmless passing test.
func TestRuntimeExecPropertyHelper(t *testing.T) {
	switch os.Getenv("PARAM_RUNTIME_PROPERTY_MODE") {
	case "input":
		input, err := io.ReadAll(os.Stdin)
		if err != nil {
			os.Exit(2)
		}
		if err := json.NewEncoder(os.Stdout).Encode(runtimeExecPropertyPayload{
			Input: string(input), EnvInput: os.Getenv("PARAM_INPUT"),
			ChunkIndex: os.Getenv("PARAM_CHUNK_INDEX"), TotalChunks: os.Getenv("PARAM_TOTAL_CHUNKS"),
		}); err != nil {
			os.Exit(2)
		}
		os.Exit(0)
	case "wait":
		conn, err := net.DialTimeout("tcp", os.Getenv("PARAM_RUNTIME_PROPERTY_ADDRESS"), 5*time.Second)
		if err != nil {
			os.Exit(2)
		}
		_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
		if _, err := io.WriteString(conn, "ready"); err != nil {
			_ = conn.Close()
			os.Exit(2)
		}
		var b [1]byte
		_, _ = conn.Read(b[:]) // bounded exit even if the parent test fails
		_ = conn.Close()
		os.Exit(0)
	}
}

func runtimeExecPropertyScript(t *testing.T) string {
	t.Helper()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		return "\"\"" + binary + "\" -test.run=TestRuntimeExecPropertyHelper\""
	}
	// exec makes the fixture the owned root process on POSIX shells.
	return "exec '" + strings.ReplaceAll(binary, "'", "'\"'\"'") + "' -test.run=TestRuntimeExecPropertyHelper"
}

func TestExecInputAndChunkParametersProperty(t *testing.T) {
	t.Setenv("PARAM_RUNTIME_PROPERTY_MODE", "parent-value-must-be-overridden")
	t.Setenv("PARAM_INPUT", "stale-parent-input")
	script := runtimeExecPropertyScript(t)
	e := &Executor{distro: getTestDistro(), execWhitelist: []string{script}}
	for _, input := range []string{"", "line one\nline two\n", "Unicode: λ\r\nquotes: '\"; $HOME & %PATH% $(echo never)"} {
		res := e.doExec(map[string]string{
			"cmd": script, "input": input, "chunk_index": "2", "total_chunks": "3",
			"runtime_property_mode": "input", "timeout_ms": "5000",
		})
		if !res.Success {
			t.Fatalf("real parameter execution failed: %s", res.Output)
		}
		var got runtimeExecPropertyPayload
		if err := json.Unmarshal([]byte(res.Output), &got); err != nil {
			t.Fatalf("subprocess result %q: %v", res.Output, err)
		}
		if got.Input != input || got.EnvInput != input || got.ChunkIndex != "2" || got.TotalChunks != "3" {
			t.Fatalf("input/parameters changed across execution: %#v; want input=%q, chunk 2/3", got, input)
		}
	}
}

func TestExecInvalidLimitProperty(t *testing.T) {
	e := &Executor{distro: getTestDistro(), execWhitelist: []string{"echo should-not-run"}}
	for _, limit := range []string{"", "0", "-1", "not-an-integer", "9223372036854775807"} {
		res := e.doExec(map[string]string{"cmd": "echo should-not-run", "timeout_ms": limit})
		if res.Success || !strings.Contains(res.Output, "invalid timeout_ms") {
			t.Fatalf("invalid execution limit %q was accepted: %+v", limit, res)
		}
	}
}

func TestExecCanceledBeforeLaunchProperty(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	e := &Executor{distro: getTestDistro(), execWhitelist: []string{"echo should-not-run"}}
	res := e.doExecContext(ctx, map[string]string{"cmd": "echo should-not-run"})
	if res.Success || !strings.Contains(res.Output, context.Canceled.Error()) || strings.Contains(res.Output, "should-not-run") {
		t.Fatalf("canceled command ran or lost cancellation: %+v", res)
	}
}

func TestExecCancellationAfterStartProperty(t *testing.T) {
	t.Setenv("PARAM_RUNTIME_PROPERTY_MODE", "parent-value-must-be-overridden")
	listener, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	_ = listener.SetDeadline(time.Now().Add(5 * time.Second))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	script := runtimeExecPropertyScript(t)
	events := make(chan protocol.StateEvent, 1)
	e := &Executor{distro: getTestDistro(), execWhitelist: []string{script}, resultCh: make(chan protocol.CommandResult, 1), stateEventFn: func(event protocol.StateEvent) { events <- event }}
	joined := make(chan struct{})
	var conn *net.TCPConn
	t.Cleanup(func() {
		cancel()
		if conn != nil {
			_ = conn.Close()
		}
		_ = listener.Close()
		select {
		case <-joined:
		case <-time.After(5 * time.Second):
			t.Error("execution worker did not join")
		}
	})
	go func() {
		defer close(joined)
		e.ExecuteContext(ctx, protocol.Command{CmdID: "cancel-after-start", Action: "exec", Params: map[string]string{
			"cmd": script, "runtime_property_mode": "wait", "runtime_property_address": listener.Addr().String(), "timeout_ms": "8000",
		}})
	}()
	conn, err = listener.AcceptTCP()
	if err != nil {
		t.Fatalf("subprocess did not announce startup: %v", err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	ready := make([]byte, len("ready"))
	if _, err := io.ReadFull(conn, ready); err != nil || string(ready) != "ready" {
		t.Fatalf("startup handshake %q: %v", ready, err)
	}
	cancel()
	select {
	case result := <-e.resultCh:
		if result.CmdID != "cancel-after-start" || result.Success || !strings.Contains(result.Output, context.Canceled.Error()) {
			t.Fatalf("running command cancellation became success or lost its ID: %+v", result)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("running command did not return after cancellation")
	}
	select {
	case event := <-events:
		t.Fatalf("intentional cancellation was mislabeled as a process crash: %+v", event)
	default:
	}
}

func TestExecuteCanceledFullResultQueueProperty(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	e := &Executor{resultCh: make(chan protocol.CommandResult, 1)}
	e.resultCh <- protocol.CommandResult{CmdID: "existing"}
	joined := make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-joined:
			return
		default:
		}
		select {
		case <-e.resultCh:
		default:
		} // release a broken sender after recording failure
		select {
		case <-joined:
		case <-time.After(5 * time.Second):
			t.Error("result sender did not join during cleanup")
		}
	})
	go func() {
		defer close(joined)
		e.ExecuteContext(ctx, protocol.Command{CmdID: "canceled", Action: "unknown"})
	}()
	select {
	case <-joined:
	case <-time.After(5 * time.Second):
		t.Fatal("canceled execution leaked while waiting on a full result queue")
	}
	if got := <-e.resultCh; got.CmdID != "existing" {
		t.Fatalf("preexisting queued result was replaced: %+v", got)
	}
}
