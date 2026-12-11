package bond

import (
	"context"
	"encoding/binary"
	"net"
	"os"
	"testing"
	"time"
)

// ── probeLoop — ticker path ──

func TestProbeLoopTick(t *testing.T) {
	b := New(37889)
	if err := b.Start(); err != nil {
		t.Fatal(err)
	}
	defer b.Stop()

	// probeLoop starts automatically with Start().
	// Give it a moment to tick once.
	time.Sleep(200 * time.Millisecond)

	// Should still be running after tick.
	if !b.Running() {
		t.Error("bond should still be running")
	}
}

// ── probeAll — nil conn ──

func TestProbeAllNilConn(t *testing.T) {
	b := New(37888)
	// Don't start, so conn is nil.
	b.probeAll()
	// Verify the bond is still in initial state (no panic, no side effects)
	if b.Running() {
		t.Error("bond should not be running without Start()")
	}
	if b.PeerCount() != 0 {
		t.Errorf("expected 0 peers, got %d", b.PeerCount())
	}
}

// ── handleProbeResponse — with bandwidth payload ──

func TestHandleProbeResponseWithBandwidth(t *testing.T) {
	b := New(37887)
	if err := b.Start(); err != nil {
		t.Fatal(err)
	}
	defer b.Stop()

	// Add a peer.
	id, err := b.AddPeer("127.0.0.1:37887", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", 10)
	if err != nil {
		t.Fatal(err)
	}

	// Build a probe response packet with bandwidth info in payload.
	hdr := &header{
		Magic:    Magic,
		Version:  Version,
		Flags:    FlagProbeOK,
		StreamID: id,
		Seq:      1,
		Ts:       time.Now().UnixNano(),
	}
	payload := make([]byte, 8)
	// Payload encodes 50 Mbps.
	binary.BigEndian.PutUint64(payload, 50_000_000)

	b.handleProbeResponse(hdr, payload)

	// Verify bandwidth was updated.
	if b.Peers()[0].Bandwidth() < 1 {
		t.Error("bandwidth should have been updated")
	}
}

func TestHandleProbeResponseNoPayload(t *testing.T) {
	b := New(37886)
	if err := b.Start(); err != nil {
		t.Fatal(err)
	}
	defer b.Stop()

	id, err := b.AddPeer("127.0.0.1:37886", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", 10)
	if err != nil {
		t.Fatal(err)
	}

	hdr := &header{
		Magic:    Magic,
		Version:  Version,
		Flags:    FlagProbeOK,
		StreamID: id,
		Seq:      1,
		Ts:       time.Now().UnixNano(),
	}

	// Empty payload — should not crash.
	b.handleProbeResponse(hdr, nil)
}

// ── PickPeer — hasher path ──

func TestPickPeerWithHasher(t *testing.T) {
	b := New(37885)
	b.Start()
	defer b.Stop()

	b.AddPeer("192.0.2.1:37893", "token1", 10)
	b.AddPeer("192.0.2.2:37893", "token2", 20)

	// Pick using 5-tuple — hasher should map consistently.
	ip1 := net.ParseIP("10.0.0.1")
	ip2 := net.ParseIP("10.0.0.2")

	p1 := b.PickPeer(ip1, ip2, 12345, 80, 6)
	p2 := b.PickPeer(ip1, ip2, 12345, 80, 6)

	if p1 == nil || p2 == nil {
		t.Fatal("PickPeer returned nil")
	}
	if p1.StreamID != p2.StreamID {
		t.Error("same 5-tuple should map to same peer for consistency")
	}
}

func TestPickPeerNoPeers(t *testing.T) {
	b := New(37884)
	p := b.PickPeer(nil, nil, 0, 0, 0)
	if p != nil {
		t.Error("PickPeer with no peers should return nil")
	}
}

func TestPickPeerSinglePeer(t *testing.T) {
	b := New(37883)
	b.Start()
	defer b.Stop()

	b.AddPeer("192.0.2.1:37893", "token1", 10)

	p := b.PickPeer(nil, nil, 0, 0, 0)
	if p == nil {
		t.Fatal("PickPeer should return the only peer")
	}
}

// ── weightedRoundRobin ──

func TestWeightedRoundRobinMultiPeer(t *testing.T) {
	b := New(37882)
	b.Start()
	defer b.Stop()

	b.AddPeer("192.0.2.1:37893", "token1", 10)
	b.AddPeer("192.0.2.2:37893", "token2", 20)
	b.AddPeer("192.0.2.3:37893", "token3", 30)

	// Call weightedRoundRobin directly.
	b.mu.Lock()
	p := b.weightedRoundRobin()
	b.mu.Unlock()
	if p == nil {
		t.Error("weightedRoundRobin should return a peer")
	}
}

func TestWeightedRoundRobinNoPeers(t *testing.T) {
	b := New(37881)
	b.mu.Lock()
	p := b.weightedRoundRobin()
	b.mu.Unlock()
	if p != nil {
		t.Error("weightedRoundRobin with no peers should return nil")
	}
}

// ── Connect — WebSocket path ──

func TestConnectWebSocketPath(t *testing.T) {
	_, err := Connect("wss://hub.fabric.dev/connect", "token")
	if err == nil {
		t.Error("WebSocket connect should return error (not implemented)")
	}
}

func TestConnectInvalidAddress(t *testing.T) {
	_, err := Connect("not-a-valid-address!!:abc", "token")
	if err == nil {
		t.Error("invalid address should return error")
	}
}

func TestConnectBadToken(t *testing.T) {
	// Connect with short token - note the current implementation may accept
	// any token (validation is server-side). This tests that it doesn't panic.
	_, err := Connect("127.0.0.1:37893", "short")
	if err != nil {
		t.Logf("Connect with short token returned error (expected on some platforms): %v", err)
	}
}

// ── InitFromEnv ──

func TestInitFromEnvNoServer(t *testing.T) {
	// Unset env, should return nil.
	os.Unsetenv("BOND_SERVER")
	b := InitFromEnv()
	if b != nil {
		t.Error("InitFromEnv with no BOND_SERVER should return nil")
	}
}

func TestInitFromEnvValidServer(t *testing.T) {
	// Test InitFromEnv with a server that binds and fails (expect nil return on failure).
	os.Setenv("BOND_PORT", "37893")
	os.Setenv("BOND_SERVER", "127.0.0.1:37893")
	os.Setenv("BOND_TOKEN", "token")
	defer func() {
		os.Unsetenv("BOND_PORT")
		os.Unsetenv("BOND_SERVER")
		os.Unsetenv("BOND_TOKEN")
	}()

	// Will try to bind port 37893 and add peer — may or may not succeed.
	_ = InitFromEnv()
	// Just verify it doesn't panic.
}

// ── NewBondServer ──

func TestNewBondServerDefaultPort(t *testing.T) {
	bs, err := NewBondServer(0, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if bs.port != DefaultPort {
		t.Errorf("default port should be %d, got %d", DefaultPort, bs.port)
	}
	if bs.auth == nil {
		t.Error("auth should not be nil (accept-all created)")
	}
}

func TestBondServerStartContextCancel(t *testing.T) {
	bs, err := NewBondServer(37880, nil, nil)
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // Immediately cancel.

	err = bs.Start(ctx)
	if err == nil {
		t.Error("Start with cancelled context should return error")
	}
}

func TestBondServerRunning(t *testing.T) {
	bs, err := NewBondServer(37879, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if bs.Running() {
		t.Error("server should not be running before Start")
	}
}

// ── GenerateToken ──

func TestGenerateTokenUnique(t *testing.T) {
	tok, err := GenerateToken()
	if err != nil {
		t.Fatal(err)
	}
	if len(tok) != 64 {
		t.Errorf("token should be 64 hex chars, got %d", len(tok))
	}

	// Another call should produce different token.
	tok2, _ := GenerateToken()
	if tok == tok2 {
		t.Error("tokens should be different")
	}
}

// ── Pair generation in AddPeer ──

func TestAddPeerStreamIDUnique(t *testing.T) {
	b := New(37878)
	b.Start()
	defer b.Stop()

	id1, err := b.AddPeer("192.0.2.1:37893", "token1", 10)
	if err != nil {
		t.Fatal(err)
	}
	id2, err := b.AddPeer("192.0.2.2:37893", "token2", 10)
	if err != nil {
		t.Fatal(err)
	}
	if id1 == id2 {
		t.Error("stream IDs should be unique")
	}
}

func TestAddPeerMaxPeers(t *testing.T) {
	b := New(37877)

	// Fill to max.
	for i := 0; i < MaxPeers; i++ {
		_, err := b.AddPeer("192.0.2.1:37893", "token", 10)
		if err != nil {
			t.Fatalf("unexpected error at peer %d: %v", i, err)
		}
	}

	// Next one should fail.
	_, err := b.AddPeer("192.0.2.1:37893", "token", 10)
	if err == nil {
		t.Error("should have reached max peers")
	}
}
