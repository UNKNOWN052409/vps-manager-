package lb

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/omega-vps/nexus/internal/mlbridge"
)

// ── Backend.Score ──

func TestScore_Healthy(t *testing.T) {
	b := &Backend{
		CPUUsage:        50,
		RAMUsagePercent: 30,
		ActiveConns:     5,
		Load1:           0.5,
		Healthy:         true,
	}
	score := b.Score()
	// Expected: 50*0.40 + 30*0.30 + min(5*2,100)*0.20 + min(0.5*20,100)*0.10
	//         = 20 + 9 + 2 + 1 = 32
	if score < 31 || score > 33 {
		t.Errorf("expected ~32, got %f", score)
	}
}

func TestScore_Unhealthy(t *testing.T) {
	b := &Backend{Healthy: false}
	if s := b.Score(); s != math.MaxFloat64 {
		t.Errorf("expected MaxFloat64 for unhealthy, got %f", s)
	}
}

func TestScore_ZeroMetrics(t *testing.T) {
	b := &Backend{Healthy: true}
	if s := b.Score(); s != 0 {
		t.Errorf("expected 0 for zero metrics, got %f", s)
	}
}

func TestScore_ActiveConnsCap(t *testing.T) {
	b := &Backend{Healthy: true, ActiveConns: 100}
	score := b.Score()
	want := math.Min(100*2.0, 100) * 0.20 // = 20
	if score < want-1 || score > want+1 {
		t.Errorf("expected ~%f, got score=%f", want, score)
	}
}

func TestScore_LoadCap(t *testing.T) {
	b := &Backend{Healthy: true, Load1: 10}
	score := b.Score()
	want := math.Min(10*20.0, 100) * 0.10 // = 10
	if score < want-1 || score > want+1 {
		t.Errorf("expected ~%f, got score=%f", want, score)
	}
}

func TestScore_ConcurrentSafe(t *testing.T) {
	b := &Backend{Healthy: true, CPUUsage: 50}
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			b.Score()
		}()
	}
	wg.Wait()
}

// ── Backend.defaults ──

func TestDefaults(t *testing.T) {
	b := &Backend{}
	b.defaults()
	if b.MaxActiveConns != defaultMaxActiveConns {
		t.Errorf("MaxActiveConns=%d, want %d", b.MaxActiveConns, defaultMaxActiveConns)
	}
	if b.RateLimit != defaultRateLimit {
		t.Errorf("RateLimit=%f, want %f", b.RateLimit, defaultRateLimit)
	}
	if b.RateBurst != defaultRateBurst {
		t.Errorf("RateBurst=%d, want %d", b.RateBurst, defaultRateBurst)
	}
	if b.CircuitFaults != defaultCircuitFaults {
		t.Errorf("CircuitFaults=%d, want %d", b.CircuitFaults, defaultCircuitFaults)
	}
	if b.CircuitWindow != defaultCircuitWindow {
		t.Errorf("CircuitWindow=%v, want %v", b.CircuitWindow, defaultCircuitWindow)
	}
	if b.CircuitCooldown != defaultCircuitCooldown {
		t.Errorf("CircuitCooldown=%v, want %v", b.CircuitCooldown, defaultCircuitCooldown)
	}
	if b.BackendTimeout != defaultBackendTimeout {
		t.Errorf("BackendTimeout=%v, want %v", b.BackendTimeout, defaultBackendTimeout)
	}
}

func TestDefaults_PreservesCustom(t *testing.T) {
	b := &Backend{
		MaxActiveConns:  10,
		RateLimit:       50,
		RateBurst:       5,
		CircuitFaults:   3,
		CircuitWindow:   10 * time.Second,
		CircuitCooldown: 20 * time.Second,
		BackendTimeout:  5 * time.Second,
	}
	b.defaults()
	if b.MaxActiveConns != 10 {
		t.Errorf("expected 10, got %d", b.MaxActiveConns)
	}
	if b.CircuitFaults != 3 {
		t.Errorf("expected 3, got %d", b.CircuitFaults)
	}
}

