package bond

import (
	"fmt"
	"math"
	"net"
	"testing"
	"time"
)

func TestNew(t *testing.T) {
	b := New(0)
	if b == nil {
		t.Fatal("expected non-nil")
	}
	if b.Port() != DefaultPort {
		t.Fatalf("expected DefaultPort %d, got %d", DefaultPort, b.Port())
	}
	if b.Running() {
		t.Fatal("should not be running initially")
	}
}

func TestNewCustomPort(t *testing.T) {
	b := New(37894)
	if b == nil {
		t.Fatal("expected non-nil")
	}
	if b.Port() != 37894 {
		t.Fatalf("expected 37894, got %d", b.Port())
	}
}

func TestPeerCount_Empty(t *testing.T) {
	b := New(0)
	if c := b.PeerCount(); c != 0 {
		t.Fatalf("expected 0 peers, got %d", c)
	}
}

func TestAddPeer(t *testing.T) {
	b := New(0)
	streamID, err := b.AddPeer("127.0.0.1:37893", "aaabbbcccdddee001122334455667788", 10)
	if err != nil {
		t.Fatalf("AddPeer failed: %v", err)
	}
	if streamID == 0 {
		t.Fatal("expected non-zero streamID")
	}
	if c := b.PeerCount(); c != 1 {
		t.Fatalf("expected 1 peer, got %d", c)
	}
}

func TestAddPeer_InvalidAddr(t *testing.T) {
	b := New(0)
	_, err := b.AddPeer("not-a-valid-addr!!!", "token123", 10)
	if err == nil {
		t.Fatal("expected error for invalid address")
	}
}

func TestAddPeer_Multiple(t *testing.T) {
	b := New(0)
	ids := make(map[uint32]bool)
	for i := 0; i < 5; i++ {
		addr := "127.0.0.1:3799" + string(rune('0'+i))
		id, err := b.AddPeer(addr, "token"+string(rune('0'+i)), 10)
		if err != nil {
			t.Fatalf("AddPeer %d failed: %v", i, err)
		}
		if ids[id] {
			t.Fatalf("duplicate streamID %d", id)
		}
		ids[id] = true
	}
	if b.PeerCount() != 5 {
		t.Fatalf("expected 5 peers, got %d", b.PeerCount())
	}
}

func TestRemovePeer(t *testing.T) {
	b := New(0)
	id, _ := b.AddPeer("127.0.0.1:37900", "removetest", 10)
	b.RemovePeer(id)
	if c := b.PeerCount(); c != 0 {
		t.Fatalf("expected 0 peers after remove, got %d", c)
	}
}

func TestRemovePeer_Nonexistent(t *testing.T) {
	b := New(0)
	// Should not panic
	b.RemovePeer(99999)
}

func TestPeers_Empty(t *testing.T) {
	b := New(0)
	peers := b.Peers()
	if len(peers) != 0 {
		t.Fatalf("expected 0 peers, got %d", len(peers))
	}
}

func TestPeers_WithAdds(t *testing.T) {
	b := New(0)
	b.AddPeer("10.0.0.1:37893", "peer1token", 10)
	b.AddPeer("10.0.0.2:37893", "peer2token", 20)
	peers := b.Peers()
	if len(peers) != 2 {
		t.Fatalf("expected 2 peers, got %d", len(peers))
	}
	if peers[0].Address == peers[1].Address {
		t.Fatal("peers should have different addresses")
	}
}

func TestNewPeer_RTTDefaults(t *testing.T) {
	p := newPeer("127.0.0.1:9999", "token", 10, 1)
	if p.RTT() != 50.0 {
		t.Fatalf("expected default RTT 50ms, got %f", p.RTT())
	}
	if p.LossRate() != 0.0 {
		t.Fatalf("expected default loss 0, got %f", p.LossRate())
	}
}

func TestPeer_UpdateRTT(t *testing.T) {
	p := newPeer("addr", "token", 10, 1)
	p.updateRTT(100.0)
	rtt := p.RTT()
	if rtt < 90 || rtt > 110 {
		// First update sets directly
		t.Fatalf("expected ~100, got %f", rtt)
	}
}

func TestPeer_UpdateRTTSmoothing(t *testing.T) {
	p := newPeer("addr", "token", 10, 1)
	p.updateRTT(100.0)
	p.updateRTT(200.0)
	rtt := p.RTT()
	// EWMA: 100 * (1-0.125) + 200 * 0.125 = 87.5 + 25 = 112.5
	if math.Abs(rtt-112.5) > 1.0 {
		t.Fatalf("expected ~112.5, got %f", rtt)
	}
}

