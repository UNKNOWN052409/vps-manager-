package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/omega-vps/protocol"
	"github.com/quic-go/quic-go"
)

// ── Transport abstraction ──
// Allows the agent to use either WebSocket (HTTP/1.1) or QUIC (HTTP/3)
// as the underlying transport. QUIC provides 0-RTT, no HOL blocking,
// built-in encryption, and native multiplexing.

// Transport defines the interface for agent<->nexus communication.
type Transport interface {
	// Dial connects to the nexus server using the transport protocol.
	Dial(ctx context.Context, addr string) error

	// Send sends a protocol envelope over the transport.
	Send(ctx context.Context, env *protocol.Envelope) error

	// Receive blocks until a message is received, then returns it.
	Receive(ctx context.Context) (*protocol.Envelope, error)

	// Close closes the transport connection.
	Close() error

	// IsConnected returns true if the transport has an active connection.
	IsConnected() bool
}

// ── WebSocket Transport (existing) ──

type WSTransport struct {
	conn     *websocket.Conn
	connMu   sync.RWMutex
	dialer   *websocket.Dialer
	tlsConf  *tls.Config
	readBuf  []byte
}

func NewWSTransport(tlsConf *tls.Config) *WSTransport {
	return &WSTransport{
		dialer: &websocket.Dialer{
			HandshakeTimeout: 30 * time.Second,
			TLSClientConfig:  tlsConf,
		},
		tlsConf: tlsConf,
	}
}

func (t *WSTransport) Dial(ctx context.Context, addr string) error {
	// Convert http(s) to ws(s)
	scheme := "ws"
	if t.tlsConf != nil {
		scheme = "wss"
	}
	wsURL := fmt.Sprintf("%s://%s/ws", scheme, addr)

	conn, _, err := t.dialer.DialContext(ctx, wsURL, nil)
	if err != nil {
		return fmt.Errorf("ws dial: %w", err)
	}

	t.connMu.Lock()
	t.conn = conn
	t.connMu.Unlock()
	return nil
}

func (t *WSTransport) Send(ctx context.Context, env *protocol.Envelope) error {
	t.connMu.RLock()
	conn := t.conn
	t.connMu.RUnlock()
	if conn == nil {
		return fmt.Errorf("not connected")
	}

	data := protocol.MarshalEnv(*env)
	return conn.WriteMessage(websocket.TextMessage, data)
}

func (t *WSTransport) Receive(ctx context.Context) (*protocol.Envelope, error) {
	t.connMu.RLock()
	conn := t.conn
	t.connMu.RUnlock()
	if conn == nil {
		return nil, fmt.Errorf("not connected")
	}

	_, msg, err := conn.ReadMessage()
	if err != nil {
		return nil, err
	}

	var env protocol.Envelope
	if protocol.IsBinaryFrame(msg) {
		if env, err = protocol.UnmarshalEnvBinary(msg); err != nil {
			return nil, fmt.Errorf("binary decode: %w", err)
		}
	} else if err := json.Unmarshal(msg, &env); err != nil {
		return nil, fmt.Errorf("decode: %w", err)
	}

	return &env, nil
}

func (t *WSTransport) Close() error {
	t.connMu.Lock()
	defer t.connMu.Unlock()
	if t.conn != nil {
		err := t.conn.Close()
		t.conn = nil
		return err
	}
	return nil
}

func (t *WSTransport) IsConnected() bool {
	t.connMu.RLock()
	defer t.connMu.RUnlock()
	return t.conn != nil
}

// ── QUIC Transport (world ceiling) ──
//
// QUIC provides:
// - 0-RTT connection establishment (vs 3-RTT for TCP+TLS+WS upgrade)
// - No head-of-line blocking (vs TCP where a lost packet blocks all streams)
// - Built-in encryption (TLS 1.3 mandatory)
// - Native multiplexing (multiple streams over one QUIC connection)
// - Connection migration (survives IP address changes)
// - Better loss recovery (monotonic packet numbers, more ACK ranges)
//
// This matches the world ceiling for distributed agent communication
// as used by Tailscale, Google's services, and CDN edge networks.

// QUICTransport implements Transport using quic-go with QUIC streams.
//
// Each Dial opens a QUIC connection with TLS 1.3. Messages are exchanged
// over a single persistent bidirectional QUIC stream (full-duplex), so Send
// and Receive can operate concurrently without head-of-line blocking.
//
// QUIC benefits over WebSocket (HTTP/1.1):
//   - 0-RTT on repeat connections (vs 3-RTT for TCP+TLS+WS upgrade)
//   - No head-of-line blocking (lost packet does not block other streams)
//   - Built-in encryption (TLS 1.3 mandatory)
//   - Native multiplexing
//   - Connection migration (survives IP address changes)
//   - Better loss recovery (monotonic packet numbers, more ACK ranges)
type QUICTransport struct {
	tlsConf   *tls.Config
	conn      *quic.Conn
	stream    *quic.Stream
	connMu    sync.RWMutex
	serverURL string
	isClient  bool
}

// NewQUICTransport creates a QUIC transport for the sentry agent.
// On the nexus server side, this would use an HTTP/3 server.
// On the agent side, this connects using QUIC dialing.
func NewQUICTransport(tlsConf *tls.Config) *QUICTransport {
	return &QUICTransport{
		tlsConf: tlsConf,
	}
}

