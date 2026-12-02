// Terminal relay: routes interactive PTY session traffic between mesh
// agents and attached clients through the nexus core.
//
// Flow:
//   client ──(command terminal_open/input/resize/close {target})──▶ nexus
//   nexus ──(command terminal_* {session_id})──▶ target agent
//   agent ──(envelope terminal_output {session_id, data|closed})──▶ nexus
//   nexus ──(envelope terminal_output)──▶ the client owning that session
//
// sessionMap binds each session_id to the client connection that opened
// it, so agent output always finds its way back to the right terminal
// even with many clients connected.
package main

import (
	"encoding/json"
	"log/slog"
	"sync"

	"github.com/gorilla/websocket"
	"github.com/omega-vps/protocol"
)

// terminalSessions tracks which client connection owns each terminal
// session, keyed by session_id.
type terminalSessions struct {
	mu       sync.RWMutex
	sessions map[string]*websocket.Conn // session_id → client conn
	// targetOf records which node each session runs on (for cleanup and
	// diagnostics).
	targetOf map[string]string
}

func newTerminalSessions() *terminalSessions {
	return &terminalSessions{
		sessions: make(map[string]*websocket.Conn),
		targetOf: make(map[string]string),
	}
}

// attach binds a session to a client connection.
func (t *terminalSessions) attach(sessionID, targetNode string, conn *websocket.Conn) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.sessions[sessionID] = conn
	t.targetOf[sessionID] = targetNode
}

// detach removes a session binding (client closed or shell exited).
func (t *terminalSessions) detach(sessionID string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.sessions, sessionID)
	delete(t.targetOf, sessionID)
}

// deliver forwards an agent's terminal_output envelope to the owning
// client. Returns false when no client owns the session (e.g., the client
// disconnected mid-session).
func (t *terminalSessions) deliver(sessionID string, env protocol.Envelope) bool {
	t.mu.RLock()
	conn, ok := t.sessions[sessionID]
	t.mu.RUnlock()
	if !ok || conn == nil {
		return false
	}
	if err := sendJSON(conn, env); err != nil {
		t.detach(sessionID)
		return false
	}
	return true
}

// relayTerminalCommand forwards a client's terminal command to the target
// agent via the node registry. The client's connection is remembered so
// the agent's streamed output can flow back.
func relayTerminalCommand(ts *terminalSessions, reg interface {
	SendCommand(nodeID string, cmd protocol.Command) <-chan error
}, cmd protocol.Command, clientConn *websocket.Conn) {
	params := cmd.Params
	sessionID := params["session_id"]
	target := params["target"]
	if sessionID == "" || target == "" {
		sendJSON(clientConn, protocol.NewEnvelope(protocol.TypeResult, protocol.CommandResult{
			CmdID: cmd.CmdID, Success: false,
			Output: "terminal commands require 'session_id' and 'target' params",
		}))
		return
	}

	switch cmd.Action {
	case "terminal_open":
		ts.attach(sessionID, target, clientConn)
	case "terminal_close":
		// Detach immediately so late agent output finds no home.
		defer ts.detach(sessionID)
	}

	// Forward to the agent; strip the routing-only 'target' param.
	fwd := protocol.Command{CmdID: cmd.CmdID, Action: cmd.Action, Params: make(map[string]string, len(params))}
	for k, v := range params {
		if k == "target" {
			continue
		}
		fwd.Params[k] = v
	}
	if errCh := reg.SendCommand(target, fwd); errCh != nil {
		go func() {
			if err := <-errCh; err != nil {
				slog.Warn("[Terminal] relay to agent failed", "session", sessionID, "node", target, "err", err)
				ts.detach(sessionID)
				sendJSON(clientConn, protocol.NewEnvelope(protocol.TypeResult, protocol.CommandResult{
					CmdID: cmd.CmdID, Success: false,
					Output: "relay: " + err.Error(),
				}))
			}
		}()
	}
}

// decodeTerminalMsg parses a terminal_output envelope payload.
func decodeTerminalMsg(data json.RawMessage) (protocol.TerminalSessionMsg, error) {
	var msg protocol.TerminalSessionMsg
	err := json.Unmarshal(data, &msg)
	return msg, err
}
