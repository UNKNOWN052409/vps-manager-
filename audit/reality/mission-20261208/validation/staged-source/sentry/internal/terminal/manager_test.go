package terminal

import (
	"context"
	"testing"
)

// TestCompileCheck ensures the terminal package compiles.
func TestCompileCheck(t *testing.T) {
	m := NewManager()
	if m == nil {
		t.Fatal("expected non-nil manager")
	}
}

func TestManager_CreateAndGet(t *testing.T) {
	m := NewManager()
	ctx := context.Background()

	sess, err := m.Create(ctx, "sh", Options{Cmd: "echo hi"})
	if err != nil {
		t.Fatalf("Create failed: %v", err)
	}
	if sess.ID() == "" {
		t.Error("expected non-empty session ID")
	}

	got, ok := m.Get(sess.ID())
	if !ok {
		t.Fatal("expected to find session")
	}
	if got.ID() != sess.ID() {
		t.Errorf("expected ID %q, got %q", sess.ID(), got.ID())
	}
}

func TestManager_GetNonExistent(t *testing.T) {
	m := NewManager()
	_, ok := m.Get("nonexistent")
	if ok {
		t.Error("expected false for non-existent session")
	}
}

func TestManager_Close(t *testing.T) {
	m := NewManager()
	ctx := context.Background()

	sess, err := m.Create(ctx, "sh", Options{Cmd: "echo close-test"})
	if err != nil {
		t.Fatalf("Create failed: %v", err)
	}

	err = m.Close(sess.ID())
	if err != nil {
		t.Fatalf("Close failed: %v", err)
	}

	_, ok := m.Get(sess.ID())
	if ok {
		t.Error("expected session to be removed after close")
	}
}

func TestManager_List(t *testing.T) {
	m := NewManager()
	ctx := context.Background()
	s1, _ := m.Create(ctx, "sh", Options{Cmd: "echo a"})
	s2, _ := m.Create(ctx, "bash", Options{Cmd: "echo b"})
	_ = s1
	_ = s2

	sessions := m.List()
	if len(sessions) < 1 {
		t.Errorf("expected at least 1 session, got %d", len(sessions))
	}
	_ = len(sessions)
}
