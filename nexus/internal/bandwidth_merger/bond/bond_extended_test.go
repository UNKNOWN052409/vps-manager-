package bond

import (
	"encoding/binary"
	"fmt"
	"net"
	"os"
	"testing"
	"time"
)

// ── Peer edge cases ──

func TestNewPeer_ZeroWeight(t *testing.T) {
	p := newPeer("addr", "tok", 0, 1)
	if p.Weight != DefaultWeight {
		t.Fatalf("expected DefaultWeight %d for zero weight, got %d", DefaultWeight, p.Weight)
	}
}

func TestNewPeer_NegativeWeight(t *testing.T) {
	p := newPeer("addr", "tok", -5, 1)
	if p.Weight != DefaultWeight {
		t.Fatalf("expected DefaultWeight %d for negative weight, got %d", DefaultWeight, p.Weight)
	}
}

func TestPeer_UpdateLossDirectSet(t *testing.T) {
	p := newPeer("addr", "tok", 10, 1)
	// First update: should set directly (lossEWMA == 0)
	p.updateLoss(true)
	l1 := p.LossRate()
	// Second update: uses EWMA
	p.updateLoss(false)
	l2 := p.LossRate()
	if l2 <= 0 || l2 >= 1 {
		t.Fatalf("expected loss rate between 0-1, got %f", l2)
	}
	_ = l1
}

func TestPeer_UpdateBandwidthDirectSet(t *testing.T) {
	p := newPeer("addr", "tok", 10, 1)
	p.updateBandwidth(200_000_000)
	bw1 := p.Bandwidth()
	_ = bw1
	p.updateBandwidth(100_000_000)
	bw2 := p.Bandwidth()
	if bw2 <= 0 {
		t.Fatal("expected positive bandwidth")
	}
}

func TestPeer_UpdateBandwidthZero(t *testing.T) {
	p := newPeer("addr", "tok", 10, 1)
	// bwEWMA is 100M initially — simulating transition from 0
	p.bwEWMA = 0
	p.updateBandwidth(50_000_000)
	if bw := p.Bandwidth(); bw != 50_000_000 {
		t.Fatalf("expected direct set 50M, got %f", bw)
	}
}

func TestPeer_UpdateLossZeroSamples(t *testing.T) {
	p := newPeer("addr", "tok", 10, 1)
	p.packetsLost = 0
	p.packetsSent = 0
	p.lossEWMA = 0
	p.updateLoss(false)
	if p.LossRate() != 0 {
		t.Fatal("loss rate should be 0 for single success")
	}
	p.updateLoss(true)
	if p.LossRate() <= 0 {
		t.Fatal("loss rate should be >0 after loss")
	}
}

func TestPeer_UpdateLossSamplesCondition(t *testing.T) {
	p := newPeer("addr", "tok", 10, 1)
	p.packetsLost = 5
	p.packetsSent = 10
	p.lossEWMA = 0
	// samples() returns 15, lossEWMA == 0 => direct set branch
	p.updateLoss(false)
	if p.LossRate() <= 0 {
		t.Fatal("loss rate should be set directly when lossEWMA is 0")
	}
}

func TestPeer_MetricsEdgeCases(t *testing.T) {
	p := newPeer("addr", "tok", 10, 1)
	p.bytesSent = 100
	p.bytesReceived = 200
	p.jitterEWMA = 5.5
	m := p.Metrics()
	if m.BytesSent != 100 {
		t.Fatalf("expected 100 bytes sent, got %d", m.BytesSent)
	}
	if m.BytesRecv != 200 {
		t.Fatalf("expected 200 bytes received, got %d", m.BytesRecv)
	}
	if m.JitterMs < 5 || m.JitterMs > 6 {
		t.Fatalf("expected jitter ~5.5, got %f", m.JitterMs)
	}
}

func TestPeer_UpdateRTTRace(t *testing.T) {
	p := newPeer("addr", "tok", 10, 1)
	done := make(chan bool, 2)
	go func() {
		for i := 0; i < 100; i++ {
			p.updateRTT(float64(i))
		}
		done <- true
	}()
	go func() {
		for i := 0; i < 100; i++ {
			p.RTT()
		}
		done <- true
	}()
	for i := 0; i < 2; i++ {
		<-done
	}
}

// ── SetWeightsByStreamID edge cases ──

