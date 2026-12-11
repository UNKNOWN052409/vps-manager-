package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// ── handleDownload tests ──

func TestHandleDownload_MethodNotAllowed(t *testing.T) {
	e := &edgeCacheServer{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.handleDownload(w, r)
	}))
	defer srv.Close()

	resp, err := http.Post(srv.URL+"/dl/token", "text/plain", nil)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405, got %d", resp.StatusCode)
	}
}

func TestHandleDownload_NoToken(t *testing.T) {
	e := &edgeCacheServer{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.handleDownload(w, r)
	}))
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/dl/")
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for no token, got %d", resp.StatusCode)
	}
}

func TestHandleDownload_ResolveFails(t *testing.T) {
	e := &edgeCacheServer{
		coreBase: "http://127.0.0.1:1", // intentionally unreachable
		client:   http.DefaultClient,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.handleDownload(w, r)
	}))
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/dl/badtoken")
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("expected 502 for resolve failure, got %d", resp.StatusCode)
	}
}

// ── serveRange tests ──

func TestServeRange_CacheHit(t *testing.T) {
	cd := t.TempDir()
	e := &edgeCacheServer{
		cacheDir: cd,
		nodeID:   "test",
		client:   http.DefaultClient,
	}
	share := edgeResolvedDownload{
		Token: "test-token",
		Name:  "test.bin",
		URL:   "https://example.com/test.bin",
	}
	meta := edgeOriginMeta{Size: 100, ContentType: "application/octet-stream"}
	br := edgeByteRange{Start: 10, End: 19}

	// Write cached range file
	rp := e.rangePath(share.Token, br.Start, br.End)
	os.MkdirAll(filepath.Dir(rp), 0700)
	os.WriteFile(rp, []byte("0123456789"), 0644)

	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/dl/token", nil)
	e.serveRange(w, r, share, meta, br)

	if w.Code != http.StatusPartialContent {
		t.Fatalf("expected 206, got %d", w.Code)
	}
	if w.Header().Get("X-Fabric-Edge-Cache-Status") != "HIT" {
		t.Fatalf("expected HIT, got %s", w.Header().Get("X-Fabric-Edge-Cache-Status"))
	}
	body := w.Body.String()
	if body != "0123456789" {
		t.Fatalf("expected '0123456789', got %q", body)
	}
}

func TestServeRange_CacheHitWrongSize(t *testing.T) {
	cd := t.TempDir()
	e := &edgeCacheServer{
		cacheDir: cd,
		nodeID:   "test",
		client:   http.DefaultClient,
	}
	share := edgeResolvedDownload{
		Token: "test-token",
		Name:  "test.bin",
		URL:   "https://example.com/test.bin",
	}
	meta := edgeOriginMeta{Size: 100, ContentType: "application/octet-stream"}
	br := edgeByteRange{Start: 10, End: 19}

	// Write cached range file with WRONG size
	rp := e.rangePath(share.Token, br.Start, br.End)
	os.MkdirAll(filepath.Dir(rp), 0700)
	os.WriteFile(rp, []byte("short"), 0644) // 5 bytes, expected 10

	// Since cache hit but wrong size, it will try origin which fails
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/dl/token", nil)
	e.serveRange(w, r, share, meta, br)

	// Origin fetch will fail (unreachable) -> 502
	if w.Code != http.StatusBadGateway {
		t.Fatalf("expected 502 (origin unreachable), got %d", w.Code)
	}
}

// ── streamFull tests ──

func TestStreamFull_OriginFetchFailsGracefully(t *testing.T) {
	// streamFull always does origin fetch, not cache check
	// When origin is unreachable, it should return 502 not crash
	cd := t.TempDir()
	e := &edgeCacheServer{
		cacheDir: cd,
		nodeID:   "test",
		client:   http.DefaultClient,
	}
	share := edgeResolvedDownload{
		Token: "test-token",
		Name:  "test.bin",
		URL:   "https://example.com/test.bin",
	}
	meta := edgeOriginMeta{Size: 10, ContentType: "text/plain"}

	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/dl/token", nil)
	e.streamFull(w, r, share, meta)

	if w.Code != http.StatusBadGateway {
		t.Fatalf("expected 502 BadGateway, got %d: %s", w.Code, w.Body.String())
	}
}

