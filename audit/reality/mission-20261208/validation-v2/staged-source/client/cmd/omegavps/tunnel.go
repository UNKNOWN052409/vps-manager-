// cmdTunnel implements `omegavps tunnel <node>` — the SSH -D replacement.
// It opens a SOCKS5 listener on the local machine (default 127.0.0.1:1080)
// and tunnels every proxied connection through the mesh to the target VPS,
// where the agent dials the real destination with the VPS's own IP and
// bandwidth. Flow per SOCKS connection:
//
//   app → [local SOCKS5] → WS proxy_open/proxy_input → nexus relay
//     → agent net.Dial (REAL egress from the VPS) → internet
//     ← WS proxy_output envelopes ← nexus ← agent
//
// --tune additionally sends the kernel_tune command so the VPS applies the
// BBR/buffer tunnel-optimization sysctl profile (honest per-item report).
package main

import (
	"bufio"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	"github.com/omega-vps/protocol"
)

// socksSession binds one SOCKS5 client connection to its mesh session id.
type socksSession struct {
	local net.Conn
}

// tunnelClient owns the mesh websocket and every live SOCKS session.
type tunnelClient struct {
	conn *websocket.Conn
	wmu  sync.Mutex // gorilla: one writer at a time

	mu       sync.Mutex
	sessions map[string]*socksSession
	waiters  map[string]chan protocol.CommandResult

	nextSID atomic.Int64
	node    string
}

// write sends one envelope (gorilla conns are not safe for concurrent writes).
func (t *tunnelClient) write(env protocol.Envelope) error {
	t.wmu.Lock()
	defer t.wmu.Unlock()
	return t.conn.WriteMessage(websocket.TextMessage, protocol.MarshalEnv(env))
}

// sendCommand sends a proxy-family command to the target node via the relay.
func (t *tunnelClient) sendCommand(cmdID, action string, params map[string]string) bool {
	if params == nil {
		params = map[string]string{}
	}
	params["target"] = t.node
	cmd := protocol.Command{CmdID: cmdID, Action: action, Params: params}
	return t.write(protocol.NewEnvelope(protocol.TypeCommand, cmd)) == nil
}

// waitResult registers a one-shot waiter for a command result.
func (t *tunnelClient) waitResult(cmdID string) <-chan protocol.CommandResult {
	ch := make(chan protocol.CommandResult, 1)
	t.mu.Lock()
	t.waiters[cmdID] = ch
	t.mu.Unlock()
	return ch
}

func (t *tunnelClient) dropWaiter(cmdID string) {
	t.mu.Lock()
	delete(t.waiters, cmdID)
	t.mu.Unlock()
}

// readLoop demultiplexes the mesh: proxy data to its session's local conn,
// command results to waiters. Runs until the WS dies.
func (t *tunnelClient) readLoop() {
	for {
		_, raw, err := t.conn.ReadMessage()
		if err != nil {
			t.teardown(fmt.Errorf("nexus connection lost: %v", err))
			return
		}
		var env protocol.Envelope
		if json.Unmarshal(raw, &env) != nil {
			continue
		}
		switch env.Type {
		case protocol.TypeProxyOut:
			var msg protocol.ProxySessionMsg
			if json.Unmarshal(env.Data, &msg) != nil {
				continue
			}
			t.deliverProxy(&msg)
		case protocol.TypeResult:
			var res protocol.CommandResult
			if json.Unmarshal(env.Data, &res) != nil {
				continue
			}
			t.mu.Lock()
			ch, ok := t.waiters[res.CmdID]
			delete(t.waiters, res.CmdID)
			t.mu.Unlock()
			if ok {
				ch <- res
			}
		}
	}
}

// deliverProxy routes one proxy_output payload to the SOCKS client socket.
func (t *tunnelClient) deliverProxy(msg *protocol.ProxySessionMsg) {
	t.mu.Lock()
	sess, ok := t.sessions[msg.SessionID]
	t.mu.Unlock()
	if !ok {
		return // late data after close — ignore
	}
	if msg.Err != "" {
		fmt.Fprintf(os.Stderr, "[tunnel] session %s error: %s\n", msg.SessionID, msg.Err)
	}
	if len(msg.Data) > 0 {
		if raw, err := base64.StdEncoding.DecodeString(msg.Data); err == nil {
			if _, werr := sess.local.Write(raw); werr != nil {
				t.closeSession(msg.SessionID)
				return
			}
		}
	}
	if msg.EOF || msg.Err != "" {
		t.closeSession(msg.SessionID)
	}
}

