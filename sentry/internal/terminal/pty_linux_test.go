//go:build linux

package terminal

import (
	"bytes"
	"context"
	"strings"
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

	var out bytes.Buffer
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := m.Attach(ctx, s.ID(), strings.NewReader(""), &out); err != nil {
		t.Fatalf("Attach: %v", err)
	}

	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(out.String(), "terminal-42") {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !strings.Contains(out.String(), "terminal-42") {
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
