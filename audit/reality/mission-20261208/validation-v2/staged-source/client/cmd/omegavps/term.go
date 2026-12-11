// cmdTerm implements `omegavps term <node>` — a real interactive terminal
// over the mesh: the client opens a PTY session on the target node through
// the nexus relay, streams raw keystrokes up, and renders streamed shell
// output to the local screen. This is the SSH replacement surface: no sshd,
// no root, just the agent's PTY + the mesh.
package main

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/omega-vps/protocol"
)

// termDialEnv is resolved from the same env vars the rest of the CLI uses.
type termDialEnv struct {
	coreURL    string // ws(s)://host:port
	token      string
	targetNode string
}

func termEnvFromFlags(args []string) termDialEnv {
	env := termDialEnv{coreURL: os.Getenv("FABRIC_CORE_URL"), token: os.Getenv("FABRIC_AUTH_TOKEN")}
	// Strip node arg; remaining flags: --core, --token
	nodeArgs := []string{}
	i := 0
	for i < len(args) {
		switch args[i] {
		case "--core":
			if i+1 < len(args) {
				env.coreURL = args[i+1]
				i += 2
				continue
			}
		case "--token":
			if i+1 < len(args) {
				env.token = args[i+1]
				i += 2
				continue
			}
		default:
			nodeArgs = append(nodeArgs, args[i])
		}
		i++
	}
	if len(nodeArgs) > 0 {
		env.targetNode = nodeArgs[0]
	}
	return env
}