// closeSession closes the local socket and deregisters the session.
func (t *tunnelClient) closeSession(sid string) {
	t.mu.Lock()
	sess, ok := t.sessions[sid]
	delete(t.sessions, sid)
	t.mu.Unlock()
	if ok {
		_ = sess.local.Close()
	}
}

// shutdown closes everything on WS death.
func (t *tunnelClient) teardown(reason error) {
	fmt.Fprintln(os.Stderr, "[tunnel]", reason)
	t.mu.Lock()
	sessions := t.sessions
	t.sessions = map[string]*socksSession{}
	t.mu.Unlock()
	for sid, sess := range sessions {
		_ = sess.local.Close()
		_ = sid
	}
}

// cmdTunnel is the entry: `omegavps tunnel <node> [--core URL] [--token T]
// [--port N] [--tune]`.
func cmdTunnel(args []string) {
	node := ""
	coreURL := os.Getenv("FABRIC_CORE_URL")
	token := os.Getenv("FABRIC_AUTH_TOKEN")
	listenPort := 1080
	tune := false

	rest := []string{}
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--core":
			if i+1 < len(args) {
				coreURL = args[i+1]
				i++
			}
		case "--token":
			if i+1 < len(args) {
				token = args[i+1]
				i++
			}
		case "--port":
			if i+1 < len(args) {
				if p, err := strconv.Atoi(args[i+1]); err == nil && p > 0 && p < 65536 {
					listenPort = p
				}
				i++
			}
		case "--tune":
			tune = true
		default:
			rest = append(rest, args[i])
		}
	}
	if len(rest) < 1 || coreURL == "" || token == "" {
		fmt.Fprintln(os.Stderr, "usage: omegavps tunnel <node> --core ws://host:port --token T [--port 1080] [--tune]")
		os.Exit(2)
	}
	node = rest[0]

	// Dial the nexus core with the same auth as `term`.
	header := http.Header{"Authorization": []string{"Bearer " + token}}
	conn, _, err := websocket.DefaultDialer.Dial(coreURL+"/ws", header)
	if err != nil {
		fmt.Fprintf(os.Stderr, "tunnel: dial nexus: %v\n", err)
		os.Exit(1)
	}
	t := &tunnelClient{
		conn:     conn,
		sessions: make(map[string]*socksSession),
		waiters:  make(map[string]chan protocol.CommandResult),
		node:     node,
	}
	defer conn.Close()

	// Register as a client so the relay routes agent output to us.
	if err := t.write(protocol.MarshalClientSession(protocol.ClientSession{
		ClientID: fmt.Sprintf("tunnel-%d", time.Now().UnixNano()),
	})); err != nil {
		fmt.Fprintf(os.Stderr, "tunnel: register: %v\n", err)
		os.Exit(1)
	}
	go t.readLoop()

	// Optional kernel tuning on the VPS — real sysctl writes with honest
	// per-item results (permission failures print the exact sudo line).
	if tune {
		ch := t.waitResult("tune-1")
		if t.sendCommand("tune-1", "kernel_tune", map[string]string{"profile": "tunnel"}) {
			select {
			case res := <-ch:
				printTuneReport(res)
			case <-time.After(20 * time.Second):
				fmt.Fprintln(os.Stderr, "[tune] timed out")
			}
		}
	}

	// Local SOCKS5 listener.
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", listenPort))
	if err != nil {
		fmt.Fprintf(os.Stderr, "tunnel: listen: %v\n", err)
		os.Exit(1)
	}
	fmt.Fprintf(os.Stderr, `[mesh tunnel] node=%s socks5=127.0.0.1:%d

  Use it anywhere a proxy is accepted:
    curl --socks5-hostname 127.0.0.1:%d https://ifconfig.me
    export ALL_PROXY=socks5://127.0.0.1:%d
  Browser: set SOCKS5 proxy 127.0.0.1:%d (remote DNS is used).
  Ctrl-C to exit.

`, node, listenPort, listenPort, listenPort, listenPort)

	for {
		local, err := ln.Accept()
		if err != nil {
			return
		}
		go t.handleSocks(local)
	}
}