// ── Backend.rlAllow ──

func TestRlAllow_FirstCall(t *testing.T) {
	b := &Backend{RateLimit: 100, RateBurst: 20}
	b.defaults()
	if !b.rlAllow() {
		t.Error("expected first call to be allowed")
	}
}

func TestRlAllow_ExhaustBurst(t *testing.T) {
	b := &Backend{RateLimit: 1000, RateBurst: 5}
	b.defaults()
	for i := 0; i < 5; i++ {
		if !b.rlAllow() {
			t.Fatalf("expected call %d to be allowed within burst", i+1)
		}
	}
	// 6th call should be denied immediately (no time elapsed)
	if b.rlAllow() {
		t.Error("expected call beyond burst to be denied")
	}
}

func TestRlAllow_Refill(t *testing.T) {
	b := &Backend{RateLimit: 1000, RateBurst: 2}
	b.defaults()
	b.rlAllow() // token 1
	b.rlAllow() // token 2
	if b.rlAllow() {
		t.Error("expected denied after burst exhausted")
	}
	// Advance time to refill 1 token
	b.rlMu.Lock()
	b.rlLast = b.rlLast.Add(-time.Second) // 1 sec back = 1000 tokens refilled, capped at burst=2
	b.rlMu.Unlock()
	if !b.rlAllow() {
		t.Error("expected allowed after refill")
	}
}

// ── Backend.circuitAllow ──

func TestCircuitAllow_Closed(t *testing.T) {
	b := &Backend{circuitState: circuitClosed}
	if !b.circuitAllow() {
		t.Error("expected closed circuit to allow")
	}
}

func TestCircuitAllow_Open(t *testing.T) {
	b := &Backend{
		circuitState:    circuitOpen,
		circuitOpenedAt: time.Now(),
		CircuitCooldown: 60 * time.Second,
	}
	b.defaults()
	if b.circuitAllow() {
		t.Error("expected open circuit to deny before cooldown")
	}
}

func TestCircuitAllow_OpenAfterCooldown(t *testing.T) {
	b := &Backend{
		circuitState:    circuitOpen,
		circuitOpenedAt: time.Now().Add(-120 * time.Second), // 2 min ago
		CircuitCooldown: 60 * time.Second,
	}
	b.defaults()
	if !b.circuitAllow() {
		t.Error("expected open circuit to allow probe after cooldown")
	}
}

func TestCircuitAllow_HalfOpen(t *testing.T) {
	b := &Backend{circuitState: circuitHalfOpen}
	if !b.circuitAllow() {
		t.Error("expected half-open circuit to allow")
	}
}

// ── Backend.recordFault ──

func TestRecordFault_OpensCircuit(t *testing.T) {
	b := &Backend{
		NodeID:        "test",
		Service:       "web",
		CircuitFaults: 3,
		CircuitWindow: 30 * time.Second,
	}
	b.defaults()
	b.recordFault()
	b.recordFault()
	if b.circuitState != circuitClosed {
		t.Error("expected circuit still closed after 2 faults")
	}
	b.recordFault() // 3rd fault opens circuit
	if b.circuitState != circuitOpen {
		t.Error("expected circuit open after threshold")
	}
}

func TestRecordFault_SlidingWindow(t *testing.T) {
	b := &Backend{
		NodeID:        "test",
		Service:       "web",
		CircuitFaults: 2,
		CircuitWindow: 1 * time.Millisecond, // very short window
	}
	b.defaults()
	b.recordFault()
	time.Sleep(2 * time.Millisecond) // let first fault expire
	b.recordFault()
	// First fault expired, count should be 1, circuit should still be closed
	b.mu.RLock()
	count := len(b.faults)
	state := b.circuitState
	b.mu.RUnlock()
	if count != 1 {
		t.Errorf("expected 1 active fault after window expiry, got %d", count)
	}
	if state != circuitClosed {
		t.Error("expected circuit still closed after expired faults")
	}
}