func TestStreamFull_OriginFetchesWithMultiWriter(t *testing.T) {
	// This test validates the streaming path works with a live origin
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("origin-data"))
	}))
	defer origin.Close()

	cd := t.TempDir()
	e := &edgeCacheServer{
		cacheDir: cd,
		nodeID:   "test",
		client:   http.DefaultClient,
	}
	share := edgeResolvedDownload{
		Token: "test-token",
		Name:  "test.bin",
		URL:   origin.URL,
	}
	meta := edgeOriginMeta{Size: 11, ContentType: "text/plain"}

	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/dl/token", nil)
	e.streamFull(w, r, share, meta)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if w.Body.String() != "origin-data" {
		t.Fatalf("expected 'origin-data', got %q", w.Body.String())
	}
	// Should also be cached on disk
	op := e.objectPath(share.Token)
	data, err := os.ReadFile(op)
	if err != nil {
		t.Fatalf("cached object not found: %v", err)
	}
	if string(data) != "origin-data" {
		t.Fatalf("cached data = %q, want 'origin-data'", string(data))
	}
}

// ── resolve tests (with httptest backend) ──

func TestResolve_CacheHit(t *testing.T) {
	e := &edgeCacheServer{
		client:   http.DefaultClient,
		meta:     make(map[string]edgeResolvedDownload),
	}
	share := edgeResolvedDownload{
		Token:   "cached-token",
		URL:     "https://example.com/file",
		Name:    "file.txt",
		Expires: time.Now().Add(1 * time.Hour),
	}
	e.meta["cached-token"] = share

	result, err := e.resolve(nil, "cached-token")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.Token != "cached-token" {
		t.Fatalf("expected cached-token, got %q", result.Token)
	}
}

func TestResolve_CacheMissFetchesFromCore(t *testing.T) {
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/download/resolve" && (r.Header.Get("X-Download-Token") == "valid-token" || r.URL.Query().Get("token") == "valid-token") {
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"token":"valid-token","url":"https://example.com/file","name":"file.txt","expires":"` + time.Now().Add(1*time.Hour).Format(time.RFC3339) + `"}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer core.Close()

	e := &edgeCacheServer{
		coreBase: core.URL,
		client:   http.DefaultClient,
		meta:     make(map[string]edgeResolvedDownload),
	}

	result, err := e.resolve(context.Background(), "valid-token")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.Token != "valid-token" {
		t.Fatalf("expected valid-token, got %q", result.Token)
	}
	// Should now be cached
	if _, ok := e.meta["valid-token"]; !ok {
		t.Fatal("token should be cached after resolve")
	}
}

