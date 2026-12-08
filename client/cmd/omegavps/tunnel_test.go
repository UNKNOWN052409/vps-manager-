package main

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/omega-vps/protocol"
)

// fakeTunnelNexus mirrors the REAL nexus proxy relay just enough to drive
// the client's handleSocks: it forwards proxy_* commands to the agent
// side, and streams agent proxy_output envelopes back to the client.
// The relay logic here is the same shape as nexus cmd/server/proxy_relay.go.
func fakeTunnelNexus(t *testing.T) (*httptest.Server, *tunnelNexusState) {
	t.Helper()
	st := &tunnelNexusState{
		nodeConns: make(map[string]*websocket.Conn),
		client:    nil,
	}
	up := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	mux := http.NewServeMux()

	// Agent endpoint: register by heartbeat; agent proxy output surfaces
	// here (the executor writes on its client-side socket).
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
		for {
			_, raw, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var env protocol.Envelope
			if json.Unmarshal(raw, &env) != nil {
				continue
			}
			if env.Type == protocol.TypeProxyOut {
				// Deliver to the attached client (relay deliver path).
				st.mu.RLock()
				cc := st.client
				st.mu.RUnlock()
				if cc != nil {
					_ = cc.WriteMessage(websocket.TextMessage, raw)
				}
			}
			if env.Type == protocol.TypeResult {
				// Deliver to the attached client — the nexus relay's
				// result-delivery path (clients demux by CmdID).
				st.mu.RLock()
				cc := st.client
				st.mu.RUnlock()
				if cc != nil {
					_ = cc.WriteMessage(websocket.TextMessage, raw)
				}
			}
		}
	})

	// Client endpoint: register + forward proxy commands to the agent.
	mux.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		conn, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		if _, _, rerr := conn.ReadMessage(); rerr != nil { // client session registration
			return
		}
		st.mu.Lock()
		st.client = conn
		st.mu.Unlock()
		for {
			_, raw, err := conn.ReadMessage()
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
			if !strings.HasPrefix(cmd.Action, "proxy_") && cmd.Action != "kernel_tune" {
				continue
			}
			st.mu.RLock()
			nc := st.nodeConns[cmd.Params["target"]]
			st.mu.RUnlock()
			if nc == nil {
				continue
			}
			fwd := protocol.Command{CmdID: cmd.CmdID, Action: cmd.Action, Params: map[string]string{}}
			for k, v := range cmd.Params {
				if k != "target" {
					fwd.Params[k] = v
				}
			}
			_ = nc.WriteMessage(websocket.TextMessage,
				protocol.MarshalEnv(protocol.NewEnvelope(protocol.TypeCommand, fwd)))
		}
	})

	srv := httptest.NewServer(mux)
	return srv, st
}

type tunnelNexusState struct {
	mu        sync.RWMutex
	nodeConns map[string]*websocket.Conn
	client    *websocket.Conn
}

// echoTCP starts a real echo listener and returns host, port.
func echoTCP(t *testing.T) (string, int) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("echo listen: %v", err)
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				io.Copy(c, c)
			}(c)
		}
	}()
	t.Cleanup(func() { ln.Close() })
	host, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port := 0
	for i, ch := range portStr {
		port = port*10 + int(ch-'0')
		_ = i
	}
	return host, port
}

