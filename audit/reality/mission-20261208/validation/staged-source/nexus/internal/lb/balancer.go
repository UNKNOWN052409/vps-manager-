// Package lb provides a built-in load balancer that distributes incoming
// traffic across VPS backends based on real-time health scores.
//
// The Nexus tracks every Sentry's CPU, RAM, and load via heartbeats.
// This balancer uses that data to route each request to the healthiest backend,
// ensuring no single VPS gets overloaded while others sit idle.
package lb

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/omega-vps/nexus/internal/mlbridge"

	"github.com/omega-vps/nexus/internal/fleet"
)

// Context key for storing the selected backend in the request context.
type lbContextKey string

const (
	lbBackendKey        lbContextKey = "lb_backend"
	lbDecrementSentinel lbContextKey = "lb_decrement"
	lbRejectReason      lbContextKey = "lb_reject_reason"

	// Default DDoS protection limits
	defaultMaxActiveConns  = 50
	defaultRateLimit       = 100.0 // req/s
	defaultRateBurst       = 20
	defaultCircuitFaults   = 10 // faults before circuit opens
	defaultCircuitWindow   = 30 * time.Second
	defaultCircuitCooldown = 60 * time.Second
	defaultBackendTimeout  = 30 * time.Second
)

// Backend represents a VPS node running real services.
// circuitState tracks per-backend circuit breaker state.
type circuitState int

const (
	circuitClosed   circuitState = iota // normal operation
	circuitOpen                         // fast-failing
	circuitHalfOpen                     // probing after cooldown
)

// Backend represents a VPS node running real services.
type Backend struct {
	NodeID  string
	Address string // "vps-01.internal:8080"
	Service string // "web", "api", etc.

	CPUUsage        float64 // 0-100
	RAMUsagePercent float64 // 0-100
	Load1           float64
	ActiveConns     int64
	LastSeen        time.Time
	Healthy         bool
	OfferingType    string // "full", "cpu", "gpu", "bandwidth", "storage"
	GPUCapable      bool   // has GPU offering
	BandwidthGB     uint64 // BW offering in GB/mo

	// DeployWeight is the deployment traffic fraction (0.0-1.0) used by
	// blue/green shifts; 0 drains the backend, 1 serves full traffic.
	DeployWeight float64

	// DDoS protection (configurable)
	MaxActiveConns  int           // 0 = default (50)
	RateLimit       float64       // req/s; 0 = default (100)
	RateBurst       int           // 0 = default (20)
	CircuitFaults   int           // faults before circuit opens; 0 = default (10)
	CircuitWindow   time.Duration // sliding window for fault counting; 0 = default (30s)
	CircuitCooldown time.Duration // how long circuit stays open; 0 = default (60s)
	BackendTimeout  time.Duration // per-request timeout; 0 = default (30s)

	// circuit breaker state (internal)
	faults          []time.Time // sliding window fault timestamps
	circuitState    circuitState
	circuitOpenedAt time.Time

	// rate limiter state (internal)
	rlTokens float64
	rlLast   time.Time
	rlMu     sync.Mutex

	mu sync.RWMutex
}

// Score computes a load score for this backend. Lower = better (less loaded).
// Weights: CPU 40%, RAM 30%, active connections 20%, load avg 10%.
func (b *Backend) defaults() {
	b.DeployWeight = 1.0

	if b.MaxActiveConns <= 0 {
		b.MaxActiveConns = defaultMaxActiveConns
	}
	if b.RateLimit <= 0 {
		b.RateLimit = defaultRateLimit
	}
	if b.RateBurst <= 0 {
		b.RateBurst = defaultRateBurst
	}
	if b.CircuitFaults <= 0 {
		b.CircuitFaults = defaultCircuitFaults
	}
	if b.CircuitWindow <= 0 {
		b.CircuitWindow = defaultCircuitWindow
	}
	if b.CircuitCooldown <= 0 {
		b.CircuitCooldown = defaultCircuitCooldown
	}
	if b.BackendTimeout <= 0 {
		b.BackendTimeout = defaultBackendTimeout
	}
}