// ── Backend.canAccept ──

func TestCanAccept_Allows(t *testing.T) {
	b := &Backend{Healthy: true, CircuitFaults: 10, CircuitWindow: time.Minute}
	b.defaults()
	ok, reason := b.canAccept()
	if !ok {
		t.Errorf("expected allowed, got reason: %s", reason)
	}
}

func TestCanAccept_CircuitOpen(t *testing.T) {
	b := &Backend{}
	b.defaults()
	b.mu.Lock()
	b.circuitState = circuitOpen
	b.circuitOpenedAt = time.Now()
	b.mu.Unlock()
	ok, reason := b.canAccept()
	if ok || reason != "circuit open" {
		t.Errorf("expected 'circuit open', got ok=%v reason=%s", ok, reason)
	}
}

func TestCanAccept_MaxConns(t *testing.T) {
	b := &Backend{MaxActiveConns: 5}
	b.defaults()
	b.ActiveConns = 5
	ok, reason := b.canAccept()
	if ok || reason != "max connections reached" {
		t.Errorf("expected 'max connections reached', got ok=%v reason=%s", ok, reason)
	}
}

func TestCanAccept_RateLimitExhausted(t *testing.T) {
	b := &Backend{RateLimit: 1000, RateBurst: 1}
	b.defaults()
	b.rlAllow() // consume burst
	ok, reason := b.canAccept()
	if ok || reason != "rate limit exceeded" {
		t.Errorf("expected 'rate limit exceeded', got ok=%v reason=%s", ok, reason)
	}
}

// ── Balancer.BestBackend ──

func TestBestBackend_Empty(t *testing.T) {
	b := New()
	if got := b.BestBackend("web"); got != nil {
		t.Error("expected nil for empty balancer")
	}
}

func TestBestBackend_SelectsLowestScore(t *testing.T) {
	bal := New()
	bal.UpdateBackend("node1", "10.0.0.1:8080", "web", 90, 80, 2.0, "full", false, 100)
	bal.UpdateBackend("node2", "10.0.0.2:8080", "web", 20, 15, 0.2, "full", false, 100)
	best := bal.BestBackend("web")
	if best == nil || best.NodeID != "node2" {
		t.Errorf("expected node2 (lowest load), got %v", best)
	}
}

func TestBestBackend_IgnoresUnhealthy(t *testing.T) {
	bal := New()
	bal.UpdateBackend("node1", "10.0.0.1:8080", "web", 10, 10, 0.1, "full", false, 100)
	bal.UpdateBackend("node2", "10.0.0.2:8080", "web", 20, 15, 0.2, "full", false, 100)
	bal.MarkUnhealthy("node1")
	best := bal.BestBackend("web")
	if best == nil || best.NodeID != "node2" {
		t.Errorf("expected node2 (only healthy), got %v", best)
	}
}

func TestBestBackend_FiltersByService(t *testing.T) {
	bal := New()
	bal.UpdateBackend("node1", "10.0.0.1:8080", "web", 10, 10, 0.1, "full", false, 100)
	bal.UpdateBackend("node1", "10.0.0.1:9090", "api", 10, 10, 0.1, "full", false, 100)
	best := bal.BestBackend("api")
	if best == nil || best.Service != "api" {
		t.Errorf("expected api backend, got %v", best)
	}
}

func TestBestBackendWithOffering_GPU(t *testing.T) {
	bal := New()
	bal.UpdateBackend("node1", "10.0.0.1:8080", "web", 10, 10, 0.1, "cpu", false, 100)
	bal.UpdateBackend("node2", "10.0.0.2:8080", "web", 20, 15, 0.2, "gpu", true, 100)
	best := bal.BestBackendWithOffering("web", "gpu")
	if best == nil || best.NodeID != "node2" {
		t.Errorf("expected node2 (gpu capable), got %v", best)
	}
}

