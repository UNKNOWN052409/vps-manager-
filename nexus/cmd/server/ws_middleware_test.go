package main

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gorilla/websocket"
	"github.com/omega-vps/protocol"
)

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
