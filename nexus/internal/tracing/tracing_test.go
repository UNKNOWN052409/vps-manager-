package tracing

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestInitNoopMode(t *testing.T) {
	// Unset endpoint to force no-op mode
	os.Unsetenv(EnvOTLPEndpoint)

	shutdown, err := Init(context.Background(), "test-service", "0.0.1")
	if err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	defer shutdown()

	// Verify no-op spans don't panic
	ctx, span := Start(context.Background(), "test-span")
	span.SetAttributes(StringAttr("test.key", "test.value"))
	span.End()

	select {
	case <-ctx.Done():
		t.Fatal("context should not be cancelled")
	default:
	}
}

func TestStartAndEndSpan(t *testing.T) {
	os.Unsetenv(EnvOTLPEndpoint)
	shutdown, err := Init(context.Background(), "test", "1.0")
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer shutdown()

	// Start a span, add attributes, end
	ctx, span := Start(context.Background(), "operation-test")
	span.SetAttributes(StringAttr("file", "/tmp/test.txt"))
	span.SetAttributes(Int64Attr("size", 4096))
	span.AddEvent("read-complete")
	span.End()

	// Child span
	_, child := Start(ctx, "child-operation")
	child.End()

	// No assertion beyond no panic — no-op exporter doesn't record
}

func TestWithAttributes(t *testing.T) {
	os.Unsetenv(EnvOTLPEndpoint)
	shutdown, _ := Init(context.Background(), "test", "1.0")
	defer shutdown()

	opts := WithAttributes(
		StringAttr("key1", "val1"),
		Int64Attr("key2", 42),
		BoolAttr("key3", true),
	)

	_, span := Start(context.Background(), "attr-test", opts)
	span.End()
}

func TestParseHeaders(t *testing.T) {
	tests := []struct {
		input string
		want  map[string]string
	}{
		{"", map[string]string{}},
		{"key=value", map[string]string{"key": "value"}},
		{"a=1,b=2,c=3", map[string]string{"a": "1", "b": "2", "c": "3"}},
		{"Authorization=Bearer+token", map[string]string{"Authorization": "Bearer+token"}},
	}
	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			got := parseHeaders(tt.input)
			if len(got) != len(tt.want) {
				t.Errorf("len = %d, want %d", len(got), len(tt.want))
			}
			for k, v := range tt.want {
				if got[k] != v {
					t.Errorf("header[%q] = %q, want %q", k, got[k], v)
				}
			}
		})
	}
}

func TestSampleRate(t *testing.T) {
	tests := []struct {
		env  string
		want float64
		desc string
	}{
		{"", 1.0, "default"},
		{"0.5", 0.5, "half"},
		{"1.0", 1.0, "always"},
		{"0.0", 0.0, "never"},
		{"invalid", 1.0, "fallback to 1.0"},
		{"-1", 1.0, "negative clamped to 1.0"},
		{"2.0", 1.0, ">1 clamped by TraceIDRatioBased"},
	}
	for _, tt := range tests {
		t.Run(tt.desc, func(t *testing.T) {
			if tt.env != "" {
				t.Setenv(EnvTraceSample, tt.env)
			} else {
				os.Unsetenv(EnvTraceSample)
			}
			got := sampleRate()
			if got != tt.want {
				t.Errorf("sampleRate() = %f, want %f", got, tt.want)
			}
		})
	}
}

func TestEnvOrDefault(t *testing.T) {
	key := "TEST_TRACING_ENV_KEY_" + filepath.Base(t.TempDir())
	os.Unsetenv(key)

	if got := envOrDefault(key, "default-val"); got != "default-val" {
		t.Errorf("got %q, want default-val", got)
	}

	t.Setenv(key, "custom-val")
	if got := envOrDefault(key, "default-val"); got != "custom-val" {
		t.Errorf("got %q, want custom-val", got)
	}
}

func TestSpanTiming(t *testing.T) {
	os.Unsetenv(EnvOTLPEndpoint)
	shutdown, _ := Init(context.Background(), "test", "1.0")
	defer shutdown()

	start := time.Now()
	_, span := Start(context.Background(), "timing-test")
	time.Sleep(5 * time.Millisecond)
	span.End()
	elapsed := time.Since(start)

	if elapsed < 5*time.Millisecond {
		t.Errorf("expected at least 5ms elapsed, got %v", elapsed)
	}
}