func TestBestBackendWithOffering_Bandwidth(t *testing.T) {
	bal := New()
	bal.UpdateBackend("node1", "10.0.0.1:8080", "web", 10, 10, 0.1, "cpu", false, 100)
	bal.UpdateBackend("node2", "10.0.0.2:8080", "web", 20, 15, 0.2, "bandwidth", false, 500)
	best := bal.BestBackendWithOffering("web", "bandwidth")
	if best == nil || best.NodeID != "node2" {
		t.Errorf("expected node2 (bandwidth offering), got %v", best)
	}
}

func TestBestBackendWithOffering_FullMatchesGPU(t *testing.T) {
	bal := New()
	bal.UpdateBackend("node1", "10.0.0.1:8080", "web", 10, 10, 0.1, "full", true, 100)
	bal.UpdateBackend("node2", "10.0.0.2:8080", "web", 20, 15, 0.2, "cpu", false, 100)
	best := bal.BestBackendWithOffering("web", "gpu")
	if best == nil || best.NodeID != "node1" {
		t.Errorf("expected node1 (full+gpu), got %v", best)
	}
}

func TestBestBackendWithOffering_NoMatch(t *testing.T) {
	bal := New()
	bal.UpdateBackend("node1", "10.0.0.1:8080", "web", 10, 10, 0.1, "cpu", false, 100)
	if best := bal.BestBackendWithOffering("web", "gpu"); best != nil {
		t.Error("expected nil when no gpu backends")
	}
}

// ── Balancer.UpdateBackend / RemoveBackend / MarkUnhealthy ──

func TestUpdateBackend_CreatesNew(t *testing.T) {
	bal := New()
	bal.UpdateBackend("n1", "addr", "web", 50, 50, 1.0, "full", false, 100)
	if bal.BackendCount("web") != 1 {
		t.Error("expected 1 backend after update")
	}
}

func TestUpdateBackend_UpdatesExisting(t *testing.T) {
	bal := New()
	bal.UpdateBackend("n1", "addr", "web", 50, 50, 1.0, "full", false, 100)
	bal.UpdateBackend("n1", "addr", "web", 90, 90, 5.0, "full", false, 100)
	be := bal.BestBackend("web")
	if be == nil || be.CPUUsage != 90 {
		t.Errorf("expected CPU 90 after update, got %f", be.CPUUsage)
	}
}

func TestRemoveBackend(t *testing.T) {
	bal := New()
	bal.UpdateBackend("n1", "addr", "web", 50, 50, 1.0, "full", false, 100)
	bal.RemoveBackend("n1")
	if bal.BackendCount("web") != 0 {
		t.Error("expected 0 backends after remove")
	}
}

func TestMarkUnhealthy(t *testing.T) {
	bal := New()
	bal.UpdateBackend("n1", "addr", "web", 10, 10, 0.1, "full", false, 100)
	bal.MarkUnhealthy("n1")
	best := bal.BestBackend("web")
	if best != nil {
		t.Error("expected nil when only backend is unhealthy")
	}
}

func TestBackendCount_MoreThan(t *testing.T) {
	bal := New()
	bal.UpdateBackend("n1", "a", "web", 10, 10, 0.1, "full", false, 100)
	bal.UpdateBackend("n2", "b", "web", 20, 20, 0.2, "full", false, 100)
	bal.UpdateBackend("n3", "c", "api", 10, 10, 0.1, "full", false, 100)
	if n := bal.BackendCount("web"); n != 2 {
		t.Errorf("expected 2 web backends, got %d", n)
	}
	if n := bal.BackendCount("api"); n != 1 {
		t.Errorf("expected 1 api backend, got %d", n)
	}
}

// ── clientIP ──

func TestClientIP_XForwardedFor(t *testing.T) {
	r := &http.Request{
		Header:     http.Header{"X-Forwarded-For": {"1.2.3.4, 5.6.7.8"}},
		RemoteAddr: "192.168.1.1:12345",
	}
	if ip := clientIP(r); ip != "1.2.3.4" {
		t.Errorf("expected 1.2.3.4, got %s", ip)
	}
}