// rlAllow implements per-backend token bucket rate limiting.
func (b *Backend) rlAllow() bool {
	b.rlMu.Lock()
	defer b.rlMu.Unlock()

	now := time.Now()
	if b.rlLast.IsZero() {
		b.rlTokens = float64(b.RateBurst)
		b.rlLast = now
	}

	elapsed := now.Sub(b.rlLast).Seconds()
	b.rlTokens += elapsed * b.RateLimit
	if b.rlTokens > float64(b.RateBurst) {
		b.rlTokens = float64(b.RateBurst)
	}
	b.rlLast = now

	if b.rlTokens >= 1 {
		b.rlTokens--
		return true
	}
	return false
}

// circuitAllow returns true if the circuit breaker permits the request.
func (b *Backend) circuitAllow() bool {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.circuitAllowLocked()
}

// circuitAllowLocked requires b.mu to be held for reading or writing.
func (b *Backend) circuitAllowLocked() bool {
	switch b.circuitState {
	case circuitClosed:
		return true
	case circuitOpen:
		// Check if cooldown has elapsed to allow half-open probe
		if time.Since(b.circuitOpenedAt) >= b.CircuitCooldown {
			return true // half-open probe
		}
		return false
	case circuitHalfOpen:
		return true
	default:
		return true
	}
}

// recordFault records a backend failure for the circuit breaker.
func (b *Backend) recordFault() {
	b.mu.Lock()
	defer b.mu.Unlock()

	now := time.Now()
	// Prune faults outside the window
	cutoff := now.Add(-b.CircuitWindow)
	filtered := b.faults[:0]
	for _, t := range b.faults {
		if t.After(cutoff) {
			filtered = append(filtered, t)
		}
	}
	b.faults = append(filtered, now)

	// Open circuit if threshold crossed
	if len(b.faults) >= b.CircuitFaults && b.circuitState == circuitClosed {
		b.circuitState = circuitOpen
		b.circuitOpenedAt = now
		slog.Warn("[LB] Circuit OPEN", "backend", b.NodeID, "service", b.Service, "faults", len(b.faults), "window_seconds", b.CircuitWindow.Seconds())
	}
}

// canAccept checks all DDoS guards and consumes a rate token on success,
// without reserving a connection. Forwarding requests must use tryAcquire.
func (b *Backend) canAccept() (bool, string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.canAcceptLocked()
}

// tryAcquire checks admission and reserves a connection in one critical section.
func (b *Backend) tryAcquire() (bool, string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if ok, reason := b.canAcceptLocked(); !ok {
		return false, reason
	}
	b.ActiveConns++
	return true, ""
}

// canAcceptLocked requires b.mu to be held for writing. The lock order is
// b.mu then b.rlMu; do not call the locking circuitAllow wrapper here.
func (b *Backend) canAcceptLocked() (bool, string) {
	// 1. Circuit breaker — fast fail
	if !b.circuitAllowLocked() {
		return false, "circuit open"
	}

	// 2. Active connections cap
	if b.ActiveConns >= int64(b.MaxActiveConns) {
		return false, "max connections reached"
	}

	// 3. Rate limit
	if !b.rlAllow() {
		return false, "rate limit exceeded"
	}

	return true, ""
}

// Score computes a load score for this backend. Lower = better (less loaded).
// Weights: CPU 40%, RAM 30%, active connections 20%, load avg 10%.
func (b *Backend) Score() float64 {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.scoreLocked()
}

// scoreLocked requires b.mu to be held for reading or writing.
func (b *Backend) scoreLocked() float64 {
	if !b.Healthy {
		return math.MaxFloat64
	}

	cpu := b.CPUUsage                               // 0-100
	ram := b.RAMUsagePercent                        // 0-100
	conn := math.Min(float64(b.ActiveConns)*2, 100) // each conn = 2%, cap at 100
	load := math.Min(b.Load1*20, 100)               // each load point = 20%, cap at 100

	return cpu*0.40 + ram*0.30 + conn*0.20 + load*0.10
}

// ── Balancer ──

