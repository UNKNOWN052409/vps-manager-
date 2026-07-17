package ddos

import (
	"crypto/sha256"
	"encoding/hex"
	"net"
	"sync"
	"testing"
	"time"
)

func TestSYNFloodDetector(t *testing.T) {
	d := NewSYNFloodDetector(5.0) // 5 SYN/sec threshold

	// Under threshold
	flooded := false
	for i := 0; i < 4; i++ {
		if d.RecordSYN("10.0.0.1") {
			flooded = true
		}
	}
	if flooded {
		t.Error("false positive: under threshold flagged as flood")
	}

	// Over threshold
	flooded = d.RecordSYN("10.0.0.1") // 5th SYN = 5, not over
	if flooded {
		t.Error("false positive: exactly at threshold")
	}

	// Actually over
	flooded = d.RecordSYN("10.0.0.1") // 6th SYN > 5
	if !flooded {
		t.Error("false negative: over threshold not flagged")
	}

	// New window (reset)
	time.Sleep(1100 * time.Millisecond)
	flooded = d.RecordSYN("10.0.0.1")
	if flooded {
		t.Error("false positive: new window should reset counter")
	}

	// Different IP not affected
	flooded = d.RecordSYN("10.0.0.2")
	if flooded {
		t.Error("false positive: different IP flagged")
	}
}

func TestSYNFloodDetectorReset(t *testing.T) {
	d := NewSYNFloodDetector(3.0)
	for i := 0; i < 5; i++ {
		d.RecordSYN("10.0.0.1")
	}
	d.Reset("10.0.0.1")

	// After reset, should start fresh
	flooded := false
	for i := 0; i < 2; i++ {
		if d.RecordSYN("10.0.0.1") {
			flooded = true
		}
	}
	if flooded {
		t.Error("reset did not clear counter")
	}
}

func TestVolumeAnomalyDetector(t *testing.T) {
	d := NewVolumeAnomalyDetector(3.0, 0.3)

	// Establish baseline (normal traffic)
	for i := 0; i < 10; i++ {
		anomaly, _ := d.RecordObservation("10.0.0.1", 100.0)
		if anomaly && i > 2 {
			t.Errorf("false anomaly at observation %d", i)
		}
	}

	// Spike
	anomaly, dev := d.RecordObservation("10.0.0.1", 500.0)
	if !anomaly {
		t.Errorf("false negative: spike not detected (dev=%.1f)", dev)
	}
	if dev < 3.0 {
		t.Errorf("deviation too low: %.1f", dev)
	}
}

func TestVolumeAnomalyDetectorReset(t *testing.T) {
	d := NewVolumeAnomalyDetector(3.0, 0.3)
	for i := 0; i < 5; i++ {
		d.RecordObservation("10.0.0.1", 100.0)
	}
	d.Reset("10.0.0.1")

	anomaly, _ := d.RecordObservation("10.0.0.1", 500.0)
	if anomaly {
		t.Error("reset did not clear state")
	}
}

func TestRequestRateTracker(t *testing.T) {
	tracker := NewRequestRateTracker(5.0) // 5 req/s max

	// 3 requests under limit
	for i := 0; i < 3; i++ {
		allowed, rate := tracker.RecordRequest("10.0.0.1")
		if !allowed {
			t.Errorf("request %d should be allowed (rate=%.0f)", i, rate)
		}
	}

	// 3 more = 6, over limit
	allowed, rate := tracker.RecordRequest("10.0.0.1")
	if !allowed {
		t.Errorf("request should be allowed at rate %.0f (window not reset, intermediate check)", rate)
	}
	allowed, rate = tracker.RecordRequest("10.0.0.1")
	if !allowed {
		t.Errorf("request should be allowed at rate %.0f", rate)
	}

	// After 1s+, window resets
	time.Sleep(1100 * time.Millisecond)
	allowed, rate = tracker.RecordRequest("10.0.0.1")
	if !allowed {
		t.Errorf("after window reset, request should be allowed (rate=%.0f)", rate)
	}
}

func TestConnectionTable(t *testing.T) {
	ct := NewConnectionTable(2) // max 2 connections per IP

	if !ct.Connect("10.0.0.1") {
		t.Error("first connection should be allowed")
	}
	if !ct.Connect("10.0.0.1") {
		t.Error("second connection should be allowed")
	}
	if ct.Connect("10.0.0.1") {
		t.Error("third connection should be blocked")
	}

	ct.Disconnect("10.0.0.1")
	if !ct.Connect("10.0.0.1") {
		t.Error("after disconnect, connection should be allowed")
	}

	// Different IP not affected
	if !ct.Connect("10.0.0.2") {
		t.Error("different IP should be allowed")
	}
}

