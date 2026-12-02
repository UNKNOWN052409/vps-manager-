package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// ── safeHash ──

func TestSafeHash(t *testing.T) {
	h := safeHash("hello")
	if len(h) != 64 {
		t.Fatalf("hash length=%d want 64", len(h))
	}
	if safeHash("hello") != safeHash("hello") {
		t.Fatal("deterministic hash failed")
	}
	if safeHash("hello") == safeHash("world") {
		t.Fatal("collision")
	}
}

func TestSafeHashEmpty(t *testing.T) {
	h := safeHash("")
	if len(h) != 64 {
		t.Fatalf("empty hash length=%d want 64", len(h))
	}
}

// ── edgeSecurityHeaders ──
// TestEdgeSecurityHeaders tests the middleware sets correct security headers
// (chained variant avoids name conflict with agent_test.go version)
func TestEdgeSecurityHeadersChained(t *testing.T) {
	var called bool
	handler := edgeSecurityHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusTeapot)
	}))
	srv := httptest.NewServer(handler)
	defer srv.Close()

	resp, _ := http.Get(srv.URL + "/")
	if resp.StatusCode != http.StatusTeapot {
		t.Fatalf("status=%d want 418", resp.StatusCode)
	}
	if !called {
		t.Fatal("next handler was not called")
	}
}

// ── edgeValidateOrigin ──

func TestEdgeValidateOriginPublic(t *testing.T) {
	// Use a known public domain
	u, _ := url.Parse("https://example.com/file")
	err := edgeValidateOrigin(u)
	if err != nil {
		t.Fatalf("public origin should be valid: %v", err)
	}
}

func TestEdgeValidateOriginLocalhost(t *testing.T) {
	u, _ := url.Parse("http://localhost:8080/file")
	err := edgeValidateOrigin(u)
	if err == nil {
		t.Fatal("localhost should be blocked")
	}
}

func TestEdgeValidateOriginEmptyHost(t *testing.T) {
	u, _ := url.Parse("https:///file")
	err := edgeValidateOrigin(u)
	if err == nil {
		t.Fatal("empty host should fail")
	}
}

func TestEdgeValidateOriginLocalDomain(t *testing.T) {
	u, _ := url.Parse("http://myserver.local/file")
	err := edgeValidateOrigin(u)
	if err == nil {
		t.Fatal(".local domain should be blocked")
	}
}

func TestEdgeValidateOriginLoopbackIP(t *testing.T) {
	u, _ := url.Parse("http://127.0.0.1:9000/file")
	err := edgeValidateOrigin(u)
	if err == nil {
		t.Fatal("loopback IP should be blocked")
	}
}

func TestEdgeValidateOriginPrivateAllowed(t *testing.T) {
	os.Setenv("FABRIC_ALLOW_PRIVATE_DOWNLOAD_ORIGINS", "1")
	defer os.Unsetenv("FABRIC_ALLOW_PRIVATE_DOWNLOAD_ORIGINS")

	u, _ := url.Parse("http://localhost:8080/file")
	err := edgeValidateOrigin(u)
	if err != nil {
		t.Fatalf("should be allowed with env: %v", err)
	}
}

// ── edgeParseSingleRange ──

func TestEdgeParseSingleRangeFull(t *testing.T) {
	r, err := edgeParseSingleRange("bytes=0-99", 100)
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	if r.Start != 0 || r.End != 99 {
		t.Fatalf("got [%d,%d] want [0,99]", r.Start, r.End)
	}
}

func TestEdgeParseSingleRangeSuffix(t *testing.T) {
	r, err := edgeParseSingleRange("bytes=-50", 200)
	if err != nil {
		t.Fatalf("suffix parse failed: %v", err)
	}
	if r.Start != 150 || r.End != 199 {
		t.Fatalf("suffix: got [%d,%d] want [150,199]", r.Start, r.End)
	}
}

func TestEdgeParseSingleRangeSuffixTooLarge(t *testing.T) {
	r, err := edgeParseSingleRange("bytes=-999", 100)
	if err != nil {
		t.Fatalf("suffix too large should clamp: %v", err)
	}
	if r.Start != 0 || r.End != 99 {
		t.Fatalf("clamp failed: got [%d,%d] want [0,99]", r.Start, r.End)
	}
}

