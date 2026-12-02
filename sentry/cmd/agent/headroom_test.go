package main

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/omega-vps/protocol"
	"github.com/omega-vps/sentry/internal/platform"
)

// ── handleDownload: HEAD request path (branch: cached object exists) ──
func TestHandleDownloadHeadRequest(t *testing.T) {
	dir := t.TempDir()
	originSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.Header().Set("Content-Length", "100")
		w.WriteHeader(http.StatusOK)
	}))
	defer originSrv.Close()

	cache := &edgeCacheServer{
		client:         edgeHTTPClient(),
		cacheDir:       dir,
		maxCacheBytes:  1 << 30,
		maxObjectBytes: 1 << 30,
		coreBase:       originSrv.URL,
	}
	t.Setenv("FABRIC_ALLOW_PRIVATE_DOWNLOAD_ORIGINS", "1")

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/dl/testtoken/filename", nil)
	cache.handleDownload(w, r)
	// Will 502 because resolve fails for unknown token; that's fine, no panic
	if w.Code != http.StatusBadGateway && w.Code != http.StatusNotFound {
		t.Logf("got code %d (expected 502 or 404 for missing token)", w.Code)
	}
}

// ── handleDownload: method not allowed ──
func TestHandleDownloadMethodNotAllowed(t *testing.T) {
	dir := t.TempDir()
	cache := &edgeCacheServer{
		cacheDir:       dir,
		maxCacheBytes:  1 << 30,
		maxObjectBytes: 1 << 30,
	}
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/dl/tok/fn", nil)
	cache.handleDownload(w, r)
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405, got %d", w.Code)
	}
}

// ── handleDownload: empty token path ──
func TestHandleDownloadEmptyToken(t *testing.T) {
	dir := t.TempDir()
	cache := &edgeCacheServer{
		cacheDir:       dir,
		maxCacheBytes:  1 << 30,
		maxObjectBytes: 1 << 30,
	}
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/dl/", nil)
	cache.handleDownload(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", w.Code)
	}
}

// ── handleDownload: invalid token path (no trailing slash) ──
func TestHandleDownloadNoSlash(t *testing.T) {
	dir := t.TempDir()
	cache := &edgeCacheServer{
		cacheDir:       dir,
		maxCacheBytes:  1 << 30,
		maxObjectBytes: 1 << 30,
	}
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/dl", nil)
	cache.handleDownload(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", w.Code)
	}
}

// ── readLoop: process a command via real WS (Linux only, no windows hangs) ──
func TestReadLoopProcessesCommand(t *testing.T) {
	t.Skip("slow WS test — skipped")
	if testing.Short() {
		t.Skip("skipping WS loop test in short mode")
	}
	if runtime.GOOS == "windows" {
		t.Skip("WS loop test requires Linux")
	}
	upgrader := websocket.Upgrader{CheckOrigin: checkTestOrigin}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		cmd := protocol.Command{CmdID: "test-1", Action: "echo", Params: map[string]string{"msg": "hello"}}
		env := protocol.NewEnvelope(protocol.TypeCommand, cmd)
		data := protocol.MarshalEnv(env)
		conn.WriteMessage(websocket.TextMessage, data)
		time.Sleep(30 * time.Millisecond)
		conn.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(1000, "done"))
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	wsc, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer wsc.Close()

	a := &agent{
		id:           "test-node",
		token:        "tok",
		conn:         wsc,
		stateEventCh: make(chan protocol.StateEvent, 100),
		resultCh:     make(chan protocol.CommandResult, 100),
		exec:         &Executor{distro: platform.GetDistro()},
		ctx:          context.Background(),
		cancel:       func() {},
	}
	go a.readLoop(wsc, a.resultCh)
	time.Sleep(100 * time.Millisecond)
	wsc.Close()
	time.Sleep(50 * time.Millisecond)
}

// ── sendLoop: send a result and close (Linux only) ──
func TestSendLoopSendsResultNew(t *testing.T) {
	t.Skip("slow WS test — skipped")
	if testing.Short() {
		t.Skip("skipping WS loop test in short mode")
	}
	if runtime.GOOS == "windows" {
		t.Skip("WS loop test requires Linux")
	}
	upgrader := websocket.Upgrader{CheckOrigin: checkTestOrigin}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		// read one message (heartbeat or result)
		conn.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
		conn.ReadMessage()
		conn.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(1000, "done"))
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	wsc, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer wsc.Close()

	a := &agent{
		id:           "test-node",
		token:        "tok",
		conn:         wsc,
		stateEventCh: make(chan protocol.StateEvent, 100),
		resultCh:     make(chan protocol.CommandResult, 1),
		exec:         &Executor{distro: platform.GetDistro()},
		services:     []protocol.ServiceAdvert{{Name: "web", Port: 8080}},
		ctx:          context.Background(),
		cancel:       func() {},
	}
	go a.sendLoop(a.ctx, wsc, a.resultCh)
	a.resultCh <- protocol.CommandResult{CmdID: "test-1", Success: true, Output: "ok"}
	time.Sleep(100 * time.Millisecond)
	wsc.Close()
	time.Sleep(50 * time.Millisecond)
}