// Balancer routes incoming HTTP requests to the healthiest VPS backend.
type Balancer struct {
	backends map[string]*Backend // key: "nodeID:service"
	mu       sync.RWMutex
	proxy    *httputil.ReverseProxy

	// Per-IP rate limiter (global balancer-level DDoS protection)
	ipRL      *fleet.RateLimiter
	ipRLRate  float64
	ipRLBurst int
	mlClient  *mlbridge.Client
}

// New creates a load balancer. The proxy listens on a user-configured port.
func New() *Balancer {
	b := &Balancer{
		backends:  make(map[string]*Backend),
		ipRL:      fleet.NewRateLimiter(500.0, 100), // 500 req/s per IP, burst 100
		ipRLRate:  500.0,
		ipRLBurst: 100,
	}
	b.proxy = &httputil.ReverseProxy{
		Director: b.director,
		Transport: &http.Transport{
			MaxIdleConns:        100,
			MaxIdleConnsPerHost: 10,
			IdleConnTimeout:     90 * time.Second,
		},
		ModifyResponse: b.modifyResponse,
		ErrorHandler:   b.errorHandler,
	}
	return b
}

// SetIPRateLimit configures the per-IP rate limiter. rate = req/s, burst = max burst.
// Call before handling requests to avoid race on the underlying bucket map.
func (b *Balancer) SetIPRateLimit(rate float64, burst int) {
	b.ipRL = fleet.NewRateLimiter(rate, burst)
	b.ipRLRate = rate
	b.ipRLBurst = burst
}

// UpdateBackend registers or updates a VPS backend with live metrics.
func (b *Balancer) UpdateBackend(nodeID, address, service string, cpu, ram, load1 float64, offeringType string, gpuCapable bool, bw uint64) {
	key := nodeID + ":" + service

	b.mu.Lock()
	be, exists := b.backends[key]
	if !exists {
		be = &Backend{NodeID: nodeID, Address: address, Service: service}
		be.defaults()
		b.backends[key] = be
		slog.Info("[LB] New backend", "node", nodeID, "address", address, "service", service)
	}
	be.mu.Lock()
	be.CPUUsage = cpu
	be.RAMUsagePercent = ram
	be.Load1 = load1
	be.LastSeen = time.Now()
	be.Healthy = true
	be.OfferingType = offeringType
	be.GPUCapable = gpuCapable
	be.BandwidthGB = bw
	be.mu.Unlock()
	b.mu.Unlock()
}

// RemoveBackend removes a backend (e.g., on node shutdown or crash).
func (b *Balancer) RemoveBackend(nodeID string) {
	b.mu.Lock()
	for key, be := range b.backends {
		if be.NodeID == nodeID {
			delete(b.backends, key)
			slog.Info("[LB] Removed backend", "node", nodeID, "service", be.Service)
		}
	}
	b.mu.Unlock()
}