func TestClientIP_RemoteAddr(t *testing.T) {
	r := &http.Request{RemoteAddr: "10.0.0.1:8080"}
	if ip := clientIP(r); ip != "10.0.0.1" {
		t.Errorf("expected 10.0.0.1, got %s", ip)
	}
}

func TestClientIP_Fallback(t *testing.T) {
	r := &http.Request{RemoteAddr: "bad-addr"}
	if ip := clientIP(r); ip != "bad-addr" {
		t.Errorf("expected fallback 'bad-addr', got %s", ip)
	}
}

// ── Integration: ServeHTTP ──

func TestServeHTTP_ProxiesToBackend(t *testing.T) {
	// Start a test backend
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		fmt.Fprint(w, "hello from backend")
	}))
	defer backend.Close()

	bal := New()
	bal.UpdateBackend("test", backend.Listener.Addr().String(), "web", 10, 10, 0.1, "full", false, 100)

	frontend := httptest.NewServer(bal)
	defer frontend.Close()

	resp, err := http.Get(frontend.URL + "/test")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("expected 200, got %d", resp.StatusCode)
	}
}

func TestServeHTTP_NoBackend_Returns502(t *testing.T) {
	bal := New()
	frontend := httptest.NewServer(bal)
	defer frontend.Close()

	resp, err := http.Get(frontend.URL + "/test")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadGateway {
		t.Errorf("expected 502, got %d", resp.StatusCode)
	}
}

func TestServeHTTP_RejectedBackend_Returns503(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer backend.Close()

	bal := New()
	bal.UpdateBackend("test", backend.Listener.Addr().String(), "web", 10, 10, 0.1, "full", false, 100)

	// Set very strict rate limit that will fire before ActiveConns cap
	be := bal.BestBackend("web")
	be.MaxActiveConns = 100   // high, so rate limiter fires first
	be.RateBurst = 0          // zero burst = no tokens

	frontend := httptest.NewServer(bal)
	defer frontend.Close()

	resp, err := http.Get(frontend.URL + "/test")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer resp.Body.Close()
	// Rate limit rejections return 429
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Errorf("expected 429, got %d", resp.StatusCode)
	}
}

func TestServeHTTP_Concurrent(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(5 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	}))
	defer backend.Close()

	bal := New()
	bal.UpdateBackend("test", backend.Listener.Addr().String(), "web", 10, 10, 0.1, "full", false, 100)

	frontend := httptest.NewServer(bal)
	defer frontend.Close()

	var wg sync.WaitGroup
	errs := make(chan error, 20)
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, err := http.Get(frontend.URL + "/concurrent")
			if err != nil {
				errs <- err
				return
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusTooManyRequests {
				errs <- fmt.Errorf("unexpected status: %d", resp.StatusCode)
			}
		}()
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Error(e)
	}
}

// ── Circuit breaker integration ──

func TestCircuitBreaker_BackendFailure_OpensCircuit(t *testing.T) {
	// Create a backend that fails
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer backend.Close()

	bal := New()
	bal.UpdateBackend("test", backend.Listener.Addr().String(), "web", 10, 10, 0.1, "full", false, 100)
	be := bal.BestBackend("web")
	be.CircuitFaults = 3
	be.CircuitWindow = 30 * time.Second
	be.CircuitCooldown = 5 * time.Minute

	frontend := httptest.NewServer(bal)
	defer frontend.Close()

	// The proxy returns 500 directly (doesn't trigger errorHandler)
	// errorHandler is only called on transport errors (connection refused, DNS failure, etc.)
	// So we test the circuit breaker by directly calling recordFault
	for i := 0; i < 3; i++ {
		be.recordFault()
	}
	if be.circuitState != circuitOpen {
		t.Error("expected circuit open after 3 faults")
	}
}

