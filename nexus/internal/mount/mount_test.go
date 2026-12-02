package mount

import (
	"testing"
)

func TestNewMountManager(t *testing.T) {
	tmpDir := t.TempDir()
	local := NewLocalDirBackend(tmpDir)
	mm := NewMountManager(local)
	if mm == nil {
		t.Fatal("expected non-nil")
	}
}

func TestNewLocalDirBackend(t *testing.T) {
	b := NewLocalDirBackend(t.TempDir())
	if b == nil {
		t.Fatal("expected non-nil")
	}
}

func TestNewFileServer(t *testing.T) {
	local := NewLocalDirBackend(t.TempDir())
	fs := NewFileServer(local, 0, "token")
	if fs == nil {
		t.Fatal("expected non-nil")
	}
}

func TestNewMultiBackend(t *testing.T) {
	local := NewLocalDirBackend(t.TempDir())
	mb := NewMultiBackend([]Backend{local}, []string{"local"})
	if mb == nil {
		t.Fatal("expected non-nil")
	}
}

func TestLocalDirBackendCRUD(t *testing.T) {
	tmpDir := t.TempDir()
	b := NewLocalDirBackend(tmpDir)

	w, err := b.OpenWrite("test.txt")
	if err != nil {
		t.Fatalf("OpenWrite: %v", err)
	}
	if _, err := w.Write([]byte("hello")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("Close writer: %v", err)
	}

	r, err := b.OpenRead("test.txt")
	if err != nil {
		t.Fatalf("OpenRead: %v", err)
	}
	if err := r.Close(); err != nil {
		t.Fatalf("Close reader: %v", err)
	}

	fi, err := b.Stat("test.txt")
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if fi.Name != "test.txt" {
		t.Errorf("Name = %q", fi.Name)
	}

	entries, err := b.List("")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(entries) < 1 {
		t.Error("expected entries")
	}

	err = b.Remove("test.txt")
	if err != nil {
		t.Fatalf("Remove: %v", err)
	}
}

func TestMountTarget(t *testing.T) {
	mt := MountTarget{NodeID: "cell-a", MountPath: "/mnt/data"}
	if mt.NodeID != "cell-a" {
		t.Errorf("NodeID = %q", mt.NodeID)
	}
}
