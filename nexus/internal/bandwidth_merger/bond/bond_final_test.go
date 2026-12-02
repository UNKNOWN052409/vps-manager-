package bond

import (
	"context"
	"fmt"
	"net"
	"os"
	"testing"
	"time"
)

// ── BondServer Start/Stop ──

func TestBondServer_StartStop(t *testing.T) {
	s, err := NewBondServer(38001, nil, nil)
	if err != nil {
		t.Fatalf("NewBondServer: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- s.Start(ctx)
	}()
	time.Sleep(100 * time.Millisecond)
	if !s.Running() {
		t.Fatal("should be running after Start")
	}
	cancel()
	err = <-done
	if err != nil && err != context.Canceled {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestBondServer_StartPortInUse(t *testing.T) {
	s1, _ := NewBondServer(38002, nil, nil)
	ctx1, cancel1 := context.WithCancel(context.Background())
	defer cancel1()
	go s1.Start(ctx1)
	time.Sleep(100 * time.Millisecond)

	s2, _ := NewBondServer(38002, nil, nil)
	ctx2 := context.Background()
	err := s2.Start(ctx2)
	if err == nil {
		t.Fatal("expected error for port in use")
	}
}

func TestBondServer_StatsWithClients(t *testing.T) {
	s, _ := NewBondServer(0, nil, nil)
	s.clients["test:1234"] = &bondClient{
		streamID:  1,
		connected: true,
		bytesIn:   100,
		bytesOut:  200,
		lastSeen:  time.Now(),
	}
	stats := s.Stats()
	clients, ok := stats["clients"].([]map[string]interface{})
	if !ok || len(clients) != 1 {
		t.Fatalf("expected 1 client, got %d", len(clients))
	}
	if clients[0]["bytes_in"].(int64) != 100 {
		t.Fatalf("expected 100 bytes in, got %d", clients[0]["bytes_in"])
	}
}

// ── InitFromEnv ──

func TestInitFromEnv_WithServer(t *testing.T) {
	os.Setenv("BOND_SERVER", "127.0.0.1:38003")
	os.Setenv("BOND_TOKEN", "test-token-abc123")
	os.Setenv("BOND_PORT", "38003")
	defer os.Unsetenv("BOND_SERVER")
	defer os.Unsetenv("BOND_TOKEN")
	defer os.Unsetenv("BOND_PORT")

	result := InitFromEnv()
	if result != nil {
		result.Stop()
	}
}

// ── GenerateToken edge ──

func TestGenerateTokenLength(t *testing.T) {
	tok, err := GenerateToken()
	if err != nil {
		t.Fatalf("GenerateToken: %v", err)
	}
	if len(tok) != 64 {
		t.Fatalf("expected 64 hex chars, got %d", len(tok))
	}
}

// ── Connect edge cases ──

func TestConnect_NoHost(t *testing.T) {
	_, err := Connect(":37893", "tok")
	if err == nil {
		t.Fatal("expected error for missing host")
	}
}

func TestConnect_ResolveFail(t *testing.T) {
	_, err := Connect("nonexistent.example.com:37893", "tok")
	if err == nil {
		t.Fatal("expected resolve error")
	}
}

// ── PickPeer with different 5-tuple ──

func TestPickPeer_DifferentFlows(t *testing.T) {
	b := New(0)
	b.AddPeer("10.0.0.1:37893", "tok1", 50)
	b.AddPeer("10.0.0.2:37893", "tok2", 50)

	p1 := b.PickPeer(net.ParseIP("1.1.1.1"), net.ParseIP("2.2.2.2"), 1000, 80, 6)
	p2 := b.PickPeer(net.ParseIP("3.3.3.3"), net.ParseIP("4.4.4.4"), 2000, 443, 6)
	if p1 == nil || p2 == nil {
		t.Fatal("expected non-nil peers")
	}
}

// ── weightedRoundRobin with multiple peers ──

func TestWeightedRoundRobin_Multi(t *testing.T) {
	b := New(0)
	b.AddPeer("10.0.0.1:37893", "tok1", 30)
	b.AddPeer("10.0.0.2:37893", "tok2", 70)

	for i := 0; i < 100; i++ {
		b.mu.Lock()
		p := b.weightedRoundRobin()
		b.mu.Unlock()
		if p == nil {
			t.Fatal("expected peer")
		}
	}
}

// ── probeLoop stop via done ──

func TestProbeLoop_Stop(t *testing.T) {
	b := New(0)
	b.AddPeer("10.0.0.1:37893", "tok", 10)
	go func() {
		time.Sleep(50 * time.Millisecond)
		close(b.done)
	}()
	b.probeLoop()
}

// ── AddPeer edge: max peers ──

func TestAddPeer_MaxPeersAlready(t *testing.T) {
	b := New(0)
	for i := 0; i < MaxPeers; i++ {
		addr := fmt.Sprintf("10.0.0.%d:379%02d", (i%250)+1, i%90+10)
		b.AddPeer(addr, "tok", 10)
	}
	_, err := b.AddPeer("10.0.0.99:37999", "too-many", 10)
	if err != ErrTooManyPeers {
		t.Fatalf("expected ErrTooManyPeers, got %v", err)
	}
}

// ── RemovePeer with hasher update ──

func TestRemovePeer_UpdatesHasher(t *testing.T) {
	b := New(0)
	id1, _ := b.AddPeer("10.0.0.1:37893", "tok1", 10)
	id2, _ := b.AddPeer("10.0.0.2:37893", "tok2", 10)
	b.RemovePeer(id1)
	if b.PeerCount() != 1 {
		t.Fatalf("expected 1 peer after remove, got %d", b.PeerCount())
	}
	p := b.PickPeer(net.ParseIP("1.1.1.1"), net.ParseIP("2.2.2.2"), 8080, 443, 6)
	if p == nil || p.StreamID != id2 {
		t.Fatal("hasher should route to remaining peer")
	}
}

// ── DefaultConfig with port lookup ──

func TestDefaultConfig_BadPort(t *testing.T) {
	os.Setenv("BOND_PORT", "not-a-port")
	defer os.Unsetenv("BOND_PORT")
	port, _, _ := DefaultConfig()
	if port != DefaultPort {
		t.Fatalf("expected default port for bad env value, got %d", port)
	}
}
