//go:build linux

package terminal

import (
	"bytes"
	"context"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestManager_RealPTYEcho drives a real shell through a real pty: run a
// command, read its output back through the session, and confirm the
// process is actually alive behind the session.
func TestManager_RealPTYEcho(t *testing.T) {
	m := NewManager()

	s, err := m.Create(context.Background(), "/bin/sh", Options{
		Shell: "/bin/sh",
		Cmd:   "echo terminal-$((40+2)); sleep 5",
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	defer m.Close(s.ID())

	out := ptyOutputCapture{ready: make(chan struct{})}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := m.Attach(ctx, s.ID(), strings.NewReader(""), &out); err != nil {
		t.Fatalf("Attach: %v", err)
	}

	select {
	case <-out.ready:
	case <-ctx.Done():
		t.Fatalf("pty output did not contain command result; got %q", out.String())
	}

	// SessionInfo must carry the real shell pid.
	var found bool
	for _, si := range m.List() {
		if si.ID == s.ID() {
			if si.PID <= 0 {
				t.Fatalf("session PID not populated: %+v", si)
			}
			found = true
		}
	}
	if !found {
		t.Fatal("session missing from List()")
	}
}

// TestManager_ResizeRealPTY verifies TIOCSWINSZ against a live pty.
func TestManager_ResizeRealPTY(t *testing.T) {
	m := NewManager()
	s, err := m.Create(context.Background(), "/bin/sh", Options{Cmd: "sleep 5"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	defer m.Close(s.ID())

	if err := s.Resize(120, 40); err != nil {
		t.Fatalf("Resize: %v", err)
	}
}

// ptyOutputCapture is shared with Attach's asynchronous output pump.
type ptyOutputCapture struct {
	mu    sync.Mutex
	buf   bytes.Buffer
	ready chan struct{}
	seen  bool
}

func (o *ptyOutputCapture) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	n, err := o.buf.Write(p)
	if !o.seen && strings.Contains(o.buf.String(), "terminal-42") {
		o.seen = true
		close(o.ready)
	}
	return n, err
}

func (o *ptyOutputCapture) String() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.buf.String()
}