// handleSocks runs one RFC1928 SOCKS5 connection end to end.
func (t *tunnelClient) handleSocks(local net.Conn) {
	defer local.Close()
	br := bufio.NewReader(local)

	// Greeting: VER NMETHODS METHODS...
	head := make([]byte, 2)
	if _, err := io.ReadFull(br, head); err != nil || head[0] != 5 {
		return
	}
	methods := make([]byte, head[1])
	if _, err := io.ReadFull(br, methods); err != nil {
		return
	}
	hasNoAuth := false
	for _, m := range methods {
		if m == 0x00 {
			hasNoAuth = true
		}
	}
	if !hasNoAuth {
		_, _ = local.Write([]byte{5, 0xFF}) // no acceptable methods
		return
	}
	if _, err := local.Write([]byte{5, 0x00}); err != nil {
		return
	}

	// Request: VER CMD RSV ATYP ADDR PORT (CONNECT only).
	req := make([]byte, 4)
	if _, err := io.ReadFull(br, req); err != nil || req[0] != 5 || req[1] != 1 {
		return
	}
	var host string
	switch req[3] {
	case 0x01: // IPv4
		b := make([]byte, 4)
		if _, err := io.ReadFull(br, b); err != nil {
			return
		}
		host = net.IP(b).String()
	case 0x03: // domain
		l := make([]byte, 1)
		if _, err := io.ReadFull(br, l); err != nil {
			return
		}
		b := make([]byte, l[0])
		if _, err := io.ReadFull(br, b); err != nil {
			return
		}
		host = string(b)
	case 0x04: // IPv6
		b := make([]byte, 16)
		if _, err := io.ReadFull(br, b); err != nil {
			return
		}
		host = net.IP(b).String()
	default:
		socksReply(local, 0x08) // address type not supported
		return
	}
	pb := make([]byte, 2)
	if _, err := io.ReadFull(br, pb); err != nil {
		return
	}
	port := int(binary.BigEndian.Uint16(pb))

	// Open the tunnel session on the target agent.
	sid := fmt.Sprintf("px-%d", t.nextSID.Add(1))
	cmdID := sid + "-open"
	ch := t.waitResult(cmdID)
	if !t.sendCommand(cmdID, "proxy_open", map[string]string{
		"session_id": sid,
		"host":       host,
		"port":       strconv.Itoa(port),
	}) {
		socksReply(local, 0x01)
		return
	}
	var res *protocol.CommandResult
	select {
	case r := <-ch:
		res = &r
	case <-time.After(25 * time.Second):
		t.dropWaiter(cmdID)
		socksReply(local, 0x01) // general failure (dial timeout)
		return
	}
	if !res.Success {
		fmt.Fprintf(os.Stderr, "[tunnel] %s:%d refused: %s\n", host, port, res.Output)
		socksReply(local, 0x01)
		return
	}

	t.mu.Lock()
	t.sessions[sid] = &socksSession{local: local}
	t.mu.Unlock()
	socksReply(local, 0x00) // success

	// Pump local → agent until the app closes its side.
	buf := make([]byte, 16*1024)
	for {
		n, rerr := br.Read(buf)
		if n > 0 {
			if !t.sendCommand(sid+"-in", "proxy_input", map[string]string{
				"session_id": sid,
				"data":       base64.StdEncoding.EncodeToString(buf[:n]),
			}) {
				break
			}
		}
		if rerr != nil {
			break
		}
	}
	// Half-close the remote end and deregister (deliverProxy may have done
	// it already — proxy_close on an unknown session is a harmless no-op).
	t.sendCommand(sid+"-close", "proxy_close", map[string]string{"session_id": sid})
	t.closeSession(sid)
}

// socksReply writes the RFC1928 reply: VER REP RSV ATYP BND.ADDR BND.PORT.
func socksReply(w net.Conn, rep byte) {
	_, _ = w.Write([]byte{5, rep, 0, 1, 0, 0, 0, 0, 0, 0})
}

// printTuneReport renders the kernel_tune outcome with honest per-item state.
func printTuneReport(res protocol.CommandResult) {
	var report protocol.KernelTuneReport
	if err := json.Unmarshal([]byte(res.Output), &report); err != nil {
		fmt.Fprintf(os.Stderr, "[tune] raw result: %s\n", res.Output)
		return
	}
	fmt.Fprintf(os.Stderr, "[tune] profile=%s applied=%d failed=%d\n", report.Profile, report.Applied, report.Failed)
	for _, it := range report.Items {
		mark := "✔"
		if !it.Applied {
			mark = "✘"
		}
		line := fmt.Sprintf("  %s %-42s = %s", mark, it.Key, it.Value)
		if it.Error != "" {
			line += "  (" + it.Error + ")"
		}
		fmt.Fprintln(os.Stderr, line)
		if it.SudoLine != "" {
			fmt.Fprintf(os.Stderr, "      → %s\n", it.SudoLine)
		}
	}
}