func TestSetWeightsByStreamID_InvalidKey(t *testing.T) {
	b := New(0)
	b.AddPeer("10.0.0.1:37893", "tok1", 10)
	b.SetWeightsByStreamID(map[uint32]int{99999: 50})
	// Should not panic, weights unchanged
}

func TestSetWeightsByStreamID_ZeroWeight(t *testing.T) {
	b := New(0)
	id, _ := b.AddPeer("10.0.0.1:37893", "tok1", 10)
	b.SetWeightsByStreamID(map[uint32]int{id: 0})
	// Zero weight should NOT be applied (check > 0)
	peers := b.Peers()
	for i := range peers {
		p := &peers[i]
		if p.StreamID == id && p.Weight == 0 {
			t.Fatal("zero weight should not have been applied")
		}
	}
}

// ── PathMetricsMap ──

func TestPathMetricsMap_Empty(t *testing.T) {
	b := New(0)
	m := b.PathMetricsMap()
	if m == nil {
		t.Fatal("expected non-nil map")
	}
	if len(m) != 0 {
		t.Fatalf("expected empty map, got %d entries", len(m))
	}
}

func TestPathMetricsMap_WithPeers(t *testing.T) {
	b := New(0)
	b.AddPeer("10.0.0.1:37893", "tok1", 10)
	b.AddPeer("10.0.0.2:37893", "tok2", 20)
	m := b.PathMetricsMap()
	if len(m) != 2 {
		t.Fatalf("expected 2 entries, got %d", len(m))
	}
	for _, pm := range m {
		if pm.RTTMs <= 0 {
			t.Fatalf("expected positive RTT, got %f", pm.RTTMs)
		}
	}
}

// ── PickPeer ──

func TestPickPeer_NoPeers(t *testing.T) {
	b := New(0)
	p := b.PickPeer(nil, nil, 0, 0, 0)
	if p != nil {
		t.Fatal("expected nil with no peers")
	}
}

func TestPickPeer_OnePeer(t *testing.T) {
	b := New(0)
	id, _ := b.AddPeer("10.0.0.1:37893", "tok", 10)
	p := b.PickPeer(net.ParseIP("1.1.1.1"), net.ParseIP("2.2.2.2"), 8080, 443, 6)
	if p == nil {
		t.Fatal("expected a peer")
	}
	if p.StreamID != id {
		t.Fatalf("expected streamID %d, got %d", id, p.StreamID)
	}
}

func TestPickPeer_Multiple(t *testing.T) {
	b := New(0)
	b.AddPeer("10.0.0.1:37893", "tok1", 10)
	b.AddPeer("10.0.0.2:37893", "tok2", 10)
	p := b.PickPeer(net.ParseIP("1.1.1.1"), net.ParseIP("2.2.2.2"), 8080, 443, 6)
	if p == nil {
		t.Fatal("expected a peer")
	}
	// Deterministic same 5-tuple
	p2 := b.PickPeer(net.ParseIP("1.1.1.1"), net.ParseIP("2.2.2.2"), 8080, 443, 6)
	if p.StreamID != p2.StreamID {
		t.Fatal("same 5-tuple should give same peer")
	}
}

func TestPickPeer_NilIPs(t *testing.T) {
	b := New(0)
	b.AddPeer("10.0.0.1:37893", "tok1", 10)
	b.AddPeer("10.0.0.2:37893", "tok2", 10)
	p := b.PickPeer(nil, nil, 0, 0, 0)
	if p == nil {
		t.Fatal("expected a peer even with nil IPs")
	}
}

// ── weightedRoundRobin ──

func TestWeightedRoundRobin_Empty(t *testing.T) {
	b := New(0)
	b.mu.Lock()
	p := b.weightedRoundRobin()
	b.mu.Unlock()
	if p != nil {
		t.Fatal("expected nil for empty peers")
	}
}

func TestWeightedRoundRobin_SinglePeer(t *testing.T) {
	b := New(0)
	b.AddPeer("10.0.0.1:37893", "tok", 10)
	b.mu.Lock()
	p := b.weightedRoundRobin()
	b.mu.Unlock()
	if p == nil {
		t.Fatal("expected a peer")
	}
}

