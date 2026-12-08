// Package ddos provides real-time DDoS detection and mitigation for the
// Web Hosting Runtime. It monitors traffic patterns per source IP,
// detects volumetric and protocol attacks, and feeds the auto-blacklist.
//
// Architecture:
//
//	Detector (per-IP traffic monitoring)
//	   ├── SYN flood detector
//	   ├── Volume anomaly detector (EWMA + 3σ threshold)
//	   ├── Request rate tracker
//	   └── Connection table
//
//	Mitigator (enforcement)
//	   ├── Connection limiter (per-IP cap)
//	   ├── Auto-blacklist (dynamic + persistent)
//	   ├── Rate limiter (token bucket, per-IP)
//	   └── Challenge gate (PoW for suspicious IPs)
//
//	Engine (top-level)
//	   ├── Wires detector → mitigator
//	   ├── Periodic blacklist cleanup
//	   └── Prometheus metrics
package ddos

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"math"
	"net"
	"sync"
	"time"
)

// ── Detection Thresholds ────────────────────────────────────────────────────

const (
	// DefaultSYNFloodThreshold is the max SYN/sec per IP before flagging.
	DefaultSYNFloodThreshold = 100.0 // 100 SYN/s

	// DefaultVolumeAnomalySigma is the number of standard deviations above the
	// EWMA baseline that triggers a volume anomaly.
	DefaultVolumeAnomalySigma = 3.0

	// DefaultConnectionCap is the max concurrent connections from one IP.
	DefaultConnectionCap = 64

	// DefaultBlacklistTTL is how long an IP stays on the auto-blacklist.
	DefaultBlacklistTTL = 15 * time.Minute

	// DefaultCleanupInterval is how often expired blacklist entries are purged.
	DefaultCleanupInterval = 5 * time.Minute

	// MaxChallengeNonce is the upper bound for PoW challenge.
	MaxChallengeNonce = 1 << 24
)

// ── SYN Flood Detector ──────────────────────────────────────────────────────

// SYNFloodDetector tracks incoming SYN packet rates per source IP and flags
// IPs that exceed the configured threshold.
type SYNFloodDetector struct {
	mu        sync.Mutex
	threshold float64
	counters  map[string]*synCounter
}

type synCounter struct {
	count     float64
	lastReset time.Time
}

// NewSYNFloodDetector creates a detector with the given SYN/sec threshold.
func NewSYNFloodDetector(threshold float64) *SYNFloodDetector {
	if threshold <= 0 {
		threshold = DefaultSYNFloodThreshold
	}
	return &SYNFloodDetector{
		threshold: threshold,
		counters:  make(map[string]*synCounter),
	}
}

// RecordSYN records an incoming SYN packet from the given IP. Returns true
// if the IP is now in a SYN flood state.
func (d *SYNFloodDetector) RecordSYN(ip string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()

	now := time.Now()
	c, ok := d.counters[ip]
	if !ok {
		c = &synCounter{lastReset: now}
		d.counters[ip] = c
	}

	// Reset counter every second
	if now.Sub(c.lastReset) >= time.Second {
		c.count = 0
		c.lastReset = now
	}

	c.count++

	// Scale by precision: allow burst but flag sustained high rate
	return c.count > d.threshold
}

// Reset clears counters for the given IP.
func (d *SYNFloodDetector) Reset(ip string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.counters, ip)
}

// ── Volume Anomaly Detector ────────────────────────────────────────────────

// VolumeAnomalyDetector uses an EWMA (exponentially weighted moving average)
// plus a 3-sigma band to detect sudden traffic spikes or drops.
type VolumeAnomalyDetector struct {
	mu    sync.Mutex
	ewma  map[string]*volumeState
	sigma float64
	alpha float64 // EWMA smoothing factor
}

type volumeState struct {
	mean     float64
	variance float64
	count    int
	last     time.Time
}

// NewVolumeAnomalyDetector creates a detector with the given sigma threshold
// and EWMA alpha. Default sigma=3, alpha=0.3 (weights recent 3-4 samples).
func NewVolumeAnomalyDetector(sigma, alpha float64) *VolumeAnomalyDetector {
	if sigma <= 0 {
		sigma = DefaultVolumeAnomalySigma
	}
	if alpha <= 0 || alpha >= 1 {
		alpha = 0.3
	}
	return &VolumeAnomalyDetector{
		ewma:  make(map[string]*volumeState),
		sigma: sigma,
		alpha: alpha,
	}
}

