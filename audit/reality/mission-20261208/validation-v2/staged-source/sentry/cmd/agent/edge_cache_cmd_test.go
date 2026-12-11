package main

import (
	"net/url"
	"os"
	"strings"
	"testing"
)

// ── startEdgeCacheFromCommand ──
// This is the most complex uncovered function. It parses params, reads env vars,
// creates directories, starts an HTTP server. We test it in incremental steps.

func TestStartEdgeCacheFromCommandInvalidPort(t *testing.T) {
	a := &agent{id: "test", token: "tok"}
	res := a.startEdgeCacheFromCommand(map[string]string{"port": "999999"})
	if res.Success {
		t.Fatalf("expected failure for invalid port, got success: %s", res.Output)
	}
}

func TestStartEdgeCacheFromCommandBadPort(t *testing.T) {
	a := &agent{id: "test", token: "tok"}
	res := a.startEdgeCacheFromCommand(map[string]string{"edge_port": "abc"})
	if res.Success {
		t.Fatalf("expected failure for non-numeric port, got success: %s", res.Output)
	}
}

func TestStartEdgeCacheFromCommandStartsAndStops(t *testing.T) {
	cacheDir := t.TempDir()
	os.Setenv("FABRIC_EDGE_CACHE_DIR", cacheDir)
	defer os.Unsetenv("FABRIC_EDGE_CACHE_DIR")

	// Need to make sure globalEdgeCache is clean
	globalEdgeCache.mu.Lock()
	wasRunning := globalEdgeCache.server != nil
	globalEdgeCache.mu.Unlock()
	if wasRunning {
		t.Skip("edge cache already running globally")
	}

	a := &agent{
		id:         "test-node",
		token:      "test-token",
		baseHost:   "localhost",
		basePort:   9090,
		nexusURL:   url.URL{Scheme: "ws", Host: "localhost:9090"},
	}

	// Start on an unusual port to avoid conflicts
	res := a.startEdgeCacheFromCommand(map[string]string{
		"port":              "14489",
		"max_cache_bytes":   "100MB",
		"max_object_bytes":  "10MB",
	})

	if !res.Success {
		t.Fatalf("expected success, got: %s", res.Output)
	}
	if !strings.Contains(res.Output, "started") {
		t.Fatalf("expected 'started' in output, got: %s", res.Output)
	}

	// Second call should say already running
	res2 := a.startEdgeCacheFromCommand(map[string]string{"port": "14489"})
	if !res2.Success {
		t.Fatalf("second start should succeed, got: %s", res2.Output)
	}
	if !strings.Contains(res2.Output, "already running") {
		t.Fatalf("second start should report already running, got: %s", res2.Output)
	}

	// Cleanup: close the server
	globalEdgeCache.mu.Lock()
	if globalEdgeCache.server != nil {
		globalEdgeCache.server.Close()
		globalEdgeCache.server = nil
	}
	globalEdgeCache.mu.Unlock()
}

func TestStartEdgeCacheFromCommandWithCoreHTTPEnv(t *testing.T) {
	cacheDir := t.TempDir()
	os.Setenv("FABRIC_EDGE_CACHE_DIR", cacheDir)
	os.Setenv("FABRIC_CORE_HTTP", "http://core.test:8080")
	defer func() {
		os.Unsetenv("FABRIC_EDGE_CACHE_DIR")
		os.Unsetenv("FABRIC_CORE_HTTP")
	}()

	globalEdgeCache.mu.Lock()
	wasRunning := globalEdgeCache.server != nil
	globalEdgeCache.mu.Unlock()
	if wasRunning {
		t.Skip("edge cache already running")
	}

	a := &agent{
		id:         "test-node",
		token:      "test-token",
		baseHost:   "localhost",
		basePort:   9090,
		nexusURL:   url.URL{Scheme: "ws", Host: "localhost:9090"},
	}

	res := a.startEdgeCacheFromCommand(map[string]string{
		"port": "14490",
	})
	if !res.Success {
		t.Fatalf("expected success, got: %s", res.Output)
	}

	globalEdgeCache.mu.Lock()
	if globalEdgeCache.server != nil {
		globalEdgeCache.server.Close()
		globalEdgeCache.server = nil
	}
	globalEdgeCache.mu.Unlock()
}

func TestDefaultEdgeCacheDirCoverage(t *testing.T) {
	// defaultEdgeCacheDir call from startEdgeCacheFromCommand when no env set
	dir := defaultEdgeCacheDir()
	if dir == "" {
		t.Fatal("defaultEdgeCacheDir returned empty")
	}
}