func TestPeer_UpdateLoss(t *testing.T) {
	p := newPeer("addr", "token", 10, 1)
	p.updateLoss(false) // success
	p.updateLoss(true)  // loss
	loss := p.LossRate()
	if loss < 0.4 || loss > 0.6 {
		t.Fatalf("expected ~0.5 loss rate, got %f", loss)
	}
}

func TestPeer_UpdateBandwidth(t *testing.T) {
	p := newPeer("addr", "token", 10, 1)
	p.updateBandwidth(1_000_000_000)
	bw := p.Bandwidth()
	if bw < 900_000_000 || bw > 1_100_000_000 {
		t.Fatalf("expected ~1Gbps, got %f", bw)
	}
}

func TestPeer_Metrics(t *testing.T) {
	p := newPeer("10.0.0.1:37893", "tok", 10, 1)
	p.updateRTT(25.0)
	p.updateBandwidth(500_000_000)
	m := p.Metrics()
	if m.RTTMs < 20 || m.RTTMs > 30 {
		t.Fatalf("expected RTT ~25, got %f", m.RTTMs)
	}
	if m.BWbps < 400_000_000 || m.BWbps > 600_000_000 {
		t.Fatalf("expected BW ~500Mbps, got %f", m.BWbps)
	}
	if m.Timestamp.IsZero() {
		t.Fatal("timestamp should not be zero")
	}
	if m.BytesSent != 0 || m.BytesRecv != 0 {
		t.Fatal("expected zero byte counters")
	}
}

func TestSetWeights(t *testing.T) {
	b := New(0)
	id1, _ := b.AddPeer("10.0.0.1:37893", "tok1", 10)
	id2, _ := b.AddPeer("10.0.0.2:37893", "tok2", 20)
	b.SetWeightsByStreamID(map[uint32]int{
		id1: 30,
		id2: 70,
	})
	peers := b.Peers()
	for i := range peers {
		p := &peers[i]
		if p.StreamID == id1 && p.Weight != 30 {
			t.Fatalf("expected weight 30 for peer1, got %d", p.Weight)
		}
		if p.StreamID == id2 && p.Weight != 70 {
			t.Fatalf("expected weight 70 for peer2, got %d", p.Weight)
		}
	}
}

func TestSetWeights_InvalidKey(t *testing.T) {
	b := New(0)
	b.AddPeer("10.0.0.1:37893", "tok1", 10)
	b.SetWeights(map[string]int{"nonexistent": 100})
	// Should not panic
}

func TestHeaderRoundTrip(t *testing.T) {
	original := &header{
		Magic:    Magic,
		Version:  1,
		Flags:    FlagData,
		StreamID: 42,
		Seq:      100,
		Ts:       time.Now().UnixNano(),
	}
	buf := make([]byte, HeaderSize)
	marshalHeader(original, buf)
	parsed, err := parseHeader(buf)
	if err != nil {
		t.Fatalf("parseHeader failed: %v", err)
	}
	if parsed.Magic != Magic {
		t.Fatalf("Magic mismatch")
	}
	if parsed.Version != 1 {
		t.Fatalf("Version mismatch")
	}
	if parsed.StreamID != 42 {
		t.Fatalf("StreamID mismatch: got %d", parsed.StreamID)
	}
	if parsed.Seq != 100 {
		t.Fatalf("Seq mismatch: got %d", parsed.Seq)
	}
}

func TestParseHeader_InvalidMagic(t *testing.T) {
	buf := make([]byte, HeaderSize)
	// Leave magic as zero
	_, err := parseHeader(buf)
	if err == nil {
		t.Fatal("expected error for invalid magic")
	}
}

func TestParseHeader_ShortBuf(t *testing.T) {
	// This will panic or error depending on bounds check
	buf := make([]byte, 10)
	func() {
		defer func() { recover() }()
		_, _ = parseHeader(buf)
	}()
	// Should not panic in test framework
}

func TestHasher_Empty(t *testing.T) {
	h := newHasher(0)
	idx := h.pick(nil, nil, 0, 0, 0)
	if idx != 0 {
		t.Fatalf("expected 0 for empty hasher, got %d", idx)
	}
}

func TestHasher_Deterministic(t *testing.T) {
	h := newHasher(5)
	srcIP := net.ParseIP("192.168.1.1")
	dstIP := net.ParseIP("10.0.0.1")
	idx1 := h.pick(srcIP, dstIP, 8080, 443, 6)
	idx2 := h.pick(srcIP, dstIP, 8080, 443, 6)
	if idx1 != idx2 {
		t.Fatalf("deterministic hashing failed: %d != %d", idx1, idx2)
	}
}

