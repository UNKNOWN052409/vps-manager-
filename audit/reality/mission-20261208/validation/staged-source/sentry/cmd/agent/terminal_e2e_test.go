//go:build linux

package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/omega-vps/protocol"
)

// TestTerminalPTYEndToEnd drives the full interactive-terminal path over a
// real WebSocket: terminal_open spawns a real PTY shell, terminal_input
// sends base64 keystrokes, and shell output streams back as
// terminal_output envelopes through the agent's push path — the same wire
// flow an SSH replacement session uses.
func TestTerminalPTYEndToEnd(t *testing.T) {
	const sessionID = "sess-e2e-1"

	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}

	incoming := make(chan protocol.Envelope, 64)

	// Unix-socket listener: the WSL sandbox cannot rely on localhost TCP,
	// and unix sockets are exactly how a co-located control plane talks.
	sockPath := filepath.Join(t.TempDir(), "agent-e2e.sock")
	unixLn, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("unix listen: %v", err)
	}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Errorf("upgrade: %v", err)
			return
		}
		defer conn.Close()
		for {
			_, raw, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var env protocol.Envelope
			if protocol.IsBinaryFrame(raw) {
				env, err = protocol.UnmarshalEnvBinary(raw)
			} else {
				err = json.Unmarshal(raw, &env)
			}
			if err != nil {
				continue
			}
			select {
			case incoming <- env:
			default:
			}
		}
	}))
	srv.Listener = unixLn
	srv.Start()
	defer srv.Close()

	// Agent side: dial over the same unix socket, then feed commands
	// through the real Executor dispatch.
	dialer := websocket.Dialer{
		NetDialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", sockPath)
		},
	}
	conn, _, err := dialer.Dial("ws://agent-e2e/ws", nil)
	if err != nil {
		t.Fatalf("agent dial: %v", err)
	}
	defer conn.Close()

	resultCh := make(chan protocol.CommandResult, 16)
	e := newExecutor("test-node", "tok", resultCh, nil, nil)
	// The default 50-command whitelist is active from the environment; an
	// interactive terminal is the explicit admin-mode escape hatch, so the
	// test exercises that mode (nil whitelist = unrestricted).
	e.execWhitelist = nil

	// Wire the push path exactly as the agent constructor does.
	var wsMu sync.Mutex
	e.termPush = func(msg protocol.TerminalSessionMsg) {
		env := protocol.NewEnvelope(protocol.TypeTerminalOut, msg)
		wsMu.Lock()
		defer wsMu.Unlock()
		_ = conn.WriteMessage(websocket.TextMessage, protocol.MarshalEnv(env))
	}

	// 1. terminal_open — spawns a real pty shell.
	e.Execute(protocol.Command{CmdID: "c1", Action: "terminal_open",
		Params: map[string]string{"session_id": sessionID, "cols": "80", "rows": "24"}})
	waitResult(t, resultCh, "c1", true)

	// 2. terminal_input — run a marker command.
	payload := "echo hello-term-$((40+2))\n"
	e.Execute(protocol.Command{CmdID: "c2", Action: "terminal_input",
		Params: map[string]string{"session_id": sessionID,
			"data": base64.StdEncoding.EncodeToString([]byte(payload))}})
	waitResult(t, resultCh, "c2", true)

	// 3. terminal_resize — real TIOCSWINSZ ioctl must not error.
	e.Execute(protocol.Command{CmdID: "c3", Action: "terminal_resize",
		Params: map[string]string{"session_id": sessionID, "cols": "100", "rows": "40"}})
	waitResult(t, resultCh, "c3", true)

	// 4. Collect pushed terminal_output until the marker echoes back.
	deadline := time.After(10 * time.Second)
	var echoSeen bool
	for !echoSeen {
		select {
		case <-deadline:
			t.Fatal("PTY output with marker never arrived over the WS push path")
		case env := <-incoming:
			if env.Type != protocol.TypeTerminalOut {
				continue
			}
			var msg protocol.TerminalSessionMsg
			if err := json.Unmarshal(env.Data, &msg); err != nil {
				continue
			}
			if msg.SessionID != sessionID {
				t.Errorf("output for unexpected session %q", msg.SessionID)
				continue
			}
			raw, err := base64.StdEncoding.DecodeString(msg.Data)
			if err != nil {
				continue
			}
			if strings.Contains(string(raw), "hello-term-42") {
				echoSeen = true
			}
		}
	}

	// 5. terminal_close — must succeed and stop the session.
	e.Execute(protocol.Command{CmdID: "c4", Action: "terminal_close",
		Params: map[string]string{"session_id": sessionID}})
	waitResult(t, resultCh, "c4", true)
}

// waitResult reads a command result for the given cmd id.
func waitResult(t *testing.T, ch chan protocol.CommandResult, cmdID string, wantSuccess bool) {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for {
		select {
		case <-deadline:
			t.Fatalf("no result for %s", cmdID)
		case r := <-ch:
			if r.CmdID != cmdID {
				continue // unrelated result
			}
			if r.Success != wantSuccess {
				t.Fatalf("result %s: success=%v output=%q", cmdID, r.Success, r.Output)
			}
			return
		}
	}
}
