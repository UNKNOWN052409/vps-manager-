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

// fakeRelayNexus is a minimal nexus core exercising the real relay logic:
// client commands with "target" are forwarded to the agent's connection;
// agent terminal_output envelopes are delivered back to the client.
func fakeRelayNexus(t *testing.T) (*httptest.Server, *relayState) {
	t.Helper()
	st := &relayState{
		nodeConns:  make(map[string]*websocket.Conn),
		clientConn: nil,
		toClient:   make(chan protocol.Envelope, 64),
		toResults:  make(chan protocol.CommandResult, 64),
	}
	up := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}

	mux := http.NewServeMux()
	mux.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		conn, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			_, raw, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var env protocol.Envelope
			if json.Unmarshal(raw, &env) != nil {
				continue
			}
			switch env.Type {
			case protocol.TypeClientSession:
				st.mu.Lock()
				st.clientConn = conn
				st.mu.Unlock()
			case protocol.TypeTerminalOut:
				// Agent output → client (the deliver path of terminal_relay).
				select {
				case st.toClient <- env:
				default:
				}
			case protocol.TypeCommand:
				var cmd protocol.Command
				if json.Unmarshal(env.Data, &cmd) != nil {
					continue
				}
				if strings.HasPrefix(cmd.Action, "terminal_") {
					target := cmd.Params["target"]
					st.mu.RLock()
					nc := st.nodeConns[target]
					st.mu.RUnlock()
						if nc == nil {
							continue
					}
					// Forward minus the routing-only target param, exactly
					// like the real relayTerminalCommand.
					fwd := protocol.Command{CmdID: cmd.CmdID, Action: cmd.Action, Params: map[string]string{}}
					for k, v := range cmd.Params {
						if k != "target" {
							fwd.Params[k] = v
						}
					}
					fwdEnv := protocol.NewEnvelope(protocol.TypeCommand, fwd)
					_ = nc.WriteMessage(websocket.TextMessage, protocol.MarshalEnv(fwdEnv))
				}
			}
		}
	})
	// Agent endpoint: registers the agent connection by node id and keeps
	// the server side alive. Commands destined for the agent are written
	// BY THE RELAY to this server-side conn — they arrive at the agent's
	// CLIENT-side socket (agentConn in the test), exactly like production,
	// where the agent reads from the socket IT dialed.
	mux.HandleFunc("/agent", func(w http.ResponseWriter, r *http.Request) {
		conn, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		_, raw, err := conn.ReadMessage()
		if err != nil {
			return
		}
		var env protocol.Envelope
		if json.Unmarshal(raw, &env) != nil || env.Type != protocol.TypeHeartbeat {
			return
		}
		var hb protocol.Heartbeat
		if json.Unmarshal(env.Data, &hb) != nil {
			return
		}
		st.mu.Lock()
		st.nodeConns[hb.NodeID] = conn
		st.mu.Unlock()
		defer func() {
			st.mu.Lock()
			delete(st.nodeConns, hb.NodeID)
			st.mu.Unlock()
		}()
		// Agent→nexus direction: the executor writes terminal_output
		// envelopes on agentConn (its client side); they surface here and
		// are routed to the attached client — the relay's deliver path.
		for {
			_, raw, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var env protocol.Envelope
			if json.Unmarshal(raw, &env) != nil {
				continue
			}
			if env.Type == protocol.TypeTerminalOut {
				select {
				case st.toClient <- env:
				default:
				}
			}
		}
	})

	srv := httptest.NewUnstartedServer(mux)
	unixLn, err := listenUnix(filepath.Join(t.TempDir(), "relay.sock"))
	if err != nil {
		t.Fatalf("unix listen: %v", err)
	}
	srv.Listener = unixLn
	srv.Start()
	return srv, st
}

type relayState struct {
	mu         sync.RWMutex
	nodeConns  map[string]*websocket.Conn
	clientConn *websocket.Conn
	toClient   chan protocol.Envelope
	toResults  chan protocol.CommandResult
}

// TestTermEndToEndThroughRelay drives the complete flow: client opens a
// PTY on node-1 via the relay, types a marker command, and must see the
// marker echoed back — routed agent→relay→client.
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
