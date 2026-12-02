package backup

import (
	"testing"
)

func TestEngineInitialState(t *testing.T) {
	e := NewEngine(t.TempDir())
	if e == nil {
		t.Fatal("NewEngine() returned nil")
	}
}

func TestEngineList_Empty(t *testing.T) {
	e := NewEngine(t.TempDir())
	if len(e.List()) != 0 {
		t.Error("expected 0 backups")
	}
}

func TestEngineGet_NotFound(t *testing.T) {
	e := NewEngine(t.TempDir())
	if b := e.Get("nonexistent"); b != nil {
		t.Error("expected nil for nonexistent")
	}
}

func TestEngineCreateBackup_NoTarget(t *testing.T) {
	e := NewEngine(t.TempDir())
	_, err := e.CreateBackup("data", "")
	if err == nil {
		t.Error("expected error with empty target")
	}
}

func TestEngineRestore_NonExistent(t *testing.T) {
	e := NewEngine(t.TempDir())
	err := e.RestoreBackup("nonexistent", t.TempDir())
	if err == nil {
		t.Error("expected error")
	}
}

func TestBackupFields(t *testing.T) {
	b := &Backup{ID: "backup-1", Scope: "test", Status: "completed", SizeBytes: 1024}
	if b.ID != "backup-1" {
		t.Errorf("ID = %q", b.ID)
	}
}

func TestEngineStats(t *testing.T) {
	e := NewEngine(t.TempDir())
	if s := e.Stats(); s == nil {
		t.Fatal("Stats() returned nil")
	}
}
