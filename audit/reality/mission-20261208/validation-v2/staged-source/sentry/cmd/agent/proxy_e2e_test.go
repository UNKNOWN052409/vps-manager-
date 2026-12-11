// E2E for the SSH-replacement tunnel data plane: the fake nexus relay runs
// the real routing shape, the agent runs the REAL proxy engine, and the
// test client runs the REAL protocol flow of cmdTunnel — proxy_open →
// proxy_input → proxy_output round-trip against a REAL local TCP echo
// server, plus the kernel_tune honest-report contract.
package main

import (
	"encoding/base64"
	"os"
	"encoding/json"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/omega-vps/protocol"
)

// echoServer is a REAL TCP target: it echoes every byte it receives.
func echoServer(t *testing.T) (net.Listener, string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("echo listen: %v", err)
	}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				buf := make([]byte, 4096)
				for {
					n, rerr := c.Read(buf)
					if n > 0 {
						if _, werr := c.Write(buf[:n]); werr != nil {
							return
						}
					}
					if rerr != nil {
						return
					}
				}
			}(conn)
		}
	}()
	return ln, ln.Addr().String()
}

// TestProxyEndToEndThroughRelay proves the full tunnel path:
// client → relay → agent net.Dial (REAL egress) → echo target → back.
func TestProxyEndToEndThroughRelay(t *testing.T) {
	echoLn, echoAddr := echoServer(t)
	defer echoLn.Close()
	echoHost, echoPort, _ := net.SplitHostPort(echoAddr)

	srv, st := fakeRelayNexus(t)
	defer srv.Close()
	sockPath := extractUnixPath(t, srv)

	// Agent side (production readLoop shape — see term relay test notes).
	agentConn, err := dialUnix(sockPath, "/agent")
	if err != nil {
		t.Fatalf("agent dial: %v", err)
	}
	defer agentConn.Close()
	_ = agentConn.WriteMessage(websocket.TextMessage, protocol.MarshalEnv(
		protocol.MarshalHeartbeat(protocol.Heartbeat{NodeID: "node-1"})))
	time.Sleep(200 * time.Millisecond)

	ex := newExecutor("node-1", "", make(chan protocol.CommandResult, 8), nil, nil)
	ex.execWhitelist = nil // admin mode: egress proxy allowed
	ex.proxyPush = func(msg protocol.ProxySessionMsg) {
		env := protocol.NewEnvelope(protocol.TypeProxyOut, msg)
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

	// Client side: real protocol flow (what cmdTunnel sends).
	clientConn, err := dialUnix(sockPath, "/ws")
	if err != nil {
		t.Fatalf("client dial: %v", err)
	}
	defer clientConn.Close()
	_ = clientConn.WriteMessage(websocket.TextMessage, protocol.MarshalEnv(
		protocol.MarshalClientSession(protocol.ClientSession{ClientID: "tunnel-client-1"})))
	time.Sleep(100 * time.Millisecond)

	sendCmd := func(cmdID, action string, extra map[string]string) {
		params := map[string]string{"target": "node-1"}
		for k, v := range extra {
			params[k] = v
		}
		envl := protocol.NewEnvelope(protocol.TypeCommand, protocol.Command{
			CmdID: cmdID, Action: action, Params: params})
		if err := clientConn.WriteMessage(websocket.TextMessage, protocol.MarshalEnv(envl)); err != nil {
			t.Fatalf("send %s: %v", action, err)
		}
	}

	// 1. Open the proxied stream to the REAL echo target.
	sendCmd("px1-open", "proxy_open", map[string]string{
		"session_id": "px-1", "host": echoHost, "port": echoPort})
	deadline := time.After(8 * time.Second)
	for {
		select {
		case <-deadline:
			t.Fatal("proxy_open result never arrived")
		case res := <-st.toResults:
			if !res.Success {
				t.Fatalf("proxy_open failed: %s", res.Output)
			}
			if !strings.Contains(res.Output, echoAddr) {
				t.Fatalf("open result missing target echo %s: %q", echoAddr, res.Output)
			}
			goto opened
		case <-st.toProxy:
			// early data — impossible here; ignore
		}
	}
opened:

	// 2. Push payload bytes through the tunnel.
	payload := "mesh-tunnel-$((40+2))"
	sendCmd("px1-in", "proxy_input", map[string]string{
		"session_id": "px-1", "data": base64.StdEncoding.EncodeToString([]byte(payload))})

	// 3. The echo must come back: agent dial → echo → relay → client.
	deadline = time.After(8 * time.Second)
	var got []byte
	for {
		select {
		case <-deadline:
			t.Fatalf("echo never returned through the tunnel (got %q)", string(got))
		case env := <-st.toProxy:
			var msg protocol.ProxySessionMsg
			if json.Unmarshal(env.Data, &msg) != nil {
				continue
			}
			if msg.Err != "" {
				t.Fatalf("tunnel error: %s", msg.Err)
			}
			if raw, err := base64.StdEncoding.DecodeString(msg.Data); err == nil {
				got = append(got, raw...)
				if string(got) == payload {
					goto echoed
				}
			}
		}
	}
echoed:

	// 4. Clean close.
	sendCmd("px1-close", "proxy_close", map[string]string{"session_id": "px-1"})
	time.Sleep(200 * time.Millisecond)
	_ = filepath.Join // keep imports stable
}

// TestKernelTuneHonestReport proves the kernel_tune contract: on a
// non-root test process every write fails with permission denied AND the
// report carries the exact sudo line — never a silent fake success.
func TestKernelTuneHonestReport(t *testing.T) {
	ex := newExecutor("node-1", "", make(chan protocol.CommandResult, 4), nil, nil)
	res := ex.doKernelTune(map[string]string{"profile": "tunnel"})

	var report protocol.KernelTuneReport
	if err := json.Unmarshal([]byte(res.Output), &report); err != nil {
		t.Fatalf("report not parseable: %v", err)
	}
	if len(report.Items) == 0 {
		t.Fatal("tune produced no items")
	}
	root := os.Geteuid() == 0
	for _, it := range report.Items {
		if root {
			// root run: everything must be applied or already-correct
			if !it.Applied {
				t.Errorf("root tune: %s failed: %s", it.Key, it.Error)
			}
			continue
		}
		if it.Applied {
			// Some kernels allow per-user net.* sysctls; an applied item is
			// legitimate — but then it must not claim a sudo line.
			if it.SudoLine != "" {
				t.Errorf("applied item %s should not suggest sudo", it.Key)
			}
			continue
		}
		if it.Error == "" {
			t.Errorf("failed item %s must carry an error reason", it.Key)
		}
		if !strings.HasPrefix(it.SudoLine, "sudo sysctl -w "+it.Key+"=") {
			t.Errorf("failed item %s must carry the exact sudo line, got %q", it.Key, it.SudoLine)
		}
	}
	if !root && report.Failed == 0 && report.Applied == 0 {
		t.Fatal("non-root tune should have applied-or-failed items, got neither")
	}
}
