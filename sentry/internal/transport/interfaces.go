// Package transport provides the secure transport layer for communication
// between the agent and Nexus. Supports WebSocket today with future:
// TCP, QUIC, HTTP/3, Unix sockets, Named Pipes, TLS, mTLS, Compression, Multiplexing.
package transport

import (
	"context"
	"crypto/tls"
	"net"
	"time"
)

// ConnState describes the transport connection state.
type ConnState int

const (
	StateDisconnected  ConnState = iota
	StateConnecting
	StateConnected
	StateReconnecting
	StateClosed
)

// String returns the state name.
func (s ConnState) String() string {
	switch s {
	case StateDisconnected:
		return "disconnected"
	case StateConnecting:
		return "connecting"
	case StateConnected:
		return "connected"
	case StateReconnecting:
		return "reconnecting"
	case StateClosed:
		return "closed"
	default:
		return "unknown"
	}
}

// Connection is a generic transport connection.
type Connection interface {
	// Send writes data to the connection.
	Send(ctx context.Context, data []byte) error

	// Receive reads data from the connection.
	Receive(ctx context.Context) ([]byte, error)

	// Close closes the connection.
	Close() error

	// IsSecure returns true if the connection is encrypted.
	IsSecure() bool

	// LocalAddr returns the local address.
	LocalAddr() net.Addr

	// RemoteAddr returns the remote address.
	RemoteAddr() net.Addr
}

// Dialer establishes outbound connections.
type Dialer interface {
	// Dial connects to the given address.
	Dial(ctx context.Context, addr string) (Connection, error)

	// Scheme returns the transport scheme (e.g., "ws", "wss", "quic").
	Scheme() string
}

// Listener accepts inbound connections.
type Listener interface {
	// Accept waits for and returns the next connection.
	Accept(ctx context.Context) (Connection, error)

	// Close stops listening.
	Close() error

	// Addr returns the listener's address.
	Addr() net.Addr
}

// ConnStateListener receives connection state changes.
type ConnStateListener interface {
	OnStateChange(old, new ConnState)
}

// Config holds transport configuration.
type Config struct {
	// Address is the Nexus server address.
	Address string

	// TLS config for secure connections.
	TLS *tls.Config

	// InsecureSkipVerify skips TLS cert verification (dev only).
	InsecureSkipVerify bool

	// ReadBufferSize for the transport.
	ReadBufferSize int

	// WriteBufferSize for the transport.
	WriteBufferSize int

	// HandshakeTimeout for initial connection.
	HandshakeTimeout time.Duration

	// EnableCompression enables transport-level compression.
	EnableCompression bool

	// Subprotocols to negotiate.
	Subprotocols []string
}

// Manager controls all transport connections.
type Manager interface {
	// Connect establishes the primary connection.
	Connect(ctx context.Context) (Connection, error)

	// Disconnect closes the primary connection.
	Disconnect(ctx context.Context) error

	// Reconnect closes and re-establishes the connection.
	Reconnect(ctx context.Context) error

	// State returns the current connection state.
	State() ConnState

	// OnStateChange registers a listener.
	OnStateChange(l ConnStateListener)

	// Connection returns the active connection (nil if disconnected).
	Connection() Connection

	// Close shuts down the transport manager.
	Close() error
}
