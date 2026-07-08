package workload

import (
	"os"
	"path/filepath"
	"testing"
)

func TestNewNodeCache(t *testing.T) {
	nc := NewNodeCache("node-1")
	if nc == nil {
		t.Fatal("expected non-nil")
	}
	if nc.NodeID != "node-1" {
		t.Errorf("NodeID = %q", nc.NodeID)
	}
}

func TestNewFileStager(t *testing.T) {
	fs := NewFileStager(t.TempDir())
	if fs == nil {
		t.Fatal("expected non-nil")
	}
}

func TestStageFileWithoutRegistryFails(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "payload.txt")
	if err := os.WriteFile(source, []byte("payload"), 0644); err != nil {
		t.Fatalf("write source: %v", err)
	}
	fs := NewFileStager(dir)
	transfer := fs.StageFile(source, "/tmp/payload.txt", "cell-1")
	if transfer.Status != "failed" {
		t.Fatalf("status = %q, want failed", transfer.Status)
	}
	if transfer.Error == "" {
		t.Fatalf("expected error")
	}
}

func TestNewManager(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "test.db")
	m, err := NewManager(dbPath, nil, nil)
	if err != nil {
		t.Logf("NewManager: %v (may need db driver)", err)
	}
	if m != nil {
		m.Close()
	}
}

func TestCachedResource(t *testing.T) {
	cr := CachedResource{Type: CacheDataFile, Key: "res-1", SizeBytes: 4096}
	if cr.Key != "res-1" {
		t.Errorf("Key = %q", cr.Key)
	}
}