// SetBackendWeight sets the deployment traffic fraction for every backend
// of a node (0.0 = drained, 1.0 = full). It backs the blue/green deploy
// engine's Activate and Rollback with a real, observable effect.
func (b *Balancer) SetBackendWeight(nodeID string, weight float64) error {
	if weight < 0 || weight > 1 {
		return fmt.Errorf("lb: weight must be within [0,1], got %f", weight)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	found := false
	for key, be := range b.backends {
		if be.NodeID != nodeID {
			continue
		}
		be.mu.Lock()
		be.DeployWeight = weight
		be.mu.Unlock()
		found = true
		_ = key
	}
	if !found {
		return fmt.Errorf("lb: no backend registered for node %q", nodeID)
	}
	slog.Info("[LB] deploy weight set", "node", nodeID, "weight", weight)
	return nil
}

// MarkUnhealthy marks all backends for a node as unhealthy (but keeps them).
func (b *Balancer) MarkUnhealthy(nodeID string) {
	b.mu.Lock()
	for _, be := range b.backends {
		if be.NodeID == nodeID {
			be.mu.Lock()
			be.Healthy = false
			be.mu.Unlock()
		}
	}
	b.mu.Unlock()
}

// BestBackend returns the healthiest backend for a given service.
func (b *Balancer) BestBackend(service string) *Backend {
	return b.BestBackendWithOffering(service, "")
}

// BestBackendWithOffering returns the healthiest backend matching a required offering.
// offeringType can be "gpu", "bandwidth", "cpu", or "" for any.
func (b *Balancer) BestBackendWithOffering(service, offeringType string) *Backend {
	b.mu.RLock()
	defer b.mu.RUnlock()

	var best *Backend
	bestScore := math.MaxFloat64

	for _, be := range b.backends {
		if be.Service != service {
			continue
		}
		be.mu.RLock()
		// A backend drained by a blue/green shift (DeployWeight == 0) is
		// out of rotation even if its health metrics look perfect.
		if be.DeployWeight <= 0 {
			be.mu.RUnlock()
			continue
		}
		// Filter by offering type if specified
		if offeringType != "" {
			switch offeringType {
			case "gpu":
				if !be.GPUCapable {
					be.mu.RUnlock()
					continue
				}
			case "bandwidth", "bw":
				if be.OfferingType != "bandwidth" && be.OfferingType != "full" {
					be.mu.RUnlock()
					continue
				}
			case "cpu":
				if be.OfferingType != "cpu" && be.OfferingType != "full" {
					be.mu.RUnlock()
					continue
				}
			}
		}
		score := be.scoreLocked()
		be.mu.RUnlock()
		if score < bestScore {
			bestScore = score
			best = be
		}
	}
	return best
}

// BackendCount returns how many backends are registered for a service.
func (b *Balancer) BackendCount(service string) int {
	b.mu.RLock()
	defer b.mu.RUnlock()
	count := 0
	for _, be := range b.backends {
		if be.Service == service && be.Score() < math.MaxFloat64 {
			count++
		}
	}
	return count
}

// ServeHTTP handles an incoming request by proxying to the healthiest backend.
// Applies per-IP rate limiting before forwarding to the reverse proxy.
func (b *Balancer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Per-IP rate limit check (early rejection before backend selection)
	ip := clientIP(r)
	if !b.ipRL.Allow(ip) {
		http.Error(w, "Too Many Requests", http.StatusTooManyRequests)
		slog.Warn("[LB] Rate limited", "path", r.URL.Path, "ip", ip)
		return
	}
	// Periodic bucket cleanup delegated to StartRateLimiterReaper goroutine.
	// Inline pruning is intentionally not done here — call StartRateLimiterReaper
	// with a stop channel to run the 5-minute cleanup cycle.
	b.proxy.ServeHTTP(w, r)
}

// ── Internal ──

func (b *Balancer) director(req *http.Request) {
	// Determine service from Host header or path prefix
	service := detectService(req)

	best := b.BestBackend(service)
	if best == nil {
		slog.Warn("[LB] No healthy backend", "service", service)
		return // will 502 via errorHandler
	}

	best.mu.RLock()
	addr := best.Address
	best.mu.RUnlock()

	// Check every guard and reserve capacity before forwarding.
	if ok, reason := best.tryAcquire(); !ok {
		slog.Warn("[LB] Rejected", "path", req.URL.Path, "backend", addr, "reason", reason)
		// Use a wrapped error so errorHandler returns 503 instead of 502
		ctx := context.WithValue(req.Context(), lbRejectReason, reason)
		*req = *req.WithContext(ctx)
		return
	}

	// Share completion state across request copies and both proxy hooks.
	ctx := context.WithValue(req.Context(), lbBackendKey, best)
	ctx = context.WithValue(ctx, lbDecrementSentinel, &sync.Once{})

	*req = *req.WithContext(ctx)

	// Rewrite the request URL to the backend
	target, _ := url.Parse("http://" + addr)
	req.URL.Scheme = target.Scheme
	req.URL.Host = target.Host
	req.Host = target.Host

	best.mu.RLock()
	score, cpu, ram := best.scoreLocked(), best.CPUUsage, best.RAMUsagePercent
	best.mu.RUnlock()
	slog.Info("[LB] Route", "path", req.URL.Path, "backend", addr, "score", score, "cpu", cpu, "ram", ram)
}

// completeBackendRequest releases a reservation at most once across response and
// error callbacks, including callbacks receiving different request copies.
func completeBackendRequest(req *http.Request, complete func(*Backend)) {
	best, ok := req.Context().Value(lbBackendKey).(*Backend)
	if !ok || best == nil {
		return
	}
	if once, ok := req.Context().Value(lbDecrementSentinel).(*sync.Once); ok {
		once.Do(func() { complete(best) })
		return
	}
	// Retain support for callers supplying a backend context without director.
	if req.Context().Value(lbDecrementSentinel) != nil {
		return
	}
	complete(best)
	ctx := context.WithValue(req.Context(), lbDecrementSentinel, true)
	*req = *req.WithContext(ctx)
}

func (b *Balancer) modifyResponse(resp *http.Response) error {
	// Any backend HTTP response, including 500, completes the reservation.
	completeBackendRequest(resp.Request, func(best *Backend) {
		best.mu.Lock()
		if best.ActiveConns > 0 {
			best.ActiveConns--
		}
		// If circuit was half-open, a backend response means it's healed.
		if best.circuitState == circuitHalfOpen || best.circuitState == circuitOpen {
			best.circuitState = circuitClosed
			best.faults = nil
			slog.Info("[LB] Circuit CLOSED", "node", best.NodeID, "service", best.Service)
		}
		best.mu.Unlock()
	})
	return nil
}

func (b *Balancer) errorHandler(w http.ResponseWriter, r *http.Request, err error) {
	// Check if this was a DDoS rejection (director returned without a backend)
	if reason, ok := r.Context().Value(lbRejectReason).(string); ok && reason != "" {
		status := http.StatusServiceUnavailable
		slog.Warn("[LB] 503", "path", r.URL.Path, "reason", reason)
		if strings.HasPrefix(reason, "circuit") {
			http.Error(w, "Service temporarily unavailable", status)
		} else if reason == "rate limit exceeded" {
			http.Error(w, "Rate limit exceeded", http.StatusTooManyRequests)
		} else {
			http.Error(w, "Backend at capacity", status)
		}
		return
	}

	completeBackendRequest(r, func(best *Backend) {
		best.mu.Lock()
		if best.ActiveConns > 0 {
			best.ActiveConns--
		}
		best.mu.Unlock()
		// Record only the first terminal callback's transport failure.
		best.recordFault()
	})
	http.Error(w, "Backend unavailable: "+err.Error(), http.StatusBadGateway)
}

// detectService figures out which service the request is for.
// Default: "web". Override with X-Service header or /api/ prefix → "api".
func detectService(r *http.Request) string {
	if s := r.Header.Get("X-Service"); s != "" {
		return s
	}
	return "web"
}

// clientIP extracts the client IP from the request, respecting X-Forwarded-For.
func clientIP(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		parts := strings.Split(xff, ",")
		if ip := net.ParseIP(strings.TrimSpace(parts[0])); ip != nil {
			return ip.String()
		}
	}
	ip, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return ip
}

