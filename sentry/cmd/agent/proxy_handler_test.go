package main

import (
	"io"
	"net"
	"testing"
	"time"
)

// ── handleProxyClient ──
// Tests the forward proxy handler with real net.Pipe() connections.

func TestHandleProxyClientInvalidMethodV2(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()

	done := make(chan bool, 1)
	go func() {
		a := &agent{}
		a.handleProxyClient(server)
		done <- true
	}()

	// Send invalid request (not enough parts)
	_, err := client.Write([]byte("INVALID\r\n\r\n"))
	if err != nil {
		t.Fatalf("write: %v", err)
	}

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("handleProxyClient did not return")
	}
}

func TestHandleProxyClientConnectToUnreachable(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()

	done := make(chan bool, 1)
	go func() {
		a := &agent{}
		a.handleProxyClient(server)
		done <- true
	}()

	// CONNECT to unreachable target
	_, err := client.Write([]byte("CONNECT 127.0.0.1:1 HTTP/1.1\r\nHost: 127.0.0.1:1\r\n\r\n"))
	if err != nil {
		t.Fatalf("write: %v", err)
	}

	// Should get 502 Bad Gateway
	resp := make([]byte, 1024)
	n, err := client.Read(resp)
	if err != nil && err != io.EOF {
		t.Fatalf("read: %v", err)
	}
	if !contains(string(resp[:n]), "502") {
		t.Fatalf("expected 502, got: %s", string(resp[:n]))
	}

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("handleProxyClient did not return")
	}
}

func TestHandleProxyClientShortRead(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()

	done := make(chan bool, 1)
	go func() {
		a := &agent{}
		a.handleProxyClient(server)
		done <- true
	}()

	// Send just a partial line (should not crash)
	_, err := client.Write([]byte("GET"))
	if err != nil {
		t.Fatalf("write: %v", err)
	}

	select {
	case <-done:
		// handleProxyClient returns after short read — fine
	case <-time.After(2 * time.Second):
		t.Fatal("handleProxyClient did not return")
	}
}

func TestHandleProxyClientRelativeURL(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()

	done := make(chan bool, 1)
	go func() {
		a := &agent{}
		a.handleProxyClient(server)
		done <- true
	}()

	// Relative URL (no scheme) — handleProxyClient should return silently
	_, err := client.Write([]byte("GET /index.html HTTP/1.1\r\nHost: test\r\n\r\n"))
	if err != nil {
		t.Fatalf("write: %v", err)
	}

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("handleProxyClient did not return")
	}
}

func contains(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}
