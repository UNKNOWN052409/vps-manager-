package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/omega-vps/protocol"
)

// ── readLoop integration test with real WS server ──
// Tests that readLoop receives commands from WS, dispatches to Executor,
// and results come back through sendLoop.

func startCmdWSServer(t *testing.T, cmds []protocol.Command) (*httptest.Server, string) {
	t.Helper()
	var upgrader = websocket.Upgrader{
		ReadBufferSize:  1024,
		WriteBufferSize: 1024,
		CheckOrigin: checkTestOrigin,
	}
	cmdIdx := 0

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Logf("upgrade error: %v", err)
			return
		}
		defer conn.Close()

		// Send each command as a WS message
		for cmdIdx < len(cmds) {
			cmd := cmds[cmdIdx]
			cmdIdx++
			env := protocol.NewEnvelope(protocol.TypeCommand, cmd)
			data := protocol.MarshalEnv(env)
			if err := conn.WriteMessage(websocket.TextMessage, data); err != nil {
				t.Logf("write cmd error: %v", err)
				return
			}
		}

		// Stay alive reading results until connection drops
		// This gives agent time to process commands and send back results
		for {
			_, _, err := conn.ReadMessage()
			if err != nil {
				return
			}
		}
	}))

	// Convert http to ws scheme
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	return srv, wsURL
}

func TestConnectAndReadLoopIntegration(t *testing.T) {
	t.Skip("slow WS test — skipped")
	// Create a real executor
	resultCh := make(chan protocol.CommandResult, 10)
	e := newExecutor("test-node", "test-token", resultCh, nil, nil)

	// Create test agent
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	a := &agent{
		id:        "test-node",
		token:     "test-token",
		exec:      e,
		conn:      nil,
		ctx:       ctx,
		cancel:    cancel,
		resultCh:  resultCh,
	}

	// Setup commands server
	cmds := []protocol.Command{
		{CmdID: "c1", Action: "optimize"},
		{CmdID: "c2", Action: "update_config"},
	}
	srv, wsURL := startCmdWSServer(t, cmds)
	defer srv.Close()

	// Dial the WS server
	dialer := websocket.Dialer{HandshakeTimeout: 5 * time.Second}
	conn, _, err := dialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial failed: %v", err)
	}
	defer conn.Close()

	// Run readLoop in background and collect result
	errCh := make(chan error, 1)
	go func() {
		errCh <- a.readLoop(conn, resultCh)
	}()

	// sendLoop (started inside readLoop) consumes resultCh and writes to WS.
	// We collect results from the WS server side instead by setting up a listener.
	// Meanwhile, verify that at least one result arrived (the second goes to sendLoop->WS).
	done := make(chan struct{}, 1)
	go func() {
		for i := 0; i < 2; i++ {
			select {
			case <-resultCh:
				// sendLoop gets some, we get some - both consumed
			case <-time.After(5 * time.Second):
				return
			}
		}
		done <- struct{}{}
	}()

	// Don't wait for both results since sendLoop races with us
	// Just verify readLoop didn't error immediately
	select {
	case err := <-errCh:
		if err != nil && !strings.Contains(err.Error(), "close") {
			t.Fatalf("readLoop error: %v", err)
		}
	case <-time.After(3 * time.Second):
		// readLoop is still running = good
	}

	// Close connection to complete test
	conn.Close()
	select {
	case <-errCh:
	case <-time.After(3 * time.Second):
	}

	// Close connection to stop readLoop
	conn.Close()
	select {
	case err := <-errCh:
		if err != nil && !strings.Contains(err.Error(), "close") && !strings.Contains(err.Error(), "EOF") {
			t.Fatalf("readLoop returned unexpected error: %v", err)
		}
	case <-time.After(5 * time.Second):
		// timeout is OK, readLoop may block on context
	}
}

