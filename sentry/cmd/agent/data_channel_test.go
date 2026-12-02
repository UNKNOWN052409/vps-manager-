package main

import (
	"net"
	"os"
	"strings"
	"testing"
	"time"
)

// ── doOpenDataChannel tests ──

func TestOpenDataChannelMissingParams(t *testing.T) {
	e := newExecutor("test", "tok", nil, nil, nil)
	res := e.doOpenDataChannel(map[string]string{})
	if res.Success {
		t.Fatalf("expected failure for empty params, got success")
	}
	if !strings.Contains(res.Output, "missing") {
		t.Fatalf("expected 'missing required params', got: %s", res.Output)
	}
}

func TestOpenDataChannelInvalidPort(t *testing.T) {
	e := newExecutor("test", "tok", nil, nil, nil)
	res := e.doOpenDataChannel(map[string]string{
		"channel_id": "ch1",
		"peer_ip":    "127.0.0.1",
		"peer_port":  "abc",
		"token":      "tok",
		"direction":  "send",
	})
	if res.Success {
		t.Fatalf("expected failure for invalid port, got success")
	}
	if !strings.Contains(res.Output, "peer_port") {
		t.Fatalf("expected 'invalid peer_port', got: %s", res.Output)
	}
}

func TestOpenDataChannelUnknownDirection(t *testing.T) {
	e := newExecutor("test", "tok", nil, nil, nil)
	res := e.doOpenDataChannel(map[string]string{
		"channel_id": "ch1",
		"peer_ip":    "127.0.0.1",
		"peer_port":  "9000",
		"token":      "tok",
		"direction":  "invalid",
	})
	if res.Success {
		t.Fatalf("expected failure for unknown direction, got success")
	}
	if !strings.Contains(res.Output, "direction") {
		t.Fatalf("expected 'unknown direction', got: %s", res.Output)
	}
}

func TestOpenDataChannelReceiveAndSend(t *testing.T) {
	dir := t.TempDir()
	filePath := dir + "/received.dat"

	e := newExecutor("test-node", "test-token", nil, nil, nil)

	res := e.doOpenDataChannel(map[string]string{
		"channel_id": "e2e-test",
		"peer_ip":    "127.0.0.1",
		"peer_port":  "0",
		"token":      "secret123",
		"file_path":  filePath,
		"direction":  "receive",
	})
	if !res.Success {
		t.Fatalf("receive start failed: %s", res.Output)
	}

	prefix := "listening on port "
	idx := strings.Index(res.Output, prefix)
	if idx < 0 {
		t.Fatalf("could not find port in output: %s", res.Output)
	}
	portStr := strings.Fields(res.Output[idx+len(prefix):])[0]

	// The receive goroutine starts listener then accept. Give it time.
	var conn net.Conn
	var err error
	for i := 0; i < 5; i++ {
		conn, err = net.DialTimeout("tcp", "127.0.0.1:"+portStr, 2*time.Second)
		if err == nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("dial receiver after retries: %v", err)
	}
	defer conn.Close()

	_, err = conn.Write([]byte("secret123\n"))
	if err != nil {
		t.Fatalf("write token: %v", err)
	}

	resp := make([]byte, 16)
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	n, err := conn.Read(resp)
	if err != nil {
		t.Fatalf("read auth resp: %v", err)
	}
	if strings.TrimSpace(string(resp[:n])) != "AUTH_OK" {
		t.Fatalf("auth failed: %s", string(resp[:n]))
	}

	data := []byte("hello-world-data-channel")
	_, err = conn.Write(data)
	if err != nil {
		t.Fatalf("write data: %v", err)
	}
	conn.Close()

	time.Sleep(300 * time.Millisecond)

	received, err := os.ReadFile(filePath)
	if err != nil {
		t.Fatalf("read received file: %v", err)
	}
	if string(received) != string(data) {
		t.Fatalf("received data mismatch: got %q, want %q", string(received), string(data))
	}
}

func TestOpenDataChannelSendMissingFile(t *testing.T) {
	e := newExecutor("test", "tok", nil, nil, nil)
	res := e.doOpenDataChannel(map[string]string{
		"channel_id": "ch2",
		"peer_ip":    "127.0.0.1",
		"peer_port":  "9999",
		"token":      "tok",
		"file_path":  "/nonexistent/file.dat",
		"direction":  "send",
	})
	if !res.Success {
		t.Fatalf("send start should succeed immediately (error is async): %s", res.Output)
	}
	if !strings.Contains(res.Output, "sending") {
		t.Fatalf("expected 'sending', got: %s", res.Output)
	}
}

func TestOpenDataChannelReceiveWithBadToken(t *testing.T) {
	e := newExecutor("test", "tok", nil, nil, nil)

	res := e.doOpenDataChannel(map[string]string{
		"channel_id": "bad-token-test",
		"peer_ip":    "127.0.0.1",
		"peer_port":  "0",
		"token":      "expected-token",
		"file_path":  t.TempDir() + "/out.dat",
		"direction":  "receive",
	})
	if !res.Success {
		t.Fatalf("receive start failed: %s", res.Output)
	}

	prefix := "listening on port "
	idx := strings.Index(res.Output, prefix)
	if idx < 0 {
		t.Fatalf("no port in output: %s", res.Output)
	}
	portStr := strings.Fields(res.Output[idx+len(prefix):])[0]

	// Retry dial to give goroutine time to call Accept
	var conn net.Conn
	var err error
	for i := 0; i < 5; i++ {
		conn, err = net.DialTimeout("tcp", "127.0.0.1:"+portStr, 2*time.Second)
		if err == nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("dial after retries: %v", err)
	}
	defer conn.Close()

	conn.Write([]byte("WRONG_TOKEN\n"))
	resp := make([]byte, 64)
	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	conn.Read(resp)
	// Should fail gracefully — no crash
}
