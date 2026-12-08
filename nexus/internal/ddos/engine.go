package ddos

import (
	"github.com/omega-vps/nexus/internal/mlbridge"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"
)

// ── Metrics ─────────────────────────────────────────────────────────────────

// Metrics holds runtime counters for the DDoS protection engine.
type Metrics struct {
	TotalRequests   int64
	BlockedRequests int64
	ChallengedIPs   int64
	RateLimited     int64
	SYNFloods       int64
	Anomalies       int64
	ActiveBlacklist int64
}

// ── Middleware State ────────────────────────────────────────────────────────

// MiddlewareState is the per-request evaluation result used by HTTP middleware
// to decide whether to allow, challenge, rate-limit, or block a request.
type MiddlewareState struct {
	mu sync.RWMutex

	// Detectors
	synFlood   *SYNFloodDetector
	volume     *VolumeAnomalyDetector
	reqTracker *RequestRateTracker
	connTable  *ConnectionTable

	// Mitigators
	blacklist     *AutoBlacklist
	rateLimiter   *TokenBucket
	challengeGate *ChallengeGate

	// State
	metrics   Metrics
	isRunning bool
	stopCh    chan struct{}
	mlClient  *mlbridge.Client
}

// NewMiddlewareState creates a fully wired DDoS protection state.
func NewMiddlewareState(cfg *Config) *MiddlewareState {
	if cfg == nil {
		cfg = DefaultConfig()
	}

	s := &MiddlewareState{
		synFlood:      NewSYNFloodDetector(cfg.SYNFloodThreshold),
		volume:        NewVolumeAnomalyDetector(cfg.VolumeAnomalySigma, 0.3),
		reqTracker:    NewRequestRateTracker(cfg.MaxRequestRate),
		connTable:     NewConnectionTable(cfg.MaxConnectionsPerIP),
		blacklist:     NewAutoBlacklist(cfg.BlacklistTTL, cfg.BlacklistPath),
		rateLimiter:   NewTokenBucket(cfg.RateLimitRate, cfg.RateLimitBurst),
		challengeGate: NewChallengeGate(cfg.ChallengeDifficulty, cfg.ChallengeTTL),
		stopCh:        make(chan struct{}),
	}

	return s
}

// Start begins periodic anomaly detection cycles.
func (s *MiddlewareState) Start() {
	s.mu.Lock()
	if s.isRunning {
		s.mu.Unlock()
		return
	}
	s.isRunning = true
	s.mu.Unlock()

	slog.Info("[ddos] DDoS protection engine started")

	// Periodic metrics update
	go func() {
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				s.refreshMetrics()
			case <-s.stopCh:
				return
			}
		}
	}()
}

// Stop shuts down the engine.
func (s *MiddlewareState) Stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.isRunning {
		return
	}
	s.isRunning = false
	close(s.stopCh)
	s.blacklist.Stop()
	slog.Info("[ddos] DDoS protection engine stopped")
}

// EvaluateRequest checks an incoming request against all DDoS protection
// layers without retaining a concurrent-request slot. HTTP handlers must use
// BeginRequest and release the returned lease when their work finishes.
func (s *MiddlewareState) EvaluateRequest(ip string) MitigationResult {
	result, lease := s.BeginRequest(ip)
	lease.Release()
	return result
}

// BeginRequest evaluates a request and returns its owned slot when allowed.
// Rejected requests return no lease and retain no slot of their own.
func (s *MiddlewareState) BeginRequest(ip string) (MitigationResult, *ConnectionLease) {
	atomic.AddInt64(&s.metrics.TotalRequests, 1)

	// 1. Check blacklist first (fast path)
	if s.blacklist.IsBlocked(ip) {
		atomic.AddInt64(&s.metrics.BlockedRequests, 1)
		atomic.AddInt64(&s.metrics.ActiveBlacklist, int64(s.blacklist.Len()))
		return MitigationResult{
			Action: ActionBlock,
			Reason: "IP is blacklisted",
		}, nil
	}

	// 2. Check connection cap
	lease := s.connTable.Acquire(ip)
	if lease == nil {
		atomic.AddInt64(&s.metrics.BlockedRequests, 1)
		return MitigationResult{
			Action: ActionBlock,
			Reason: "Connection limit exceeded",
		}, nil
	}

	// 3. Check request rate
	if allowed, rate := s.reqTracker.RecordRequest(ip); !allowed {
		atomic.AddInt64(&s.metrics.RateLimited, 1)
		_ = rate
		lease.Release()
		return MitigationResult{
			Action: ActionRateLimit,
			Reason: "Request rate exceeded",
		}, nil
	}

	// 4. Check rate limiter (token bucket)
	if !s.rateLimiter.Allow(ip) {
		atomic.AddInt64(&s.metrics.RateLimited, 1)
		lease.Release()
		return MitigationResult{
			Action: ActionRateLimit,
			Reason: "Token bucket exhausted",
		}, nil
	}

	// 5. Check SYN flood state (if caller reports SYN packets)
	// This is checked separately via RecordSYN call from transport layer

	return MitigationResult{
		Action: ActionAllow,
		Reason: "OK",
	}, lease
}

