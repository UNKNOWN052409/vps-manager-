//go:build windows

package main

import (
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gorilla/websocket"
)

// On Windows the co-located transport is localhost TCP; the fake relay
// serves on a loopback listener instead of a unix socket.
func listenUnix(path string) (net.Listener, error) {
	return net.Listen("tcp", "127.0.0.1:0")
}

func extractUnixPath(t *testing.T, srv *httptest.Server) string {
	t.Helper()
	if ln, ok := srv.Listener.(*net.TCPListener); ok {
		return ln.Addr().String()
	}
	t.Fatal("server is not on TCP")
	return ""
}

func dialUnix(sockPath, path string) (*websocket.Conn, error) {
	u := "ws://" + sockPath + path
	conn, _, err := websocket.DefaultDialer.Dial(u, nil)
	return conn, err
}

var _ = strings.HasPrefix
var _ = http.StatusOK