// RecordObservation feeds a new traffic volume sample for the given IP.
// Returns (isAnomaly, deviation) where deviation > sigma means anomaly.
func (d *VolumeAnomalyDetector) RecordObservation(ip string, volume float64) (bool, float64) {
	d.mu.Lock()
	defer d.mu.Unlock()

	s, ok := d.ewma[ip]
	if !ok {
		s = &volumeState{
			mean:     volume,
			variance: 1.0,
			count:    1,
			last:     time.Now(),
		}
		d.ewma[ip] = s
		return false, 0
	}

	// Compute deviation using PRE-update statistics so the anomaly
	// reflects the established baseline, not the one that already
	// absorbed this observation.
	s.count++
	diff := volume - s.mean

	oldStddev := math.Sqrt(s.variance)
	if oldStddev < 0.001 {
		oldStddev = 0.001
	}
	deviation := math.Max(diff, 0) / oldStddev

	// Update EWMA mean and variance AFTER computing deviation
	s.mean += d.alpha * diff
	s.variance = (1-d.alpha)*s.variance + d.alpha*diff*diff
	s.last = time.Now()

	return deviation > d.sigma, deviation
}

// Reset clears the volume state for the given IP.
func (d *VolumeAnomalyDetector) Reset(ip string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.ewma, ip)
}

// ── Request Rate Tracker ────────────────────────────────────────────────────

// RequestRateTracker monitors req/s per IP and flags clients exceeding
// a configurable rate limit.
type RequestRateTracker struct {
	mu      sync.Mutex
	buckets map[string]*rateBucket
	maxRate float64
}

type rateBucket struct {
	count       float64
	windowStart time.Time
}

// NewRequestRateTracker creates a tracker with the given max requests/sec.
func NewRequestRateTracker(maxRate float64) *RequestRateTracker {
	if maxRate <= 0 {
		maxRate = 1000.0 // default 1000 req/s
	}
	return &RequestRateTracker{
		buckets: make(map[string]*rateBucket),
		maxRate: maxRate,
	}
}

// RecordRequest increments the counter for the given IP. Returns
// (allowed, currentRate). If currentRate > maxRate, the request should be
// rate-limited.
func (t *RequestRateTracker) RecordRequest(ip string) (bool, float64) {
	t.mu.Lock()
	defer t.mu.Unlock()

	now := time.Now()
	b, ok := t.buckets[ip]
	if !ok {
		b = &rateBucket{windowStart: now}
		t.buckets[ip] = b
	}

	// Slide window: if more than 1 second has passed, reset
	if now.Sub(b.windowStart) >= time.Second {
		b.count = 0
		b.windowStart = now
	}

	b.count++
	return b.count <= t.maxRate, b.count
}

// CurrentRate returns the current req/s rate for the given IP.
func (t *RequestRateTracker) CurrentRate(ip string) float64 {
	t.mu.Lock()
	defer t.mu.Unlock()

	b, ok := t.buckets[ip]
	if !ok {
		return 0
	}
	return b.count
}

// ── Connection Table ───────────────────────────────────────────────────────

// ConnectionTable tracks concurrent connections per source IP and enforces
// a per-IP cap.
type ConnectionTable struct {
	mu     sync.Mutex
	conns  map[string]int64
	legacy map[string]int64
	cap    int
}

// ConnectionLease owns one admitted slot. Copies share the same release guard.
// A nil or zero lease owns nothing and is safe to release.
type ConnectionLease struct {
	once  *sync.Once
	table *ConnectionTable
	ip    string
}

// Release returns this lease's slot exactly once, including concurrent calls.
func (l *ConnectionLease) Release() {
	if l == nil || l.once == nil || l.table == nil {
		return
	}
	l.once.Do(func() {
		l.table.mu.Lock()
		defer l.table.mu.Unlock()
		if l.table.conns[l.ip] > 1 {
			l.table.conns[l.ip]--
		} else {
			delete(l.table.conns, l.ip)
		}
	})
}

// NewConnectionTable creates a table with the given per-IP connection cap.
func NewConnectionTable(cap int) *ConnectionTable {
	if cap <= 0 {
		cap = DefaultConnectionCap
	}
	return &ConnectionTable{
		conns:  make(map[string]int64),
		legacy: make(map[string]int64),
		cap:    cap,
	}
}

// Acquire returns ownership of one slot, or nil when the cap is reached.
// Only the returned lease can release an acquired slot.
func (t *ConnectionTable) Acquire(ip string) *ConnectionLease {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.conns[ip] >= int64(t.cap) {
		return nil
	}
	t.conns[ip]++
	return &ConnectionLease{once: &sync.Once{}, table: t, ip: ip}
}

// Connect increments the connection counter for the given IP. Returns true
// if the connection is allowed (under cap). Prefer Acquire for owned slots.
func (t *ConnectionTable) Connect(ip string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.conns[ip] >= int64(t.cap) {
		return false
	}
	t.conns[ip]++
	t.legacy[ip]++
	return true
}

