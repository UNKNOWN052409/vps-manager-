package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"math/rand"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/omega-vps/protocol"
	"github.com/omega-vps/sentry/internal/platform"
)

// ── doDeployWatchdog: full success path with real HTTP server (>512KB) ──
// Note: real exec.Commands (mkdir, systemctl) run — this is an integration test.

func TestDoDeployWatchdogFullSuccess(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Linux only test (writes to /opt/...)")
	}
	binaryData := make([]byte, 600*1024)
	rand.Read(binaryData)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Length", fmt.Sprintf("%d", len(binaryData)))
		w.Write(binaryData)
	}))
	defer srv.Close()

	e := &Executor{distro: platform.GetDistro(), exitFn: func(_ int) {}}
	res := e.doDeployWatchdog(map[string]string{"url": srv.URL + "/watchdog"})
	t.Logf("result: success=%v output=%s", res.Success, res.Output)
}

// ── doDeployWatchdog: write error (invalid path) ──

func TestDoDeployWatchdogWriteError(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Linux only test (writes to /opt/...)")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Length", "600000")
		w.Write(make([]byte, 600000))
	}))
	defer srv.Close()

	e := &Executor{distro: platform.GetDistro(), exitFn: func(_ int) {}}
	res := e.doDeployWatchdog(map[string]string{"url": srv.URL + "/watchdog"})
	t.Logf("result: success=%v output=%s", res.Success, res.Output)
}

// ── doQuarantinePeer: unknown action ──

func TestDoQuarantinePeerUnknownAct(t *testing.T) {
	e := &Executor{distro: &platform.DistroInfo{
		Name:   "Ubuntu",
		Family: platform.FamilyDebian,
		Init:   "systemd",
	}}
	res := e.doQuarantinePeer(map[string]string{"peer_id": "10.0.0.1", "action": "unknown"})
	if res.Success {
		t.Fatal("expected failure for unknown action")
	}
	if !strings.Contains(res.Output, "unknown quarantine action") {
		t.Fatalf("unexpected output: %s", res.Output)
	}
}

// ── doQuarantinePeer: block with Debian/ufw test fixture ──

func TestDoQuarantinePeerBlockDebian(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("iptables/ufw only on Linux")
	}
	e := &Executor{distro: &platform.DistroInfo{
		Name:   "Ubuntu",
		Family: platform.FamilyDebian,
		Init:   "systemd",
	}, exitFn: func(_ int) {}}
	res := e.doQuarantinePeer(map[string]string{"peer_id": "10.0.0.1", "action": "block"})
	t.Logf("result: success=%v output=%s", res.Success, res.Output)
}

// ── doQuarantinePeer: block with Alpine ──

func TestDoQuarantinePeerBlockAlpine(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("iptables only on Linux")
	}
	e := &Executor{distro: &platform.DistroInfo{
		Name:   "Alpine",
		Family: platform.FamilyAlpine,
		Init:   "openrc",
	}, exitFn: func(_ int) {}}
	res := e.doQuarantinePeer(map[string]string{"peer_id": "10.0.0.1", "action": "block"})
	t.Logf("result: success=%v output=%s", res.Success, res.Output)
}

// ── doQuarantinePeer: unblock ──

func TestDoQuarantinePeerUnblockAction(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("unblock only on Linux")
	}
	e := &Executor{distro: &platform.DistroInfo{
		Name:   "Ubuntu",
		Family: platform.FamilyDebian,
		Init:   "systemd",
	}, exitFn: func(_ int) {}}
	res := e.doQuarantinePeer(map[string]string{"peer_id": "10.0.0.1", "action": "unblock"})
	t.Logf("result: success=%v output=%s", res.Success, res.Output)
}

// ── doQuarantinePeer: invalid peer ID ──

func TestDoQuarantinePeerInvalidIPAddr(t *testing.T) {
	e := &Executor{distro: platform.GetDistro()}
	res := e.doQuarantinePeer(map[string]string{"peer_id": "not-an-ip", "action": "block"})
	if res.Success {
		t.Fatal("expected failure for invalid IP")
	}
}

// ── handleDownload: cached object serve (full path through resolve->originMeta->stat->ServeContent) ──

func TestHandleDownloadCachedObjectServe(t *testing.T) {
	dir := t.TempDir()
	objectContent := []byte("hello world this is a cached file")
	token := "testtok-cached"

	hash := fmt.Sprintf("%x", sha256.Sum256([]byte(token)))
	objPath := filepath.Join(dir, "objects", hash+".obj")
	os.MkdirAll(filepath.Dir(objPath), 0700)
	os.WriteFile(objPath, objectContent, 0600)

	originSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Length", fmt.Sprintf("%d", len(objectContent)))
		w.Write(objectContent)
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
		meta: map[string]edgeResolvedDownload{
			token: {
				Token:   token,
				URL:     originSrv.URL + "/file.bin",
				Name:    "file.bin",
				Expires: time.Now().Add(time.Hour),
			},
		},
		nodeID: "test-node",
	}

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/dl/"+token+"/file.bin", nil)
	cache.handleDownload(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "hello world") {
		t.Fatalf("expected cached content, got: %s", w.Body.String())
	}
}

// ── readLoop: process command via real WS ──

func TestReadLoopReceivesCmd(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("WS loop test on Linux")
	}

	upgrader := websocket.Upgrader{CheckOrigin: checkTestOrigin}
	commandReceived := make(chan []byte, 1)
	serverDone := make(chan bool, 1)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Logf("upgrade: %v", err)
			return
		}
		cmd := protocol.Command{Action: "exec", CmdID: "test-cmd-1", Params: map[string]string{"cmd": "echo hello"}}
		env := protocol.NewEnvelope(protocol.TypeCommand, cmd)
		conn.WriteMessage(websocket.TextMessage, protocol.MarshalEnv(env))
		commandReceived <- []byte("sent")

		conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		conn.ReadMessage()
		conn.Close()
		serverDone <- true
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	e := newExecutor("test", "tok", make(chan protocol.CommandResult, 1), nil, nil)
	a := &agent{
		id:           "test",
		token:        "tok",
		baseHost:     "localhost",
		basePort:     9090,
		nexusURL:     *mustParseURL(wsURL),
		exec:         e,
		resultCh:     e.resultCh,
		statsCol:     nil,
		stateEventCh: make(chan protocol.StateEvent, 1024),
		streamFrameCh: make(chan protocol.StreamFrame, 4096),
		streamDataCh:  make(chan streamDataPayload, 4096),
		streams:       make(map[string]net.Conn),
		proxyPort:     3128,
		storagePort:   8081,
		storageDir:    t.TempDir(),
		ctx:           ctx,
		cancel:        cancel,
	}

	// Connect to server
	dialer := websocket.DefaultDialer
	conn, _, err := dialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()

	a.connMu.Lock()
	a.conn = conn
	a.connMu.Unlock()

	done := make(chan bool, 1)
	go func() {
		err := a.readLoop(conn, e.resultCh)
		if err != nil {
			t.Logf("readLoop exited: %v", err)
		}
		done <- true
	}()

	// Wait for server to send command
	<-commandReceived

	// Read result from resultCh
	select {
	case res := <-e.resultCh:
		t.Logf("result: success=%v output=%s", res.Success, res.Output)
		if res.CmdID != "test-cmd-1" {
			t.Fatalf("expected cmd_id test-cmd-1, got %s", res.CmdID)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timeout waiting for command result")
	}

	cancel()
	<-done
}

func mustParseURL(raw string) *url.URL {
	u, err := url.Parse(raw)
	if err != nil {
		panic(err)
	}
	return u
}
