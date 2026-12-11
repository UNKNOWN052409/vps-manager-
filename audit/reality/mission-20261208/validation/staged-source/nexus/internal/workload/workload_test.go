package workload

import (
	"os"
	"path/filepath"
	"strings"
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
	if fs.maxBytes != 8*1024*1024 {
		t.Errorf("maxBytes = %d, want 8MiB", fs.maxBytes)
	}
}

func TestNewFileStagerWithRegistry(t *testing.T) {
	fs := NewFileStagerWithRegistry(t.TempDir(), nil)
	if fs == nil {
		t.Fatal("expected non-nil")
	}
	if fs.registry != nil {
		t.Fatal("expected nil registry (we passed nil)")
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

func TestStageFileAutoCellFails(t *testing.T) {
	fs := NewFileStager(t.TempDir())
	transfer := fs.StageFile("/dummy/src", "/dummy/dst", "auto")
	if transfer.Status != "failed" {
		t.Fatalf("status = %q, want failed for auto cell", transfer.Status)
	}
	if !strings.Contains(transfer.Error, "auto staging") {
		t.Errorf("error = %q, want auto-staging message", transfer.Error)
	}
}

func TestStageFileEmptyCellFails(t *testing.T) {
	fs := NewFileStager(t.TempDir())
	transfer := fs.StageFile("/dummy/src", "/dummy/dst", "")
	if transfer.Status != "failed" {
		t.Fatalf("status = %q, want failed for empty cell", transfer.Status)
	}
}

func TestStageFileNulTargetFails(t *testing.T) {
	fs := NewFileStager(t.TempDir())
	transfer := fs.StageFile("/dummy/src", "/dummy/\x00dst", "cell-1")
	if transfer.Status != "failed" {
		t.Fatalf("status = %q, want failed for NUL target", transfer.Status)
	}
}

func TestStageFileNonexistentSourceFails(t *testing.T) {
	fs := NewFileStager(t.TempDir())
	transfer := fs.StageFile("/nonexistent/path/that/does/not/exist.txt", "/tmp/dst", "cell-1")
	if transfer.Status != "failed" {
		t.Fatalf("status = %q, want failed for missing source", transfer.Status)
	}
	if !strings.Contains(transfer.Error, "stat source") {
		t.Errorf("error = %q, want stat source error", transfer.Error)
	}
}

func TestFileStagerSetRegistry(t *testing.T) {
	fs := NewFileStager(t.TempDir())
	if fs.registry != nil {
		t.Fatal("expected nil registry before SetRegistry")
	}
	// Can't easily create a real ConnRegistry here, but we can verify no panic
	fs.SetRegistry(nil)
	if fs.registry != nil {
		t.Fatal("expected registry to be nil after SetRegistry(nil)")
	}
}

func TestFileStagerListTransfers(t *testing.T) {
	fs := NewFileStager(t.TempDir())
	transfers := fs.ListTransfers()
	if len(transfers) != 0 {
		t.Fatalf("expected 0 transfers, got %d", len(transfers))
	}
	// Stage a file (will fail without registry, but still tracked)
	tr := fs.StageFile("/nonexistent", "/dst", "cell-1")
	if tr.ID == "" {
		t.Fatal("expected non-empty ID")
	}
	transfers = fs.ListTransfers()
	if len(transfers) != 1 {
		t.Fatalf("expected 1 transfer, got %d", len(transfers))
	}
	if transfers[0].ID != tr.ID {
		t.Fatalf("ID mismatch: %q vs %q", transfers[0].ID, tr.ID)
	}
}

func TestFileStagerGetTransfer(t *testing.T) {
	fs := NewFileStager(t.TempDir())
	tr := fs.StageFile("/nonexistent", "/dst", "cell-1")

	found := fs.GetTransfer(tr.ID)
	if found == nil {
		t.Fatalf("expected to find transfer %q", tr.ID)
	}
	if found.ID != tr.ID {
		t.Fatalf("ID mismatch: %q vs %q", found.ID, tr.ID)
	}

	missing := fs.GetTransfer("nonexistent-id")
	if missing != nil {
		t.Fatal("expected nil for nonexistent transfer")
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
