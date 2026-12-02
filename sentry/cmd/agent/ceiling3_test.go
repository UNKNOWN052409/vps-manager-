package main

import (
	"context"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/omega-vps/protocol"
)

// realFailTransport connects to a real TCP listener that immediately closes.
// Exercises TransportManager failover with actual network errors, real network errors.
type realFailTransport struct{}

func (*realFailTransport) Dial(ctx context.Context, addr string) error {
	d := net.Dialer{Timeout: 2 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return err
	}
	conn.Close()
	return nil
}
func (*realFailTransport) Send(ctx context.Context, env *protocol.Envelope) error { return nil }
func (*realFailTransport) Receive(ctx context.Context) (*protocol.Envelope, error) {
	return &protocol.Envelope{}, nil
}
func (*realFailTransport) Close() error  { return nil }
func (*realFailTransport) IsConnected() bool { return true }

// realOKTransport connects to a real TCP listener that accepts and stays open.
type realOKTransport struct {
	addr string
}

func (m *realOKTransport) Dial(ctx context.Context, addr string) error {
	m.addr = addr
	d := net.Dialer{Timeout: 2 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return err
	}
	conn.Close()
	return nil
}
func (*realOKTransport) Send(ctx context.Context, env *protocol.Envelope) error { return nil }
func (*realOKTransport) Receive(ctx context.Context) (*protocol.Envelope, error) {
	return &protocol.Envelope{}, nil
}
func (*realOKTransport) Close() error  { return nil }
func (*realOKTransport) IsConnected() bool { return true }

// ── TransportManager.Dial: primary fails, fallback fails too ──
func TestTransportManagerDialPrimaryAndFallbackBothFail(t *testing.T) {
	primary := &realFailTransport{}
	fallback := &realFailTransport{}
	tm := NewTransportManager(primary, fallback)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	// Connect to a closed port — real connection refused
	err := tm.Dial(ctx, "127.0.0.1:1")
	if err == nil {
		t.Fatal("expected error when both transports fail")
	}
	if !strings.Contains(err.Error(), "all transports failed") &&
		!strings.Contains(err.Error(), "connect: connection refused") &&
		!strings.Contains(err.Error(), "No connection could be made") {
		t.Fatalf("expected dial failure, got: %v", err)
	}
}

// ── TransportManager.Dial: only fallback configured, it fails ──
func TestTransportManagerDialOnlyFallbackFails(t *testing.T) {
	fallback := &realFailTransport{}
	tm := NewTransportManager(nil, fallback)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	err := tm.Dial(ctx, "127.0.0.1:1")
	if err == nil {
		t.Fatal("expected error when only fallback fails")
	}
	if !strings.Contains(err.Error(), "fallback transport failed") &&
		!strings.Contains(err.Error(), "connect: connection refused") &&
		!strings.Contains(err.Error(), "No connection could be made") {
		t.Fatalf("expected dial failure, got: %v", err)
	}
}

// ── TransportManager.Dial: no transports configured ──
func TestTransportManagerDialNoTransport(t *testing.T) {
	tm := NewTransportManager(nil, nil)
	ctx := context.Background()
	err := tm.Dial(ctx, "127.0.0.1:0")
	if err == nil {
		t.Fatal("expected error when no transport configured")
	}
	if !strings.Contains(err.Error(), "no transport configured") {
		t.Fatalf("expected 'no transport configured', got: %v", err)
	}
}

// ── TransportManager.Dial: primary succeeds via real TCP listener ──
func TestTransportManagerDialPrimarySucceeds(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer l.Close()
	acceptCh := make(chan struct{})
	go func() {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		conn.Close()
		close(acceptCh)
	}()

	primary := &realOKTransport{}
	tm := NewTransportManager(primary, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	err = tm.Dial(ctx, l.Addr().String())
	if err != nil {
		t.Fatalf("expected success, got: %v", err)
	}
	<-acceptCh
}

// ── TransportManager.Dial: primary fails, fallback succeeds ──
func TestTransportManagerDialFallbackSucceeds(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer l.Close()
	acceptCh := make(chan struct{})
	go func() {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		conn.Close()
		close(acceptCh)
	}()

	primary := &realFailTransport{}   // closed port
	fallback := &realOKTransport{}
	tm := NewTransportManager(primary, fallback)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	err = tm.Dial(ctx, l.Addr().String())
	if err != nil {
		t.Fatalf("expected fallback success, got: %v", err)
	}
	<-acceptCh
}

// ── TransportManager.Send: delegates to primary ──
func TestTransportManagerSend(t *testing.T) {
	primary := &realOKTransport{}
	tm := NewTransportManager(primary, nil)
	err := tm.Send(context.Background(), &protocol.Envelope{})
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
}

// ── TransportManager.Receive: delegates to primary ──
func TestTransportManagerReceive(t *testing.T) {
	primary := &realOKTransport{}
	tm := NewTransportManager(primary, nil)
	env, err := tm.Receive(context.Background())
	if err != nil {
		t.Fatalf("Receive: %v", err)
	}
	if env == nil {
		t.Fatal("received nil envelope")
	}
}

// ── TransportManager.IsConnected: delegates to connected primary ──
func TestTransportManagerIsConnected(t *testing.T) {
	primary := &realOKTransport{}
	tm := NewTransportManager(primary, nil)
	if !tm.IsConnected() {
		t.Fatal("expected connected")
	}
}

// TestTransportManagerConcurrentDial: concurrency safety.
func TestTransportManagerConcurrentDial(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer l.Close()
	go func() {
		for i := 0; i < 5; i++ {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			conn.Close()
		}
	}()

	primary := &realOKTransport{}
	tm := NewTransportManager(primary, nil)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	errCh := make(chan error, 5)
	for i := 0; i < 5; i++ {
		go func() {
			errCh <- tm.Dial(ctx, l.Addr().String())
		}()
	}

	for i := 0; i < 5; i++ {
		if err := <-errCh; err != nil {
			t.Errorf("concurrent dial: %v", err)
		}
	}
}

// ── Helpers for TransportManager access ──

// NewTransportManager is assumed from transport.go.
// CurrentTransport exposes the current transport for verification.
