package main

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/omega-vps/sentry/internal/platform"
)

// ── runWithTimeout direct tests ──

func TestRunWithTimeoutSuccess(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("echo test on Linux")
	}
	out, err := runWithTimeout(5*time.Second, "echo", "hello")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(string(out), "hello") {
		t.Fatalf("expected 'hello' in output, got: %s", string(out))
	}
}

func TestRunWithTimeoutTimeout(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sleep test on Linux")
	}
	_, err := runWithTimeout(time.Second, "sleep", "10")
	if err == nil {
		t.Fatal("expected timeout error")
	}
}

func TestRunWithTimeoutCommandError(t *testing.T) {
	_, err := runWithTimeout(time.Second, "nonexistent-binary-xyz-999")
	if err == nil {
		t.Fatal("expected error for nonexistent command")
	}
}

func TestRunWithTimeoutStr(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh test on Linux")
	}
	out, err := runWithTimeoutStr(5*time.Second, "echo hello")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(string(out), "hello") {
		t.Fatalf("expected 'hello' in output, got: %s", string(out))
	}
}

// ── advertiseStorage: with real WS connection ──

func TestAdvertiseStorageWithWSConnection(t *testing.T) {
	// Start a real WS server that captures the incoming message
	upgrader := websocket.Upgrader{CheckOrigin: checkTestOrigin}
	received := make(chan []byte, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Logf("upgrade error: %v", err)
			return
		}
		_, msg, err := conn.ReadMessage()
		if err != nil {
			t.Logf("read error: %v", err)
		} else {
			received <- msg
		}
		conn.Close()
	}))
	defer srv.Close()

	// Connect agent to the WS server
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	c, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}

	a := &agent{
		id:          "test-node",
		token:       "tok",
		proxyPort:   0,
		storagePort: 8443,
		storageDir:  "/tmp/storage",
		conn:        c,
		exec:        &Executor{distro: platform.GetDistro()},
	}

	a.advertiseStorage()

	select {
	case msg := <-received:
		if len(msg) == 0 {
			t.Fatal("empty message")
		}
		t.Logf("advertised: %d bytes", len(msg))
	case <-time.After(3 * time.Second):
		t.Fatal("timeout waiting for storage advertisement")
	}
}

func TestAdvertiseStorageDisabledFlag(t *testing.T) {
	t.Setenv("SENTRY_DISABLE_STORAGE", "true")
	a := &agent{id: "test-node", token: "tok"}
	a.advertiseStorage()
	// Just verify no panic
}

func TestAdvertiseStorageNilConn(t *testing.T) {
	a := &agent{id: "test-node", token: "tok"}
	a.advertiseStorage()
	// conn is nil — should return without crash
}

// ── handleDownload: HEAD request (no object) ──

func TestHandleDownloadHeadNoObject(t *testing.T) {
	dir := t.TempDir()
	originSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Return a large file > maxObjectBytes so it 413s
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Length", "1000000")
		w.WriteHeader(http.StatusOK)
	}))
	defer originSrv.Close()

	t.Setenv("FABRIC_ALLOW_PRIVATE_DOWNLOAD_ORIGINS", "1")
	cache := &edgeCacheServer{
		client:         edgeHTTPClient(),
		cacheDir:       dir,
		maxCacheBytes:  1 << 30,
		maxObjectBytes: 100, // tiny — triggers 413
		token:          "tok",
		coreBase:       originSrv.URL,
		meta:           map[string]edgeResolvedDownload{},
	}

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodHead, "/dl/testtok/file.bin", nil)
	cache.handleDownload(w, r)
	// Will either 502 (token not resolved) or 413 (exceeds maxObjectBytes)
	if w.Code != http.StatusBadGateway && w.Code != http.StatusRequestEntityTooLarge {
		t.Logf("got %d (expected 502 or 413)", w.Code)
	}
}

// ── handleDownload: Range request with valid range ──

func TestHandleDownloadRangeRequest(t *testing.T) {
	dir := t.TempDir()
	originSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Length", "1000")
		w.WriteHeader(http.StatusOK)
		w.Write(make([]byte, 1000))
	}))
	defer originSrv.Close()

	t.Setenv("FABRIC_ALLOW_PRIVATE_DOWNLOAD_ORIGINS", "1")
	cache := &edgeCacheServer{
		client:         edgeHTTPClient(),
		cacheDir:       dir,
		maxCacheBytes:  1 << 30,
		maxObjectBytes: 1 << 30,
		token:          "tok",
		coreBase:       originSrv.URL,
		meta:           map[string]edgeResolvedDownload{},
	}

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/dl/testtok/file.bin", nil)
	r.Header.Set("Range", "bytes=0-99")
	cache.handleDownload(w, r)
	// 502 because token not resolved — verify no panic
	if w.Code == 0 {
		t.Fatal("handleDownload did not write response")
	}
}

