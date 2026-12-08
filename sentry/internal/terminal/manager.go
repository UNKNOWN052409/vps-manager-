// Package terminal provides real terminal streaming: every session runs an
// actual shell (or command) attached to a pseudo-terminal on Linux, and
// multiplexes its I/O over the transport layer. There is no channel-only
// session: Create() either starts a process or returns an error.
package terminal

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"runtime"
	"sync"
	"time"
)

// sessionImpl is a live terminal session backed by a real process.
//   - Session.Write  → data the SHELL produced (forwarded to attached writers)
//   - Session.Read   → keystrokes typed by the user (fed into the shell)
type sessionImpl struct {
	mu        sync.RWMutex
	id        string
	shell     string
	cmd       string
	rows      int
	cols      int
	createdAt time.Time

	readMu  sync.Mutex // serializes reads and protects pending input
	pending []byte

	input  chan []byte // user keystrokes waiting to be written to the pty
	output chan []byte // shell output waiting to be forwarded to the user
	done   chan struct{}
	closed bool

	pty   *ptyProcess // Linux: real pty-backed process (nil on other platforms)
	proc  *exec.Cmd   // non-Linux fallback process with plain pipes
	stdin io.WriteCloser

	// procStdout is the fallback process's stdout; the output pump reads it
	// when pty is nil.
	procStdout io.Reader
}

func (s *sessionImpl) ID() string { return s.id }

// Write delivers shell-produced output toward attached users.
func (s *sessionImpl) Write(p []byte) (int, error) {
	// Own the queued bytes before returning; io.Writer callers may reuse p.
	data := bytes.Clone(p)
	select {
	case s.output <- data:
		return len(p), nil
	case <-s.done:
		return 0, io.EOF
	}
}

// Read consumes user keystrokes; the pty input pump feeds them to the shell.
func (s *sessionImpl) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	s.readMu.Lock()
	defer s.readMu.Unlock()

	for len(s.pending) == 0 {
		select {
		case <-s.done:
			return 0, io.EOF
		default:
		}
		select {
		case data, ok := <-s.input:
			if !ok {
				return 0, io.EOF
			}
			s.pending = data
		case <-s.done:
			return 0, io.EOF
		}
	}
	n := copy(p, s.pending)
	s.pending = s.pending[n:]
	if len(s.pending) == 0 {
		s.pending = nil
	}
	return n, nil
}

// Close kills the shell process and releases the session.
func (s *sessionImpl) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.mu.Unlock()

	close(s.done)

	if s.pty != nil {
		// Kill first — decisively. Closing the master alone cannot be
		// relied on (a pending master Read defers the real close(2), which
		// blocks cmd.Wait forever). SIGHUP lets the shell run its cleanup;
		// SIGKILL guarantees the reap.
		if s.pty.cmd.Process != nil {
			_ = s.pty.cmd.Process.Signal(signalHUP())
			deadline := time.Now().Add(300 * time.Millisecond)
			for time.Now().Before(deadline) {
				if err := s.pty.cmd.Process.Signal(signalAlive()); err != nil {
					break // process gone
				}
				time.Sleep(20 * time.Millisecond)
			}
			_ = s.pty.cmd.Process.Kill()
		}
		s.pty.master.Close()
		_ = s.pty.cmd.Wait()
		return nil
	}
	if s.proc != nil && s.proc.Process != nil {
		_ = s.proc.Process.Kill()
		_ = s.proc.Wait()
	}
	return nil
}

// Resize adjusts the pty window size (Linux). Non-Linux sessions report the
// limitation honestly.
func (s *sessionImpl) Resize(width, height int) error {
	s.mu.Lock()
	s.cols = width
	s.rows = height
	s.mu.Unlock()

	if s.pty != nil {
		return s.pty.resize(width, height)
	}
	if s.proc != nil {
		return fmt.Errorf("terminal: resize requires a pty (unavailable on %s)", runtime.GOOS)
	}
	return fmt.Errorf("terminal: session has no process")
}

// pid returns the OS pid of the backing process, or 0.
func (s *sessionImpl) pid() int {
	if s.pty != nil && s.pty.cmd.Process != nil {
		return s.pty.cmd.Process.Pid
	}
	if s.proc != nil && s.proc.Process != nil {
		return s.proc.Process.Pid
	}
	return 0
}

// ManagerImpl implements the Manager interface over real sessions.
type ManagerImpl struct {
	mu       sync.RWMutex
	sessions map[string]*sessionImpl
	wg       sync.WaitGroup
}

// NewManager creates a terminal manager.
func NewManager() *ManagerImpl {
	return &ManagerImpl{
		sessions: make(map[string]*sessionImpl),
	}
}