// Disconnect releases a legacy Connect slot. It cannot release a lease.
func (t *ConnectionTable) Disconnect(ip string) {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.legacy[ip] > 0 {
		t.legacy[ip]--
		if t.legacy[ip] == 0 {
			delete(t.legacy, ip)
		}
		t.conns[ip]--
		if t.conns[ip] == 0 {
			delete(t.conns, ip)
		}
	}
}

// ActiveConns returns how many connections are active from the given IP.
func (t *ConnectionTable) ActiveConns(ip string) int64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.conns[ip]
}

// ── Connection Tracker Interface ───────────────────────────────────────────

// ConnectionTracker is the interface the HTTP middleware needs to track
// connections per remote address.
type ConnectionTracker interface {
	Connect(addr string) bool
	Disconnect(addr string)
}

// ── Challenge Gate (Proof-of-Work) ─────────────────────────────────────────

// Challenge represents a proof-of-work challenge for suspicious clients.
type Challenge struct {
	Prefix     string // hex prefix the solution must hash to
	Difficulty int    // number of leading zero bits
	CreatedAt  time.Time
	ExpiresAt  time.Time
}

// ChallengeGate issues and verifies proof-of-work challenges to rate-limit
// suspicious clients without blocking legitimate users behind CAPTCHA.
type ChallengeGate struct {
	mu         sync.Mutex
	challenges map[string]*Challenge
	difficulty int
	ttl        time.Duration
}

// NewChallengeGate creates a PoW challenge gate.
func NewChallengeGate(difficulty int, ttl time.Duration) *ChallengeGate {
	if difficulty <= 0 {
		difficulty = 16 // ~65K hashes on average
	}
	if ttl <= 0 {
		ttl = 60 * time.Second
	}
	return &ChallengeGate{
		challenges: make(map[string]*Challenge),
		difficulty: difficulty,
		ttl:        ttl,
	}
}

// IssueChallenge creates a new PoW challenge for the given IP.
func (g *ChallengeGate) IssueChallenge(ip string) *Challenge {
	g.mu.Lock()
	defer g.mu.Unlock()

	prefix := make([]byte, 8)
	if _, err := rand.Read(prefix); err != nil {
		// Fallback to timestamp-based prefix
		t := time.Now().UnixNano()
		prefix = []byte(hex.EncodeToString([]byte{byte(t), byte(t >> 8), byte(t >> 16), byte(t >> 24)}))
	}

	ch := &Challenge{
		Prefix:     hex.EncodeToString(prefix),
		Difficulty: g.difficulty,
		CreatedAt:  time.Now(),
		ExpiresAt:  time.Now().Add(g.ttl),
	}
	// Truncate prefix to reasonable length for client hashing
	if len(ch.Prefix) > 16 {
		ch.Prefix = ch.Prefix[:16]
	}
	g.challenges[ip] = ch
	return ch
}

// VerifyChallenge checks if the client's solution is correct.
// The client must find a nonce N such that:
//
//	SHA256(prefix + N) starts with 'difficulty' zero bits.
func (g *ChallengeGate) VerifyChallenge(ip, nonceHex string) bool {
	g.mu.Lock()
	ch, ok := g.challenges[ip]
	if !ok || time.Now().After(ch.ExpiresAt) {
		g.mu.Unlock()
		return false
	}
	delete(g.challenges, ip)
	g.mu.Unlock()

	// Verify the PoW: SHA256(prefix + nonceHex) must have at least
	// difficulty leading zero bits.
	data := ch.Prefix + nonceHex
	hash := sha256.Sum256([]byte(data))

	// Count leading zero bits in the hash
	zeroBits := 0
	for _, b := range hash {
		if b == 0 {
			zeroBits += 8
			continue
		}
		// Count leading zero bits in this byte
		for i := 7; i >= 0; i-- {
			if b&(1<<uint(i)) == 0 {
				zeroBits++
			} else {
				break
			}
		}
		break
	}

	return zeroBits >= ch.Difficulty
}

// ── Traffic Profile ─────────────────────────────────────────────────────────

// TrafficProfile summarizes observed traffic for a single IP.
type TrafficProfile struct {
	IP              string
	SynRate         float64
	RequestRate     float64
	ConnectionCount int64
	VolumeAnomaly   float64 // standard deviations from baseline
	IsBlacklisted   bool
	IsChallenged    bool
	LastSeen        time.Time
	FirstSeen       time.Time
	BlockedRequests int64
}

// DetectorSnapshot holds the aggregate state for all tracked IPs.
type DetectorSnapshot struct {
	TotalTrackedIPs int
	Profiles        []TrafficProfile
	ActiveBlacklist int
}

// ── IP Extraction Utility ───────────────────────────────────────────────────

// ExtractIP extracts the IP address from a remote address string (host:port).
func ExtractIP(remoteAddr string) string {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		// If there's no port, treat the whole string as an IP
		return remoteAddr
	}
	return host
}