// TestSocks5HandshakeThroughTunnel drives the REAL client SOCKS5 code
// (tunnelClient + handleSocks) against the fake relay and a real echo
// target — RFC1928 greeting, CONNECT, data, and reply bytes.
func TestSocks5HandshakeThroughTunnel(t *testing.T) {
	echoHost, echoPort := echoTCP(t)

	srv, _ := fakeTunnelNexus(t)
	defer srv.Close()

	// Agent: real proxy executor, output pushed on its own socket.
	agentConn, _, err := websocket.DefaultDialer.Dial(strings.Replace(srv.URL, "http", "ws", 1)+"/agent", nil)
	if err != nil {
		t.Fatalf("agent dial: %v", err)
	}
	defer agentConn.Close()
	// Command results and target data/EOF share one WebSocket writer.
	var agentWriteMu sync.Mutex
	writeAgent := func(data []byte) error {
		agentWriteMu.Lock()
		defer agentWriteMu.Unlock()
		return agentConn.WriteMessage(websocket.TextMessage, data)
	}
	_ = writeAgent(protocol.MarshalEnv(
		protocol.MarshalHeartbeat(protocol.Heartbeat{NodeID: "vps-1"})))
	time.Sleep(150 * time.Millisecond)

	// Agent-side stub speaking the REAL protocol: proxy_open dials the
	// target with net.Dial, proxy_input writes bytes, responses stream back
	// as proxy_output envelopes, and every command result is returned.
	go func() {
		type stream struct {
			conn net.Conn
		}
		streams := map[string]stream{}
		var smu sync.Mutex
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
			res := protocol.CommandResult{CmdID: cmd.CmdID, Success: true}
			switch cmd.Action {
			case "proxy_open":
				c, derr := net.DialTimeout("tcp",
					net.JoinHostPort(cmd.Params["host"], cmd.Params["port"]), 5*time.Second)
				if derr != nil {
					res.Success = false
					res.Output = derr.Error()
				} else {
					smu.Lock()
					streams[cmd.Params["session_id"]] = stream{conn: c}
					smu.Unlock()
					res.Output = "proxy " + cmd.Params["session_id"]
					// Read pump: target → client as proxy_output envelopes.
					sid := cmd.Params["session_id"]
					go func() {
						buf := make([]byte, 4096)
						for {
							n, rerr := c.Read(buf)
							if n > 0 {
								_ = writeAgent(protocol.MarshalEnv(
									protocol.NewEnvelope(protocol.TypeProxyOut, protocol.ProxySessionMsg{
										SessionID: sid,
										Data:      base64.StdEncoding.EncodeToString(buf[:n]),
									})))
							}
							if rerr != nil {
								_ = writeAgent(protocol.MarshalEnv(
									protocol.NewEnvelope(protocol.TypeProxyOut, protocol.ProxySessionMsg{
										SessionID: sid, EOF: true})))
								return
							}
						}
					}()
				}
			case "proxy_input":
				smu.Lock()
				s, ok := streams[cmd.Params["session_id"]]
				smu.Unlock()
				if ok {
					if b, berr := base64.StdEncoding.DecodeString(cmd.Params["data"]); berr == nil {
						_, _ = s.conn.Write(b)
					} else {
						res.Success = false
						res.Output = berr.Error()
					}
				} else {
					res.Success = false
					res.Output = "unknown session"
				}
			case "proxy_close":
				smu.Lock()
				s, ok := streams[cmd.Params["session_id"]]
				if ok {
					delete(streams, cmd.Params["session_id"])
				}
				smu.Unlock()
				if ok {
					_ = s.conn.Close()
				}
			}
			_ = writeAgent(protocol.MarshalEnv(
				protocol.NewEnvelope(protocol.TypeResult, res)))
		}
	}()

	// Client: the REAL tunnelClient over the fake relay.
	wsURL := strings.Replace(srv.URL, "http", "ws", 1) + "/ws"
	header := http.Header{"Authorization": []string{"Bearer test"}}
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, header)
	if err != nil {
		t.Fatalf("client dial: %v", err)
	}
	defer conn.Close()
	tc := &tunnelClient{
		conn:     conn,
		sessions: make(map[string]*socksSession),
		waiters:  make(map[string]chan protocol.CommandResult),
		node:     "vps-1",
	}
	_ = tc.write(protocol.MarshalClientSession(protocol.ClientSession{ClientID: "socks-test"}))
	go tc.readLoop()
	time.Sleep(150 * time.Millisecond)

	// Drive handleSocks directly with a net.Pipe pair — full control.
	serverSide, clientSide := net.Pipe()
	go tc.handleSocks(serverSide)

	// 1. Greeting: VER=5, 1 method, NO-AUTH.
	if _, err := clientSide.Write([]byte{5, 1, 0}); err != nil {
		t.Fatalf("greeting write: %v", err)
	}
	selectReply := make([]byte, 2)
	if _, err := io.ReadFull(clientSide, selectReply); err != nil {
		t.Fatalf("method select read: %v", err)
	}
	if selectReply[0] != 5 || selectReply[1] != 0 {
		t.Fatalf("bad method select: %x", selectReply)
	}

	// 2. CONNECT request: domain-name ATYP for the echo target.
	req := []byte{5, 1, 0, 3, byte(len(echoHost))}
	req = append(req, echoHost...)
	var pb [2]byte
	binary.BigEndian.PutUint16(pb[:], uint16(echoPort))
	req = append(req, pb[:]...)
	if _, err := clientSide.Write(req); err != nil {
		t.Fatalf("connect write: %v", err)
	}

	// 3. Success reply: VER REP RSV ATYP BND.ADDR(4) BND.PORT(2) = 10 bytes.
	reply := make([]byte, 10)
	if _, err := io.ReadFull(clientSide, reply); err != nil {
		t.Fatalf("connect reply read: %v", err)
	}
	if reply[0] != 5 || reply[1] != 0 {
		t.Fatalf("connect reply = %x, want REP=0", reply[:2])
	}

	// 4. Send a payload; the REAL echo target must return it through the
	// whole chain: socks → client mesh → relay → agent dial → echo → back.
	payload := "socks5-mesh-$((40+2))"
	_, err = clientSide.Write([]byte(payload))
	if err != nil {
		t.Fatalf("payload write: %v", err)
	}
	got := make([]byte, len(payload))
	if _, err := io.ReadFull(clientSide, got); err != nil {
		t.Fatalf("echo read: %v", err)
	}
	if string(got) != payload {
		t.Fatalf("echo mismatch: got %q want %q", got, payload)
	}

	_ = binary.BigEndian
}
