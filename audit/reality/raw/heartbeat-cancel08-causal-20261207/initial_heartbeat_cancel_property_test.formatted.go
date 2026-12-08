package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/omega-vps/protocol"
	"github.com/omega-vps/sentry/internal/platform"
)

// The gate starts after the HTTP upgrade. Closing the private transport must
// unblock its first application Write; no socket-buffer pressure or sleeps are
// used to arrange cancellation. The success mode cancels after the real first
// Write succeeds, before connectLoop can publish it.
type heartbeatCancelConn struct {
	net.Conn
	a                    *agent
	cancelAfterSuccess   bool
	upgraded             atomic.Bool
	header               []byte
	attempt              chan struct{}
	closed               chan struct{}
	closeOnce            sync.Once
	writes               atomic.Int32
	firstSucceeded       atomic.Bool
	publishedAfterCancel atomic.Bool
}

func (c *heartbeatCancelConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if n > 0 && !c.upgraded.Load() {
		c.header = append(c.header, p[:n]...)
		if bytes.Contains(c.header, []byte("\r\n\r\n")) {
			c.upgraded.Store(true)
			c.header = nil
		}
	}
	return n, err
}

func (c *heartbeatCancelConn) Write(p []byte) (int, error) {
	if !c.upgraded.Load() {
		return c.Conn.Write(p)
	}
	if c.writes.Add(1) != 1 {
		return c.Conn.Write(p)
	}
	close(c.attempt)
	if c.cancelAfterSuccess {
		n, err := c.Conn.Write(p)
		if err == nil && n == len(p) {
			c.firstSucceeded.Store(true)
			c.a.cancel()
		}
		return n, err
	}
	<-c.closed
	return 0, net.ErrClosed
}

func (c *heartbeatCancelConn) SetWriteDeadline(deadline time.Time) error {
	if c.a.ctx.Err() != nil {
		c.a.connMu.RLock()
		published := c.a.conn != nil
		c.a.connMu.RUnlock()
		if published {
			c.publishedAfterCancel.Store(true)
		}
	}
	return c.Conn.SetWriteDeadline(deadline)
}

func (c *heartbeatCancelConn) Close() error {
	err := c.Conn.Close()
	c.closeOnce.Do(func() { close(c.closed) })
	return err
}

func startHeartbeatCancelFixture(t *testing.T, cancelAfterSuccess bool) (*agent, <-chan *heartbeatCancelConn, <-chan struct{}) {
	t.Helper()
	t.Setenv("SENTRY_DISABLE_STORAGE", "false")
	ctx, cancel := context.WithCancel(context.Background())
	var peersMu sync.Mutex
	var peers []*websocket.Conn
	upgrader := websocket.Upgrader{Subprotocols: []string{protocol.BinaryProtocolName}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		peersMu.Lock()
		peers = append(peers, conn)
		peersMu.Unlock()
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}))
	endpoint, err := url.Parse("ws" + strings.TrimPrefix(server.URL, "http") + "/ws")
	if err != nil {
		cancel()
		server.Close()
		t.Fatal(err)
	}
	port, err := strconv.Atoi(endpoint.Port())
	if err != nil {
		cancel()
		server.Close()
		t.Fatal(err)
	}
	a := &agent{
		id: "heartbeat-cancel-node", token: "isolated-fixture-token", group: "heartbeat-cancel-group",
		baseHost: endpoint.Hostname(), basePort: port, nexusURL: *endpoint,
		statsCol: platform.NewCollector(), capacityInventory: initialHeartbeatInventory{},
		storagePort: 8081, storageDir: "/isolated-fixture-storage", tlsConf: &tls.Config{MinVersion: tls.VersionTLS12},
		ctx: ctx, cancel: cancel, stateEventCh: make(chan protocol.StateEvent, 4),
	}
	first := make(chan *heartbeatCancelConn, 1)
	var transport atomic.Pointer[heartbeatCancelConn]
	originalDialer := websocket.DefaultDialer
	dialer := *originalDialer
	dialer.Proxy = nil
	dialer.NetDial = nil
	dialer.HandshakeTimeout = 3 * time.Second
	dialer.NetDialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		conn, err := (&net.Dialer{}).DialContext(ctx, network, address)
		if err != nil {
			return nil, err
		}
		gated := &heartbeatCancelConn{Conn: conn, a: a, cancelAfterSuccess: cancelAfterSuccess,
			attempt: make(chan struct{}), closed: make(chan struct{})}
		transport.Store(gated)
		first <- gated
		return gated, nil
	}
	websocket.DefaultDialer = &dialer
	done := make(chan struct{})
	t.Cleanup(func() {
		defer func() { websocket.DefaultDialer = originalDialer }()
		cancel()
		if conn := transport.Load(); conn != nil {
			_ = conn.Close()
		}
		peersMu.Lock()
		for _, peer := range peers {
			_ = peer.Close()
		}
		peersMu.Unlock()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Error("actual connectLoop failed to join after fixture transport cleanup")
		}
		server.Close()
	})
	go func() {
		defer close(done)
		a.connectLoop(make(chan protocol.CommandResult))
	}()
	return a, first, done
}

func awaitHeartbeatCancelWrite(t *testing.T, first <-chan *heartbeatCancelConn) *heartbeatCancelConn {
	t.Helper()
	var conn *heartbeatCancelConn
	select {
	case conn = <-first:
	case <-time.After(5 * time.Second):
		t.Fatal("actual connectLoop did not dial cancellation fixture")
	}
	select {
	case <-conn.attempt:
	case <-time.After(5 * time.Second):
		t.Fatal("actual connectLoop did not enter initial transport Write")
	}
	return conn
}

func TestConnectLoopCancelBlockedInitialWriteClosesPrivateTransportProperty(t *testing.T) {
	a, first, done := startHeartbeatCancelFixture(t, false)
	conn := awaitHeartbeatCancelWrite(t, first)
	a.connMu.RLock()
	published := a.conn != nil
	a.connMu.RUnlock()
	if published {
		t.Fatal("initial transport was published before its first Write completed")
	}
	a.cancel()
	select {
	case <-conn.closed:
	case <-time.After(2 * time.Second):
		t.Fatal("cancellation did not close the unpublished transport while its initial Write was blocked")
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("connectLoop did not stop after cancellation released initial Write")
	}
	if conn.writes.Load() != 1 || conn.publishedAfterCancel.Load() {
		t.Fatal("cancelled initial connection reached post-publication writers")
	}
	a.connMu.RLock()
	defer a.connMu.RUnlock()
	if a.conn != nil {
		t.Fatal("cancelled initial connection remained published")
	}
}

func TestConnectLoopCancelAfterInitialWritePreventsPublicationProperty(t *testing.T) {
	a, first, done := startHeartbeatCancelFixture(t, true)
	conn := awaitHeartbeatCancelWrite(t, first)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("connectLoop did not stop after cancellation at initial Write completion")
	}
	if !conn.firstSucceeded.Load() || a.ctx.Err() == nil {
		t.Fatal("fixture did not complete a successful initial Write before cancelling")
	}
	select {
	case <-conn.closed:
	default:
		t.Fatal("cancelled successful initial transport was not closed")
	}
	if conn.publishedAfterCancel.Load() || conn.writes.Load() != 1 {
		t.Fatal("successful initial Write was followed by publication/startup traffic after cancellation")
	}
	a.connMu.RLock()
	defer a.connMu.RUnlock()
	if a.conn != nil {
		t.Fatal("connection cancelled before publication remained published")
	}
}
