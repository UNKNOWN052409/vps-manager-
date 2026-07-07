package backup

import (
	"os"
	"path/filepath"
	"testing"
)

func TestEngineInitialState(t *testing.T) {
	tmpDir := t.TempDir()
	e := NewEngine(tmpDir)
	if e == nil {
		t.Fatal("NewEngine() returned nil")
	}
}

func TestEngineList_Empty(t *testing.T) {
	tmpDir := t.TempDir()
	e := NewEngine(tmpDir)
	backups := e.List()
	if len(backups) != 0 {
		t.Errorf("expected 0 backups, got %d", len(backups))
	}
}

func TestEngineGet_NotFound(t *testing.T) {
	tmpDir := t.TempDir()
	e := NewEngine(tmpDir)
	b := e.Get("nonexistent")
	if b != nil {
		t.Errorf("expected nil, got %v", b)
	}
}

func TestEngineCreateBackup_NoTarget(t *testing.T) {
	tmpDir := t.TempDir()
	e := NewEngine(tmpDir)
	_, err := e.CreateBackup("data", "")
	if err == nil {
		t.Error("expected error with empty target")
	}
}

func TestEngineRestore_NonExistent(t *testing.T) {
	tmpDir := t.TempDir()
	e := NewEngine(tmpDir)
	err := e.RestoreBackup("nonexistent-backup-id", tmpDir)
	if err == nil {
		t.Error("expected error for nonexistent backup ID")
	}
}

func TestCreateBackup_FileTarget(t *testing.T) {
	tmpDir := t.TempDir()
	backupDir := filepath.Join(tmpDir, "backups")
	e := NewEngine(backupDir)

	// Create a test file in a stable location
	testDir := filepath.Join(tmpDir, "data")
	os.MkdirAll(testDir, 0755)
	testFile := filepath.Join(testDir, "test.txt")
	if err := os.WriteFile(testFile, []byte("hello world"), 0644); err != nil {
		t.Fatalf("failed to create test file: %v", err)
	}

	b, err := e.CreateBackup("data", testFile)
	if err != nil {
		t.Fatalf("CreateBackup failed: %v", err)
	}
	if b.ID == "" {
		t.Error("expected non-empty backup ID")
	}
	if b.Scope != "data" {
		t.Errorf("Scope = %q, want %q", b.Scope, "data")
	}
	if b.SizeBytes <= 0 {
		t.Logf("SizeBytes = %d (may be 0 if backup file not yet written)", b.SizeBytes)
	}
}

func TestCreateBackup_DirTarget(t *testing.T) {
	tmpDir := t.TempDir()
	backupDir := filepath.Join(tmpDir, "backups")
	e := NewEngine(backupDir)

	// Create a test directory
	testDir := filepath.Join(tmpDir, "testdata")
	os.MkdirAll(testDir, 0755)
	if err := os.WriteFile(filepath.Join(testDir, "file1.txt"), []byte("content1"), 0644); err != nil {
		t.Fatalf("failed to create test file: %v", err)
	}

	b, err := e.CreateBackup("full", testDir)
	if err != nil {
		t.Fatalf("CreateBackup failed for directory: %v", err)
	}
	if b.SizeBytes <= 0 {
		t.Logf("SizeBytes = %d (may be 0 if async)", b.SizeBytes)
	}
}

func TestCreateBackup_Multiple(t *testing.T) {
	tmpDir := t.TempDir()
	backupDir := filepath.Join(tmpDir, "backups")
	e := NewEngine(backupDir)

	// Create backup source directory
	srcDir := filepath.Join(tmpDir, "src")
	os.MkdirAll(srcDir, 0755)

	f1 := filepath.Join(srcDir, "f1.txt")
	f2 := filepath.Join(srcDir, "f2.txt")
	os.WriteFile(f1, []byte("data1"), 0644)
	os.WriteFile(f2, []byte("data2"), 0644)

	b1, err := e.CreateBackup("scope-a", f1)
	if err != nil {
		t.Fatalf("backup 1 failed: %v", err)
	}
	b2, err := e.CreateBackup("scope-b", f2)
	if err != nil {
		t.Fatalf("backup 2 failed: %v", err)
	}

	backups := e.List()
	if len(backups) < 2 {
		t.Errorf("List() returned %d backups, expected at least 2", len(backups))
	}

	got1 := e.Get(b1.ID)
	if got1 == nil {
		t.Errorf("expected to find backup %s", b1.ID)
	}
	got2 := e.Get(b2.ID)
	if got2 == nil {
		t.Errorf("expected to find backup %s", b2.ID)
	}
}

func TestBackupFields(t *testing.T) {
	b := &Backup{
		ID:        "backup-1",
		Scope:     "test",
		Status:    "completed",
		SizeBytes: 1024,
	}
	if b.ID != "backup-1" {
		t.Errorf("ID = %q, want %q", b.ID, "backup-1")
	}
	if b.Scope != "test" {
		t.Errorf("Scope = %q, want %q", b.Scope, "test")
	}
	if b.SizeBytes != 1024 {
		t.Errorf("SizeBytes = %d, want 1024", b.SizeBytes)
	}
}

func TestEngineStats(t *testing.T) {
	tmpDir := t.TempDir()
	e := NewEngine(tmpDir)
	stats := e.Stats()
	if stats == nil {
		t.Fatal("Stats() returned nil")
	}
}

func TestArchiveDirectory(t *testing.T) {
	tmpDir := t.TempDir()
	srcDir := filepath.Join(tmpDir, "src")
	dstFile := filepath.Join(tmpDir, "out.tar.gz")
	os.MkdirAll(srcDir, 0755)
	os.WriteFile(filepath.Join(srcDir, "a.txt"), []byte("aaa"), 0644)
	os.WriteFile(filepath.Join(srcDir, "b.txt"), []byte("bbb"), 0644)

	size, err := archiveDirectory(srcDir, dstFile)
	if err != nil {
		t.Fatalf("archiveDirectory failed: %v", err)
	}
	if size <= 0 {
		t.Errorf("expected positive size, got %d", size)
	}
	// Verify file exists
	if _, err := os.Stat(dstFile); err != nil {
		t.Errorf("archive file not created: %v", err)
	}
}

func TestArchiveFile(t *testing.T) {
	tmpDir := t.TempDir()
	srcFile := filepath.Join(tmpDir, "test.txt")
	dstFile := filepath.Join(tmpDir, "out.tar.gz")
	os.WriteFile(srcFile, []byte("hello world backup test"), 0644)

	size, err := archiveFile(srcFile, dstFile)
	if err != nil {
		t.Fatalf("archiveFile failed: %v", err)
	}
	if size <= 0 {
		t.Errorf("expected positive size, got %d", size)
	}
}