// stopChanAdapter wraps a <-chan struct{} to implement the Done() interface
// expected by fleet.RateLimiter.PeriodicReaper.
type stopChanAdapter <-chan struct{}

func (s stopChanAdapter) Done() <-chan struct{} { return s }

// StartRateLimiterReaper runs a background goroutine that prunes stale
// rate limiter buckets every 5 minutes. Must be called before handling requests.
func (b *Balancer) StartRateLimiterReaper(stopCh <-chan struct{}) {
	b.ipRL.PeriodicReaper(stopChanAdapter(stopCh))
}

// ── Background Health Check ──

// StartHealthCheck runs a background goroutine that marks backends
// as unhealthy if they haven't sent a heartbeat in the given timeout.
func (b *Balancer) StartHealthCheck(timeout time.Duration, stopCh <-chan struct{}) {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			now := time.Now()
			b.mu.Lock()
			for _, be := range b.backends {
				be.mu.Lock()
				if be.Healthy && now.Sub(be.LastSeen) > timeout {
					be.Healthy = false
					slog.Warn("[LB] Backend unhealthy (no heartbeat)", "node",
						be.NodeID, be.Service, timeout)
				}
				be.mu.Unlock()
			}
			b.mu.Unlock()
		case <-stopCh:
			return
		}
	}
}
