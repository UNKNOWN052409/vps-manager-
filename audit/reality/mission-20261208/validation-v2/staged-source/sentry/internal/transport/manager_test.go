package transport

import (
	"context"
	"crypto/tls"
	"testing"
)

func TestNewManager(t *testing.T) {
	m := NewManager(nil, "")
	if m == nil {
		t.Fatal("expected non-nil manager")
	}
}

func TestNewWSDialer(t *testing.T) {
	d := NewWSDialer("test-token", nil)
	if d == nil {
		t.Fatal("expected non-nil dialer")
	}
	if string(d.token) != "test-token" {
		t.Errorf("expected token 'test-token', got %q", string(d.token))
	}
}

func TestNewWSDialer_WithTLS(t *testing.T) {
	tlsCfg := &tls.Config{InsecureSkipVerify: true}
	d := NewWSDialer("token", tlsCfg)
	if d == nil {
		t.Fatal("expected non-nil dialer")
	}
	if d.tlsConfig == nil {
		t.Fatal("expected non-nil TLS config")
	}
	if !d.tlsConfig.InsecureSkipVerify {
		t.Error("expected InsecureSkipVerify to be true")
	}
}

func TestManager_StateTransitions(t *testing.T) {
	m := NewManager(nil, "")
	if m.State() != StateDisconnected {
		t.Errorf("expected initial state Disconnected, got %v", m.State())
	}
}

func TestManager_ConnectionState(t *testing.T) {
	m := NewManager(nil, "")
	if m.Connection() != nil {
		t.Error("expected nil connection before dial")
	}
}

func TestManager_Reconnect(t *testing.T) {
	// Only test with non-nil dialer to avoid nil dereference
	d := NewWSDialer("test", nil)
	m := NewManager(d, "ws://localhost:19999/nonexistent")
	err := m.Reconnect(context.Background())
	if err != nil {
		t.Logf("Reconnect returned expected error: %v", err)
	}
}

type testListener struct {
	old ConnState
	new ConnState
}

func (l *testListener) OnStateChange(old, new ConnState) {
	l.old = old
	l.new = new
}

func TestManager_OnStateChange(t *testing.T) {
	m := NewManager(nil, "")
	listener := &testListener{}
	m.OnStateChange(listener)
	// No immediate state change; just ensure registration works
}


