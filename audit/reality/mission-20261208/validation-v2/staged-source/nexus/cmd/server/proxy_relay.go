// Proxy tunnel relay: routes tunnel session traffic (the ssh -D / full
// tunnel data plane) between mesh agents and attached clients. Mirrors
// terminal_relay.go — same session-registry shape, but carries
// ProxySessionMsg envelopes and routes by (session_id → client conn),
// with the agent dialing the real target host:port.
package main

import (
	"encoding/json"

	"github.com/gorilla/websocket"
	"github.com/omega-vps/protocol"
)

// relayProxyCommand forwards a client's proxy command to the target agent
// via the node registry and remembers which client owns the session so
// the agent's streamed data flows back. Reuses terminalSessions as the
// generic session-id→client-conn registry (a separate instance lives in
// main so terminal and proxy namespaces never collide).
func relayProxyCommand(ps *terminalSessions, reg interface {
	SendCommand(nodeID string, cmd protocol.Command) <-chan error
}, cmd protocol.Command, clientConn *websocket.Conn) {
	params := cmd.Params
	sessionID := params["session_id"]
	target := params["target"]
	if sessionID == "" || target == "" {
		sendJSON(clientConn, protocol.NewEnvelope(protocol.TypeResult, protocol.CommandResult{
			CmdID: cmd.CmdID, Success: false,
			Output: "proxy commands require 'session_id' and 'target' params",
		}))
		return
	}

	switch cmd.Action {
	case "proxy_open":
		ps.attach(sessionID, target, clientConn)
	case "proxy_close":
		defer ps.detach(sessionID)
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
				ps.detach(sessionID)
				sendJSON(clientConn, protocol.NewEnvelope(protocol.TypeResult, protocol.CommandResult{
					CmdID: cmd.CmdID, Success: false,
					Output: "relay: " + err.Error(),
				}))
			}
		}()
	}
}

// decodeProxyMsg parses a proxy_output envelope payload.
func decodeProxyMsg(data json.RawMessage) (protocol.ProxySessionMsg, error) {
	var msg protocol.ProxySessionMsg
	err := json.Unmarshal(data, &msg)
	return msg, err
}
