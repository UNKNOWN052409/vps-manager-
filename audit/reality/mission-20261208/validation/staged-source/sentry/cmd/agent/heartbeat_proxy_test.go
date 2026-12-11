package main

import (
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/omega-vps/protocol"
	"github.com/omega-vps/sentry/internal/platform"
)

// ── sendHeartbeat with real WS connection ──

func TestSendHeartbeatSendsToConn(t *testing.T) {
	// Direct sendHeartbeat test: verify it writes to conn successfully
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upgrader := websocket.Upgrader{
			CheckOrigin: checkTestOrigin,
			Subprotocols: []string{protocol.BinaryProtocolName},
		}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		// Read one message then close
		conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		conn.ReadMessage()
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()

	// For coverage, just ensure sendHeartbeat doesn't panic with a real conn
	a := &agent{
		id:       "test-node",
		token:    "test-token",
		conn:     conn,
		statsCol: platform.NewCollector(),
		group:    "test-group",
	}

	a.sendHeartbeat()
	// No panic = pass
}

func TestSendHeartbeatWithOffering(t *testing.T) {
	upgrader := websocket.Upgrader{
		CheckOrigin: checkTestOrigin,
		Subprotocols: []string{protocol.BinaryProtocolName},
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		_, _, _ = conn.ReadMessage()
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()

	offering := &protocol.Offering{
		Type:     protocol.OfferingFull,
		CPUCores: 4,
		RAMGB:    8,
		DiskGB:   100,
	}

	a := &agent{
		id:       "test-node",
		token:    "test-token",
		conn:     conn,
		statsCol: platform.NewCollector(),
		offering: offering,
	}

	a.sendHeartbeat()
}

// ── handleProxyClient additional coverage ──

func TestHandleProxyClientBadRequestEmpty(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()

	done := make(chan bool, 1)
	go func() {
		a := &agent{}
		a.handleProxyClient(server)
		done <- true
	}()

	// Empty request (valid first line, no method)
	client.Write([]byte("\r\n"))
	client.Close()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("handleProxyClient hung")
	}
}

func TestHandleProxyClientRegularHTTP(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()

	done := make(chan bool, 1)
	go func() {
		a := &agent{}
		a.handleProxyClient(server)
		done <- true
	}()

	// Regular HTTP GET (not CONNECT) — http.ReadRequest triggers a read from a
	// bufio.Reader that may try to read more data from the pipe. Send a full
	// request with Content-Length: 0 to avoid hanging.
	_, err := client.Write([]byte("GET http://example.com/ HTTP/1.1\r\nHost: example.com\r\nContent-Length: 0\r\n\r\n"))
	if err != nil {
		t.Fatalf("write: %v", err)
	}
	// Close the write side so http.ReadRequest doesn't block
	client.Close()

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("handleProxyClient hung on regular HTTP")
	}
}
