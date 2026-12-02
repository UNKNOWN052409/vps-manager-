package filesystem

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// TestCompileCheck ensures the filesystem package compiles.
func TestCompileCheck(t *testing.T) {
	s := NewService("")
	if s == nil {
		t.Fatal("expected non-nil service")
	}
}

func TestService_Operations(t *testing.T) {
	dir := t.TempDir()
	s := NewService(dir)
	ctx := context.Background()

	// Write file
	path := filepath.Join(dir, "test.txt")
	wr, err := s.Write(ctx, path, []byte("hello world"), WriteOptions{})
	if err != nil {
		t.Fatalf("Write failed: %v", err)
	}
	if wr == nil || wr.BytesWritten != 11 {
		t.Errorf("expected 11 bytes written, got %v", wr)
	}

	// Read file
	f, err := s.Read(ctx, path, ReadOptions{})
	if err != nil {
		t.Fatalf("Read failed: %v", err)
	}
	if string(f.Data) != "hello world" {
		t.Errorf("expected 'hello world', got %q", string(f.Data))
	}

	// Stat file
	stat, err := s.Stat(ctx, path)
	if err != nil {
		t.Fatalf("Stat failed: %v", err)
	}
	if stat.Size != 11 {
		t.Errorf("expected size 11, got %d", stat.Size)
	}

	// Delete file
	err = s.Delete(ctx, path)
	if err != nil {
		t.Fatalf("Delete failed: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Error("expected file to be deleted")
	}
}

func TestService_Mkdir(t *testing.T) {
	dir := t.TempDir()
	s := NewService(dir)
	ctx := context.Background()

	newDir := filepath.Join(dir, "a", "b", "c")
	err := s.Mkdir(ctx, newDir, MkdirOptions{Mode: 0755, All: true})
	if err != nil {
		t.Fatalf("Mkdir failed: %v", err)
	}
	if _, err := os.Stat(newDir); os.IsNotExist(err) {
		t.Error("expected directory to exist")
	}
}

func TestService_List(t *testing.T) {
	dir := t.TempDir()
	s := NewService(dir)
	ctx := context.Background()

	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("a"), 0644)
	os.WriteFile(filepath.Join(dir, "b.txt"), []byte("b"), 0644)

	files, err := s.List(ctx, dir)
	if err != nil {
		t.Fatalf("List failed: %v", err)
	}
	if len(files) != 2 {
		t.Errorf("expected 2 files, got %d", len(files))
	}
}

func TestService_Exists(t *testing.T) {
	dir := t.TempDir()
	s := NewService(dir)
	ctx := context.Background()

	exists, err := s.Exists(ctx, filepath.Join(dir, "nonexistent.txt"))
	if err != nil {
		t.Fatalf("Exists failed: %v", err)
	}
	if exists {
		t.Error("expected non-existent file to return false")
	}
}
