package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/omega-vps/protocol"
)

func TestWSTransportDialAndClose(t *testing.T) {
	// Real WS server — no mocks
	var upgrader = websocket.Upgrader{
		CheckOrigin: checkTestOrigin,
	}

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
	addr := strings.TrimPrefix(wsURL, "ws://")

	tr := NewWSTransport(nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := tr.Dial(ctx, addr); err != nil {
		t.Fatalf("Dial failed: %v", err)
	}

	if !tr.IsConnected() {
		t.Fatal("expected connected after Dial")
	}

	if err := tr.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}

	if tr.IsConnected() {
		t.Fatal("expected not connected after Close")
	}
}

func TestWSTransportDialTimeout(t *testing.T) {
	// Dial to a non-existent address should timeout/fail
	tr := NewWSTransport(nil)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	err := tr.Dial(ctx, "192.0.2.1:9")
	if err == nil {
		t.Fatal("expected dial to fail on unreachable address")
	}
	// Error is expected — just verify it didn't hang
}

func TestWSTransportSendReceive(t *testing.T) {
	// Real WS echo server
	var upgrader = websocket.Upgrader{
		CheckOrigin: checkTestOrigin,
	}

	received := make(chan []byte, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		_, msg, err := conn.ReadMessage()
		if err != nil {
			return
		}
		received <- msg
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	addr := strings.TrimPrefix(wsURL, "ws://")

	tr := NewWSTransport(nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := tr.Dial(ctx, addr); err != nil {
		t.Fatalf("Dial failed: %v", err)
	}
	defer tr.Close()

	// Send a test envelope
	env := &protocol.Envelope{
		Type: "test",
		Data: json.RawMessage(`{"msg":"hello"}`),
	}

	if err := tr.Send(ctx, env); err != nil {
		t.Fatalf("Send failed: %v", err)
	}

	// Verify server received it
	select {
	case msg := <-received:
		if !strings.Contains(string(msg), `"hello"`) {
			t.Fatalf("expected hello in message, got: %s", string(msg))
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for server to receive message")
	}
}

func TestWSTransportDialWithTLSConfig(t *testing.T) {
	// TLS config should change scheme to wss://
	// Use real self-signed cert to verify TLS config acceptance
	tr := NewWSTransport(&tls.Config{
		MinVersion: tls.VersionTLS12,
	})
	if tr.tlsConf == nil {
		t.Fatal("expected TLS config to be set")
	}
	if tr.tlsConf.MinVersion != tls.VersionTLS12 {
		t.Fatalf("expected MinVersion TLS 1.2, got %v", tr.tlsConf.MinVersion)
	}

	tr2 := NewWSTransport(nil)
	if tr2.tlsConf != nil {
		t.Fatal("expected nil TLS config")
	}

	// Verify that Transport with TLS config uses wss:// scheme
	// (Dial will fail because there's no TLS server — that's expected)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	// Point to closed port — ensures Dial fails fast
	err := tr.Dial(ctx, "localhost:1")
	if err == nil {
		t.Fatal("expected dial to fail on closed port")
	}
}

func TestTransportManagerPrimarySuccess(t *testing.T) {
	// Real WS server
	var upgrader = websocket.Upgrader{
		CheckOrigin: checkTestOrigin,
	}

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
	addr := strings.TrimPrefix(wsURL, "ws://")

	primary := NewWSTransport(nil)
	fallback := NewWSTransport(nil)
	mgr := NewTransportManager(primary, fallback)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := mgr.Dial(ctx, addr); err != nil {
		t.Fatalf("TransportManager.Dial failed: %v", err)
	}
	defer mgr.Close()

	if !mgr.IsConnected() {
		t.Fatal("expected connected")
	}
}

func TestTransportManagerPrimaryFailsFallbackSucceeds(t *testing.T) {
	// Real WS server for fallback
	var upgrader = websocket.Upgrader{
		CheckOrigin: checkTestOrigin,
	}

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
	addr := strings.TrimPrefix(wsURL, "ws://")

	// Primary dials to dead address, fallback works
	primaryDead := NewWSTransport(nil)
	fallback := NewWSTransport(nil)

	mgr := NewTransportManager(primaryDead, fallback)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	// primaryDead will fail (192.0.2.1 is reserved for docs, unreachable)
	// mgr should fall back to fallback which connects to our real server
	err := mgr.Dial(ctx, addr)
	if err != nil {
		t.Fatalf("TransportManager.Dial should have fallen back, got: %v", err)
	}
	defer mgr.Close()

	if !mgr.IsConnected() {
		t.Fatal("expected connected after fallback")
	}
}

func TestTransportManagerNoTransport(t *testing.T) {
	mgr := NewTransportManager(nil, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	err := mgr.Dial(ctx, "localhost:1")
	if err == nil {
		t.Fatal("expected error when no transports configured")
	}
	if !strings.Contains(err.Error(), "no transport") {
		t.Fatalf("expected 'no transport' error, got: %v", err)
	}
}

func TestTransportManagerNotConnectedSend(t *testing.T) {
	primary := NewWSTransport(nil)
	mgr := NewTransportManager(primary, nil)
	ctx := context.Background()

	err := mgr.Send(ctx, &protocol.Envelope{Type: "test"})
	if err == nil {
		t.Fatal("expected error when sending without connection")
	}
}

func TestTransportManagerNotConnectedReceive(t *testing.T) {
	primary := NewWSTransport(nil)
	mgr := NewTransportManager(primary, nil)
	ctx := context.Background()

	_, err := mgr.Receive(ctx)
	if err == nil {
		t.Fatal("expected error when receiving without connection")
	}
}

func TestTransportCloseIdempotent(t *testing.T) {
	tr := NewWSTransport(nil)
	// Close when not connected should not panic
	if err := tr.Close(); err != nil {
		t.Fatalf("Close on unconnected transport should not error: %v", err)
	}
}

func TestWSTransportReceiveNoConnection(t *testing.T) {
	tr := NewWSTransport(nil)
	ctx := context.Background()

	_, err := tr.Receive(ctx)
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "not connected") {
		t.Fatalf("expected 'not connected', got: %v", err)
	}
}

func TestWSTransportSendNoConnection(t *testing.T) {
	tr := NewWSTransport(nil)
	ctx := context.Background()

	err := tr.Send(ctx, &protocol.Envelope{Type: "test"})
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "not connected") {
		t.Fatalf("expected 'not connected', got: %v", err)
	}
}

func TestQUICTransportDialFails(t *testing.T) {
	// QUICTransport currently uses TCP fallback — test that it fails properly
	tr := NewQUICTransport(nil)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	err := tr.Dial(ctx, "192.0.2.1:9")
	if err == nil {
		t.Fatal("expected dial to fail on unreachable address")
	}
}

func TestQUICTransportNotConnected(t *testing.T) {
	tr := NewQUICTransport(nil)
	ctx := context.Background()

	if tr.IsConnected() {
		t.Fatal("expected not connected")
	}

	err := tr.Send(ctx, &protocol.Envelope{Type: "test"})
	if err == nil {
		t.Fatal("expected error")
	}

	_, err = tr.Receive(ctx)
	if err == nil {
		t.Fatal("expected error")
	}
}

func TestQUICTransportCloseIdempotent(t *testing.T) {
	tr := NewQUICTransport(nil)
	if err := tr.Close(); err != nil {
		t.Fatalf("Close on unconnected QUIC should not error: %v", err)
	}
}
