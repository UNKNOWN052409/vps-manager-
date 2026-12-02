package ddos

import (
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

// ── Auto-Blacklist ──────────────────────────────────────────────────────────

// BlacklistEntry records a single blacklist event for an IP.
type BlacklistEntry struct {
	IP        string    `json:"ip"`
	Reason    string    `json:"reason"`
	BlockedAt time.Time `json:"blocked_at"`
	ExpiresAt time.Time `json:"expires_at"`
	HitCount  int64     `json:"hit_count"`
}

// IsExpired returns true if the entry has passed its TTL.
func (e *BlacklistEntry) IsExpired() bool {
	return time.Now().After(e.ExpiresAt)
}

// RemainingTTL returns how long this entry is still active.
func (e *BlacklistEntry) RemainingTTL() time.Duration {
	rem := time.Until(e.ExpiresAt)
	if rem < 0 {
		return 0
	}
	return rem
}

// AutoBlacklist maintains a dynamic, time-based blacklist of IPs that
// have been flagged by DDoS detectors. It supports:
//   - Configurable TTL per entry
//   - Automatic cleanup of expired entries
//   - Persistent storage to disk (JSON)
//   - Hit counting (IP readded = higher severity)
type AutoBlacklist struct {
	mu       sync.RWMutex
	entries  map[string]*BlacklistEntry
	ttl      time.Duration
	dbPath   string
	stopCh   chan struct{}
}

// NewAutoBlacklist creates a blacklist with the given TTL and optional
// persistent storage path. Pass empty string for in-memory only.
func NewAutoBlacklist(ttl time.Duration, dbPath string) *AutoBlacklist {
	if ttl <= 0 {
		ttl = DefaultBlacklistTTL
	}
	b := &AutoBlacklist{
		entries: make(map[string]*BlacklistEntry),
		ttl:     ttl,
		dbPath:  dbPath,
		stopCh:  make(chan struct{}),
	}

	// Load persisted state
	if dbPath != "" {
		b.load()
	}

	// Start periodic cleanup
	go b.cleanupLoop(DefaultCleanupInterval)

	return b
}

// Block adds or updates a blacklist entry for the given IP.
func (b *AutoBlacklist) Block(ip, reason string) {
	b.mu.Lock()
	defer b.mu.Unlock()

	existing, ok := b.entries[ip]
	if ok {
		existing.HitCount++
		// Extend expiry proportional to hit count (but cap at 24h)
		extendedTTL := b.ttl * time.Duration(1+existing.HitCount/2)
		if extendedTTL > 24*time.Hour {
			extendedTTL = 24 * time.Hour
		}
		existing.ExpiresAt = time.Now().Add(extendedTTL)
		existing.Reason = reason
	} else {
		b.entries[ip] = &BlacklistEntry{
			IP:        ip,
			Reason:    reason,
			BlockedAt: time.Now(),
			ExpiresAt: time.Now().Add(b.ttl),
			HitCount:  1,
		}
	}

	b.persist()
}

// IsBlocked returns true if the given IP is currently blacklisted.
func (b *AutoBlacklist) IsBlocked(ip string) bool {
	b.mu.RLock()
	entry, ok := b.entries[ip]
	b.mu.RUnlock()

	if !ok {
		return false
	}
	if entry.IsExpired() {
		b.mu.Lock()
		delete(b.entries, ip)
		b.persist()
		b.mu.Unlock()
		return false
	}
	return true
}

// Unblock removes an IP from the blacklist.
func (b *AutoBlacklist) Unblock(ip string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.entries, ip)
	b.persist()
}

// List returns all currently active blacklist entries sorted by blocked time.
func (b *AutoBlacklist) List() []BlacklistEntry {
	b.mu.RLock()
	defer b.mu.RUnlock()

	now := time.Now()
	result := make([]BlacklistEntry, 0, len(b.entries))
	for _, entry := range b.entries {
		if now.Before(entry.ExpiresAt) {
			result = append(result, *entry)
		}
	}

	sort.Slice(result, func(i, j int) bool {
		return result[i].BlockedAt.Before(result[j].BlockedAt)
	})
	return result
}

// Len returns the number of currently active blacklist entries.
func (b *AutoBlacklist) Len() int {
	b.mu.RLock()
	defer b.mu.RUnlock()

	now := time.Now()
	count := 0
	for _, entry := range b.entries {
		if now.Before(entry.ExpiresAt) {
			count++
		}
	}
	return count
}

// Stop terminates the cleanup loop.
func (b *AutoBlacklist) Stop() {
	close(b.stopCh)
	b.persist()
}

