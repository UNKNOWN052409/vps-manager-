// Package auth — GCRA Rate Limiter (Token Bucket formulation)
//
// Ceiling-level: Generic Cell Rate Algorithm (GCRA), implemented via
// the token bucket variant. Used by Cloudflare, AWS API Gateway, Kong.
//
// Algorithm: O(1) per Allow(), no goroutines, no background GC.
//
//	tokens(t) = min(burst, tokens(t-1) + rate*(t - t-1))
//	if tokens >= cost: tokens -= cost; ALLOW
//	else: REJECT
//
// References:
//   - ITU-T I.371 — Traffic control in B-ISDN
//   - Cloudflare "How we built rate limiting" (engineering blog)
//   - Google "Token Bucket" — used in Google Cloud Armor
package auth

import (
	"sync"
	"time"
)

// GCRA is a per-key rate limiter using the token-bucket formulation.
// Thread-safe. O(1) per Allow() call. No background goroutines.
type GCRA struct {
	mu     sync.Mutex
	limits map[string]*tokenBucket
	rate   float64 // tokens per second
	burst  int     // max burst
}

type tokenBucket struct {
	tokens    float64
	lastCheck time.Time
}

// NewGCRA creates a rate limiter.
// rate: requests per second (e.g., 10.0)
// burst: maximum burst size (e.g., 20)
func NewGCRA(rate float64, burst int) *GCRA {
	if rate <= 0 {
		rate = 1
	}
	if burst < 1 {
		burst = 1
	}
	return &GCRA{
		limits: make(map[string]*tokenBucket),
		rate:   rate,
		burst:  burst,
	}
}

// Allow reports whether the key may proceed.
func (g *GCRA) Allow(key string) bool {
	return g.AllowN(key, 1)
}

// AllowN reports whether the key may proceed with n units of cost.
func (g *GCRA) AllowN(key string, n int) bool {
	g.mu.Lock()
	defer g.mu.Unlock()

	b, ok := g.limits[key]
	if !ok {
		// First access — prime the bucket at full burst
		g.limits[key] = &tokenBucket{
			tokens:    float64(g.burst),
			lastCheck: time.Now(),
		}
		b = g.limits[key]
	}

	// Refill tokens based on elapsed time
	now := time.Now()
	elapsed := now.Sub(b.lastCheck).Seconds()
	b.tokens += elapsed * g.rate
	if b.tokens > float64(g.burst) {
		b.tokens = float64(g.burst)
	}
	b.lastCheck = now

	// Check if enough tokens
	if n > int(b.tokens) {
		return false
	}

	b.tokens -= float64(n)
	return true
}

// Remaining returns the estimated remaining capacity for the key.
// math.MaxInt32 means effectively unlimited (no backoff needed).
func (g *GCRA) Remaining(key string) int {
	g.mu.Lock()
	defer g.mu.Unlock()

	b, ok := g.limits[key]
	if !ok {
		return g.burst
	}

	now := time.Now()
	elapsed := now.Sub(b.lastCheck).Seconds()
	tokens := b.tokens + elapsed*g.rate
	if tokens > float64(g.burst) {
		tokens = float64(g.burst)
	}

	return int(tokens)
}

// Reset clears the rate limit state for the given key.
func (g *GCRA) Reset(key string) {
	g.mu.Lock()
	delete(g.limits, key)
	g.mu.Unlock()
}

// ResetAll clears all rate limit state.
func (g *GCRA) ResetAll() {
	g.mu.Lock()
	g.limits = make(map[string]*tokenBucket)
	g.mu.Unlock()
}

// Cleanup removes stale entries that haven't been accessed since before the cutoff.
func (g *GCRA) Cleanup(before time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for k, b := range g.limits {
		if b.lastCheck.Before(before) {
			delete(g.limits, k)
		}
	}
}
