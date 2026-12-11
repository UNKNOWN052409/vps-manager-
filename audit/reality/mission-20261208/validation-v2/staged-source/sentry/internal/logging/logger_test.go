package logging

import (
	"bytes"
	"strings"
	"testing"
)

// TestCompileCheck ensures the logging package compiles.
func TestCompileCheck(t *testing.T) {
	l := NewLogger(&Config{
		Level:  LevelInfo,
		Format: FormatText,
		Output: &bytes.Buffer{},
	})
	if l == nil {
		t.Fatal("expected non-nil logger")
	}
}

func TestLogger_Info(t *testing.T) {
	var buf bytes.Buffer
	l := NewLogger(&Config{
		Level:  LevelInfo,
		Format: FormatText,
		Output: &buf,
	})

	l.Info("hello world")
	output := buf.String()
	if !strings.Contains(output, "hello world") {
		t.Errorf("expected 'hello world' in output, got %q", output)
	}
}

func TestLogger_Debug(t *testing.T) {
	var buf bytes.Buffer
	l := NewLogger(&Config{
		Level:  LevelDebug,
		Format: FormatText,
		Output: &buf,
	})

	l.Debug("debug message")
	output := buf.String()
	if !strings.Contains(output, "debug message") {
		t.Errorf("expected 'debug message' in output, got %q", output)
	}
}

func TestLogger_DebugSuppressed(t *testing.T) {
	var buf bytes.Buffer
	l := NewLogger(&Config{
		Level:  LevelInfo,
		Format: FormatText,
		Output: &buf,
	})

	l.Debug("should not appear")
	if buf.Len() > 0 {
		t.Error("expected no output for debug message at info level")
	}
}

func TestLogger_Warn(t *testing.T) {
	var buf bytes.Buffer
	l := NewLogger(&Config{
		Level:  LevelWarn,
		Format: FormatText,
		Output: &buf,
	})

	l.Warn("warning!")
	output := buf.String()
	if !strings.Contains(output, "warning!") {
		t.Errorf("expected 'warning!' in output, got %q", output)
	}
}

func TestLogger_Error(t *testing.T) {
	var buf bytes.Buffer
	l := NewLogger(&Config{
		Level:  LevelError,
		Format: FormatText,
		Output: &buf,
	})

	l.Error("error!")
	output := buf.String()
	if !strings.Contains(output, "error!") {
		t.Errorf("expected 'error!' in output, got %q", output)
	}
}

func TestLevelFromString(t *testing.T) {
	tests := []struct {
		input string
		want  Level
	}{
		{"debug", LevelDebug},
		{"info", LevelInfo},
		{"warn", LevelWarn},
		{"error", LevelError},
		{"INFO", LevelInfo},
		{"unknown", LevelInfo},
	}
	for _, tt := range tests {
		got := LevelFromString(tt.input)
		if got != tt.want {
			t.Errorf("LevelFromString(%q) = %v, want %v", tt.input, got, tt.want)
		}
	}
}
