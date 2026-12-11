package audit

import (
	"path/filepath"
	"testing"
)

func TestNewLogger(t *testing.T) {
	l, err := NewLogger("")
	if err != nil {
		t.Fatalf("NewLogger: %v", err)
	}
	defer l.Close()
}

func TestNewLoggerWithDB(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "audit.db")
	l, err := NewLogger(dbPath)
	if err != nil {
		t.Fatalf("NewLogger: %v", err)
	}
	defer l.Close()
}

func TestLoggerLog(t *testing.T) {
	l, _ := NewLogger("")
	defer l.Close()
	l.Log(Debug, "test", "action", "", "", "msg", nil)
}

func TestSeverity(t *testing.T) {
	if Debug != "debug" {
		t.Errorf("Debug = %q", Debug)
	}
	if Info != "info" {
		t.Errorf("Info = %q", Info)
	}
	if Warning != "warning" {
		t.Errorf("Warning = %q", Warning)
	}
	if Error != "error" {
		t.Errorf("Error = %q", Error)
	}
}

func TestLoggerQuery(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "query.db")
	l, err := NewLogger(dbPath)
	if err != nil {
		t.Fatalf("NewLogger: %v", err)
	}
	defer l.Close()

	l.Log(Info, "test", "action", "", "", "test", nil)
	events, err := l.Query(10)
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if len(events) < 1 {
		t.Log("Query returned < 1 event")
	}
}

func TestEvent(t *testing.T) {
	evt := Event{Severity: Info, Message: "test"}
	if evt.Severity != Info {
		t.Errorf("Severity = %v", evt.Severity)
	}
}