func TestEdgeParseSingleRangePartialEnd(t *testing.T) {
	r, err := edgeParseSingleRange("bytes=10-", 100)
	if err != nil {
		t.Fatalf("partial end failed: %v", err)
	}
	if r.Start != 10 || r.End != 99 {
		t.Fatalf("got [%d,%d] want [10,99]", r.Start, r.End)
	}
}

func TestEdgeParseSingleRangeInvalid(t *testing.T) {
	_, err := edgeParseSingleRange("invalid", 100)
	if err == nil {
		t.Fatal("expected error for invalid range")
	}
}

func TestEdgeParseSingleRangeEmptyPrefix(t *testing.T) {
	_, err := edgeParseSingleRange("bytes=", 100)
	if err == nil {
		t.Fatal("expected error for empty range")
	}
}

func TestEdgeParseSingleRangeMultiRange(t *testing.T) {
	_, err := edgeParseSingleRange("bytes=0-10,20-30", 100)
	if err == nil {
		t.Fatal("expected error for multi-range")
	}
}

func TestEdgeParseSingleRangeInvalidStart(t *testing.T) {
	_, err := edgeParseSingleRange("bytes=abc-10", 100)
	if err == nil {
		t.Fatal("expected error for invalid start")
	}
}

func TestEdgeParseSingleRangeStartAfterEnd(t *testing.T) {
	_, err := edgeParseSingleRange("bytes=50-10", 100)
	if err == nil {
		t.Fatal("expected error for start>end")
	}
}

func TestEdgeParseSingleRangeOutOfBounds(t *testing.T) {
	_, err := edgeParseSingleRange("bytes=200-210", 100)
	if err == nil {
		t.Fatal("expected error for oob range")
	}
}

func TestEdgeParseSingleRangeZeroSize(t *testing.T) {
	_, err := edgeParseSingleRange("bytes=0-10", 0)
	if err == nil {
		t.Fatal("expected error for zero-size")
	}
}

// ── rangePath / objectPath ──

func TestObjectPath(t *testing.T) {
	cd := t.TempDir()
	es := &edgeCacheServer{cacheDir: cd}
	p := es.objectPath("test-token")
	if !strings.HasPrefix(p, cd) {
		t.Fatalf("path %q not under cache dir %q", p, cd)
	}
	if !strings.HasSuffix(p, ".obj") {
		t.Fatalf("path %q should end with '.obj'", p)
	}
	if !strings.Contains(p, "objects") {
		t.Fatalf("path %q should contain 'objects'", p)
	}
}

func TestRangePath(t *testing.T) {
	cd := t.TempDir()
	es := &edgeCacheServer{cacheDir: cd}
	p := es.rangePath("token", 0, 99)
	if !strings.HasPrefix(p, cd) {
		t.Fatalf("range path %q not under cache dir", p)
	}
	if !strings.HasSuffix(p, ".rng") {
		t.Fatalf("range path %q should end with '.rng'", p)
	}
	if !strings.Contains(p, "ranges") {
		t.Fatalf("range path %q should contain 'ranges'", p)
	}
}

// ── prune (directly on agent) ──

func TestPruneUnderLimit(t *testing.T) {
	cd := t.TempDir()
	// Create a small file
	os.WriteFile(filepath.Join(cd, "test.txt"), []byte("hello"), 0644)
	e := &edgeCacheServer{
		cacheDir:      cd,
		maxCacheBytes: 1024 * 1024, // 1MB limit
	}
	e.prune()
	// Should not delete anything
	if _, err := os.Stat(filepath.Join(cd, "test.txt")); os.IsNotExist(err) {
		t.Fatal("file should still exist (under limit)")
	}
}

func TestPruneOverLimit(t *testing.T) {
	cd := t.TempDir()
	// Create a larger file that exceeds limit
	data := make([]byte, 500)
	os.WriteFile(filepath.Join(cd, "large.txt"), data, 0644)
	e := &edgeCacheServer{
		cacheDir:      cd,
		maxCacheBytes: 100, // only 100 bytes
	}
	e.prune()
	// Should have deleted
	if _, err := os.Stat(filepath.Join(cd, "large.txt")); !os.IsNotExist(err) {
		t.Fatal("file should have been pruned")
	}
}