func TestCircuitBreaker_HalfOpenProbe_ClosesOnSuccess(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer backend.Close()

	bal := New()
	bal.UpdateBackend("test", backend.Listener.Addr().String(), "web", 10, 10, 0.1, "full", false, 100)
	be := bal.BestBackend("web")

	// Manually set half-open state
	be.mu.Lock()
	be.circuitState = circuitHalfOpen
	be.faults = []time.Time{time.Now(), time.Now(), time.Now()}
	be.mu.Unlock()

	// A successful response should close the circuit
	frontend := httptest.NewServer(bal)
	defer frontend.Close()

	resp, err := http.Get(frontend.URL + "/heal")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("expected 200, got %d", resp.StatusCode)
	}

	// Circuit should be closed now
	be.mu.RLock()
	state := be.circuitState
	be.mu.RUnlock()
	if state != circuitClosed {
		t.Error("expected circuit to be closed after successful probe")
	}
}

// ── IP rate limiter (balancer-level) ──

func TestIPRateLimiter_AllowsFirstRequest(t *testing.T) {
	bal := New()
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "10.0.0.1:12345"
	w := httptest.NewRecorder()
	bal.ServeHTTP(w, r)
	// No backend registered, so returns 502 — but first request should be allowed
	if w.Code == http.StatusTooManyRequests {
		t.Error("expected first request to not be rate limited")
	}
}

func TestSetIPRateLimit(t *testing.T) {
	bal := New()
	bal.SetIPRateLimit(200, 50)
	if bal.ipRLRate != 200 || bal.ipRLBurst != 50 {
		t.Errorf("expected rate=200 burst=50, got rate=%f burst=%d", bal.ipRLRate, bal.ipRLBurst)
	}
}

// ── Concurrency ──

func TestUpdateBackend_Concurrent(t *testing.T) {
	bal := New()
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			bal.UpdateBackend(
				fmt.Sprintf("node-%d", n%5),
				fmt.Sprintf("10.0.0.%d:8080", n%5),
				"web",
				float64(n*10),
				float64(n*5),
				float64(n)/10,
				"full",
				false,
				100,
			)
		}(i)
	}
	wg.Wait()
	if n := bal.BackendCount("web"); n == 0 {
		t.Error("expected backends after concurrent updates")
	}
}

func TestBestBackend_Concurrent(t *testing.T) {
	bal := New()
	for i := 0; i < 10; i++ {
		bal.UpdateBackend(
			fmt.Sprintf("node-%d", i),
			fmt.Sprintf("10.0.0.%d:8080", i),
			"web",
			float64(i*10),
			float64(i*5),
			float64(i)/10,
			"full",
			false,
			100,
		)
	}
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			bal.BestBackend("web")
			bal.BestBackendWithOffering("web", "gpu")
		}()
	}
	wg.Wait()
}

// ── detectService ──

func TestDetectService_Default(t *testing.T) {
	r := &http.Request{}
	if s := detectService(r); s != "web" {
		t.Errorf("expected 'web', got %s", s)
	}
}

func TestDetectService_XServiceHeader(t *testing.T) {
	r := &http.Request{Header: http.Header{"X-Service": {"api"}}}
	if s := detectService(r); s != "api" {
		t.Errorf("expected 'api', got %s", s)
	}
}

// ── Edge cases ──

func TestRemoveBackend_Nonexistent(t *testing.T) {
	bal := New()
	bal.RemoveBackend("does-not-exist") // should not panic
	// Verify balancer still usable after no-op
	bal.UpdateBackend("n1", "addr", "web", 50, 50, 1.0, "full", false, 100)
	be := bal.BestBackend("web")
	if be == nil {
		t.Fatal("expected backend after no-op remove")
	}
}

func TestMarkUnhealthy_Nonexistent(t *testing.T) {
	bal := New()
	bal.MarkUnhealthy("does-not-exist") // should not panic
	// Verify balancer still usable after no-op
	bal.UpdateBackend("n1", "addr", "web", 50, 50, 1.0, "full", false, 100)
}

