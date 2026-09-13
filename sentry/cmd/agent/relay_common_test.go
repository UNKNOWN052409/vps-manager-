// Platform-neutral fake nexus relay used by the terminal and proxy e2e
// tests. Sockets come from the per-platform helpers (unix on Linux, TCP on
// Windows) so every OS runs the same wire protocol.
package main

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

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
		toProxy:    make(chan protocol.Envelope, 256),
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
			case protocol.TypeProxyOut:
				// Tunnel data → client (the deliver path of proxy_relay).
				select {
				case st.toProxy <- env:
				default:
				}
			case protocol.TypeCommand:
				var cmd protocol.Command
				if json.Unmarshal(env.Data, &cmd) != nil {
					continue
				}
				if strings.HasPrefix(cmd.Action, "terminal_") ||
					strings.HasPrefix(cmd.Action, "proxy_") ||
					cmd.Action == "kernel_tune" {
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
			if env.Type == protocol.TypeProxyOut {
				select {
				case st.toProxy <- env:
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
	toProxy    chan protocol.Envelope
}

// TestTermEndToEndThroughRelay drives the complete flow: client opens a
// PTY on node-1 via the relay, types a marker command, and must see the
// marker echoed back — routed agent→relay→client.