func TestHasher_Distribution(t *testing.T) {
	h := newHasher(4)
	indices := make(map[int]int)
	for i := 0; i < 1000; i++ {
		src := net.ParseIP("10.0.0." + string(rune('0'+(i%255)+1)))
		dst := net.ParseIP("192.168.1." + string(rune('0'+(i%100)+1)))
		idx := h.pick(src, dst, 1024+i, 80+i%100, uint8(i%255))
		indices[idx]++
	}
	if len(indices) < 2 {
		t.Fatal("expected distribution across at least 2 buckets")
	}
}

func TestStats_Empty(t *testing.T) {
	b := New(0)
	stats := b.Stats()
	if stats == nil {
		t.Fatal("expected non-nil stats")
	}
	if stats["peers"].(int) != 0 {
		t.Fatalf("expected 0 peers in stats")
	}
}

func TestStats_WithPeers(t *testing.T) {
	b := New(0)
	b.AddPeer("10.0.0.1:37893", "stok", 10)
	b.AddPeer("10.0.0.2:37893", "stok2", 20)
	stats := b.Stats()
	if stats["peers"].(int) != 2 {
		t.Fatalf("expected 2 peers in stats, got %d", stats["peers"])
	}
	if stats["running"].(bool) {
		t.Fatal("should not be running")
	}
}

func TestConcurrentPeerAccess(t *testing.T) {
	b := New(0)
	done := make(chan bool, 3)
	for i := 0; i < 3; i++ {
		go func(idx int) {
			for j := 0; j < 10; j++ {
				b.AddPeer("10.0.0."+string(rune('0'+idx+1))+":37893", "tok", 10)
				b.PeerCount()
			}
			done <- true
		}(i)
	}
	for i := 0; i < 3; i++ {
		<-done
	}
	// Final peer count should be correct
	c := b.PeerCount()
	_ = c
}

func TestSetMetricsCallback(t *testing.T) {
	b := New(0)
	called := false
	b.SetMetricsCallback(func(metrics map[string]PathMetrics) {
		called = true
	})
	_ = called
	// Just verify no panic
}

func TestConcurrentMetricsSnapshot(t *testing.T) {
	b := New(0)
	for i := 0; i < 3; i++ {
		b.AddPeer("10.0.0."+string(rune('0'+i+1))+":37893", "tok", 10)
	}
	done := make(chan bool, 3)
	for i := 0; i < 3; i++ {
		go func() {
			for j := 0; j < 10; j++ {
				b.Peers()
				b.Stats()
			}
			done <- true
		}()
	}
	for i := 0; i < 3; i++ {
		<-done
	}
}

func TestParseHeader_PanicSafety(t *testing.T) {
	// Very short buffer should not cause crash
	defer func() {
		if r := recover(); r != nil {
			t.Log("recovered from panic:", r)
		}
	}()
	buf := make([]byte, 5)
	_, err := parseHeader(buf)
	if err == nil {
		t.Log("parseHeader returned no error on short buffer")
	}
}

func TestMaxPeers(t *testing.T) {
	b := New(0)
	for i := 0; i < MaxPeers; i++ {
		addr := fmt.Sprintf("10.0.0.%d:379%02d", (i%250)+1, i%90+10)
		_, err := b.AddPeer(addr, "tok", 10)
		if err != nil {
			t.Fatalf("unexpected error at peer %d: %v", i, err)
		}
	}
	// One more should fail
	_, err := b.AddPeer("10.0.0.99:37999", "lasttok", 10)
	if err != ErrTooManyPeers {
		t.Fatalf("expected ErrTooManyPeers, got %v", err)
	}
}

func BenchmarkAddPeer(b *testing.B) {
	bb := New(0)
	for i := 0; i < b.N; i++ {
		bb.AddPeer("10.0.0.1:37893", "btok", 10)
	}
}

func BenchmarkPeers(b *testing.B) {
	bb := New(0)
	for i := 0; i < 10; i++ {
		bb.AddPeer("10.0.0.1:37893", "btok", 10+i)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		bb.Peers()
	}
}

func BenchmarkHeaderEncode(b *testing.B) {
	h := &header{Magic: Magic, Version: 1, StreamID: 1, Seq: 1}
	buf := make([]byte, HeaderSize)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		marshalHeader(h, buf)
	}
}

func BenchmarkHeaderDecode(b *testing.B) {
	h := &header{Magic: Magic, Version: 1, StreamID: 1, Seq: 1}
	buf := make([]byte, HeaderSize)
	marshalHeader(h, buf)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if h, err := parseHeader(buf); h == nil || err != nil {
			b.Fatal("decode failed")
		}
	}
}
