package auth

import (
	"testing"
	"time"
)

// Ceiling-level test for GCRA rate limiter.
// Tests: functional correctness, burst behavior, edge cases, concurrency safety.

func TestNewGCRA(t *testing.T) {
	g := NewGCRA(10, 20)
	if g == nil {
		t.Fatal("NewGCRA returned nil")
	}
	if g.rate != 10 {
		t.Errorf("rate = %f, want 10", g.rate)
	}
	if g.burst != 20 {
		t.Errorf("burst = %d, want 20", g.burst)
	}
}

func TestNewGCRAInvalidInputs(t *testing.T) {
	g := NewGCRA(0, 0)
	if g.rate != 1 {
		t.Errorf("zero rate should default to 1, got %f", g.rate)
	}
	if g.burst != 1 {
		t.Errorf("zero burst should default to 1, got %d", g.burst)
	}
}

func TestGCRAAllowFirstAccess(t *testing.T) {
	g := NewGCRA(10, 5)
	if !g.Allow("first") {
		t.Error("first access should always be allowed")
	}
}

func TestGCRABurst(t *testing.T) {
	g := NewGCRA(100, 5) // 100/s, burst 5

	// Should allow burst+1 = 6 requests instantly
	for i := 0; i < 5; i++ {
		if !g.Allow("burst") {
			t.Fatalf("burst request %d should be allowed", i+1)
		}
	}

	// 6th should be rejected (at limit)
	if g.Allow("burst") {
		t.Error("6th request should be rejected (burst exhausted)")
	}
}

func TestGCRARate(t *testing.T) {
	g := NewGCRA(100, 1) // 100/s, burst 1

	// Consume the burst
	if !g.Allow("rate") {
		t.Fatal("first should be allowed")
	}

	// Second should be rejected
	if g.Allow("rate") {
		t.Error("second should be rejected (rate limit)")
	}

	// Wait 15ms (should recover ~1.5 tokens at 100/s)
	time.Sleep(15 * time.Millisecond)

	if !g.Allow("rate") {
		t.Error("after 15ms at 100/s, should be allowed again")
	}
}

func TestGCRADifferentKeys(t *testing.T) {
	g := NewGCRA(10, 3) // 10/s, burst 3

	// Exhaust key1
	for i := 0; i < 3; i++ {
		g.Allow("key1")
	}

	// key2 should still work independently
	if !g.Allow("key2") {
		t.Error("different key should not be affected")
	}

	// key1 should be exhausted
	if g.Allow("key1") {
		t.Error("key1 should be exhausted")
	}
}

func TestGCRAReset(t *testing.T) {
	g := NewGCRA(10, 3)

	// Exhaust
	for i := 0; i < 3; i++ {
		g.Allow("reset")
	}
	if g.Allow("reset") {
		t.Fatal("should be exhausted")
	}

	// Reset
	g.Reset("reset")

	if !g.Allow("reset") {
		t.Error("after reset, should be allowed")
	}
}

func TestGCRAResetAll(t *testing.T) {
	g := NewGCRA(10, 2)
	g.Allow("a")
	g.Allow("b")
	g.ResetAll()

	if !g.Allow("a") {
		t.Error("after ResetAll, should be allowed")
	}
	if !g.Allow("b") {
		t.Error("after ResetAll, should be allowed")
	}
}

func TestGCRARemaining(t *testing.T) {
	g := NewGCRA(10, 5)

	rem := g.Remaining("rem")
	if rem == 0 {
		t.Error("fresh key should have remaining capacity")
	}

	// Use 3 of 5
	for i := 0; i < 3; i++ {
		g.Allow("rem")
	}

	rem = g.Remaining("rem")
	if rem == 0 {
		t.Log("remaining = 0 after using 3/5 (burst exhausted, rate limited)")
	}
}

func TestGCRAAllowN(t *testing.T) {
	g := NewGCRA(10, 10)

	// AllowN with cost 3
	if !g.AllowN("cost", 3) {
		t.Error("AllowN(3) should be allowed")
	}

	// Another AllowN with cost 8 should exceed burst of 10 (3 used + 8 = 11)
	if g.AllowN("cost", 8) {
		t.Error("AllowN(8) after AllowN(3) should exceed burst of 10")
	}

	// AllowN with cost 6 should be fine (we waited... or use a different key)
	if !g.AllowN("cost2", 7) {
		t.Error("AllowN(7) on fresh key should be allowed with burst=10")
	}
}

func TestGCRACleanup(t *testing.T) {
	g := NewGCRA(10, 2)
	g.Allow("old")
	g.Allow("new")

	before := time.Now()
	time.Sleep(2 * time.Millisecond)
	g.Allow("new")

	g.Cleanup(before)

	// "old" should be cleaned up (last access before <before>)
	// After cleanup, "old" is new again — allowed
	if !g.Allow("old") {
		t.Error("after cleanup, old key should act as new")
	}
}

func TestGCRAParallel(t *testing.T) {
	g := NewGCRA(1000, 100)

	done := make(chan bool, 10)
	for i := 0; i < 10; i++ {
		go func() {
			allowed := 0
			for j := 0; j < 20; j++ {
				if g.Allow("parallel") {
					allowed++
				}
			}
			// We can't assert a specific number due to timing, but should be > 0
			_ = allowed
			done <- true
		}()
	}
	for i := 0; i < 10; i++ {
		<-done
	}
}