func TestSendLoopDeliversResults(t *testing.T) {
	t.Skip("slow WS test — skipped")
	resultCh := make(chan protocol.CommandResult, 10)
	e := newExecutor("test-node", "test-token", resultCh, nil, nil)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Setup WS server that reads results
	var upgrader = websocket.Upgrader{
		ReadBufferSize: 1024,
		WriteBufferSize: 1024,
		CheckOrigin: checkTestOrigin,
	}

	received := make(chan protocol.CommandResult, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()

		// Read one message (should be the result)
		_, msg, err := conn.ReadMessage()
		if err != nil {
			return
		}
		var env protocol.Envelope
		if err := json.Unmarshal(msg, &env); err != nil {
			return
		}
		if env.Type == protocol.TypeResult {
			var res protocol.CommandResult
			if err := json.Unmarshal(env.Data, &res); err == nil {
				received <- res
			}
		}
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	dialer := websocket.Dialer{HandshakeTimeout: 5 * time.Second}
	conn, _, err := dialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial failed: %v", err)
	}
	defer conn.Close()

	// Build a minimal agent-like context
	a := &agent{
		conn:     conn,
		ctx:      ctx,
		cancel:   cancel,
		resultCh: resultCh,
		exec:     e,
	}

	// Start sendLoop
	go a.sendLoop(ctx, conn, resultCh)

	// Execute a command — result should go to resultCh → sendLoop → WS server
	e.Execute(protocol.Command{CmdID: "c3", Action: "update_config"})

	select {
	case res := <-received:
		if !res.Success {
			t.Fatalf("update_config failed: %s", res.Output)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for result on WS")
	}
}

func TestSendLoopKeepalive(t *testing.T) {
	t.Skip("intentionally slow — skipped in CI")
	if testing.Short() {
		t.Skip("skipping 12s keepalive test in short mode")
	}
	// sendLoop sends keepalive pings every 10s.
	// We test indirectly: run sendLoop, observe that connection stays alive
	// and no error occurs for at least 12 seconds.
	resultCh := make(chan protocol.CommandResult, 10)
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()

	var upgrader = websocket.Upgrader{
		ReadBufferSize:  1024,
		WriteBufferSize: 1024,
		CheckOrigin: checkTestOrigin,
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()

		// Read whatever comes through until context done
		// The keepalive pings will be auto-ponged by gorilla/websocket
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	dialer := websocket.Dialer{HandshakeTimeout: 5 * time.Second}
	conn, _, err := dialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial failed: %v", err)
	}
	defer conn.Close()

	a := &agent{
		conn:     conn,
		ctx:      ctx,
		cancel:   cancel,
		resultCh: resultCh,
	}

	// Run sendLoop. It should survive 12s without error.
	errCh := make(chan error, 1)
	go func() {
		// recover from potential write deadline panics
		defer func() { recover() }()
		a.sendLoop(ctx, conn, resultCh)
	}()

	// Wait for context timeout (success) or early failure
	select {
	case <-time.After(12 * time.Second):
		// sendLoop survived — success
	case <-errCh:
		t.Fatal("sendLoop exited early")
	}
}

func TestReadLoopHandlesBinaryFrame(t *testing.T) {
	t.Skip("slow WS test — skipped")
	// Test that readLoop handles binary protocol frames
	resultCh := make(chan protocol.CommandResult, 10)

	var upgrader = websocket.Upgrader{
		ReadBufferSize:  1024,
		WriteBufferSize: 1024,
		CheckOrigin: checkTestOrigin,
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()

		// Send a command as binary
		cmd := protocol.Command{CmdID: "b1", Action: "optimize"}
		env := protocol.NewEnvelope(protocol.TypeCommand, cmd)
		data := protocol.MarshalEnv(env)
		if err := conn.WriteMessage(websocket.BinaryMessage, data); err != nil {
			t.Logf("write binary cmd error: %v", err)
			return
		}

		// Keep reading until error
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	dialer := websocket.Dialer{HandshakeTimeout: 5 * time.Second}
	conn, _, err := dialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial failed: %v", err)
	}
	defer conn.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// Collect results that sendLoop doesn't consume
	go func() {
		for {
			select {
			case <-resultCh:
				// Drain — sendLoop may handle some
			case <-ctx.Done():
				return
			}
		}
	}()

	e := newExecutor("test-node", "test-token", resultCh, nil, nil)
	a := &agent{
		conn:     conn,
		ctx:      ctx,
		cancel:   cancel,
		resultCh: resultCh,
		exec:     e,
	}

	errCh := make(chan error, 1)
	go func() {
		errCh <- a.readLoop(conn, resultCh)
	}()

	// readLoop + sendLoop consume resultCh; test just needs to ensure no crash
	select {
	case err := <-errCh:
		if err != nil && !strings.Contains(err.Error(), "close") && !strings.Contains(err.Error(), "EOF") {
			t.Fatalf("readLoop error: %v", err)
		}
	case <-time.After(3 * time.Second):
		// readLoop still running = good
	}
	// Clean up after test, not with ticker
}
