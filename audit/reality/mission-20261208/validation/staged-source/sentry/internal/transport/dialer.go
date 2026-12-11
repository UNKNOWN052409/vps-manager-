// Package transport provides a real WebSocket-based transport implementation.
package transport

import (
	"context"
	"crypto/tls"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// wsConnection implements Connection over gorilla/websocket.
type wsConnection struct {
	conn      *websocket.Conn
	mu        sync.Mutex
	readMu    sync.Mutex
	closed    bool
	localAddr net.Addr
	remoteAddr net.Addr
	secure    bool
}

func (c *wsConnection) Send(ctx context.Context, data []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return fmt.Errorf("transport: connection closed")
	}
	c.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	return c.conn.WriteMessage(websocket.TextMessage, data)
}

func (c *wsConnection) Receive(ctx context.Context) ([]byte, error) {
	c.readMu.Lock()
	defer c.readMu.Unlock()
	if c.closed {
		return nil, fmt.Errorf("transport: connection closed")
	}
	c.conn.SetReadDeadline(time.Now().Add(60 * time.Second))
	_, data, err := c.conn.ReadMessage()
	return data, err
}

func (c *wsConnection) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil
	}
	c.closed = true
	return c.conn.Close()
}

func (c *wsConnection) IsSecure() bool { return c.secure }

func (c *wsConnection) LocalAddr() net.Addr { return c.localAddr }

func (c *wsConnection) RemoteAddr() net.Addr { return c.remoteAddr }

// WSDialer implements Dialer using gorilla/websocket.
type WSDialer struct {
	tlsConfig *tls.Config
	token     string
}

// NewWSDialer creates a WebSocket dialer.
func NewWSDialer(token string, tlsConfig *tls.Config) *WSDialer {
	return &WSDialer{
		token:     token,
		tlsConfig: tlsConfig,
	}
}

func (d *WSDialer) Dial(ctx context.Context, addr string) (Connection, error) {
	u, err := url.Parse(addr)
	if err != nil {
		return nil, fmt.Errorf("transport: invalid address %q: %w", addr, err)
	}

	// Only allow ws/wss schemes
	switch u.Scheme {
	case "wss", "https":
		u.Scheme = "wss"
	case "ws", "http", "":
		u.Scheme = "ws"
	default:
		return nil, fmt.Errorf("transport: unsupported scheme %q (must be ws:// or wss://)", u.Scheme)
	}

	dialer := websocket.Dialer{
		HandshakeTimeout: 10 * time.Second,
		TLSClientConfig:  d.tlsConfig,
	}

	hdr := http.Header{
		"User-Agent": []string{"Fabric-Agent/1.0"},
	}
	if d.token != "" {
		hdr.Set("Authorization", "Bearer "+d.token)
	}

	slog.Info("[Transport] Dialing", "addr", u.String(), "scheme", u.Scheme)

	conn, _, err := dialer.DialContext(ctx, u.String(), hdr)
	if err != nil {
		return nil, fmt.Errorf("transport: dial: %w", err)
	}

	isSecure := u.Scheme == "wss"

	return &wsConnection{
		conn:       conn,
		localAddr:  conn.LocalAddr(),
		remoteAddr: conn.RemoteAddr(),
		secure:     isSecure,
	}, nil
}

func (d *WSDialer) Scheme() string { return "ws" }

// ManagerImpl implements the Manager interface.
type ManagerImpl struct {
	mu         sync.RWMutex
	dialer     Dialer
	conn       Connection
	state      ConnState
	listeners  []ConnStateListener
	addr       string
	reconnectCh chan struct{}
	closed     bool
}

// NewManager creates a transport manager.
func NewManager(dialer Dialer, addr string) *ManagerImpl {
	return &ManagerImpl{
		dialer:      dialer,
		addr:        addr,
		state:       StateDisconnected,
		reconnectCh: make(chan struct{}, 1),
	}
}

// Connect establishes the primary connection.
func (m *ManagerImpl) Connect(ctx context.Context) (Connection, error) {
	m.setState(StateConnecting)

	conn, err := m.dialer.Dial(ctx, m.addr)
	if err != nil {
		m.setState(StateDisconnected)
		return nil, err
	}

	m.mu.Lock()
	m.conn = conn
	m.mu.Unlock()

	m.setState(StateConnected)
	return conn, nil
}

// Disconnect closes the primary connection.
func (m *ManagerImpl) Disconnect(ctx context.Context) error {
	m.mu.Lock()
	conn := m.conn
	m.conn = nil
	m.closed = true
	m.mu.Unlock()

	if conn != nil {
		return conn.Close()
	}
	return nil
}

// Reconnect closes and re-establishes the connection.
func (m *ManagerImpl) Reconnect(ctx context.Context) error {
	m.mu.Lock()
	if m.conn != nil {
		m.conn.Close()
		m.conn = nil
	}
	m.mu.Unlock()

	m.setState(StateReconnecting)
	return m.reconnectWithBackoff(ctx)
}

// State returns the current connection state.
func (m *ManagerImpl) State() ConnState {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.state
}

// OnStateChange registers a listener.
func (m *ManagerImpl) OnStateChange(l ConnStateListener) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.listeners = append(m.listeners, l)
}

// Connection returns the active connection.
func (m *ManagerImpl) Connection() Connection {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.conn
}

// Close shuts down the transport manager.
func (m *ManagerImpl) Close() error {
	m.mu.Lock()
	m.closed = true
	conn := m.conn
	m.conn = nil
	m.mu.Unlock()

	if conn != nil {
		return conn.Close()
	}
	return nil
}

func (m *ManagerImpl) reconnectWithBackoff(ctx context.Context) error {
	baseDelay := 500 * time.Millisecond
	maxDelay := 5 * time.Second

	for attempt := 1; attempt <= 3; attempt++ {
		conn, err := m.dialer.Dial(ctx, m.addr)
		if err == nil {
			m.mu.Lock()
			m.conn = conn
			m.mu.Unlock()
			m.setState(StateConnected)
			return nil
		}

		slog.Warn("[Transport] Reconnect failed", "attempt", attempt, "error", err)

		delay := time.Duration(int64(baseDelay) * (1 << (attempt - 1)))
		if delay > maxDelay {
			delay = maxDelay
		}

		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	m.setState(StateDisconnected)
	return fmt.Errorf("transport: reconnect exhausted")
}

func (m *ManagerImpl) setState(s ConnState) {
	m.mu.Lock()
	old := m.state
	m.state = s
	listeners := make([]ConnStateListener, len(m.listeners))
	copy(listeners, m.listeners)
	m.mu.Unlock()

	for _, l := range listeners {
		l.OnStateChange(old, s)
	}
}