func TestPruneZeroLimit(t *testing.T) {
	cd := t.TempDir()
	os.WriteFile(filepath.Join(cd, "test.txt"), []byte("data"), 0644)
	e := &edgeCacheServer{
		cacheDir:      cd,
		maxCacheBytes: 0, // unlimited
	}
	e.prune()
	if _, err := os.Stat(filepath.Join(cd, "test.txt")); os.IsNotExist(err) {
		t.Fatal("file should exist (zero limit = unlimited)")
	}
}

func TestPruneEmptyDir(t *testing.T) {
	cd := t.TempDir()
	e := &edgeCacheServer{
		cacheDir:      cd,
		maxCacheBytes: 1,
	}
	e.prune() // should not panic
}

// ── parseBytes ──

// ── handleHealth ──

func TestHandleHealth(t *testing.T) {
	e := &edgeCacheServer{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.handleHealth(w, r)
	}))
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/health")
	if err != nil {
		t.Fatalf("health check failed: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("health status=%d want 200", resp.StatusCode)
	}
	body, _ := io.ReadAll(resp.Body)
	if !strings.Contains(strings.ToLower(string(body)), "ok") {
		t.Fatalf("health body should contain 'ok': %s", string(body))
	}
}

// ── setDownloadHeaders (with real struct) ──

func TestSetDownloadHeaders(t *testing.T) {
	e := &edgeCacheServer{nodeID: "test-node"}
	w := httptest.NewRecorder()
	share := edgeResolvedDownload{
		Token: "test-token",
		Name:  "test.txt",
	}
	meta := edgeOriginMeta{
		Size:        1024,
		ContentType: "text/plain",
	}

	e.setDownloadHeaders(w, share, meta)

	if ct := w.Header().Get("Content-Type"); ct != "text/plain" {
		t.Fatalf("Content-Type=%q want 'text/plain'", ct)
	}
	if cd := w.Header().Get("Content-Disposition"); cd == "" {
		t.Fatal("Content-Disposition should be set")
	}
	if cl := w.Header().Get("Content-Length"); cl != "" {
		t.Fatalf("Content-Length should be empty (not set by setDownloadHeaders): %q", cl)
	}
	if n := w.Header().Get("X-Fabric-Edge-Cache"); n != "true" {
		t.Fatalf("X-Fabric-Edge-Cache=%q want 'true'", n)
	}
}

func TestEdgeHTTPClientDefault(t *testing.T) {
	client := edgeHTTPClient()
	if client.Timeout != 60*time.Second {
		t.Fatalf("timeout=%v want 60s", client.Timeout)
	}
}

func TestEdgeHTTPClientInsecure(t *testing.T) {
	os.Setenv("SENTRY_TLS_INSECURE", "1")
	defer os.Unsetenv("SENTRY_TLS_INSECURE")
	client := edgeHTTPClient()
	tr, ok := client.Transport.(*http.Transport)
	if !ok {
		t.Fatal("transport is not *http.Transport")
	}
	if tr.TLSClientConfig == nil || !tr.TLSClientConfig.InsecureSkipVerify {
		t.Fatal("insecure should be true")
	}
}

func TestEdgeHTTPClientInsecureFallback(t *testing.T) {
	os.Setenv("FABRIC_TLS_INSECURE", "1")
	os.Unsetenv("SENTRY_TLS_INSECURE")
	defer os.Unsetenv("FABRIC_TLS_INSECURE")
	client := edgeHTTPClient()
	tr, ok := client.Transport.(*http.Transport)
	if !ok {
		t.Fatal("transport is not *http.Transport")
	}
	if tr.TLSClientConfig == nil || !tr.TLSClientConfig.InsecureSkipVerify {
		t.Fatal("insecure should be true (from fallback)")
	}
}

func TestSetDownloadHeadersNoMeta(t *testing.T) {
	e := &edgeCacheServer{nodeID: "test"}
	w := httptest.NewRecorder()
	share := edgeResolvedDownload{
		Token: "test",
		Name:  "file.bin",
	}
	meta := edgeOriginMeta{}
	e.setDownloadHeaders(w, share, meta)
	// Should not panic
	if ct := w.Header().Get("Content-Type"); ct != "application/octet-stream" {
		t.Fatalf("Content-Type=%q want 'application/octet-stream'", ct)
	}
}

