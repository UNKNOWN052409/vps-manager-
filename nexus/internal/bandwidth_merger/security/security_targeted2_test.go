package security

import (
	"testing"
)

// Coverage: AmplificationGuard.Reset()
func TestAmplificationGuardReset(t *testing.T) {
	ag := NewAmplificationGuard()
	ag.AllowResponse("10.0.0.1", 1024)
	ag.Reset()
	if !ag.AllowResponse("10.0.0.1", 4096) {
		t.Fatal("should allow after reset")
	}
}

// Coverage: NonceTracker evict with size limit
func TestNonceTrackerEvictOlder(t *testing.T) {
	nt := NewNonceTracker()
	nt.maxSize = 2
	_ = nt.Seen("a")
	_ = nt.Seen("b")
	_ = nt.Seen("c") // triggers eviction
	_ = nt.Size()
}

// Coverage: RateLimiter.Cleanup empty
func TestRateLimiterCleanupEmpty(t *testing.T) {
	rl := NewRateLimiter()
	if n := rl.Cleanup(); n != 0 {
		t.Fatalf("expected 0, got %d", n)
	}
}

// Coverage: RateLimiter.Allow combined — empty userID branch
func TestRateLimiterAllowEmptyUser(t *testing.T) {
	rl := NewRateLimiter()
	rl.maxIP = 1
	rl.Allow("10.0.0.1", "user1")
	// Allow with empty userID when IP is already limited
	if rl.Allow("10.0.0.1", "") {
		t.Fatal("should be blocked by IP limit")
	}
}

// Coverage: min helper
func TestMinHelper(t *testing.T) {
	if min(1, 2) != 1 {
		t.Fatal("min(1,2) should be 1")
	}
	if min(5, 3) != 3 {
		t.Fatal("min(5,3) should be 3")
	}
	if min(0, 0) != 0 {
		t.Fatal("min(0,0) should be 0")
	}
}