// RecordSYN reports a SYN packet from the given IP. Returns the mitigation
// action if the IP exceeds the SYN flood threshold.
func (s *MiddlewareState) RecordSYN(ip string) MitigationResult {
	if s.synFlood.RecordSYN(ip) {
		atomic.AddInt64(&s.metrics.SYNFloods, 1)
		s.blacklist.Block(ip, "SYN flood detected")
		atomic.AddInt64(&s.metrics.ActiveBlacklist, int64(s.blacklist.Len()))
		return MitigationResult{
			Action: ActionBlock,
			Reason: "SYN flood detected",
		}
	}
	return MitigationResult{
		Action: ActionAllow,
		Reason: "SYN rate under threshold",
	}
}

// RecordTrafficVolume feeds bandwidth data for anomaly detection.
func (s *MiddlewareState) RecordTrafficVolume(ip string, bytes float64) {
	anomaly, dev := s.volume.RecordObservation(ip, bytes)
	if anomaly {
		atomic.AddInt64(&s.metrics.Anomalies, 1)
		slog.Warn("[ddos] Volume anomaly detected", "ip", ip, "sigma", dev)

		// If deviation is extreme (>10σ), auto-blacklist
		if dev > 10.0 {
			s.blacklist.Block(ip, "extreme volume anomaly")
			atomic.AddInt64(&s.metrics.ActiveBlacklist, int64(s.blacklist.Len()))
		}
	}
}

// IssueChallenge creates a PoW challenge for a suspicious IP.
func (s *MiddlewareState) IssueChallenge(ip string) *Challenge {
	atomic.AddInt64(&s.metrics.ChallengedIPs, 1)
	return s.challengeGate.IssueChallenge(ip)
}

// VerifyChallenge checks a PoW solution from a client.
func (s *MiddlewareState) VerifyChallenge(ip, nonce string) bool {
	return s.challengeGate.VerifyChallenge(ip, nonce)
}

// Disconnect releases a legacy Connect slot, never a BeginRequest lease.
func (s *MiddlewareState) Disconnect(ip string) {
	s.connTable.Disconnect(ip)
}

// Metrics returns a snapshot of the DDoS engine metrics.
func (s *MiddlewareState) Metrics() Metrics {
	m := Metrics{
		TotalRequests:   atomic.LoadInt64(&s.metrics.TotalRequests),
		BlockedRequests: atomic.LoadInt64(&s.metrics.BlockedRequests),
		ChallengedIPs:   atomic.LoadInt64(&s.metrics.ChallengedIPs),
		RateLimited:     atomic.LoadInt64(&s.metrics.RateLimited),
		SYNFloods:       atomic.LoadInt64(&s.metrics.SYNFloods),
		Anomalies:       atomic.LoadInt64(&s.metrics.Anomalies),
		ActiveBlacklist: int64(s.blacklist.Len()),
	}
	return m
}

func (s *MiddlewareState) refreshMetrics() {
	atomic.StoreInt64(&s.metrics.ActiveBlacklist, int64(s.blacklist.Len()))
}

// ── Config ──────────────────────────────────────────────────────────────────

// Config holds all DDoS protection configuration parameters.
type Config struct {
	// SYN flood detection
	SYNFloodThreshold float64 `json:"syn_flood_threshold"`

	// Volume anomaly detection
	VolumeAnomalySigma float64 `json:"volume_anomaly_sigma"`

	// Request rate tracking
	MaxRequestRate float64 `json:"max_request_rate"`

	// Connection limiting
	MaxConnectionsPerIP int `json:"max_connections_per_ip"`

	// Rate limiter (token bucket)
	RateLimitRate  float64 `json:"rate_limit_rate"`
	RateLimitBurst int     `json:"rate_limit_burst"`

	// Blacklist
	BlacklistTTL  time.Duration `json:"blacklist_ttl"`
	BlacklistPath string        `json:"blacklist_path"`

	// Challenge gate
	ChallengeDifficulty int           `json:"challenge_difficulty"`
	ChallengeTTL        time.Duration `json:"challenge_ttl"`
}

// DefaultConfig returns sensible defaults for the DDoS engine.
func DefaultConfig() *Config {
	return &Config{
		SYNFloodThreshold:   100.0,
		VolumeAnomalySigma:  3.0,
		MaxRequestRate:      1000.0,
		MaxConnectionsPerIP: 64,
		RateLimitRate:       100.0,
		RateLimitBurst:      200,
		BlacklistTTL:        15 * time.Minute,
		BlacklistPath:       "",
		ChallengeDifficulty: 16,
		ChallengeTTL:        60 * time.Second,
	}
}