// cmdTerm runs an interactive mesh terminal session.
func cmdTerm(args []string) {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "usage: omegavps term <node-id> [--core ws://host:port] [--token T]")
		os.Exit(2)
	}
	env := termEnvFromFlags(args)
	if env.targetNode == "" || env.coreURL == "" || env.token == "" {
		fmt.Fprintln(os.Stderr, "term: node id, core URL (FABRIC_CORE_URL) and token (FABRIC_AUTH_TOKEN) required")
		os.Exit(2)
	}

	header := http.Header{"Authorization": []string{"Bearer " + env.token}}
	conn, _, err := websocket.DefaultDialer.Dial(env.coreURL+"/ws", header)
	if err != nil {
		fmt.Fprintf(os.Stderr, "term: dial nexus: %v\n", err)
		os.Exit(1)
	}
	defer conn.Close()

	sessionID := fmt.Sprintf("term-%d", time.Now().UnixNano())

	// Register as a client so the relay knows where to route output.
	if err := conn.WriteMessage(websocket.TextMessage, protocol.MarshalEnv(
		protocol.MarshalClientSession(protocol.ClientSession{ClientID: sessionID + "-client"}))); err != nil {
		fmt.Fprintf(os.Stderr, "term: register: %v\n", err)
		os.Exit(1)
	}

	// Open the PTY on the target node through the relay.
	termCmd := protocol.Command{
		CmdID:  sessionID + "-open",
		Action: "terminal_open",
		Params: map[string]string{
			"session_id": sessionID,
			"target":     env.targetNode,
			"cols":       fmt.Sprint(termWidth()),
			"rows":       fmt.Sprint(termHeight()),
		},
	}
	if err := conn.WriteMessage(websocket.TextMessage, protocol.MarshalEnv(
		protocol.NewEnvelope(protocol.TypeCommand, termCmd))); err != nil {
		fmt.Fprintf(os.Stderr, "term: open: %v\n", err)
		os.Exit(1)
	}

	fmt.Fprintf(os.Stderr, "\r\n[mesh terminal] node=%s session=%s\r\n(Ctrl-] to exit)\r\n\r\n", env.targetNode, sessionID)

	// Raw mode so keystrokes (including control chars) go straight to the
	// remote pty — the local terminal renders whatever the agent streams.
	enableRaw()
	defer disableRaw()

	var once sync.Once
	closeSession := func() {
		once.Do(func() {
			closeCmd := protocol.Command{
				CmdID:  sessionID + "-close",
				Action: "terminal_close",
				Params: map[string]string{"session_id": sessionID, "target": env.targetNode},
			}
			_ = conn.WriteMessage(websocket.TextMessage, protocol.MarshalEnv(
				protocol.NewEnvelope(protocol.TypeCommand, closeCmd)))
			conn.Close()
		})
	}
	defer closeSession()

	// Ctrl-] (0x1d, telnet-style escape) exits the session locally.
	const escapeByte = 0x1d

	// Reader goroutine: stdin bytes → terminal_input commands.
	stdinDone := make(chan struct{})
	go func() {
		defer close(stdinDone)
		buf := make([]byte, 1024)
		for {
			n, err := os.Stdin.Read(buf)
			if err != nil || n == 0 {
				return
			}
			// Local escape check: exit only when the escape byte arrives
			// alone, so pasted content containing it is still forwarded.
			if n == 1 && buf[0] == escapeByte {
				closeSession()
				return
			}
			inCmd := protocol.Command{
				CmdID:  sessionID + "-in",
				Action: "terminal_input",
				Params: map[string]string{
					"session_id": sessionID,
					"target":     env.targetNode,
					"data":        base64.StdEncoding.EncodeToString(buf[:n]),
				},
			}
			if err := conn.WriteMessage(websocket.TextMessage, protocol.MarshalEnv(
				protocol.NewEnvelope(protocol.TypeCommand, inCmd))); err != nil {
				return
			}
		}
	}()

	// SIGWINCH → resize the remote pty (Unix; Windows terminals do not
	// deliver resize signals — users resize via the agent's next open).
	if sig := sigwinchSignal(); sig != nil {
		winch := make(chan os.Signal, 1)
		signal.Notify(winch, sig)
		defer signal.Stop(winch)
		go func() {
			for range winch {
				rsCmd := protocol.Command{
					CmdID:  sessionID + "-rs",
					Action: "terminal_resize",
					Params: map[string]string{
						"session_id": sessionID,
						"target":     env.targetNode,
						"cols":       fmt.Sprint(termWidth()),
						"rows":       fmt.Sprint(termHeight()),
					},
				}
				_ = conn.WriteMessage(websocket.TextMessage, protocol.MarshalEnv(
					protocol.NewEnvelope(protocol.TypeCommand, rsCmd)))
			}
		}()
	}

	// Main loop: agent output → local screen; exit when the shell closes.
	reader := bufio.NewReaderSize(conn.UnderlyingConn(), 4096)
	_ = reader
	for {
		_, raw, err := conn.ReadMessage()
		if err != nil {
			closeSession()
			return
		}
		var env2 protocol.Envelope
		if err := json.Unmarshal(raw, &env2); err != nil {
			continue
		}
		switch env2.Type {
		case protocol.TypeTerminalOut:
			var msg protocol.TerminalSessionMsg
			if err := json.Unmarshal(env2.Data, &msg); err != nil || msg.SessionID != sessionID {
				continue
			}
			if msg.Closed {
				fmt.Fprint(os.Stderr, "\r\n[mesh terminal] session closed\r\n")
				closeSession()
				return
			}
			if data, err := base64.StdEncoding.DecodeString(msg.Data); err == nil {
				os.Stdout.Write(data)
			}
		case protocol.TypeResult:
			var res protocol.CommandResult
			if err := json.Unmarshal(env2.Data, &res); err == nil && !res.Success &&
				strings.Contains(res.CmdID, "-open") {
				fmt.Fprintf(os.Stderr, "\r\n[mesh terminal] open failed: %s\r\n", res.Output)
				closeSession()
				return
			}
		}
	}
}

// termWidth returns the current terminal width.
func termWidth() int { w, _ := termSize(); return w }

// termHeight returns the current terminal height.
func termHeight() int { _, h := termSize(); return h }