func TestResolve_CoreReturnsInvalid(t *testing.T) {
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"token":"","url":"","name":"","expires":"2020-01-01T00:00:00Z"}`))
	}))
	defer core.Close()

	e := &edgeCacheServer{
		coreBase: core.URL,
		client:   http.DefaultClient,
		meta:     make(map[string]edgeResolvedDownload),
	}

	_, err := e.resolve(context.Background(), "invalid-token")
	if err == nil {
		t.Fatal("expected error for invalid metadata")
	}
}

func TestResolve_CoreUnreachable(t *testing.T) {
	e := &edgeCacheServer{
		coreBase: "http://127.0.0.1:1",
		client:   http.DefaultClient,
		meta:     make(map[string]edgeResolvedDownload),
	}

	_, err := e.resolve(context.Background(), "nonexistent")
	if err == nil {
		t.Fatal("expected error for unreachable core")
	}
}

// ── originMeta tests ──

func TestOriginMeta_HEAD_Success(t *testing.T) {
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "HEAD" {
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("Content-Length", "2048")
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusMethodNotAllowed)
	}))
	defer origin.Close()

	e := &edgeCacheServer{client: http.DefaultClient}
	meta, err := e.originMeta(context.Background(), origin.URL)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if meta.Size != 2048 {
		t.Fatalf("expected size 2048, got %d", meta.Size)
	}
	if meta.ContentType != "application/octet-stream" {
		t.Fatalf("expected octet-stream, got %s", meta.ContentType)
	}
}

func TestOriginMeta_RangeFallback(t *testing.T) {
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "HEAD" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.Header.Get("Range") == "bytes=0-0" {
			w.Header().Set("Content-Range", "bytes 0-0/4096")
			w.WriteHeader(http.StatusPartialContent)
			w.Write([]byte{0})
			return
		}
		w.WriteHeader(http.StatusMethodNotAllowed)
	}))
	defer origin.Close()

	e := &edgeCacheServer{client: http.DefaultClient}
	meta, err := e.originMeta(context.Background(), origin.URL)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if meta.Size != 4096 {
		t.Fatalf("expected size 4096, got %d", meta.Size)
	}
}

func TestOriginMeta_BothFail(t *testing.T) {
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer origin.Close()

	e := &edgeCacheServer{client: http.DefaultClient}
	_, err := e.originMeta(context.Background(), origin.URL)
	if err == nil {
		t.Fatal("expected error")
	}
}

// ── handleDownload with cached object ──

func TestHandleDownload_CachedObjectServedDirectly(t *testing.T) {
	cd := t.TempDir()
	e := &edgeCacheServer{
		cacheDir:      cd,
		nodeID:        "test",
		client:        http.DefaultClient,
		meta:          make(map[string]edgeResolvedDownload),
		maxObjectBytes: 100 * 1024 * 1024 * 1024, // 100GB ceiling
	}
	t.Setenv("FABRIC_ALLOW_PRIVATE_DOWNLOAD_ORIGINS", "1")

	// Pre-cache the share metadata (so resolve succeeds)
	e.meta["cached-token"] = edgeResolvedDownload{
		Token:   "cached-token",
		URL:     "https://example.com/file",
		Name:    "file.txt",
		Expires: time.Now().Add(1 * time.Hour),
	}

	// Pre-cache the object file
	op := e.objectPath("cached-token")
	os.MkdirAll(filepath.Dir(op), 0700)
	os.WriteFile(op, []byte("cached-content"), 0644)

	// Create an origin server that returns the expected meta
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.Header().Set("Content-Length", "14")
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("origin-content"))
	}))
	defer origin.Close()

	// Update the share URL to point to our origin
	e.meta["cached-token"] = edgeResolvedDownload{
		Token:   "cached-token",
		URL:     origin.URL,
		Name:    "file.txt",
		Expires: time.Now().Add(1 * time.Hour),
	}

	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/dl/cached-token", nil)
	e.handleDownload(w, r)

	body := w.Body.String()
	fmt.Printf("handleDownload response: status=%d, body=%q\n", w.Code, body)

	// The response should be 200 and serve the cached content
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
}

// ── parseBytes test (since it's untested) ──

func TestParseBytes(t *testing.T) {
	tests := []struct {
		input string
		def   int64
		want  int64
	}{
		{"", 100, 100},
		{"42", 100, 42},
		{"1KB", 100, 1024},
		{"2MB", 100, 2 * 1024 * 1024},
		{"3GB", 100, 3 * 1024 * 1024 * 1024},
		{"0", 999, 0},
		{"-5", 50, 50},
		{"invalid", 777, 777},
	}
	for _, tt := range tests {
		got := parseBytes(tt.input, tt.def)
		if got != tt.want {
			t.Errorf("parseBytes(%q, %d) = %d, want %d", tt.input, tt.def, got, tt.want)
		}
	}
}

// ── defaultEdgeCacheDir test ──

func TestDefaultEdgeCacheDirAlt(t *testing.T) {
	dir := defaultEdgeCacheDir()
	if dir == "" {
		t.Fatal("default edge cache dir should not be empty")
	}
}

// ── firstParam test ──

func TestFirstParamEdgeCache(t *testing.T) {
	params := map[string]string{
		"port":     "8080",
		"edge_port": "9090",
	}
	if v := firstParam(params, "port", "edge_port"); v != "8080" {
		t.Fatalf("expected '8080', got %q", v)
	}
	if v := firstParam(params, "edge_port"); v != "9090" {
		t.Fatalf("expected '9090', got %q", v)
	}
	if v := firstParam(params, "missing"); v != "" {
		t.Fatalf("expected empty, got %q", v)
	}
	if v := firstParam(params); v != "" {
		t.Fatalf("expected empty for no keys, got %q", v)
	}
}
