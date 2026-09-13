//go:build linux

// Full-path test for the SSH-replacement terminal: a fake nexus core runs
// the REAL relay logic (terminalSessions + forwarding), a real agent runs
// the REAL PTY executor, and the test client runs the REAL protocol flow
// that cmdTerm drives. Proves: open → keystrokes → PTY echo → close,
// routed through the relay, with no SSH anywhere.
package main

import (
	"encoding/base64"
	"fmt"
	"encoding/json"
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

func TestTermEndToEndThroughRelay(t *testing.T) {
	srv, st := fakeRelayNexus(t)
	defer srv.Close()

	sockPath := extractUnixPath(t, srv)

	// Agent side: dial like the real agent (heartbeat announces node id).
	agentConn, err := dialUnix(sockPath, "/agent")
	if err != nil {
		t.Fatalf("agent dial: %v", err)
	}
	defer agentConn.Close()
	hb := protocol.MarshalHeartbeat(protocol.Heartbeat{NodeID: "node-1"})
	_ = agentConn.WriteMessage(websocket.TextMessage, protocol.MarshalEnv(hb))
	time.Sleep(200 * time.Millisecond) // let the relay register the node

	// Agent-side dispatch — the production readLoop: commands arrive on the
	// agent's OWN socket (the relay wrote them to the server side). Execute
	// them; termPush writes output back on this same socket, which the
	// /agent handler routes to the client.
	ex := newExecutor("node-1", "", make(chan protocol.CommandResult, 8), nil, nil)
	ex.execWhitelist = nil // admin mode: terminal sessions allowed
	ex.termPush = func(msg protocol.TerminalSessionMsg) {
		env := protocol.NewEnvelope(protocol.TypeTerminalOut, msg)
		_ = agentConn.WriteMessage(websocket.TextMessage, protocol.MarshalEnv(env))
	}
	go func() {
		for res := range ex.resultCh {
			select {
			case st.toResults <- res:
			default:
			}
		}
	}()
	go func() {
		for {
			_, raw, err := agentConn.ReadMessage()
			if err != nil {
				return
			}
			var env protocol.Envelope
			if json.Unmarshal(raw, &env) != nil || env.Type != protocol.TypeCommand {
				continue
			}
			var cmd protocol.Command
			if json.Unmarshal(env.Data, &cmd) != nil {
				continue
			}
			go ex.Execute(cmd)
		}
	}()

	// Client side: register, open, type, read output — cmdTerm's flow.
	clientConn, err := dialUnix(sockPath, "/ws")
	if err != nil {
		t.Fatalf("client dial: %v", err)
	}
	defer clientConn.Close()
	_ = clientConn.WriteMessage(websocket.TextMessage, protocol.MarshalEnv(
		protocol.MarshalClientSession(protocol.ClientSession{ClientID: "client-1"})))
	time.Sleep(100 * time.Millisecond)

	sendTermCmd := func(action string, extra map[string]string) {
		params := map[string]string{"session_id": "s1", "target": "node-1"}
		for k, v := range extra {
			params[k] = v
		}
		envl := protocol.NewEnvelope(protocol.TypeCommand, protocol.Command{
			CmdID: action + "-" + fmt.Sprint(time.Now().UnixNano()), Action: action, Params: params})
		_ = clientConn.WriteMessage(websocket.TextMessage, protocol.MarshalEnv(envl))
	}

	sendTermCmd("terminal_open", map[string]string{"cols": "80", "rows": "24"})

	// Wait for the agent's open result before typing: the pty must exist
	// before any keystroke can land (open is async process spawn).
	openDeadline := time.After(8 * time.Second)
opened:
	for {
		select {
		case <-openDeadline:
			t.Fatal("terminal_open result never arrived")
		case res := <-st.toResults:
			if !res.Success {
				t.Fatalf("terminal_open failed: %s", res.Output)
			}
			break opened
		case <-st.toClient:
			// Early pty banner output — harmless, keep waiting for result.
		}
	}
	time.Sleep(300 * time.Millisecond) // drain pty banner

	sendTermCmd("terminal_input", map[string]string{
		"data": base64.StdEncoding.EncodeToString([]byte("echo mesh-term-$((40+2))\n"))})

	// The echo must come back over the relay: agent pty → nexus → client.
	deadline := time.After(12 * time.Second)
	saw := false
	for !saw {
		select {
		case <-deadline:
			t.Fatal("marker never reached the client through the relay")
		case env := <-st.toClient:
			if env.Type != protocol.TypeTerminalOut {
				continue
			}
			var msg protocol.TerminalSessionMsg
			if json.Unmarshal(env.Data, &msg) != nil {
				continue
			}
			raw, err := base64.StdEncoding.DecodeString(msg.Data)
			if err != nil {
				continue
			}
			if strings.Contains(string(raw), "mesh-term-42") {
				saw = true
			}
		}
	}

	sendTermCmd("terminal_close", nil)
}
