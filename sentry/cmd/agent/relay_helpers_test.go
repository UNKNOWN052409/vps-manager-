//go:build linux

package main

import (
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gorilla/websocket"
)

// listenUnix opens the unix listener the relay test serves on (WSL's
// localhost TCP is unusable; unix sockets are the co-located transport).
func listenUnix(path string) (net.Listener, error) {
	return net.Listen("unix", path)
}

// extractUnixPath recovers the socket path from the httptest server.
func extractUnixPath(t *testing.T, srv *httptest.Server) string {
	t.Helper()
	if ln, ok := srv.Listener.(*net.UnixListener); ok {
		return ln.Addr().String()
	}
	t.Fatal("server is not on a unix socket")
	return ""
}

// dialUnix opens a websocket to the unix-socket server.
func dialUnix(sockPath, path string) (*websocket.Conn, error) {
	d := websocket.Dialer{
		NetDial: func(network, addr string) (net.Conn, error) {
			return net.Dial("unix", sockPath)
		},
	}
	conn, _, err := d.Dial("ws://relay"+path, nil)
	return conn, err
}

var _ = http.StatusOK