func TestAutoBlacklist(t *testing.T) {
	b := NewAutoBlacklist(100*time.Millisecond, "")

	if b.IsBlocked("10.0.0.1") {
		t.Error("IP should not start blacklisted")
	}

	b.Block("10.0.0.1", "test")
	if !b.IsBlocked("10.0.0.1") {
		t.Error("IP should be blacklisted after block")
	}

	// Wait for expiry
	time.Sleep(150 * time.Millisecond)
	if b.IsBlocked("10.0.0.1") {
		t.Error("IP should be unblocked after TTL expiry")
	}
}

func TestAutoBlacklistHitCount(t *testing.T) {
	b := NewAutoBlacklist(1*time.Hour, "")

	b.Block("10.0.0.1", "first")
	b.Block("10.0.0.1", "second")
	b.Block("10.0.0.1", "third")

	entries := b.List()
	if len(entries) != 1 {
		t.Fatalf("expected 1 entry, got %d", len(entries))
	}
	if entries[0].HitCount != 3 {
		t.Errorf("expected hit count 3, got %d", entries[0].HitCount)
	}
}

func TestAutoBlacklistUnblock(t *testing.T) {
	b := NewAutoBlacklist(1*time.Hour, "")

	b.Block("10.0.0.1", "test")
	if !b.IsBlocked("10.0.0.1") {
		t.Fatal("IP should be blocked")
	}

	b.Unblock("10.0.0.1")
	if b.IsBlocked("10.0.0.1") {
		t.Error("IP should be unblocked after Unblock call")
	}
}

func solveChallenge(prefix string, difficulty int) string {
	// Brute-force a nonce that satisfies the PoW
	for i := 0; i < 1000000; i++ {
		nonce := hex.EncodeToString([]byte{byte(i), byte(i >> 8), byte(i >> 16)})
		data := prefix + nonce
		hash := sha256.Sum256([]byte(data))
		zeroBits := 0
		for _, b := range hash {
			if b == 0 {
				zeroBits += 8
				continue
			}
			for j := 7; j >= 0; j-- {
				if b&(1<<uint(j)) == 0 {
					zeroBits++
				} else {
					break
				}
			}
			break
		}
		if zeroBits >= difficulty {
			return nonce
		}
	}
	return ""
}

func TestChallengeGate(t *testing.T) {
	g := NewChallengeGate(8, 10*time.Second)

	ch := g.IssueChallenge("10.0.0.1")
	if ch == nil {
		t.Fatal("expected challenge to be issued")
	}
	if ch.Prefix == "" {
		t.Error("challenge prefix should not be empty")
	}

	// Solve the PoW with a valid nonce
	nonce := solveChallenge(ch.Prefix, 8)
	if nonce == "" {
		t.Fatal("failed to solve PoW challenge")
	}

	// Verify with valid nonce
	if !g.VerifyChallenge("10.0.0.1", nonce) {
		t.Error("valid challenge should verify")
	}

	// Replay should fail (challenge consumed)
	if g.VerifyChallenge("10.0.0.1", nonce) {
		t.Error("reused challenge should fail verification")
	}
}

func TestChallengeGateExpiry(t *testing.T) {
	g := NewChallengeGate(8, 50*time.Millisecond)

	g.IssueChallenge("10.0.0.1")
	time.Sleep(100 * time.Millisecond)

	if g.VerifyChallenge("10.0.0.1", "deadbeef") {
		t.Error("expired challenge should fail verification")
	}
}

func TestTokenBucket(t *testing.T) {
	tb := NewTokenBucket(100, 200)

	// Should allow within burst
	for i := 0; i < 200; i++ {
		if !tb.Allow("10.0.0.1") {
			t.Fatalf("request %d should be allowed within burst", i)
		}
	}

	// Burst exhausted
	if tb.Allow("10.0.0.1") {
		t.Error("should be rate-limited after burst")
	}
}

func TestTokenBucketReset(t *testing.T) {
	tb := NewTokenBucket(100, 10)
	for i := 0; i < 10; i++ {
		tb.Allow("10.0.0.1")
	}

	tb.Reset("10.0.0.1")
	if !tb.Allow("10.0.0.1") {
		t.Error("after reset, should allow requests")
	}
}