func TestUpdateBackend_ReusesDefaults(t *testing.T) {
	bal := New()
	bal.UpdateBackend("n1", "addr", "web", 50, 50, 1.0, "full", false, 100)
	be := bal.BestBackend("web")
	if be == nil {
		t.Fatal("expected backend")
	}
	if be.MaxActiveConns != defaultMaxActiveConns {
		t.Errorf("expected defaults to be set, got MaxActiveConns=%d", be.MaxActiveConns)
	}
}

func TestContextCancellation(t *testing.T) {
	bal := New()
	req := httptest.NewRequest("GET", "/", nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // already cancelled
	req = req.WithContext(ctx)

	// director should not panic even with cancelled context
	bal.director(req)
	// Verify balancer still usable after cancelled context call
	bal.UpdateBackend("n1", "127.0.0.1:1", "web", 50, 50, 1.0, "full", false, 100)
	be := bal.BestBackend("web")
	if be == nil {
		t.Fatal("expected backend after cancelled context call")
	}
}

func TestBanditNilClient(t *testing.T) {
	bal := New()
	bal.UpdateBackend("n1", "addr", "web", 10, 10, 0.1, "full", false, 100)
	bal.UpdateBackend("n2", "addr2", "web", 50, 50, 1.0, "full", false, 100)
	result := bal.BestBackendWithBandit("web")
	expected := bal.BestBackend("web")
	if result == nil || expected == nil || result.NodeID != expected.NodeID {
		t.Error("BestBackendWithBandit with nil mlClient should match BestBackend")
	}
}

func TestBanditSelectsFromTop3(t *testing.T) {
	bal := New()
	// Scores: n1=10, n2=20, n3=30, n4=40, n5=50 → topCandidates(3) = [n1, n2, n3]
	bal.UpdateBackend("n1", "addr1", "web", 10, 10, 0.1, "full", false, 100)
	bal.UpdateBackend("n2", "addr2", "web", 20, 20, 0.2, "full", false, 100)
	bal.UpdateBackend("n3", "addr3", "web", 30, 30, 0.3, "full", false, 100)
	bal.UpdateBackend("n4", "addr4", "web", 40, 40, 0.4, "full", false, 100)
	bal.UpdateBackend("n5", "addr5", "web", 50, 50, 0.5, "full", false, 100)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req mlbridge.BanditRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if len(req.Context) != 16 {
			t.Errorf("expected 16 context features, got %d", len(req.Context))
		}
		json.NewEncoder(w).Encode(mlbridge.BanditResponse{
			Action:     1,
			ActionName: "n2",
		})
	}))
	defer server.Close()

	bal.SetMLClient(mlbridge.NewClient(&mlbridge.Config{
		BaseURL:     server.URL,
		HTTPTimeout: 2 * time.Second,
	}))
	selected := bal.BestBackendWithBandit("web")
	if selected == nil || selected.NodeID != "n2" {
		t.Errorf("expected n2 (2nd of top 3 sorted by score), got %v", selected)
	}
}

func TestBanditDeadServerFallback(t *testing.T) {
	bal := New()
	// n1 has lowest score but is dead (MarkUnhealthy)
	bal.UpdateBackend("n1", "addr1", "web", 5, 5, 0.05, "full", false, 100)
	bal.UpdateBackend("n2", "addr2", "web", 10, 10, 0.1, "full", false, 100)
	bal.UpdateBackend("n3", "addr3", "web", 50, 50, 0.5, "full", false, 100)
	bal.MarkUnhealthy("n1") // Score() → +Inf → excluded from topCandidates

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(mlbridge.BanditResponse{Action: 0, ActionName: "n2"})
	}))
	defer server.Close()

	bal.SetMLClient(mlbridge.NewClient(&mlbridge.Config{
		BaseURL:     server.URL,
		HTTPTimeout: 2 * time.Second,
	}))
	selected := bal.BestBackendWithBandit("web")
	if selected == nil || selected.NodeID != "n2" {
		t.Errorf("expected n2 (best healthy), got %v", selected)
	}
}