// Create starts a new terminal session running a real shell.
func (m *ManagerImpl) Create(ctx context.Context, shell string, opts Options) (Session, error) {
	id := "term-" + termGenerateID()
	if shell == "" {
		shell = "/bin/sh"
	}
	if opts.Shell != "" {
		shell = opts.Shell
	}

	s := &sessionImpl{
		id:        id,
		shell:     shell,
		cmd:       opts.Cmd,
		rows:      opts.Height,
		cols:      opts.Width,
		createdAt: time.Now(),
		input:     make(chan []byte, 256),
		output:    make(chan []byte, 256),
		done:      make(chan struct{}),
	}

	if s.rows == 0 {
		s.rows = 24
	}
	if s.cols == 0 {
		s.cols = 80
	}

	if err := m.startProcess(s, opts); err != nil {
		return nil, err
	}

	// Pump: shell output → Session.Write (chan output → attached writers).
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		defer func() {
			if r := recover(); r != nil {
				slog.Error("[Terminal] Panic in output pump", "session", id, "panic", r)
			}
		}()
		buf := make([]byte, 4096)
		for {
			var n int
			var err error
			if s.pty != nil {
				n, err = s.pty.master.Read(buf)
			} else if s.procStdout != nil {
				n, err = s.procStdout.Read(buf)
			} else {
				return
			}
			if err != nil {
				s.mu.RLock()
				closed := s.closed
				s.mu.RUnlock()
				if !closed {
					slog.Info("[Terminal] shell output ended", "session", id, "error", err)
				}
				_ = s.Close()
				return
			}
			if _, werr := s.Write(buf[:n]); werr != nil {
				return
			}
		}
	}()

	// Pump: user keystrokes (Session.Read) → shell stdin.
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		defer func() {
			if r := recover(); r != nil {
				slog.Error("[Terminal] Panic in input pump", "session", id, "panic", r)
			}
		}()
		buf := make([]byte, 4096)
		for {
			n, err := s.Read(buf)
			if err != nil {
				return
			}
			var werr error
			if s.pty != nil {
				_, werr = s.pty.master.Write(buf[:n])
			} else if s.stdin != nil {
				_, werr = s.stdin.Write(buf[:n])
			} else {
				return
			}
			if werr != nil {
				_ = s.Close()
				return
			}
		}
	}()

	m.mu.Lock()
	m.sessions[id] = s
	m.mu.Unlock()

	return s, nil
}

// startProcess launches the backing process: a real PTY shell on Linux, or
// a pipe-backed shell elsewhere.
func (m *ManagerImpl) startProcess(s *sessionImpl, opts Options) error {
	argv := []string{s.shell}
	if s.cmd != "" {
		argv = []string{s.shell, "-c", s.cmd}
	}
	if runtime.GOOS == "windows" && s.cmd != "" {
		argv = []string{s.shell, "/c", s.cmd}
	}

	env := os.Environ()
	term := opts.Term
	if term == "" {
		term = "xterm-256color"
	}
	env = append(env, "TERM="+term)
	for k, v := range opts.Env {
		env = append(env, k+"="+v)
	}

	if runtime.GOOS == "linux" {
		pty, err := startPty(argv, env, s.cols, s.rows)
		if err != nil {
			return err
		}
		s.pty = pty
		return nil
	}

	// Non-Linux: real process with plain pipes (no pty). Interactive job
	// control is unavailable; that limitation is reported by Resize().
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Env = env
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("terminal: stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("terminal: stdout pipe: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return fmt.Errorf("terminal: stderr pipe: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("terminal: start shell: %w", err)
	}
	s.proc = cmd
	s.stdin = stdin
	s.procStdout = stdout

	// Forward stderr into the same user-facing output stream as stdout;
	// each reader pushes into the session's output channel independently.
	go func() {
		buf := make([]byte, 4096)
		for {
			n, rerr := stderr.Read(buf)
			if rerr != nil {
				return
			}
			if _, werr := s.Write(buf[:n]); werr != nil {
				return
			}
		}
	}()
	return nil
}

// Get returns an existing session.
func (m *ManagerImpl) Get(id string) (Session, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.sessions[id]
	return s, ok
}

// Close terminates a session.
func (m *ManagerImpl) Close(id string) error {
	m.mu.Lock()
	s, ok := m.sessions[id]
	if ok {
		delete(m.sessions, id)
	}
	m.mu.Unlock()

	if !ok {
		return fmt.Errorf("terminal: %q not found", id)
	}

	return s.Close()
}

// List returns all active sessions.
func (m *ManagerImpl) List() []SessionInfo {
	m.mu.RLock()
	defer m.mu.RUnlock()

	info := make([]SessionInfo, 0, len(m.sessions))
	for _, s := range m.sessions {
		info = append(info, SessionInfo{
			ID:        s.id,
			Command:   s.cmd,
			CreatedAt: s.createdAt.Unix(),
			PID:       s.pid(),
		})
	}
	return info
}

// Attach connects a reader/writer to an existing session: user keystrokes
// flow in through stdin, shell output flows out through stdout.
func (m *ManagerImpl) Attach(ctx context.Context, id string, stdin io.Reader, stdout io.Writer) error {
	m.mu.RLock()
	s, ok := m.sessions[id]
	m.mu.RUnlock()

	if !ok {
		return fmt.Errorf("terminal: %q not found", id)
	}

	go func() {
		defer func() {
			if r := recover(); r != nil {
				slog.Error("[Terminal] Panic in stdin reader", "panic", r)
			}
		}()
		b := make([]byte, 4096)
		for {
			select {
			case <-s.done:
				return
			case <-ctx.Done():
				return
			default:
			}
			n, err := stdin.Read(b)
			if n > 0 {
				// Read will consume this later, after stdin reuses b.
				data := bytes.Clone(b[:n])
				select {
				case s.input <- data:
				case <-s.done:
					return
				case <-ctx.Done():
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()

	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		defer func() {
			if r := recover(); r != nil {
				slog.Error("[Terminal] Panic in stdout writer", "panic", r)
			}
		}()
		for {
			select {
			case data := <-s.output:
				if _, err := stdout.Write(data); err != nil {
					return
				}
			case <-s.done:
				return
			case <-ctx.Done():
				return
			}
		}
	}()

	return nil
}

// termGenerateID returns a cryptographically random hex string for terminal session IDs.
func termGenerateID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}