// ── Internal ────────────────────────────────────────────────────────────────

func (b *AutoBlacklist) cleanupLoop(interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			b.purgeExpired()
		case <-b.stopCh:
			return
		}
	}
}

func (b *AutoBlacklist) purgeExpired() {
	b.mu.Lock()
	defer b.mu.Unlock()

	now := time.Now()
	for ip, entry := range b.entries {
		if now.After(entry.ExpiresAt) {
			delete(b.entries, ip)
		}
	}
	b.persist()
}

func (b *AutoBlacklist) persist() {
	if b.dbPath == "" {
		return
	}

	dir := filepath.Dir(b.dbPath)
	if err := os.MkdirAll(dir, 0755); err != nil {
		slog.Warn("[ddos] blacklist mkdir error", "err", err)
		return
	}

	entries := make([]BlacklistEntry, 0, len(b.entries))
	for _, entry := range b.entries {
		entries = append(entries, *entry)
	}

	data, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		slog.Warn("[ddos] blacklist marshal error", "err", err)
		return
	}

	if err := os.WriteFile(b.dbPath, data, 0644); err != nil {
		slog.Warn("[ddos] blacklist write error", "err", err)
	}
}

func (b *AutoBlacklist) load() {
	data, err := os.ReadFile(b.dbPath)
	if err != nil {
		if !os.IsNotExist(err) {
			slog.Warn("[ddos] blacklist load error", "err", err)
		}
		return
	}

	var entries []BlacklistEntry
	if err := json.Unmarshal(data, &entries); err != nil {
		slog.Warn("[ddos] blacklist parse error", "err", err)
		return
	}

	now := time.Now()
	for i := range entries {
		if now.Before(entries[i].ExpiresAt) {
			b.entries[entries[i].IP] = &entries[i]
		}
	}
}

// ── Mitigation Action ───────────────────────────────────────────────────────

// Action represents what mitigation action was taken for a request.
type Action int

const (
	ActionAllow Action = iota
	ActionBlock
	ActionChallenge
	ActionRateLimit
)

func (a Action) String() string {
	switch a {
	case ActionAllow:
		return "allow"
	case ActionBlock:
		return "block"
	case ActionChallenge:
		return "challenge"
	case ActionRateLimit:
		return "rate_limit"
	default:
		return "unknown"
	}
}

// MitigationResult is returned after evaluating a request against all
// DDoS protection layers.
type MitigationResult struct {
	Action      Action `json:"action"`
	Reason      string `json:"reason"`
	BlacklistID string `json:"blacklist_id,omitempty"`
}

// ── Rate Limiter (Token Bucket) ─────────────────────────────────────────────

// TokenBucket implements a per-IP token bucket rate limiter used by
// the Web Hosting Runtime to smooth traffic from individual clients.
type TokenBucket struct {
	mu       sync.Mutex
	buckets  map[string]*tokenState
	rate     float64 // tokens per second
	burst    int     // max burst size
}

type tokenState struct {
	tokens    float64
	lastRefill time.Time
}

// NewTokenBucket creates a rate limiter with the given rate (tokens/sec)
// and burst capacity.
func NewTokenBucket(rate float64, burst int) *TokenBucket {
	if rate <= 0 {
		rate = 100
	}
	if burst <= 0 {
		burst = 200
	}
	return &TokenBucket{
		buckets: make(map[string]*tokenState),
		rate:    rate,
		burst:   burst,
	}
}

// Allow checks if the given key (IP or user ID) is allowed to proceed.
func (tb *TokenBucket) Allow(key string) bool {
	tb.mu.Lock()
	defer tb.mu.Unlock()

	now := time.Now()
	s, ok := tb.buckets[key]
	if !ok {
		s = &tokenState{
			tokens:    float64(tb.burst),
			lastRefill: now,
		}
		tb.buckets[key] = s
	}

	// Refill tokens based on elapsed time
	elapsed := now.Sub(s.lastRefill).Seconds()
	s.tokens = s.tokens + elapsed*tb.rate
	if s.tokens > float64(tb.burst) {
		s.tokens = float64(tb.burst)
	}
	s.lastRefill = now

	if s.tokens >= 1.0 {
		s.tokens--
		return true
	}
	return false
}

// Reset clears the rate limiter state for the given key.
func (tb *TokenBucket) Reset(key string) {
	tb.mu.Lock()
	defer tb.mu.Unlock()
	delete(tb.buckets, key)
}

// ── Interface for HTTP Middleware ───────────────────────────────────────────

// RateLimiter is the interface the server middleware uses for rate limiting.
type RateLimiter interface {
	Allow(key string) bool
}