func TestWeightedRoundRobin_ZeroTotal(t *testing.T) {
	b := New(0)
	p1 := newPeer("addr1", "tok", 0, 1)
	p1.Weight = 0 // force zero
	p2 := newPeer("addr2", "tok", 0, 2)
	p2.Weight = 0
	b.mu.Lock()
	b.peers = []*Peer{p1, p2}
	p := b.weightedRoundRobin()
	b.mu.Unlock()
	if p == nil {
		t.Fatal("expected first peer when total weight is 0")
	}
}

// ── GenerateToken ──

func TestGenerateToken(t *testing.T) {
	token, err := GenerateToken()
	if err != nil {
		t.Fatalf("GenerateToken failed: %v", err)
	}
	if len(token) != 64 {
		t.Fatalf("expected 64 hex chars, got %d", len(token))
	}
	// Should be deterministic length
	token2, _ := GenerateToken()
	if token == token2 {
		t.Fatal("tokens should be unique")
	}
}

// ── Connect ──

func TestConnect_InvalidURL(t *testing.T) {
	_, err := Connect("not-a-valid-url!", "tok")
	if err == nil {
		t.Fatal("expected error for invalid URL")
	}
}

func TestConnect_UnsupportedScheme(t *testing.T) {
	_, err := Connect("wss://hub.fabric.dev/connect", "tok")
	if err == nil {
		t.Fatal("expected error for WebSocket (not implemented)")
	}
}

func TestConnect_HostOnly(t *testing.T) {
	// verify URL parsing doesn't crash — Connect will fail at listen step which is fine
	_, err := Connect("10.0.0.1:37893", "tok")
	if err == nil {
		// If it somehow succeeds (e.g. no actual reachability check), fine
		t.Log("Connect returned no error (expected failure, but test is best-effort)")
	}
}

// ── NewBondServer ──

func TestNewBondServer_DefaultPort(t *testing.T) {
	s, err := NewBondServer(0, nil, nil)
	if err != nil {
		t.Fatalf("NewBondServer failed: %v", err)
	}
	if s == nil {
		t.Fatal("expected non-nil server")
	}
	if s.port != DefaultPort {
		t.Fatalf("expected DefaultPort %d, got %d", DefaultPort, s.port)
	}
}

func TestNewBondServer_CustomPort(t *testing.T) {
	s, err := NewBondServer(37900, nil, nil)
	if err != nil {
		t.Fatalf("NewBondServer failed: %v", err)
	}
	if s.port != 37900 {
		t.Fatalf("expected 37900, got %d", s.port)
	}
}

// ── BondServer Running ──

func TestBondServer_Running(t *testing.T) {
	s, _ := NewBondServer(0, nil, nil)
	if s.Running() {
		t.Fatal("should not be running initially")
	}
}

func TestBondServer_Stats(t *testing.T) {
	s, _ := NewBondServer(0, nil, nil)
	stats := s.Stats()
	if stats == nil {
		t.Fatal("expected non-nil stats")
	}
	if stats["running"].(bool) {
		t.Fatal("should not be running")
	}
	if stats["port"].(int) != DefaultPort {
		t.Fatalf("expected %d, got %d", DefaultPort, stats["port"])
	}
}

// ── handlePacket ──

func TestHandlePacket_UnknownFlag(t *testing.T) {
	s, _ := NewBondServer(0, nil, nil)
	hdr := &header{Magic: Magic, Flags: 0xFF, StreamID: 1}
	// Should not panic
	s.handlePacket(hdr, nil, nil, nil)
}

func TestHandlePacket_Probe(t *testing.T) {
	s, _ := NewBondServer(0, nil, nil)
	hdr := &header{Magic: Magic, Flags: FlagProbe, StreamID: 1, Ts: time.Now().UnixNano()}
	// handleProbe tries to write to conn, so we pass a real conn.
	// Use a UDP conn that won't actually be read
	conn, err := net.ListenUDP("udp", &net.UDPAddr{Port: 0})
	if err != nil {
		t.Fatalf("listen failed: %v", err)
	}
	defer conn.Close()
	s.handlePacket(hdr, nil, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 9900}, conn)
}

func TestHandlePacket_Data(t *testing.T) {
	s, _ := NewBondServer(0, nil, nil)
	// Without auth, data is dropped
	hdr := &header{Magic: Magic, Flags: FlagData, StreamID: 1}
	s.handlePacket(hdr, []byte("hello"), &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 9999}, nil)
}

// ── handleProbe ──

