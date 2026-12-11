package main

import (
	"crypto/tls"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gorilla/websocket"
	"github.com/omega-vps/protocol"
)

func TestDownloadOriginIPPolicyBlocksPrivateRanges(t *testing.T) {
	privateIPs := []string{"127.0.0.1", "10.0.0.1", "172.16.0.1", "192.168.1.1", "169.254.1.1", "::1"}
	for _, raw := range privateIPs {
		if !isPrivateOriginIP(net.ParseIP(raw)) {
			t.Fatalf("%s should be blocked", raw)
		}
	}
	if isPrivateOriginIP(net.ParseIP("8.8.8.8")) {
		t.Fatalf("public resolver IP should not be classified private")
	}
}

func TestAPILogMiddlewarePreservesWebSocketUpgrade(t *testing.T) {
	handler := apiLogMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Fatalf("websocket upgrade failed inside handler: %v", err)
		}
		_ = conn.Close()
	}))

	server := httptest.NewTLSServer(handler)
	defer server.Close()

	dialer := websocket.Dialer{
		Subprotocols: []string{protocol.BinaryProtocolName},
		TLSClientConfig: &tls.Config{
			InsecureSkipVerify: true,
		},
	}

	url := "wss" + server.URL[len("https"):]
	conn, resp, err := dialer.Dial(url, nil)
	if err != nil {
		status := "<nil>"
		if resp != nil {
			status = resp.Status
		}
		t.Fatalf("dial through apiLogMiddleware failed: %v status=%s", err, status)
	}
	_ = conn.Close()
}
