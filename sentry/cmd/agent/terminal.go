// Interactive PTY terminal sessions — the SSH-replacement surface of the
// agent. Each session runs a real shell on a pseudo-terminal (Linux) and
// streams I/O over the existing outbound WebSocket: keystrokes arrive as
// terminal_input commands, shell output is pushed as terminal_output
// envelopes the moment it is produced.
//
// Security model: interactive shells are only available in unrestricted
// admin mode. When SENTRY_EXEC_WHITELIST is set, the whitelist is the
// security boundary and an unlogged shell would bypass it — so
// terminal_open is refused in that mode, exactly like SSH would be on a
// host where you only whitelist specific commands.
package main

import (
	"context"
	"encoding/base64"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/omega-vps/protocol"
	"github.com/omega-vps/sentry/internal/terminal"
)

// termSession is one live interactive shell.
type termSession struct {
	coreID string // session id chosen by the core
	mgrID  string // id assigned by the terminal manager
	sess   terminal.Session
	stdin  chan []byte
	done   chan struct{}
}

// agentTerminals owns all interactive sessions of this agent.
type agentTerminals struct {
	mu       sync.Mutex
	sessions map[string]*termSession
	mgr      *terminal.ManagerImpl
	push     func(protocol.TerminalSessionMsg) // wired to the WS by the agent
	nextID   int
}

func newAgentTerminals(push func(protocol.TerminalSessionMsg)) *agentTerminals {
	return &agentTerminals{
		sessions: make(map[string]*termSession),
		mgr:      terminal.NewManager(),
		push:     push,
	}
}

// stdinReader adapts terminal_input commands into the io.Reader that the
// terminal manager's Attach pump consumes.
type stdinReader struct{ s *termSession }

func (r *stdinReader) Read(p []byte) (int, error) {
	select {
	case data := <-r.s.stdin:
		n := copy(p, data)
		return n, nil
	case <-r.s.done:
		return 0, fmt.Errorf("terminal session closed")
	}
}

// wsOutputWriter forwards shell output to the core as terminal_output
// envelopes. Write is called by the manager's output pump.
type wsOutputWriter struct {
	t *agentTerminals
	s *termSession
}

func (w *wsOutputWriter) Write(p []byte) (int, error) {
	if w.t.push != nil && len(p) > 0 {
		w.t.push(protocol.TerminalSessionMsg{
			SessionID: w.s.coreID,
			Data:      base64.StdEncoding.EncodeToString(p),
		})
	}
	return len(p), nil
}

// doTerminalOpen spawns a real shell on a pty for the requested session.
// Params: session_id (required), cols, rows, shell (optional override).
func (e *Executor) doTerminalOpen(params map[string]string) protocol.CommandResult {
	if e.execWhitelist != nil {
		return protocol.CommandResult{
			Success: false,
			Output:  "terminal_open refused: SENTRY_EXEC_WHITELIST is active and an interactive shell would bypass it",
		}
	}
	if e.terminals == nil {
		e.terminals = newAgentTerminals(e.termPush)
	}
	sid := params["session_id"]
	if sid == "" {
		return protocol.CommandResult{Success: false, Output: "missing 'session_id' param"}
	}

	e.terminals.mu.Lock()
	if _, exists := e.terminals.sessions[sid]; exists {
		e.terminals.mu.Unlock()
		return protocol.CommandResult{Success: false, Output: fmt.Sprintf("session %s already open", sid)}
	}
	e.terminals.nextID++
	e.terminals.mu.Unlock()

	opts := terminal.Options{Width: atoiDefault(params["cols"], 80), Height: atoiDefault(params["rows"], 24)}
	if shell := params["shell"]; shell != "" {
		opts.Shell = shell
	}

	sess, err := e.terminals.mgr.Create(context.Background(), "", opts)
	if err != nil {
		return protocol.CommandResult{Success: false, Output: fmt.Sprintf("pty open: %v", err)}
	}

	ts := &termSession{
		coreID: sid,
		mgrID:  sess.ID(),
		sess:   sess,
		stdin:  make(chan []byte, 64),
		done:   make(chan struct{}),
	}

	// Wire I/O: keystrokes from terminal_input → shell; shell output → WS.
	ctx, cancel := context.WithCancel(context.Background())
	if err := e.terminals.mgr.Attach(ctx, sess.ID(), &stdinReader{s: ts}, &wsOutputWriter{t: e.terminals, s: ts}); err != nil {
		_ = e.terminals.mgr.Close(sess.ID())
		cancel()
		return protocol.CommandResult{Success: false, Output: fmt.Sprintf("attach: %v", err)}
	}

	e.terminals.mu.Lock()
	e.terminals.sessions[sid] = ts
	e.terminals.mu.Unlock()

	// Watchdog: when the shell process dies, tell the core and reap.
	go func() {
		defer cancel()
		ticker := time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ts.done:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				if !e.terminals.sessionAlive(ts) {
					if e.terminals.push != nil {
						e.terminals.push(protocol.TerminalSessionMsg{SessionID: sid, Closed: true})
					}
					e.terminals.remove(sid)
					return
				}
			}
		}
	}()

	slog.Info("[Terminal] session opened", "session", sid, "rows", opts.Height, "cols", opts.Width)
	return protocol.CommandResult{Success: true, Output: fmt.Sprintf("terminal %s open (pid %d)", sid, pidOfSession(e.terminals, sid))}
}

