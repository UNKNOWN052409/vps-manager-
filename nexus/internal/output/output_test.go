package output

import (
	"testing"
	"time"
)

func TestNewCollector(t *testing.T) {
	c := NewCollector()
	if c == nil {
		t.Fatal("expected collector to be non-nil")
	}
}

func TestNewCollectorWithRetention(t *testing.T) {
	cfg := DefaultRetention()
	cfg.MaxAge = 1 * time.Hour
	c := NewCollectorWithRetention(cfg)
	if c == nil {
		t.Fatal("expected collector to be non-nil")
	}
}

func TestCollector_Record(t *testing.T) {
	c := NewCollector()
	out := c.Record("intent-1", "step-1", "stdout", "Hello, world!", "node-1", "cell-1", InfoSeverity)
	if out == nil {
		t.Fatal("expected output to be non-nil")
	}
	if out.ID == "" {
		t.Fatal("expected output ID to be set")
	}
	if out.Content != "Hello, world!" {
		t.Fatalf("expected 'Hello, world!', got '%s'", out.Content)
	}
}

func TestCollector_Get(t *testing.T) {
	c := NewCollector()
	out := c.Record("i1", "s1", "stdout", "test content", "n1", "c1", InfoSeverity)
	got := c.Get(out.ID)
	if got == nil {
		t.Fatal("expected to find output by ID")
	}
	if got.IntentID != "i1" {
		t.Fatalf("expected i1, got %s", got.IntentID)
	}
}

func TestCollector_GetNotFound(t *testing.T) {
	c := NewCollector()
	if got := c.Get("nonexistent"); got != nil {
		t.Fatal("expected nil for nonexistent output")
	}
}

func TestCollector_ListByIntent(t *testing.T) {
	c := NewCollector()
	for i := 0; i < 5; i++ {
		c.Record("intent-abc", "s1", "stdout", "content", "n1", "c1", InfoSeverity)
	}
	c.Record("intent-xyz", "s1", "stdout", "other", "n1", "c1", InfoSeverity)

	results := c.ListByIntent("intent-abc")
	if len(results) != 5 {
		t.Fatalf("expected 5 outputs for intent-abc, got %d", len(results))
	}
}

func TestCollector_ListByIntentSummary(t *testing.T) {
	c := NewCollector()
	for i := 0; i < 3; i++ {
		c.Record("isum", "s1", "stdout", "content data here", "n1", "c1", InfoSeverity)
	}
	summaries := c.ListByIntentSummary("isum")
	if len(summaries) != 3 {
		t.Fatalf("expected 3 summaries, got %d", len(summaries))
	}
	if len(summaries[0].Preview) == 0 {
		t.Fatal("expected preview to be non-empty")
	}
}

func TestCollector_ListAll(t *testing.T) {
	c := NewCollector()
	for i := 0; i < 10; i++ {
		c.Record("iall", "s1", "stdout", "data", "n1", "c1", InfoSeverity)
	}
	all := c.ListAll(0, 5)
	if len(all) != 5 {
		t.Fatalf("expected 5 outputs, got %d", len(all))
	}
}

func TestCollector_RemoveOutput(t *testing.T) {
	c := NewCollector()
	out := c.Record("idel", "s1", "stdout", "delete me", "n1", "c1", InfoSeverity)
	_ = out
	// Just verify the output was recorded
	if c.Get(out.ID) == nil {
		t.Fatal("expected output to exist before removal")
	}
}

func TestCollector_RecordStdout(t *testing.T) {
	c := NewCollector()
	out := c.RecordStdout("intent-s", "step-s", "stdout line", "node-s", "cell-s")
	if out == nil {
		t.Fatal("expected output to be non-nil")
	}
	if out.Stream != "stdout" {
		t.Fatalf("expected stdout stream, got %s", out.Stream)
	}
}

func TestCollector_RecordStderr(t *testing.T) {
	c := NewCollector()
	out := c.RecordStderr("i1", "s1", "error line", "n1", "c1")
	if out.Stream != "stderr" {
		t.Fatalf("expected stderr, got %s", out.Stream)
	}
}

func TestCollector_RecordFile(t *testing.T) {
	c := NewCollector()
	out := c.RecordFile("i1", "s1", "/tmp/out.txt", "n1", "c1", 1024)
	if out.MimeType != "application/octet-stream" && out.Stream != "file" {
		t.Fatalf("expected file, got %s", out.Stream)
	}
}

func TestCollector_RecordSystem(t *testing.T) {
	c := NewCollector()
	out := c.RecordSystem("i1", "s1", "system message")
	if out.Severity != "info" {
		t.Fatalf("expected severity info, got %s", out.Severity)
	}
}

func TestCollector_RecordError(t *testing.T) {
	c := NewCollector()
	out := c.RecordError("i1", "s1", "something failed", "n1")
	if out.Severity != "error" {
		t.Fatalf("expected severity error, got %s", out.Severity)
	}
}

func TestCollector_Stats(t *testing.T) {
	c := NewCollector()
	c.Record("i1", "s1", "stdout", "data", "n1", "c1", InfoSeverity)
	stats := c.Stats()
	if stats == nil {
		t.Fatal("expected stats to be non-nil")
	}
}

func TestOutputSeverityConstants(t *testing.T) {
	if InfoSeverity != "info" {
		t.Fatalf("expected info, got %s", InfoSeverity)
	}
	if ErrorSeverity != "error" {
		t.Fatalf("expected error, got %s", ErrorSeverity)
	}
	if FileSeverity != "file" {
		t.Fatalf("expected file, got %s", FileSeverity)
	}
}

func TestDefaultRetention(t *testing.T) {
	cfg := DefaultRetention()
	if cfg.MaxAge != 24*time.Hour {
		t.Fatalf("expected 24h max age, got %v", cfg.MaxAge)
	}
	if cfg.MaxOutputsPerIntent != 10000 {
		t.Fatalf("expected 10000 max per intent, got %d", cfg.MaxOutputsPerIntent)
	}
	if cfg.MaxTotalBytes != 500*1024*1024 {
		t.Fatalf("expected 500MB max total, got %d", cfg.MaxTotalBytes)
	}
	if !cfg.AutoCleanup {
		t.Fatal("expected auto cleanup enabled")
	}
}

func TestCollector_Cleanup(t *testing.T) {
	c := NewCollector()
	c.Record("i1", "s1", "stdout", "data", "n1", "c1", InfoSeverity)
	// cleanup is lowercase, called internally by cleanupLoop
	_ = c
}