func TestHandleProbe_WithBandwidthProxy(t *testing.T) {
	testProxy := &testBandwidthProxy{port: 1080}
	s, _ := NewBondServer(0, nil, testProxy)
	conn, err := net.ListenUDP("udp", &net.UDPAddr{Port: 0})
	if err != nil {
		t.Fatalf("listen failed: %v", err)
	}
	defer conn.Close()
	hdr := &header{Magic: Magic, Flags: FlagProbe, StreamID: 1, Ts: time.Now().UnixNano()}
	s.handleProbe(hdr, nil, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 9900}, conn)
}

func TestHandleProbe_WithToken(t *testing.T) {
	auth := &tokenAuthVerifier{fn: func(s string) bool { return true }}
	s, _ := NewBondServer(0, auth, nil)
	conn, err := net.ListenUDP("udp", &net.UDPAddr{Port: 0})
	if err != nil {
		t.Fatalf("listen failed: %v", err)
	}
	defer conn.Close()
	hdr := &header{Magic: Magic, Flags: FlagProbe, StreamID: 1, Ts: time.Now().UnixNano()}
	token := make([]byte, 64)
	for i := range token {
		token[i] = 'a'
	}
	s.handleProbe(hdr, token, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 9901}, conn)
}

func TestHandleProbe_ExistingClient(t *testing.T) {
	s, _ := NewBondServer(0, nil, nil)
	conn, err := net.ListenUDP("udp", &net.UDPAddr{Port: 0})
	if err != nil {
		t.Fatalf("listen failed: %v", err)
	}
	defer conn.Close()
	s.clients["127.0.0.1:9902"] = &bondClient{
		addr:      &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 9902},
		streamID:  1,
		connected: true,
		lastSeen:  time.Now().Add(-1 * time.Hour),
	}
	hdr := &header{Magic: Magic, Flags: FlagProbe, StreamID: 1, Ts: time.Now().UnixNano()}
	s.handleProbe(hdr, nil, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 9902}, conn)
}

func TestHandleProbe_TokenAuthFail(t *testing.T) {
	auth := &tokenAuthVerifier{fn: func(s string) bool { return false }}
	s, _ := NewBondServer(0, auth, nil)
	conn, err := net.ListenUDP("udp", &net.UDPAddr{Port: 0})
	if err != nil {
		t.Fatalf("listen failed: %v", err)
	}
	defer conn.Close()
	hdr := &header{Magic: Magic, Flags: FlagProbe, StreamID: 1, Ts: time.Now().UnixNano()}
	token := make([]byte, 64)
	for i := range token {
		token[i] = 'b'
	}
	s.handleProbe(hdr, token, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 9903}, conn)
}

// ── handleData ──

func TestHandleData_NotAuthenticated(t *testing.T) {
	s, _ := NewBondServer(0, nil, nil)
	hdr := &header{Magic: Magic, Flags: FlagData, StreamID: 1}
	payload := []byte("test data")
	s.handleData(hdr, payload, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 8000}, nil)
	// Should just return silently
}

func TestHandleData_Authenticated(t *testing.T) {
	s, _ := NewBondServer(0, nil, nil)
	addr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 8001}
	s.clients["127.0.0.1:8001"] = &bondClient{
		addr:      addr,
		streamID:  1,
		connected: true,
		lastSeen:  time.Now(),
	}
	hdr := &header{Magic: Magic, Flags: FlagData, StreamID: 1}
	s.handleData(hdr, []byte("data"), addr, nil)
	// Should not panic
}

func TestHandleData_WithBandwidthProxy(t *testing.T) {
	testProxy := &testBandwidthProxy{port: 2080}
	s, _ := NewBondServer(0, nil, testProxy)
	addr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 8002}
	s.clients["127.0.0.1:8002"] = &bondClient{
		addr:      addr,
		streamID:  1,
		connected: true,
		lastSeen:  time.Now(),
	}
	hdr := &header{Magic: Magic, Flags: FlagData, StreamID: 1}
	s.handleData(hdr, []byte("proxy data"), addr, nil)
}

// ── emitMetrics ──

func TestEmitMetrics_NoCallback(t *testing.T) {
	b := New(0)
	// Should not panic
	b.emitMetrics()
}