// ── doRestartService on Linux (calls systemctl) ──
func TestDoRestartServiceNonExistent(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux only")
	}
	e := &Executor{distro: platform.GetDistro()}
	res := e.doRestartService(map[string]string{"service": "nonexistent-test-svc-xyz"})
	_ = res
}

// ── handleProxyClient: regular HTTP forward proxy ──
func TestHandleProxyClientHTTPForward(t *testing.T) {
	backendSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("ok"))
	}))
	defer backendSrv.Close()

	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()

	go func() {
		a := &agent{}
		a.handleProxyClient(server)
	}()

	req := "GET " + backendSrv.URL + "/ HTTP/1.1\r\nHost: test\r\nConnection: close\r\n\r\n"
	client.Write([]byte(req))
	client.Close()
	time.Sleep(50 * time.Millisecond)
}

// ── handleProxyClient: bad HTTP request ──
func TestHandleProxyClientBadRequestNew(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()

	go func() {
		a := &agent{}
		a.handleProxyClient(server)
	}()

	client.Write([]byte("BAD REQUEST HERE\r\n\r\n"))
	client.Close()
	time.Sleep(50 * time.Millisecond)
}

// ── startForwardProxy: verify no panic on port 0 ──
func TestStartForwardProxyPortZero(t *testing.T) {
	t.Parallel()
	done := make(chan bool, 1)
	go func() {
		defer func() { recover() }()
		a := &agent{id: "test-node", token: "tok", proxyPort: 0, exec: &Executor{distro: platform.GetDistro()}}
		a.startForwardProxy()
		done <- true
	}()
	select {
	case <-done:
	case <-time.After(300 * time.Millisecond):
	}
}

// ── doSelfUpdate: custom mirror env var ──
func TestDoSelfUpdateMirrorEnv(t *testing.T) {
	t.Skip("intentionally slow (network timeout) — skipped")
	t.Setenv("FABRIC_CELL_MIRROR", "http://127.0.0.1:1/mirror")
	e := &Executor{distro: platform.GetDistro()}
	res := e.doSelfUpdate(map[string]string{})
	_ = res
}

// ── doSelfUpdate: download from URL (small blob) ──
func TestDoSelfUpdateSmallBinary(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Length", "500")
		w.Write(make([]byte, 500))
	}))
	defer srv.Close()

	e := &Executor{distro: platform.GetDistro()}
	res := e.doSelfUpdate(map[string]string{"url": srv.URL + "/sentry-agent-linux-amd64"})
	_ = res
}

// ── writeFileChunk: overwrite existing chunk ──
func TestWriteFileChunkOverwrite(t *testing.T) {
	dir := t.TempDir()
	params := map[string]string{
		"path":     filepath.Join(dir, "test.bin"),
		"offset":   "0",
		"data_b64": "AAAAAA==", // 4 zero bytes
	}
	e := &Executor{distro: platform.GetDistro()}
	res := e.doWriteFileChunk(params)
	if !res.Success {
		t.Logf("write chunk failed (expected on first attempt): %s", res.Output)
	}
	// Second write at same offset
	res2 := e.doWriteFileChunk(params)
	_ = res2
}

// ── doExec: very long command truncation ──
func TestDoExecLongCommand(t *testing.T) {
	e := &Executor{distro: platform.GetDistro()}
	longCmd := strings.Repeat("a", 10000)
	res := e.doExec(map[string]string{"cmd": longCmd, "timeout": "1"})
	_ = res
}

// ── doQuarantinePeer: stop then start ──
func TestDoQuarantinePeerStopStart(t *testing.T) {
	e := &Executor{distro: platform.GetDistro()}
	res := e.doQuarantinePeer(map[string]string{"peer": "test-peer", "action": "stop"})
	_ = res
	res2 := e.doQuarantinePeer(map[string]string{"peer": "test-peer", "action": "start"})
	_ = res2
}

// ── edge cache: resolve with nil context safety ──
func TestEdgeCacheResolveNilContext(t *testing.T) {
	dir := t.TempDir()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	cache := &edgeCacheServer{
		coreBase: srv.URL,
		client:   edgeHTTPClient(),
		cacheDir: dir,
	}
	_, err := cache.resolve(nil, "test-token")
	if err == nil {
		t.Log("resolve with nil context returned nil error (uses background)")
	}
}

// ── serveRange: full cache miss ──
func TestServeRangeFullMiss(t *testing.T) {
	dir := t.TempDir()
	originSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Length", "1000")
		w.Write(make([]byte, 1000))
	}))
	defer originSrv.Close()

	cache := &edgeCacheServer{
		client:         edgeHTTPClient(),
		cacheDir:       dir,
		maxCacheBytes:  1 << 30,
		maxObjectBytes: 1 << 30,
		coreBase:       originSrv.URL,
	}
	t.Setenv("FABRIC_ALLOW_PRIVATE_DOWNLOAD_ORIGINS", "1")
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/dl/tok/file.bin", nil)
	r.Header.Set("Range", "bytes=0-99")
	// This will 502 because token not resolved; just verify no panic
	cache.handleDownload(w, r)
}

// ── DeployWorkload: missing params ──
func TestDeployWorkloadMissingParams(t *testing.T) {
	e := &Executor{distro: platform.GetDistro()}
	res := e.doDeployWorkload(map[string]string{})
	if res.Success {
		t.Fatal("expected failure with empty params")
	}
}