func TestExtractIP(t *testing.T) {
	tests := []struct {
		input    string
		expected string
	}{
		{"10.0.0.1:8080", "10.0.0.1"},
		{"192.168.1.1:443", "192.168.1.1"},
		{"[::1]:9090", "::1"},
		{"10.0.0.1", "10.0.0.1"},
	}

	for _, tc := range tests {
		result := ExtractIP(tc.input)
		if result != tc.expected {
			t.Errorf("ExtractIP(%q) = %q, want %q", tc.input, result, tc.expected)
		}
	}
}

func TestConcurrentConnections(t *testing.T) {
	ct := NewConnectionTable(100)
	var wg sync.WaitGroup

	// 50 concurrent connects and disconnects
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if !ct.Connect("10.0.0.1") {
				t.Error("concurrent connect should succeed")
			}
		}()
	}
	wg.Wait()

	if ct.ActiveConns("10.0.0.1") != 50 {
		t.Errorf("expected 50 active, got %d", ct.ActiveConns("10.0.0.1"))
	}
}

func TestConcurrentBlacklist(t *testing.T) {
	b := NewAutoBlacklist(5*time.Minute, "")
	var wg sync.WaitGroup

	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			ip := net.IPv4(10, 0, 0, byte(n%256)).String()
			b.Block(ip, "concurrent test")
			if !b.IsBlocked(ip) {
				t.Errorf("IP %s should be blocked", ip)
			}
		}(i)
	}
	wg.Wait()

	if b.Len() != 20 {
		t.Errorf("expected 20 blacklisted IPs, got %d", b.Len())
	}
}

func TestMiddlewareEvaluate(t *testing.T) {
	cfg := DefaultConfig()
	cfg.MaxConnectionsPerIP = 2
	cfg.MaxRequestRate = 50
	cfg.RateLimitRate = 100
	cfg.RateLimitBurst = 200

	m := NewMiddlewareState(cfg)
	m.Start()
	defer m.Stop()

	// Normal request should be allowed
	result := m.EvaluateRequest("10.0.0.1")
	if result.Action != ActionAllow {
		t.Errorf("expected allow, got %s: %s", result.Action, result.Reason)
	}

	// Blacklisted IP should be blocked
	m.blacklist.Block("10.0.0.2", "test block")
	result = m.EvaluateRequest("10.0.0.2")
	if result.Action != ActionBlock {
		t.Errorf("expected block for blacklisted IP, got %s", result.Action)
	}
}

func TestMiddlewareSYNFlood(t *testing.T) {
	cfg := DefaultConfig()
	cfg.SYNFloodThreshold = 5.0
	m := NewMiddlewareState(cfg)

	// Under threshold
	for i := 0; i < 5; i++ {
		result := m.RecordSYN("10.0.0.1")
		if result.Action != ActionAllow {
			t.Errorf("SYN %d should be allowed", i)
		}
	}

	// Over threshold
	result := m.RecordSYN("10.0.0.1")
	if result.Action != ActionBlock {
		t.Errorf("expected block for SYN flood, got %s", result.Action)
	}

	// Should now be blacklisted
	if !m.blacklist.IsBlocked("10.0.0.1") {
		t.Error("SYN flood IP should be blacklisted")
	}
}

func TestMiddlewareMetrics(t *testing.T) {
	m := NewMiddlewareState(DefaultConfig())

	m.EvaluateRequest("10.0.0.1")
	m.blacklist.Block("10.0.0.2", "test")
	m.EvaluateRequest("10.0.0.2")

	metrics := m.Metrics()
	if metrics.TotalRequests != 2 {
		t.Errorf("expected 2 total requests, got %d", metrics.TotalRequests)
	}
	if metrics.BlockedRequests != 1 {
		t.Errorf("expected 1 blocked, got %d", metrics.BlockedRequests)
	}
}

func TestMetricsRace(t *testing.T) {
	m := NewMiddlewareState(DefaultConfig())
	var wg sync.WaitGroup

	// Concurrent EvaluateRequest calls
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			ip := net.IPv4(10, 0, 0, byte(n%256)).String()
			m.EvaluateRequest(ip)
		}(i)
	}
	wg.Wait()

	metrics := m.Metrics()
	if metrics.TotalRequests != 50 {
		t.Errorf("expected 50 requests, got %d", metrics.TotalRequests)
	}
}