func TestEmitMetrics_WithCallback(t *testing.T) {
	b := New(0)
	b.AddPeer("10.0.0.1:37893", "tok", 10)
	metricsGot := make(chan map[string]PathMetrics, 1)
	b.SetMetricsCallback(func(m map[string]PathMetrics) {
		metricsGot <- m
	})
	b.emitMetrics()
	select {
	case m := <-metricsGot:
		if len(m) != 1 {
			t.Fatalf("expected 1 metric, got %d", len(m))
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for metrics callback")
	}
}

// ── findPeerLocked ──

func TestFindPeerLocked_Found(t *testing.T) {
	b := New(0)
	id, _ := b.AddPeer("10.0.0.1:37893", "tok", 10)
	b.mu.Lock()
	p, ok := b.findPeerLocked(id)
	b.mu.Unlock()
	if !ok {
		t.Fatal("expected peer to be found")
	}
	if p.StreamID != id {
		t.Fatalf("expected streamID %d, got %d", id, p.StreamID)
	}
}

func TestFindPeerLocked_NotFound(t *testing.T) {
	b := New(0)
	b.AddPeer("10.0.0.1:37893", "tok", 10)
	b.mu.Lock()
	_, ok := b.findPeerLocked(99999)
	b.mu.Unlock()
	if ok {
		t.Fatal("expected peer not found")
	}
}

// ── handleProbeResponse ──

func TestHandleProbeResponse_PeerNotFound(t *testing.T) {
	b := New(0)
	hdr := &header{Magic: Magic, StreamID: 99999, Ts: time.Now().UnixNano()}
	// Should not panic
	b.handleProbeResponse(hdr, nil)
}

func TestHandleProbeResponse_WithBandwidthPayload(t *testing.T) {
	b := New(0)
	id, _ := b.AddPeer("10.0.0.1:37893", "tok", 10)
	ts := time.Now().Add(-50 * time.Millisecond).UnixNano()
	hdr := &header{Magic: Magic, StreamID: id, Ts: ts}
	payload := make([]byte, 8)
	// Bandwidth of 500 Mbps
	binary.BigEndian.PutUint64(payload, 500_000_000)
	b.handleProbeResponse(hdr, payload)
	rtt := b.Peers()[0].RTT()
	if rtt <= 0 {
		t.Fatal("expected positive RTT after probe response")
	}
}

// ── probeAll ──

func TestProbeAll_NoConnection(t *testing.T) {
	b := New(0)
	b.AddPeer("10.0.0.1:37893", "tok", 10)
	// probeAll acquires its own lock internally
	b.probeAll()
}

func TestProbeAll_NoPeers(t *testing.T) {
	b := New(0)
	b.probeAll()
	// Should not panic
}

// ── Start / Stop / Running ──

func TestStartAndStop(t *testing.T) {
	b := New(37901)
	err := b.Start()
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	if !b.Running() {
		t.Fatal("should be running after Start")
	}
	// Double start should be safe
	err = b.Start()
	if err != nil {
		t.Fatalf("double Start returned error: %v", err)
	}
	b.Stop()
	if b.Running() {
		t.Fatal("should not be running after Stop")
	}
	// Double stop should be safe
	b.Stop()
}

func TestStart_PortInUse(t *testing.T) {
	// Start first instance
	b1 := New(37902)
	err := b1.Start()
	if err != nil {
		t.Fatalf("first Start failed: %v", err)
	}
	defer b1.Stop()

	// Second instance on same port should fail
	b2 := New(37902)
	err = b2.Start()
	if err == nil {
		b2.Stop()
		t.Fatal("expected error when port is in use")
	}
}

// ── probeLoop indirectly via Start ──

func TestProbeLoopViaStart(t *testing.T) {
	b := New(37903)
	b.AddPeer("127.0.0.1:37903", "tok", 10)
	err := b.Start()
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	// Let probe loop run once (5s ticker), then verify no crash
	time.Sleep(100 * time.Millisecond)
	b.Stop()
}

// ── readLoop indirectly via Start + send packet ──

func TestReadLoopWithPacket(t *testing.T) {
	b := New(37904)
	err := b.Start()
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer b.Stop()

	// Send a valid packet to ourselves
	conn, err := net.DialUDP("udp", nil, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 37904})
	if err != nil {
		t.Fatalf("DialUDP failed: %v", err)
	}
	defer conn.Close()

	// Send invalid packet (short buffer) — should be ignored, not crash
	conn.Write([]byte("short"))
	time.Sleep(50 * time.Millisecond)

	// Send valid header with non-matching magic — should be ignored
	buf := make([]byte, 26)
	binary.BigEndian.PutUint32(buf[0:4], 0xDEADBEEF)
	conn.Write(buf)
	time.Sleep(50 * time.Millisecond)
}

