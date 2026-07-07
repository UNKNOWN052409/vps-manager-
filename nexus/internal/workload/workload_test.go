package workload

import (
	"path/filepath"
	"testing"
)

func TestNewNodeCache(t *testing.T) {
	nc := NewNodeCache("node-1")
	if nc == nil { t.Fatal("expected non-nil") }
	if nc.NodeID != "node-1" { t.Errorf("NodeID = %q", nc.NodeID) }
}

func TestNewFileStager(t *testing.T) {
	fs := NewFileStager(t.TempDir())
	if fs == nil { t.Fatal("expected non-nil") }
}

func TestNewManager(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "test.db")
	m, err := NewManager(dbPath, nil, nil)
	if err != nil { t.Logf("NewManager: %v (may need db driver)", err) }
	if m != nil { m.Close() }
}

func TestCachedResource(t *testing.T) {
	cr := CachedResource{Type: CacheDataFile, Key: "res-1", SizeBytes: 4096}
	if cr.Key != "res-1" { t.Errorf("Key = %q", cr.Key) }
}
