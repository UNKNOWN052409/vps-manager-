package audit

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestNewLogger(t *testing.T) {
	l := NewLogger(100)
	if l == nil {
		t.Fatal("expected non-nil logger")
	}
	if l.buffer.size != 100 {
		t.Errorf("expected buffer size 100, got %d", l.buffer.size)
	}
}

func TestNewDefaultLogger(t *testing.T) {
	l := NewDefaultLogger()
	if l == nil {
		t.Fatal("expected non-nil logger")
	}
}

func TestLogger_Log(t *testing.T) {
	l := NewLogger(100)
	ctx := context.Background()

	entry := &Entry{
		Category:    CategoryAuth,
		Severity:    SeverityInfo,
		PrincipalID: "user-1",
		Action:      "login",
		Result:      "success",
	}

	l.Log(ctx, entry)

	recent := l.Recent(10)
	if len(recent) != 1 {
		t.Fatalf("expected 1 recent entry, got %d", len(recent))
	}
	if recent[0].Action != "login" {
		t.Errorf("expected action 'login', got %q", recent[0].Action)
	}
	if recent[0].PrincipalID != "user-1" {
		t.Errorf("expected principal 'user-1', got %q", recent[0].PrincipalID)
	}
}

func TestLogger_Logf(t *testing.T) {
	l := NewLogger(50)
	ctx := context.Background()

	l.Logf(ctx, CategoryAuthz, SeverityWarning, "admin",
		"authorize", "exec:bash", "deny", fmt.Errorf("no permission"),
		"reason", "policy deny-all",
		"remote_addr", "10.0.0.1",
	)

	recent := l.Recent(10)
	if len(recent) != 1 {
		t.Fatalf("expected 1 recent entry, got %d", len(recent))
	}
	if recent[0].Category != CategoryAuthz {
		t.Errorf("expected CategoryAuthz, got %v", recent[0].Category)
	}
	if recent[0].Error != "no permission" {
		t.Errorf("expected error 'no permission', got %q", recent[0].Error)
	}
	if recent[0].Metadata == nil {
		t.Fatal("expected metadata")
	}
	if recent[0].Metadata["reason"] != "policy deny-all" {
		t.Errorf("expected reason 'policy deny-all', got %q", recent[0].Metadata["reason"])
	}
}

func TestLogger_MultiSink(t *testing.T) {
	l := NewLogger(100)

	var mu sync.Mutex
	var received []*Entry

	testSink := &testSink{
		writeFn: func(ctx context.Context, e *Entry) error {
			mu.Lock()
			received = append(received, e)
			mu.Unlock()
			return nil
		},
	}

	l.RegisterSink(testSink)

	ctx := context.Background()
	l.Logf(ctx, CategoryAuth, SeverityInfo, "user-1", "logout", "", "success", nil)

	// Give async sink time to write
	time.Sleep(50 * time.Millisecond)

	mu.Lock()
	if len(received) != 1 {
		t.Fatalf("expected 1 sink write, got %d", len(received))
	}
	if received[0].Action != "logout" {
		t.Errorf("expected action 'logout', got %q", received[0].Action)
	}
	mu.Unlock()
}

func TestLogger_RingBuffer(t *testing.T) {
	l := NewLogger(5) // small buffer
	ctx := context.Background()

	for i := 0; i < 10; i++ {
		l.Logf(ctx, CategorySystem, SeverityInfo, "", fmt.Sprintf("event-%d", i), "", "success", nil)
	}

	recent := l.Recent(10)
	if len(recent) > 5 {
		t.Errorf("expected at most 5 entries in ring buffer, got %d", len(recent))
	}
}

func TestRingBuffer(t *testing.T) {
	r := newRingBuffer(3)

	// Add 4 entries (should wrap)
	for i := 0; i < 4; i++ {
		r.add(&Entry{Action: fmt.Sprintf("action-%d", i)})
	}

	recent := r.recent(3)
	if len(recent) != 3 {
		t.Fatalf("expected 3 entries, got %d", len(recent))
	}
	// Oldest should be action-1 (since size=3, we kept the last 3 of 4)
	if recent[0].Action != "action-1" {
		t.Errorf("expected first entry 'action-1', got %q", recent[0].Action)
	}
}

func TestSinkOptionDefaults(t *testing.T) {
	opts := SinkOption{Type: "console"}
	if opts.Type != "console" {
		t.Errorf("expected 'console', got %q", opts.Type)
	}
}

func TestSeverityFromString(t *testing.T) {
	tests := []struct {
		input string
		want  EventSeverity
	}{
		{"info", SeverityInfo},
		{"INFO", SeverityInfo},
		{"warning", SeverityWarning},
		{"warn", SeverityWarning},
		{"error", SeverityError},
		{"critical", SeverityCritical},
		{"unknown", SeverityInfo},
	}
	for _, tt := range tests {
		got := SeverityFromString(tt.input)
		if got != tt.want {
			t.Errorf("SeverityFromString(%q) = %v, want %v", tt.input, got, tt.want)
		}
	}
}

func TestConsoleSink(t *testing.T) {
	var buf strings.Builder
	sink := &ConsoleSink{Writer: &buf}

	err := sink.Write(context.Background(), &Entry{
		Category:    CategoryAuth,
		Severity:    SeverityInfo,
		PrincipalID: "user-1",
		Action:      "login",
		Result:      "success",
	})
	if err != nil {
		t.Fatalf("Write failed: %v", err)
	}

	output := buf.String()
	if !strings.Contains(output, "[AUDIT]") {
		t.Error("expected [AUDIT] prefix")
	}
	if !strings.Contains(output, "login") {
		t.Error("expected 'login' in output")
	}

	err = sink.Close()
	if err != nil {
		t.Errorf("Close failed: %v", err)
	}
}

func TestMultiSink(t *testing.T) {
	var buf1, buf2 strings.Builder
	sink := NewMultiSink(
		&ConsoleSink{Writer: &buf1},
		&ConsoleSink{Writer: &buf2},
	)

	err := sink.Write(context.Background(), &Entry{
		Category: CategorySystem,
		Severity: SeverityInfo,
		Action:   "test",
		Result:   "success",
	})
	if err != nil {
		t.Fatalf("MultiSink Write failed: %v", err)
	}

	if buf1.String() == "" {
		t.Error("expected output in sink 1")
	}
	if buf2.String() == "" {
		t.Error("expected output in sink 2")
	}

	sink.Close()
}

// Helper test sink
type testSink struct {
	writeFn func(ctx context.Context, e *Entry) error
}

func (s *testSink) Write(ctx context.Context, e *Entry) error {
	return s.writeFn(ctx, e)
}

func (s *testSink) Close() error { return nil }