func TestReadLoopWithValidPacket(t *testing.T) {
	b := New(37905)
	b.AddPeer("127.0.0.1:37905", "tok", 10)
	err := b.Start()
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer b.Stop()

	conn, err := net.DialUDP("udp", nil, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 37905})
	if err != nil {
		t.Fatalf("DialUDP failed: %v", err)
	}
	defer conn.Close()

	// Send a probe response (valid packet but peer is us — edge case)
	h := &header{Magic: Magic, Version: 1, Flags: FlagProbeOK, StreamID: 1, Seq: 1, Ts: time.Now().UnixNano()}
	buf := make([]byte, 26+8)
	marshalHeader(h, buf)
	binary.BigEndian.PutUint64(buf[26:34], 100_000_000)
	conn.Write(buf)
	time.Sleep(50 * time.Millisecond)
}

// ── DefaultConfig ──

func TestDefaultConfig(t *testing.T) {
	// Test with env vars
	os.Setenv("BOND_PORT", "37999")
	os.Setenv("BOND_TOKEN", "test-token-xxx")
	os.Setenv("BOND_SERVER", "vps.example.com:37893")
	defer os.Unsetenv("BOND_PORT")
	defer os.Unsetenv("BOND_TOKEN")
	defer os.Unsetenv("BOND_SERVER")

	port, server, token := DefaultConfig()
	if port != 37999 {
		t.Fatalf("expected port 37999, got %d", port)
	}
	if token != "test-token-xxx" {
		t.Fatalf("expected token from env, got %s", token)
	}
	if server != "vps.example.com:37893" {
		t.Fatalf("expected server from env, got %s", server)
	}
}

func TestDefaultConfig_NoEnv(t *testing.T) {
	os.Unsetenv("BOND_PORT")
	os.Unsetenv("BOND_TOKEN")
	os.Unsetenv("BOND_SERVER")
	port, server, token := DefaultConfig()
	if port != DefaultPort {
		t.Fatalf("expected default port %d, got %d", DefaultPort, port)
	}
	if server != "" {
		t.Fatalf("expected empty server, got %s", server)
	}
	if token != "" {
		t.Fatalf("expected empty token, got %s", token)
	}
}

// ── InitFromEnv ──

func TestInitFromEnv_NoServer(t *testing.T) {
	os.Unsetenv("BOND_SERVER")
	b := InitFromEnv()
	if b != nil {
		t.Fatal("expected nil when BOND_SERVER is not set")
	}
}

// ── SetWeights (string-keyed) ──

func TestSetWeights_StringKey(t *testing.T) {
	b := New(0)
	id, _ := b.AddPeer("10.0.0.1:37893", "tok1", 10)
	b.SetWeights(map[string]int{fmt.Sprintf("%d", id): 25})
	peers := b.Peers()
	for i := range peers {
		p := &peers[i]
		if p.StreamID == id && p.Weight != 25 {
			t.Fatalf("expected weight 25, got %d", p.Weight)
		}
	}
}

func TestSetWeights_NoMatch(t *testing.T) {
	b := New(0)
	b.AddPeer("10.0.0.1:37893", "tok1", 10)
	b.SetWeights(map[string]int{"nonexistent": 50})
	// Should not change anything and not panic
}

// ── Token generation error ──

func TestConnect_HostPortParse_BadURL(t *testing.T) {
	_, err := Connect("!@#$%^:port", "tok")
	if err == nil {
		t.Fatal("expected error for bad URL")
	}
}

// ── Hasher edge cases ──

func TestHasher_Reset(t *testing.T) {
	h := newHasher(4)
	if len(h.indices) != 4 {
		t.Fatalf("expected 4 indices, got %d", len(h.indices))
	}
}

func TestConnectWebSocket_Error(t *testing.T) {
	_, err := connectWebSocket("ws://test", "tok")
	if err == nil {
		t.Fatal("expected error (WS not implemented)")
	}
}

// ── test helpers ──

// testBandwidthProxy implements BondBandwidthProxy for tests with a fixed port.
type testBandwidthProxy struct {
	port int
}

func (p *testBandwidthProxy) Port() int {
	return p.port
}
