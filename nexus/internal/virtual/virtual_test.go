package virtual

import (
	"testing"
)

func TestNewBandwidthProxy_NilDeps(t *testing.T) {
	bp := NewBandwidthProxy(nil, 0, 0)
	if bp == nil {
		t.Fatal("expected non-nil bandwidth proxy")
	}
}

func TestNewTCPProxy_NilDeps(t *testing.T) {
	tp := NewTCPProxy(nil, 0, 0)
	if tp == nil {
		t.Fatal("expected non-nil tcp proxy")
	}
}

func TestNewSOCKSServer_NilDeps(t *testing.T) {
	s := NewSOCKSServer(nil, 0)
	if s == nil {
		t.Fatal("expected non-nil socks server")
	}
}
