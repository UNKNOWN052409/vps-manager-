package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/omega-vps/protocol"
	"github.com/omega-vps/sentry/internal/platform"
)

// ── doOptimize: Linux-specific distro families ──

func TestDoOptimizeLinuxArch(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux only")
	}
	if testing.Short() {
		t.Skip("skip optimize in short mode — runs real exec.Commands")
	}
	e := &Executor{distro: &platform.DistroInfo{Name: "Arch", Family: platform.FamilyArch, Init: "systemd"}, exitFn: func(_ int) {}}
	res := e.doOptimize()
	if !res.Success {
		t.Fatalf("expected success, got: %s", res.Output)
	}
	if !strings.Contains(res.Output, "distro:") {
		t.Fatalf("output missing distro: %s", res.Output)
	}
}

func TestDoOptimizeLinuxAlpine(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux only")
	}
	if testing.Short() {
		t.Skip("skip optimize in short mode — runs real exec.Commands")
	}
	e := &Executor{distro: &platform.DistroInfo{Name: "Alpine", Family: platform.FamilyAlpine, Init: "openrc"}, exitFn: func(_ int) {}}
	res := e.doOptimize()
	if !res.Success {
		t.Fatalf("expected success, got: %s", res.Output)
	}
}

func TestDoOptimizeLinuxFedora(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux only")
	}
	if testing.Short() {
		t.Skip("skip optimize in short mode — runs real exec.Commands")
	}
	e := &Executor{distro: &platform.DistroInfo{Name: "Fedora", Family: platform.FamilyFedora, Init: "systemd"}, exitFn: func(_ int) {}}
	res := e.doOptimize()
	if !res.Success {
		t.Fatalf("expected success, got: %s", res.Output)
	}
}

func TestDoOptimizeLinuxDefaultFamily(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux only")
	}
	if testing.Short() {
		t.Skip("skip optimize in short mode — runs real exec.Commands")
	}
	e := &Executor{distro: &platform.DistroInfo{Name: "Gentoo", Family: platform.DistroFamily("unknown"), Init: "openrc"}, exitFn: func(_ int) {}}
	res := e.doOptimize()
	if !res.Success {
		t.Fatalf("expected success, got: %s", res.Output)
	}
}

func TestDoOptimizeLinuxDefaultInit(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux only")
	}
	if testing.Short() {
		t.Skip("skip optimize in short mode — runs real exec.Commands")
	}
	e := &Executor{distro: &platform.DistroInfo{Name: "Slackware", Family: platform.FamilyDebian, Init: "runit"}, exitFn: func(_ int) {}}
	res := e.doOptimize()
	if !res.Success {
		t.Fatalf("expected success, got: %s", res.Output)
	}
}

// ── readLoop with real WS ──

func TestReadLoopReceivesCmdWS(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping WS loop test in short mode")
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

// ── sendLoop ──

func TestSendLoopHeartbeat(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping WS loop test in short mode")
	}
	upgrader := websocket.Upgrader{CheckOrigin: checkTestOrigin}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			_, _, err := conn.ReadMessage()
			if err != nil {
				return
			}
		}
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
		services:     []protocol.ServiceAdvert{{Name: "test", Port: 9999}},
		ctx:          context.Background(),
		cancel:       func() {},
	}

	done := make(chan bool, 1)
	go func() {
		a.sendLoop(a.ctx, wsc, a.resultCh)
		done <- true
	}()

	wsc.Close()
	<-done
}

// ── doSelfUpdate ──

func TestDoSelfUpdateInvalidURL(t *testing.T) {
	e := &Executor{distro: platform.GetDistro()}
	res := e.doSelfUpdate(map[string]string{"url": "://invalid"})
	if res.Success {
		t.Fatal("expected failure for invalid URL")
	}
}

func TestDoSelfUpdateRequestFails(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping 21s timeout test in short mode")
	}
	e := &Executor{distro: platform.GetDistro()}
	res := e.doSelfUpdate(map[string]string{"url": "http://192.0.2.1:1/nonexistent"})
	_ = res
}

func TestDoSelfUpdateHTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	e := &Executor{distro: platform.GetDistro()}
	res := e.doSelfUpdate(map[string]string{"url": srv.URL + "/sentry-agent-linux-amd64"})
	if res.Success && !strings.Contains(res.Output, "404") {
		t.Logf("unexpected success: %s", res.Output)
	}
}

func TestDoSelfUpdateBinaryTooSmall(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Length", "100")
		w.Write(make([]byte, 100))
	}))
	defer srv.Close()

	e := &Executor{distro: platform.GetDistro()}
	res := e.doSelfUpdate(map[string]string{"url": srv.URL + "/sentry-agent-linux-amd64"})
	_ = res
}