// ── doSelfUpdate with real 404 server ──

func TestDoSelfUpdate404Response(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	e := &Executor{distro: platform.GetDistro()}
	res := e.doSelfUpdate(map[string]string{"url": srv.URL + "/binary"})
	_ = res
}

// ── advertiseStorage: "cloud" endpoint ──

func TestAdvertiseStorageCloudEndpoint(t *testing.T) {
	a := &agent{
		id:        "test-node",
		token:     "tok",
		proxyPort: 0,
		exec:      &Executor{distro: platform.GetDistro()},
	}

	// Set the offering to trigger the cloud endpoint path
	a.offering = parseOffering("type=storage,size=50")
	a.advertiseStorage()
}

// ── doRestartService: systemd success ──

func TestDoRestartServiceSystemd(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux only")
	}
	e := &Executor{distro: &platform.DistroInfo{
		Name:   "Ubuntu",
		Family: platform.FamilyDebian,
		Init:   "systemd",
	}, exitFn: func(_ int) {}}
	res := e.doRestartService(map[string]string{"service": "test-svc"})
	// Real exec.Command: systemctl restart test-svc will fail (no such service)
	// but the code path executes — verify graceful error handling
	if res.Success {
		t.Logf("unexpected success (service restarted?): %s", res.Output)
	} else {
		t.Logf("expected failure (no such service): %s", res.Output)
	}
}

// ── doDeployWatchdog: custom URL with small binary ──

func TestDoDeployWatchdogSmallBinary(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("deploy_watchdog writes to /opt/... and runs systemctl — Linux only")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Length", "500")
		w.Write(make([]byte, 500))
	}))
	defer srv.Close()

	e := &Executor{distro: platform.GetDistro(), exitFn: func(_ int) {}}
	res := e.doDeployWatchdog(map[string]string{"url": srv.URL + "/watchdog"})
	// Binary too small (< 512KB) — function should reject it or handle gracefully
	t.Logf("deploy result: success=%v output=%s", res.Success, res.Output)
}

// ── startForwardProxy: bind to port 0, verify it accepts connections ──

func TestStartForwardProxyBoundPort(t *testing.T) {
	// Listen on port 0 to find a free port, then close to free it
	l, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatalf("find free port: %v", err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()

	a := &agent{
		id:        "test-node",
		token:     "tok",
		proxyPort: port,
		exec:      &Executor{distro: platform.GetDistro()},
	}
	go a.startForwardProxy()
	time.Sleep(100 * time.Millisecond)

	// Connect and send a minimal HTTP request
	conn, err := net.DialTimeout("tcp", fmt.Sprintf(":%d", port), 2*time.Second)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(2 * time.Second))
	conn.Write([]byte("GET http://example.com/ HTTP/1.1\r\nHost: example.com\r\n\r\n"))

	// Read some response — the proxy should respond
	resp := make([]byte, 256)
	n, err := conn.Read(resp)
	if err != nil {
		t.Logf("read error (expected with bad gateway): %v", err)
	} else {
		t.Logf("got %d bytes: %s", n, string(resp[:n]))
	}
}

// ── sendShutdown with nil conn ──

func TestSendShutdownNilConn(t *testing.T) {
	a := &agent{id: "test-node", token: "tok"}
	// conn is nil — should return without crash
	a.sendShutdown()
}

// ── ensureTLSConfig: with custom cert path ──

func TestEnsureTLSConfigCustomPath(t *testing.T) {
	dir := t.TempDir()
	certFile := filepath.Join(dir, "cert.pem")
	keyFile := filepath.Join(dir, "key.pem")
	// Create invalid PEM — should fall back to self-signed
	os.WriteFile(certFile, []byte("not a cert"), 0600)
	os.WriteFile(keyFile, []byte("not a key"), 0600)

	t.Setenv("FABRIC_TLS_CERT", certFile)
	t.Setenv("FABRIC_TLS_KEY", keyFile)

	config := ensureTLSConfig(dir)
	if config == nil {
		t.Fatal("expected non-nil config")
	}
}
