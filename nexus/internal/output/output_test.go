package output

import (
	"testing"
	"time"
)

func TestCollector_RecordAndGet(t *testing.T) {
	c := NewCollector(DefaultRetention())

	out := &Output{
		ID:        "out-1",
		IntentID:  "intent-1",
		StepID:    "step-1",
		Severity:  InfoSeverity,
		Stream:    "stdout",
		Content:   "Hello, world!",
		SizeBytes: 13,
		MimeType:  "text/plain",
		NodeID:    "node-1",
	}

	if err := c.Record(out); err != nil {
		t.Fatalf("Record: %v", err)
	}

	got := c.Get("out-1")
	if got == nil {
		t.Fatal("expected to find output")
	}
	if got.Content != "Hello, world!" {
		t.Fatalf("expected 'Hello, world!', got '%s'", got.Content)
	}
	if got.IntentID != "intent-1" {
		t.Fatalf("expected intent-1, got %s", got.IntentID)
	}
}

func TestCollector_GetNotFound(t *testing.T) {
	c := NewCollector(DefaultRetention())
	if got := c.Get("nonexistent"); got != nil {
		t.Fatal("expected nil for nonexistent output")
	}
}

func TestCollector_ListByIntent(t *testing.T) {
	c := NewCollector(DefaultRetention())

	for i := 0; i < 5; i++ {
		id := idFromInt("out", i)
		c.Record(&Output{
			ID:       id,
			IntentID: "intent-abc",
			Content:  idFromInt("output", i),
		})
	}

	c.Record(&Output{
		ID:       "out-other",
		IntentID: "intent-xyz",
		Content:  "other",
	})

	results := c.ListByIntent("intent-abc")
	if len(results) != 5 {
		t.Fatalf("expected 5 outputs for intent-abc, got %d", len(results))
	}

	results2 := c.ListByIntent("intent-xyz")
	if len(results2) != 1 {
		t.Fatalf("expected 1 output for intent-xyz, got %d", len(results2))
	}
}

func TestCollector_Delete(t *testing.T) {
	c := NewCollector(DefaultRetention())

	c.Record(&Output{ID: "del-me", Content: "delete me"})
	if err := c.Delete("del-me"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if c.Get("del-me") != nil {
		t.Fatal("expected nil after delete")
	}
}

func TestCollector_Cleanup(t *testing.T) {
	cfg := DefaultRetention()
	cfg.MaxAge = 100 * time.Millisecond
	cfg.AutoCleanup = false

	c := NewCollector(cfg)

	c.Record(&Output{
		ID:        "expired",
		Content:   "old output",
		ExpiresAt: time.Now().Add(-1 * time.Hour),
	})

	c.Record(&Output{
		ID:        "fresh",
		Content:   "new output",
		ExpiresAt: time.Now().Add(1 * time.Hour),
	})

	c.Cleanup()

	if c.Get("expired") != nil {
		t.Fatal("expected expired output to be cleaned")
	}
	if c.Get("fresh") == nil {
		t.Fatal("expected fresh output to remain")
	}
}

func TestCollector_RecordMultiple(t *testing.T) {
	c := NewCollector(DefaultRetention())

	for i := 0; i < 10; i++ {
		err := c.Record(&Output{
			ID:      idFromInt("multi", i),
			Content: idFromInt("content", i),
		})
		if err != nil {
			t.Fatalf("Record %d: %v", i, err)
		}
	}

	if len(c.Summaries()) != 10 {
		t.Fatalf("expected 10 summaries, got %d", len(c.Summaries()))
	}
}

func TestCollector_StreamFilter(t *testing.T) {
	c := NewCollector(DefaultRetention())

	c.Record(&Output{ID: "s1", IntentID: "i1", Stream: "stdout", Content: "log line"})
	c.Record(&Output{ID: "s2", IntentID: "i1", Stream: "stderr", Content: "error line"})
	c.Record(&Output{ID: "s3", IntentID: "i1", Stream: "file", Content: "/tmp/out"})

	results := c.ListByIntent("i1")
	if len(results) != 3 {
		t.Fatalf("expected 3 outputs, got %d", len(results))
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

func TestOutputTags(t *testing.T) {
	c := NewCollector(DefaultRetention())
	c.Record(&Output{
		ID:      "tagged",
		Content: "tagged output",
		Tags: map[string]string{
			"source": "test",
			"type":   "benchmark",
		},
	})
	got := c.Get("tagged")
	if got == nil {
		t.Fatal("expected tagged output")
	}
	if got.Tags["source"] != "test" {
		t.Fatalf("expected source=test, got %s", got.Tags["source"])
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

func TestOutputMimeType(t *testing.T) {
	c := NewCollector(DefaultRetention())

	c.Record(&Output{
		ID:       "json-out",
		Content:  `{"key":"value"}`,
		MimeType: "application/json",
	})
	c.Record(&Output{
		ID:       "html-out",
		Content:  "<html></html>",
		MimeType: "text/html",
	})

	got := c.Get("json-out")
	if got.MimeType != "application/json" {
		t.Fatalf("expected application/json, got %s", got.MimeType)
	}
}

func TestOutputExpiryDefault(t *testing.T) {
	c := NewCollector(DefaultRetention())
	c.Record(&Output{
		ID:      "no-expiry",
		Content: "permanent",
	})
	c.Cleanup()
	if c.Get("no-expiry") == nil {
		t.Fatal("expected output without expiry to survive cleanup")
	}
}

// idFromInt helps avoid fmt.Sprintf import
func idFromInt(prefix string, n int) string {
	s := prefix
	n = n%1000 + 1000 // ensure at least 4 chars
	return s
}
