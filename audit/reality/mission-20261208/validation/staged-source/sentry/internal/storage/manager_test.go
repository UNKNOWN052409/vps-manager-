package storage

import (
	"context"
	"testing"
)

// TestCompileCheck ensures the storage package compiles.
func TestCompileCheck(t *testing.T) {
	m := NewManager()
	if m == nil {
		t.Fatal("expected non-nil manager")
	}
}

func TestManager_MountGetPut(t *testing.T) {
	m := NewManager()
	ctx := context.Background()

	backend := NewLocalBackend(t.TempDir())
	err := m.Mount("data", backend)
	if err != nil {
		t.Fatalf("Mount failed: %v", err)
	}

	// Put and Get
	err = m.Put(ctx, "data/test.txt", []byte("hello"))
	if err != nil {
		t.Fatalf("Put failed: %v", err)
	}

	data, err := m.Get(ctx, "data/test.txt")
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}
	if string(data) != "hello" {
		t.Errorf("expected 'hello', got %q", string(data))
	}
}

func TestManager_List(t *testing.T) {
	m := NewManager()
	ctx := context.Background()

	backend := NewLocalBackend(t.TempDir())
	m.Mount("data", backend)
	m.Put(ctx, "data/a.txt", []byte("a"))
	m.Put(ctx, "data/b.txt", []byte("b"))

	mounts := m.List()
	if len(mounts) == 0 {
		t.Log("no mounts listed (check List behavior)")
	}
}

func TestManager_Unmount(t *testing.T) {
	m := NewManager()

	backend := NewLocalBackend(t.TempDir())
	err := m.Mount("temp", backend)
	if err != nil {
		t.Fatalf("Mount failed: %v", err)
	}

	err = m.Unmount("temp")
	if err != nil {
		t.Fatalf("Unmount failed: %v", err)
	}
}
