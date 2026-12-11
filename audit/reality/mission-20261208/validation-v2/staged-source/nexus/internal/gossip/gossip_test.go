package gossip

import (
	"testing"
	"time"
)

func TestNewUDPTransport(t *testing.T) {
	tr := NewUDPTransport("127.0.0.1:0")
	if tr == nil {
		t.Fatal("expected non-nil")
	}
}

func TestNewNodeWithTransport(t *testing.T) {
	tr := NewUDPTransport("127.0.0.1:0")
	cfg := Config{
		NodeID:        "test-node",
		BindAddr:      "127.0.0.1:0",
		ProbeInterval: 50 * time.Millisecond,
	}
	n := NewNode(cfg, tr)
	if n == nil {
		t.Fatal("expected non-nil node")
	}
	n.Stop()
}

func TestMember(t *testing.T) {
	m := Member{ID: "member-1", Addr: "10.0.0.1:8080"}
	if m.ID != "member-1" {
		t.Errorf("ID = %q", m.ID)
	}
}