func (t *QUICTransport) Dial(ctx context.Context, addr string) error {
	t.connMu.Lock()
	defer t.connMu.Unlock()

	// DialAddr performs the full QUIC handshake (TLS 1.3) in one round trip.
	// On repeat connections, 0-RTT is used automatically by quic-go.
	conn, err := quic.DialAddr(ctx, addr, t.tlsConf, &quic.Config{
		KeepAlivePeriod: 30 * time.Second,
	})
	if err != nil {
		return fmt.Errorf("QUIC dial %s: %w", addr, err)
	}
	t.conn = conn

	// Open a single bidirectional stream for full-duplex message exchange.
	stream, err := conn.OpenStream()
	if err != nil {
		conn.CloseWithError(1, "failed to open stream")
		return fmt.Errorf("QUIC open stream: %w", err)
	}
	t.stream = stream

	slog.Info("QUIC connected", "addr", addr, "cipher", conn.ConnectionState().TLS.CipherSuite)
	return nil
}

func (t *QUICTransport) Send(ctx context.Context, env *protocol.Envelope) error {
	t.connMu.RLock()
	stream := t.stream
	t.connMu.RUnlock()
	if stream == nil {
		return fmt.Errorf("QUIC not connected")
	}

	data := protocol.MarshalEnv(*env)
	// Write length-prefixed message: 4-byte length big-endian, then data.
	// This framing is only needed because we multiplex over a single stream;
	// full QUIC stream-per-message would use native stream demux.
	hdr := []byte{byte(len(data) >> 24), byte(len(data) >> 16), byte(len(data) >> 8), byte(len(data))}
	if _, err := stream.Write(hdr); err != nil {
		return fmt.Errorf("QUIC write header: %w", err)
	}
	if _, err := stream.Write(data); err != nil {
		return fmt.Errorf("QUIC write: %w", err)
	}
	return nil
}

func (t *QUICTransport) Receive(ctx context.Context) (*protocol.Envelope, error) {
	t.connMu.RLock()
	stream := t.stream
	t.connMu.RUnlock()
	if stream == nil {
		return nil, fmt.Errorf("QUIC not connected")
	}

	// Read 4-byte length prefix
	hdr := make([]byte, 4)
	if _, err := io.ReadFull(stream, hdr); err != nil {
		return nil, fmt.Errorf("QUIC read header: %w", err)
	}
	msglen := uint32(hdr[0])<<24 | uint32(hdr[1])<<16 | uint32(hdr[2])<<8 | uint32(hdr[3])
	if msglen > 1024*1024 { // 1MB max message size
		return nil, fmt.Errorf("QUIC message too large: %d bytes", msglen)
	}

	buf := make([]byte, msglen)
	if _, err := io.ReadFull(stream, buf); err != nil {
		return nil, fmt.Errorf("QUIC read body: %w", err)
	}

	var env protocol.Envelope
	if err := json.Unmarshal(buf, &env); err != nil {
		return nil, fmt.Errorf("QUIC decode: %w", err)
	}
	return &env, nil
}

func (t *QUICTransport) Close() error {
	t.connMu.Lock()
	defer t.connMu.Unlock()
	if t.stream != nil {
		t.stream.Close()
		t.stream = nil
	}
	if t.conn != nil {
		t.conn.CloseWithError(0, "transport closing")
		t.conn = nil
	}
	return nil
}

func (t *QUICTransport) IsConnected() bool {
	t.connMu.RLock()
	defer t.connMu.RUnlock()
	// Both connection and stream must be live
	if t.conn == nil || t.stream == nil {
		return false
	}
	// Try a non-blocking context check — if the connection ctx is done,
	// the peer has disconnected.
	select {
	case <-t.conn.Context().Done():
		return false
	default:
		return true
	}
}

// ── TransportManager ──
// Manages transport selection, auto-fallback, and monitoring.

type TransportManager struct {
	primary   Transport
	fallback  Transport
	active    Transport
	mu        sync.RWMutex
}

func NewTransportManager(primary, fallback Transport) *TransportManager {
	active := primary
	if active == nil {
		active = fallback
	}
	return &TransportManager{
		primary:  primary,
		fallback: fallback,
		active:   active,
	}
}

func (m *TransportManager) Dial(ctx context.Context, addr string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	// Try primary first
	if m.primary != nil {
		if err := m.primary.Dial(ctx, addr); err != nil {
			slog.Warn("Primary transport failed, trying fallback", "error", err)
			if m.fallback != nil {
				if err2 := m.fallback.Dial(ctx, addr); err2 != nil {
					return fmt.Errorf("all transports failed: primary=%v fallback=%v", err, err2)
				}
				m.active = m.fallback
				return nil
			}
			return fmt.Errorf("primary transport failed, no fallback: %w", err)
		}
		m.active = m.primary
		return nil
	}

	if m.fallback != nil {
		if err := m.fallback.Dial(ctx, addr); err != nil {
			return fmt.Errorf("fallback transport failed: %w", err)
		}
		m.active = m.fallback
		return nil
	}

	return fmt.Errorf("no transport configured")
}

func (m *TransportManager) Send(ctx context.Context, env *protocol.Envelope) error {
	m.mu.RLock()
	active := m.active
	m.mu.RUnlock()
	return active.Send(ctx, env)
}

func (m *TransportManager) Receive(ctx context.Context) (*protocol.Envelope, error) {
	m.mu.RLock()
	active := m.active
	m.mu.RUnlock()
	return active.Receive(ctx)
}

func (m *TransportManager) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.active != nil {
		return m.active.Close()
	}
	return nil
}

func (m *TransportManager) IsConnected() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.active != nil && m.active.IsConnected()
}