// doTerminalInput writes base64 keystrokes into the session's pty.
func (e *Executor) doTerminalInput(params map[string]string) protocol.CommandResult {
	ts := e.lookupSession(params["session_id"])
	if ts == nil {
		return protocol.CommandResult{Success: false, Output: "unknown terminal session"}
	}
	raw, err := base64.StdEncoding.DecodeString(params["data"])
	if err != nil {
		return protocol.CommandResult{Success: false, Output: fmt.Sprintf("bad base64 data: %v", err)}
	}
	select {
	case ts.stdin <- raw:
		return protocol.CommandResult{Success: true}
	case <-time.After(2 * time.Second):
		return protocol.CommandResult{Success: false, Output: "terminal input backlog full"}
	}
}

// doTerminalResize adjusts the pty window (TIOCSWINSZ → SIGWINCH).
func (e *Executor) doTerminalResize(params map[string]string) protocol.CommandResult {
	ts := e.lookupSession(params["session_id"])
	if ts == nil {
		return protocol.CommandResult{Success: false, Output: "unknown terminal session"}
	}
	cols, rows := atoiDefault(params["cols"], 80), atoiDefault(params["rows"], 24)
	if err := ts.sess.Resize(cols, rows); err != nil {
		return protocol.CommandResult{Success: false, Output: fmt.Sprintf("resize: %v", err)}
	}
	return protocol.CommandResult{Success: true}
}

// doTerminalClose kills the shell and reaps the session.
func (e *Executor) doTerminalClose(params map[string]string) protocol.CommandResult {
	sid := params["session_id"]
	e.terminals.mu.Lock()
	ts, ok := e.terminals.sessions[sid]
	if ok {
		delete(e.terminals.sessions, sid)
	}
	e.terminals.mu.Unlock()
	if !ok {
		return protocol.CommandResult{Success: false, Output: "unknown terminal session"}
	}
	close(ts.done)
	_ = e.terminals.mgr.Close(ts.mgrID)
	return protocol.CommandResult{Success: true}
}

func (t *agentTerminals) lookup(sid string) *termSession {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.sessions[sid]
}

func (t *agentTerminals) remove(sid string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.sessions, sid)
}

// sessionAlive reports whether the session's shell process still exists
// (signal 0 probe on the manager-reported pid).
func (t *agentTerminals) sessionAlive(ts *termSession) bool {
	for _, info := range t.mgr.List() {
		if info.ID == ts.mgrID {
			if info.PID <= 0 {
				return false
			}
			proc, err := os.FindProcess(info.PID)
			if err != nil {
				return false
			}
			return proc.Signal(syscallZero()) == nil
		}
	}
	return false // gone from the manager — shell exited
}

func (e *Executor) lookupSession(sid string) *termSession {
	if e.terminals == nil {
		return nil
	}
	return e.terminals.lookup(sid)
}

func pidOfSession(t *agentTerminals, sid string) int {
	t.mu.Lock()
	ts, ok := t.sessions[sid]
	t.mu.Unlock()
	if !ok {
		return 0
	}
	for _, info := range t.mgr.List() {
		if info.ID == ts.mgrID {
			return info.PID
		}
	}
	return 0
}

func atoiDefault(s string, def int) int {
	if s == "" {
		return def
	}
	v, err := strconv.Atoi(s)
	if err != nil || v <= 0 {
		return def
	}
	return v
}
