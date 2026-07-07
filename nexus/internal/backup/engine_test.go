package backup

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// waitForBackup polls until the backup reaches a terminal state.
func waitForBackup(e *Engine, id string) *Backup {
	for i := 0; i < 50; i++ {
		bp := e.Get(id)
		if bp != nil && (bp.Status == "completed" || bp.Status == "failed") {
			return bp
		}
		time.Sleep(10 * time.Millisecond)
	}
	return nil
}

func TestNewEngine(t *testing.T) {
	e := NewEngine("")
	if e == nil {
		t.Fatal("NewEngine returned nil")
	}
	if !strings.Contains(e.baseDir, "fabric-backups") {
		t.Fatalf("expected fabric-backups in baseDir, got %s", e.baseDir)
	}
}

func TestNewEngine_CustomBaseDir(t *testing.T) {
	dir := t.TempDir()
	e := NewEngine(dir)
	if e.baseDir != dir {
		t.Fatalf("expected baseDir %s, got %s", dir, e.baseDir)
	}
}

func TestEngine_CreateBackup_File(t *testing.T) {
	e := NewEngine(t.TempDir())
	srcDir := t.TempDir()
	srcFile := filepath.Join(srcDir, "test.txt")
	if err := os.WriteFile(srcFile, []byte("hello world backup test"), 0644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	b, err := e.CreateBackup("workload", srcFile)
	if err != nil {
		t.Fatalf("CreateBackup: %v", err)
	}

	bp := waitForBackup(e, b.ID)
	if bp == nil {
		t.Fatal("backup did not complete within timeout")
	}
	if bp.Status != "completed" {
		t.Fatalf("expected completed status, got %s: %s", bp.Status, bp.Error)
	}
	if bp.SizeBytes <= 0 {
		t.Fatal("expected positive size")
	}
	if bp.OutputPath == "" {
		t.Fatal("expected non-empty output path")
	}
	if _, err := os.Stat(bp.OutputPath); os.IsNotExist(err) {
		t.Fatal("backup file does not exist on disk")
	}
}

func TestEngine_CreateBackup_Directory(t *testing.T) {
	e := NewEngine(t.TempDir())
	srcDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(srcDir, "a.txt"), []byte("file a"), 0644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	subDir := filepath.Join(srcDir, "sub")
	if err := os.Mkdir(subDir, 0755); err != nil {
		t.Fatalf("Mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(subDir, "b.txt"), []byte("file b"), 0644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	b, err := e.CreateBackup("cell", srcDir)
	if err != nil {
		t.Fatalf("CreateBackup: %v", err)
	}

	bp := waitForBackup(e, b.ID)
	if bp == nil {
		t.Fatal("backup did not complete within timeout")
	}
	if bp.Status != "completed" {
		t.Fatalf("expected completed status, got %s: %s", bp.Status, bp.Error)
	}
	if bp.SizeBytes <= 0 {
		t.Fatal("expected positive size")
	}
}

func TestEngine_CreateBackup_NonExistent(t *testing.T) {
	e := NewEngine(t.TempDir())
	_, err := e.CreateBackup("workload", "/nonexistent/path/xyz123")
	if err == nil {
		t.Fatal("expected error for non-existent path")
	}
}

func TestEngine_Get(t *testing.T) {
	e := NewEngine(t.TempDir())
	srcFile := filepath.Join(t.TempDir(), "get_test.txt")
	if err := os.WriteFile(srcFile, []byte("test"), 0644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	b, err := e.CreateBackup("workload", srcFile)
	if err != nil {
		t.Fatalf("CreateBackup: %v", err)
	}
	_ = waitForBackup(e, b.ID)

	got := e.Get(b.ID)
	if got == nil {
		t.Fatal("Get returned nil")
	}
	if got.ID != b.ID {
		t.Fatalf("expected ID %s, got %s", b.ID, got.ID)
	}
	if e.Get("nonexistent") != nil {
		t.Fatal("expected nil for nonexistent backup")
	}
}

func TestEngine_List(t *testing.T) {
	e := NewEngine(t.TempDir())
	srcFile := filepath.Join(t.TempDir(), "list_test.txt")
	if err := os.WriteFile(srcFile, []byte("test"), 0644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	if _, err := e.CreateBackup("workload", srcFile); err != nil {
		t.Fatalf("CreateBackup: %v", err)
	}
	b2, err := e.CreateBackup("cell", srcFile)
	if err != nil {
		t.Fatalf("CreateBackup: %v", err)
	}
	_ = waitForBackup(e, b2.ID)

	time.Sleep(50 * time.Millisecond)
	backups := e.List()
	if len(backups) < 2 {
		t.Fatalf("expected >=2 backups, got %d", len(backups))
	}
}

func TestEngine_RestoreBackup(t *testing.T) {
	e := NewEngine(t.TempDir())
	srcDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(srcDir, "original.txt"), []byte("original content"), 0644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	b, err := e.CreateBackup("workload", srcDir)
	if err != nil {
		t.Fatalf("CreateBackup: %v", err)
	}
	bp := waitForBackup(e, b.ID)
	if bp == nil || bp.Status != "completed" {
		t.Fatalf("backup failed: status=%s err=%s", bp.Status, bp.Error)
	}

	restoreDir := t.TempDir()
	if err := e.RestoreBackup(b.ID, restoreDir); err != nil {
		t.Fatalf("RestoreBackup: %v", err)
	}

	data, err := os.ReadFile(filepath.Join(restoreDir, "original.txt"))
	if err != nil {
		t.Fatalf("ReadFile restored: %v", err)
	}
	if string(data) != "original content" {
		t.Fatalf("expected 'original content', got '%s'", string(data))
	}
}

func TestEngine_RestoreBackup_NonexistentID(t *testing.T) {
	e := NewEngine(t.TempDir())
	err := e.RestoreBackup("nonexistent-id", t.TempDir())
	if err == nil {
		t.Fatal("expected error for non-existent backup ID")
	}
}

func TestEngine_Stats(t *testing.T) {
	e := NewEngine(t.TempDir())
	srcFile := filepath.Join(t.TempDir(), "stats_test.txt")
	if err := os.WriteFile(srcFile, []byte("test"), 0644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	b, err := e.CreateBackup("workload", srcFile)
	if err != nil {
		t.Fatalf("CreateBackup: %v", err)
	}
	_ = waitForBackup(e, b.ID)

	stats := e.Stats()
	if stats["total_backups"] != 1 {
		t.Fatalf("expected 1 total backup, got %v", stats["total_backups"])
	}
}

func TestEngine_Concurrency(t *testing.T) {
	e := NewEngine(t.TempDir())
	srcFile := filepath.Join(t.TempDir(), "concurrent.txt")
	if err := os.WriteFile(srcFile, []byte("concurrent backup test"), 0644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	done := make(chan bool, 3)
	for i := 0; i < 3; i++ {
		go func() {
			b, err := e.CreateBackup("workload", srcFile)
			if err == nil {
				_ = waitForBackup(e, b.ID)
			}
			done <- true
		}()
	}
	for i := 0; i < 3; i++ {
		<-done
	}
}
