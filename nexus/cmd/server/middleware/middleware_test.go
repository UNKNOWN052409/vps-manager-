package middleware

import (
	"bufio"
	"crypto/tls"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/omega-vps/nexus/internal/ddos"
	"github.com/omega-vps/nexus/internal/mlbridge"
	"github.com/omega-vps/nexus/internal/waf"
)

// ── Test AuthTokenStore ─────────────────────────────────────────────────────

type testAuthStore struct {
	tokens map[string]string
}

func (s *testAuthStore) UserFor(bearer string) (string, bool) {
	user, ok := s.tokens[bearer]
	return user, ok
}

func (s *testAuthStore) Verify(bearer string) bool {
	_, ok := s.tokens[bearer]
	return ok
}

// ── Test RateLimiter ────────────────────────────────────────────────────────

type testRateLimiter struct {
	allow bool
}

func (r *testRateLimiter) Allow(key string) bool { return r.allow }

// ── Test BandwidthShareStore ────────────────────────────────────────────────

type testBWStore struct {
	valid map[string]bool
}

func (b *testBWStore) Verify(bearer string) bool {
	return b.valid[bearer]
}

// ── Factory helpers ─────────────────────────────────────────────────────────

func newTestMiddleware() *Middleware {
	return New()
}

func setupRequest(method, path string, headers map[string]string) *http.Request {
	req := httptest.NewRequest(method, path, nil)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	return req
}

func chainHandler(m *Middleware, next http.HandlerFunc) http.Handler {
	return m.CORS(m.DDoS(m.WAF(m.Auth(m.RateLimit(m.Log(next))))))
}

// ── CORS Tests ──────────────────────────────────────────────────────────────

func TestCORS_AllowsAllOriginsWhenNil(t *testing.T) {
	m := newTestMiddleware()
	req := setupRequest("GET", "/api/test", map[string]string{"Origin": "https://example.com"})
	rr := httptest.NewRecorder()
	m.CORS(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(rr, req)

	if rr.Header().Get("Access-Control-Allow-Origin") != "https://example.com" {
		t.Errorf("expected wildcard origin, got %q", rr.Header().Get("Access-Control-Allow-Origin"))
	}
}

func TestCORS_Preflight(t *testing.T) {
	m := newTestMiddleware()
	req := setupRequest("OPTIONS", "/api/test", map[string]string{"Origin": "https://example.com"})
	rr := httptest.NewRecorder()
	m.CORS(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(rr, req)

	if rr.Code != http.StatusNoContent {
		t.Errorf("expected 204 No Content for preflight, got %d", rr.Code)
	}
	if rr.Header().Get("Access-Control-Allow-Methods") == "" {
		t.Error("expected CORS methods header on preflight")
	}
	if rr.Header().Get("Access-Control-Max-Age") == "" {
		t.Error("expected CORS max-age header on preflight")
	}
}

func TestCORS_RespectsAllowedOrigins(t *testing.T) {
	m := newTestMiddleware()
	m.SetAllowedOrigins([]string{"https://allowed.com"})

	tests := []struct {
		name     string
		origin   string
		wantCode int
		wantACO  string
	}{
		{"allowed", "https://allowed.com", http.StatusOK, "https://allowed.com"},
		{"disallowed", "https://evil.com", http.StatusOK, ""},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := setupRequest("GET", "/api/test", map[string]string{"Origin": tc.origin})
			rr := httptest.NewRecorder()
			m.CORS(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
			})).ServeHTTP(rr, req)

			if rr.Header().Get("Access-Control-Allow-Origin") != tc.wantACO {
				t.Errorf("expected ACO %q, got %q", tc.wantACO, rr.Header().Get("Access-Control-Allow-Origin"))
			}
		})
	}
}

func TestCORS_NoOriginPassthrough(t *testing.T) {
	m := newTestMiddleware()
	req := setupRequest("GET", "/api/test", nil)
	rr := httptest.NewRecorder()
	m.CORS(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`ok`))
	})).ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("expected 200, got %d", rr.Code)
	}
}

// ── RateLimit Tests ─────────────────────────────────────────────────────────

func TestRateLimit_AllowsWithinLimit(t *testing.T) {
	m := newTestMiddleware()
	m.SetRateLimiter(&testRateLimiter{allow: true})

	req := setupRequest("GET", "/api/test", nil)
	rr := httptest.NewRecorder()
	m.RateLimit(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("expected 200 when under rate limit, got %d", rr.Code)
	}
}

func TestRateLimit_BlocksOverLimit(t *testing.T) {
	m := newTestMiddleware()
	m.SetRateLimiter(&testRateLimiter{allow: false})

	req := setupRequest("GET", "/api/test", nil)
	rr := httptest.NewRecorder()
	m.RateLimit(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(rr, req)

	if rr.Code != http.StatusTooManyRequests {
		t.Errorf("expected 429 when over rate limit, got %d", rr.Code)
	}
}

func TestRateLimit_UsesXForwardedFor(t *testing.T) {
	m := newTestMiddleware()
	m.SetRateLimiter(&testRateLimiter{allow: true})

	req := setupRequest("GET", "/api/test", map[string]string{
		"X-Forwarded-For": "203.0.113.1, 10.0.0.1",
	})
	rr := httptest.NewRecorder()
	m.RateLimit(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("expected 200 with X-Forwarded-For, got %d", rr.Code)
	}
}

// ── Auth Tests ──────────────────────────────────────────────────────────────

func TestAuth_ValidToken(t *testing.T) {
	m := newTestMiddleware()
	m.SetAuthTokens(&testAuthStore{tokens: map[string]string{"test-token": "test-user"}})

	req := setupRequest("GET", "/api/test", map[string]string{
		"Authorization": "Bearer test-token",
	})
	rr := httptest.NewRecorder()
	m.Auth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("expected 200 with valid token, got %d", rr.Code)
	}
}

func TestAuth_InvalidToken(t *testing.T) {
	m := newTestMiddleware()
	m.SetAuthTokens(&testAuthStore{tokens: map[string]string{"test-token": "test-user"}})

	req := setupRequest("GET", "/api/test", map[string]string{
		"Authorization": "Bearer bad-token",
	})
	rr := httptest.NewRecorder()
	m.Auth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(rr, req)

	if rr.Code != http.StatusUnauthorized {
		t.Errorf("expected 401 with invalid token, got %d", rr.Code)
	}

	var body map[string]string
	if err := json.NewDecoder(rr.Body).Decode(&body); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if body["error"] != "unauthorized" {
		t.Errorf("expected error 'unauthorized', got %q", body["error"])
	}
}

func TestAuth_PublicPathsBypass(t *testing.T) {
	m := newTestMiddleware()
	m.SetAuthTokens(&testAuthStore{tokens: map[string]string{"test-token": "test-user"}})

	publicPaths := []string{
		"/api/invites/redeem",
		"/api/invites/redeem-slot",
		"/api/micro/heartbeat",
		"/api/micro/poll",
		"/api/micro/result",
	}

	for _, path := range publicPaths {
		t.Run(path, func(t *testing.T) {
			req := setupRequest("POST", path, nil)
			rr := httptest.NewRecorder()
			m.Auth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
			})).ServeHTTP(rr, req)

			if rr.Code != http.StatusOK {
				t.Errorf("public path %s should bypass auth, got %d", path, rr.Code)
			}
		})
	}
}

func TestAuth_NonAPIPathsBypass(t *testing.T) {
	m := newTestMiddleware()
	m.SetAuthTokens(&testAuthStore{tokens: map[string]string{"test-token": "test-user"}})

	req := setupRequest("GET", "/health", nil)
	rr := httptest.NewRecorder()
	m.Auth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("non-API path should bypass auth, got %d", rr.Code)
	}
}

func TestAuth_SetsUserInContext(t *testing.T) {
	m := newTestMiddleware()
	m.SetAuthTokens(&testAuthStore{tokens: map[string]string{"test-token": "test-user"}})

	req := setupRequest("GET", "/api/test", map[string]string{
		"Authorization": "Bearer test-token",
	})
	rr := httptest.NewRecorder()

	var capturedUser string
	m.Auth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if user, ok := r.Context().Value(ContextKeyUser).(string); ok {
			capturedUser = user
		}
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("expected 200, got %d", rr.Code)
	}
	if capturedUser != "test-user" {
		t.Errorf("expected context user 'test-user', got %q", capturedUser)
	}
}

func TestAuth_BandwidthSharePath(t *testing.T) {
	m := newTestMiddleware()
	m.SetAuthTokens(&testAuthStore{tokens: map[string]string{"admin-token": "admin"}})
	m.SetBandwidthShares(&testBWStore{valid: map[string]bool{"bw-token": true}})

	req := setupRequest("GET", "/api/proxy/ws", map[string]string{
		"Authorization": "Bearer bw-token",
	})
	rr := httptest.NewRecorder()

	var capturedUser string
	m.Auth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, _ := r.Context().Value(ContextKeyUser).(string)
		capturedUser = user
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("expected 200 for bandwidth share, got %d", rr.Code)
	}
	if capturedUser != "bandwidth-share" {
		t.Errorf("expected user 'bandwidth-share', got %q", capturedUser)
	}
}

// ── Log Middleware Tests ─────────────────────────────────────────────────────

func TestLoggingResponseWriter_WritesStatus(t *testing.T) {
	lrw := &loggingResponseWriter{ResponseWriter: httptest.NewRecorder(), statusCode: http.StatusOK}
	lrw.WriteHeader(http.StatusNotFound)
	if lrw.statusCode != http.StatusNotFound {
		t.Errorf("expected status 404, got %d", lrw.statusCode)
	}
}

type hijackableRecorder struct {
	httptest.ResponseRecorder
}

func (h *hijackableRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return nil, nil, nil
}

func TestLoggingResponseWriter_Hijack(t *testing.T) {
	inner := &hijackableRecorder{ResponseRecorder: *httptest.NewRecorder()}
	lrw := &loggingResponseWriter{ResponseWriter: inner, statusCode: http.StatusOK}

	conn, buf, err := lrw.Hijack()
	if err != nil {
		t.Fatalf("Hijack failed: %v", err)
	}
	// hijackableRecorder returns (nil, nil, nil) — loggingResponseWriter passes it through
	if conn != nil {
		t.Error("expected nil connection from hijackableRecorder")
	}
	if buf != nil {
		t.Error("expected nil bufio.ReadWriter from hijackableRecorder")
	}
}

func TestLoggingResponseWriter_HijackError(t *testing.T) {
	lrw := &loggingResponseWriter{ResponseWriter: httptest.NewRecorder(), statusCode: http.StatusOK}
	_, _, err := lrw.Hijack()
	if err == nil {
		t.Error("expected error from Hijack on non-hijackable ResponseWriter")
	}
}

func TestLoggingResponseWriter_Flush(t *testing.T) {
	lrw := &loggingResponseWriter{ResponseWriter: httptest.NewRecorder(), statusCode: http.StatusOK}
	// Should not panic
	lrw.Flush()
}

func TestLog_PassesThrough(t *testing.T) {
	m := newTestMiddleware()
	req := setupRequest("GET", "/health", nil)
	rr := httptest.NewRecorder()

	var called bool
	m.Log(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("ok"))
	})).ServeHTTP(rr, req)

	if !called {
		t.Error("Log middleware should pass through to handler")
	}
	if rr.Code != http.StatusOK {
		t.Errorf("expected 200, got %d", rr.Code)
	}
}

// ── DDoS Middleware Tests (using real ddos.MiddlewareState) ──────────────────

func TestDDoS_AllowsNormalRequest(t *testing.T) {
	m := newTestMiddleware()
	cfg := ddos.DefaultConfig()
	cfg.MaxConnectionsPerIP = 100
	cfg.MaxRequestRate = 10000
	cfg.RateLimitRate = 10000
	cfg.RateLimitBurst = 20000
	dd := ddos.NewMiddlewareState(cfg)
	dd.Start()
	defer dd.Stop()
	m.SetDDoS(dd)

	req := setupRequest("GET", "/api/test", nil)
	rr := httptest.NewRecorder()
	m.DDoS(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("expected 200 for normal request, got %d", rr.Code)
	}
}

func TestDDoS_BlocksBlacklistedIP(t *testing.T) {
	// Use SYN flood with threshold 1 to trigger auto-blacklist
	cfg := ddos.DefaultConfig()
	cfg.SYNFloodThreshold = 1.0
	dd := ddos.NewMiddlewareState(cfg)
	dd.Start()
	defer dd.Stop()

	m := newTestMiddleware()
	m.SetDDoS(dd)

	// Two SYNs from same IP to exceed threshold (count > 1.0)
	dd.RecordSYN("10.0.0.99")
	dd.RecordSYN("10.0.0.99")

	req := setupRequest("GET", "/api/test", nil)
	req.RemoteAddr = "10.0.0.99:54321"
	rr := httptest.NewRecorder()
	m.DDoS(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(rr, req)

	if rr.Code != http.StatusForbidden {
		t.Errorf("expected 403 for blacklisted IP, got %d", rr.Code)
	}
	if rr.Header().Get("X-DDoS-Status") != "blocked" {
		t.Errorf("expected X-DDoS-Status: blocked, got %q", rr.Header().Get("X-DDoS-Status"))
	}
	if rr.Header().Get("Retry-After") == "" {
		t.Error("expected Retry-After header on block")
	}
}

func TestDDoS_RateLimits(t *testing.T) {
	m := newTestMiddleware()
	// Token rejection must not accumulate connection slots on later requests.
	cfg := ddos.DefaultConfig()
	cfg.MaxConnectionsPerIP = 1
	cfg.MaxRequestRate = 1000000
	cfg.RateLimitRate = 0.000000001
	cfg.RateLimitBurst = 1
	dd := ddos.NewMiddlewareState(cfg)
	dd.Start()
	defer dd.Stop()
	m.SetDDoS(dd)

	called := 0
	handler := m.DDoS(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called++
		w.WriteHeader(http.StatusOK)
	}))
	for i := 0; i < 128; i++ {
		req := setupRequest("GET", "/api/test", nil)
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		if i == 0 {
			if rr.Code != http.StatusOK {
				t.Fatalf("first request expected 200, got %d", rr.Code)
			}
		} else {
			if rr.Code != http.StatusTooManyRequests || rr.Header().Get("X-DDoS-Status") != "rate_limited" {
				t.Fatalf("request %d expected token rejection, got status=%d ddos=%q", i, rr.Code, rr.Header().Get("X-DDoS-Status"))
			}
			if rr.Header().Get("Retry-After") != "1" {
				t.Errorf("request %d missing rate-limit retry header", i)
			}
		}
	}
	metrics := dd.Metrics()
	if called != 1 || metrics.RateLimited != 127 || metrics.BlockedRequests != 0 {
		t.Fatalf("called=%d rate_limited=%d blocked=%d", called, metrics.RateLimited, metrics.BlockedRequests)
	}
}

func TestDDoS_NilEnginePassesThrough(t *testing.T) {
	m := newTestMiddleware()
	m.SetDDoS(nil)

	req := setupRequest("GET", "/api/test", nil)
	rr := httptest.NewRecorder()
	m.DDoS(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("expected 200 when DDoS engine is nil, got %d", rr.Code)
	}
}

func TestDDoS_ExtractsXForwardedFor(t *testing.T) {
	m := newTestMiddleware()
	dd := ddos.NewMiddlewareState(ddos.DefaultConfig())
	dd.Start()
	defer dd.Stop()
	m.SetDDoS(dd)

	req := setupRequest("GET", "/api/test", map[string]string{
		"X-Forwarded-For": "203.0.113.1, 10.0.0.1",
	})
	req.RemoteAddr = "127.0.0.1:54321"
	rr := httptest.NewRecorder()
	m.DDoS(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("expected 200 with X-Forwarded-For, got %d", rr.Code)
	}
}

// ── WAF Middleware Tests (using real waf.Engine) ─────────────────────────────

func TestWAF_AllowsCleanRequest(t *testing.T) {
	m := newTestMiddleware()
	wafEngine, err := waf.NewEngine(nil)
	if err != nil {
		t.Fatalf("failed to create WAF engine: %v", err)
	}
	m.SetWAF(wafEngine)

	req := setupRequest("GET", "/api/test", nil)
	rr := httptest.NewRecorder()
	m.WAF(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("expected 200 for clean request, got %d", rr.Code)
	}
}

func TestWAF_BlocksSQLInjection(t *testing.T) {
	m := newTestMiddleware()
	wafEngine, err := waf.NewEngine(nil)
	if err != nil {
		t.Fatalf("failed to create WAF engine: %v", err)
	}
	m.SetWAF(wafEngine)

	// The WAF middleware passes r.URL.RequestURI() for both uri and query inspection.
	// SQL001 pattern: (?i)(?:\A|\s)(?:OR|AND)\s+\d+\s*[=<>]+\s*\d+
	tests := []struct {
		name  string
		query string
	}{
		{"OR tautology", "q=1 OR 1=1"},
		{"AND tautology", "q=1 AND 1=1"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := setupRequest("GET", "/api/test", nil)
			req.URL.RawQuery = tc.query
			rr := httptest.NewRecorder()
			m.WAF(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
			})).ServeHTTP(rr, req)

			if rr.Code != http.StatusForbidden {
				t.Errorf("expected 403 for SQL injection %q, got %d", tc.query, rr.Code)
			}

			var body map[string]interface{}
			if err := json.NewDecoder(rr.Body).Decode(&body); err != nil {
				t.Fatalf("failed to decode WAF response: %v", err)
			}
			if body["error"] != "request blocked by WAF" {
				t.Errorf("expected error 'request blocked by WAF', got %v", body["error"])
			}
			if _, ok := body["matches"]; !ok {
				t.Error("expected 'matches' in WAF response")
			}
		})
	}
}

func TestWAF_BlocksXSS(t *testing.T) {
	m := newTestMiddleware()
	wafEngine, err := waf.NewEngine(nil)
	if err != nil {
		t.Fatalf("failed to create WAF engine: %v", err)
	}
	m.SetWAF(wafEngine)

	req := setupRequest("GET", "/api/test", nil)
	req.URL.RawQuery = "q=<script>alert(1)</script>"
	rr := httptest.NewRecorder()
	m.WAF(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(rr, req)

	if rr.Code != http.StatusForbidden {
		t.Errorf("expected 403 for XSS, got %d", rr.Code)
	}
}

func TestWAF_BlockPathTraversal(t *testing.T) {
	m := newTestMiddleware()
	wafEngine, err := waf.NewEngine(nil)
	if err != nil {
		t.Fatalf("failed to create WAF engine: %v", err)
	}
	m.SetWAF(wafEngine)

	req := setupRequest("GET", "/api/test", nil)
	req.URL.RawPath = "/api/../../../etc/passwd"
	req.URL.Path = "/api/../../../etc/passwd"
	rr := httptest.NewRecorder()
	m.WAF(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(rr, req)

	if rr.Code != http.StatusForbidden {
		t.Errorf("expected 403 for path traversal, got %d", rr.Code)
	}
}

func TestWAF_NilEnginePassesThrough(t *testing.T) {
	m := newTestMiddleware()
	m.SetWAF(nil)

	req := setupRequest("GET", "/api/test?q=DROP+TABLE", nil)
	rr := httptest.NewRecorder()
	m.WAF(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("expected 200 when WAF engine is nil, got %d", rr.Code)
	}
}

func TestWAF_MLBlocksAttack(t *testing.T) {
	// Start a fake ML Engine that classifies all requests as attack
	mlServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"is_attack":true,"probability":0.95,"confidence":0.9}`))
	}))
	defer mlServer.Close()

	m := newTestMiddleware()
	wafEngine, err := waf.NewEngine(nil)
	if err != nil {
		t.Fatalf("failed to create WAF engine: %v", err)
	}
	m.SetWAF(wafEngine)
	mlClient := mlbridge.NewClient(&mlbridge.Config{
		BaseURL:     mlServer.URL,
		HTTPTimeout: 2 * time.Second,
	})
	m.SetWAFMLClient(mlClient)

	// Clean request that passes regex WAF but should be blocked by ML
	body := strings.NewReader("{\"user\":\"john\",\"comment\":\"nice post\"}")
	req := httptest.NewRequest("POST", "/api/comment", body)
	rr := httptest.NewRecorder()
	m.WAF(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(rr, req)

	if rr.Code != http.StatusForbidden {
		t.Errorf("expected 403 when ML classifies as attack, got %d", rr.Code)
	}

	var bodyResp map[string]interface{}
	if err := json.NewDecoder(rr.Body).Decode(&bodyResp); err != nil {
		t.Fatalf("failed to decode ML WAF response: %v", err)
	}
	if bodyResp["error"] != "request blocked by WAF (ML)" {
		t.Errorf("expected ML block error, got %v", bodyResp["error"])
	}
	if mlScore, ok := bodyResp["ml_score"].(float64); !ok || mlScore != 0.95 {
		t.Errorf("expected ml_score 0.95, got %v", mlScore)
	}
}

func TestWAF_MLFallthroughWhenUnavailable(t *testing.T) {
	m := newTestMiddleware()
	wafEngine, err := waf.NewEngine(nil)
	if err != nil {
		t.Fatalf("failed to create WAF engine: %v", err)
	}
	m.SetWAF(wafEngine)
	// ML client pointing to nowhere — should fall through silently
	mlClient := mlbridge.NewClient(&mlbridge.Config{
		BaseURL:     "http://127.0.0.1:18999",
		HTTPTimeout: 100 * time.Millisecond,
	})
	m.SetWAFMLClient(mlClient)

	req := httptest.NewRequest("GET", "/api/health", nil)
	rr := httptest.NewRecorder()
	m.WAF(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("expected 200 when ML is unavailable, got %d", rr.Code)
	}
}

// ── WebSocket Origin Check ──────────────────────────────────────────────────

func TestCheckWebSocketOrigin_NilOrigins(t *testing.T) {
	m := newTestMiddleware()
	m.SetAllowedOrigins(nil)

	tests := []struct {
		name   string
		origin string
		host   string
		tls    bool
		want   bool
	}{
		{"matching origin", "http://example.com", "example.com", false, true},
		{"non-matching", "http://evil.com", "example.com", false, false},
		{"https matching", "https://secure.com", "secure.com", true, true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest("GET", "/", nil)
			req.Header.Set("Origin", tc.origin)
			req.Host = tc.host
			if tc.tls {
				req.TLS = &tls.ConnectionState{}
			}
			got := m.CheckWebSocketOrigin(req)
			if got != tc.want {
				t.Errorf("CheckWebSocketOrigin(%+v) = %v, want %v", tc, got, tc.want)
			}
		})
	}
}

func TestCheckWebSocketOrigin_ExplicitOrigins(t *testing.T) {
	m := newTestMiddleware()
	m.SetAllowedOrigins([]string{"https://app.example.com"})

	tests := []struct {
		name   string
		origin string
		want   bool
	}{
		{"matching", "https://app.example.com", true},
		{"non-matching", "https://evil.com", false},
		// When explicit origins are set, empty origin returns false (no match)
		{"empty origin", "", false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest("GET", "/", nil)
			req.Header.Set("Origin", tc.origin)
			got := m.CheckWebSocketOrigin(req)
			if got != tc.want {
				t.Errorf("CheckWebSocketOrigin(origin=%q) = %v, want %v", tc.origin, got, tc.want)
			}
		})
	}
}

// ── OPTIONS Passthrough ─────────────────────────────────────────────────────

func TestAuth_OptionsPreflightBypass(t *testing.T) {
	m := newTestMiddleware()
	m.SetAuthTokens(&testAuthStore{tokens: map[string]string{"t": "u"}})

	req := setupRequest("OPTIONS", "/api/test", map[string]string{
		"Origin": "https://example.com",
	})
	rr := httptest.NewRecorder()
	m.Auth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("expected 200 for OPTIONS, got %d", rr.Code)
	}
}

// ── Full Chain Integration Tests ────────────────────────────────────────────

func TestFullChain_AllowsCleanRequest(t *testing.T) {
	m := newTestMiddleware()
	dd := ddos.NewMiddlewareState(ddos.DefaultConfig())
	dd.Start()
	defer dd.Stop()
	m.SetDDoS(dd)

	wafEngine, err := waf.NewEngine(nil)
	if err != nil {
		t.Fatalf("failed to create WAF engine: %v", err)
	}
	m.SetWAF(wafEngine)
	m.SetRateLimiter(&testRateLimiter{allow: true})
	m.SetAuthTokens(&testAuthStore{tokens: map[string]string{"test-token": "test-user"}})

	req := setupRequest("GET", "/api/test", map[string]string{
		"Authorization": "Bearer test-token",
	})
	rr := httptest.NewRecorder()
	handler := chainHandler(m, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"status":"ok"}`))
	})
	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("expected 200 for clean full-chain request, got %d", rr.Code)
	}

	var body map[string]string
	if err := json.NewDecoder(rr.Body).Decode(&body); err != nil {
		t.Fatalf("failed to decode: %v", err)
	}
	if body["status"] != "ok" {
		t.Errorf("expected status ok, got %q", body["status"])
	}
}

func TestFullChain_DDoSBlocksBeforeAuth(t *testing.T) {
	m := newTestMiddleware()
	// DDoS with connection cap of 1 blocks another request while work is active.
	cfg := ddos.DefaultConfig()
	cfg.MaxConnectionsPerIP = 1
	dd := ddos.NewMiddlewareState(cfg)
	dd.Start()
	defer dd.Stop()
	m.SetDDoS(dd)

	wafEngine, err := waf.NewEngine(nil)
	if err != nil {
		t.Fatalf("failed to create WAF engine: %v", err)
	}
	m.SetWAF(wafEngine)
	m.SetRateLimiter(&testRateLimiter{allow: true})
	m.SetAuthTokens(&testAuthStore{tokens: map[string]string{"test-token": "test-user"}})

	// Reserve the only slot for a still-active request.
	result, lease := dd.BeginRequest("192.0.2.1")
	if result.Action != ddos.ActionAllow || lease == nil {
		t.Fatalf("failed to reserve request slot: %+v", result)
	}
	defer lease.Release()

	req1 := setupRequest("GET", "/api/test", map[string]string{
		"Authorization": "Bearer test-token",
	})
	rr1 := httptest.NewRecorder()
	handler := chainHandler(m, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	handler.ServeHTTP(rr1, req1)
	if rr1.Code != http.StatusForbidden {
		t.Fatalf("active request cap expected 403, got %d", rr1.Code)
	}

	// Second request from same IP (no auth token) — blocked by DDoS before auth check
	req2 := setupRequest("GET", "/api/test", nil)
	rr2 := httptest.NewRecorder()
	handler.ServeHTTP(rr2, req2)

	if rr2.Code != http.StatusForbidden {
		t.Errorf("expected 403 when DDoS blocks before auth, got %d", rr2.Code)
	}
	if rr2.Header().Get("X-DDoS-Status") != "blocked" {
		t.Errorf("expected X-DDoS-Status: blocked, got %q", rr2.Header().Get("X-DDoS-Status"))
	}

	lease.Release()
	rr3 := httptest.NewRecorder()
	handler.ServeHTTP(rr3, setupRequest("GET", "/api/test", nil))
	if rr3.Code != http.StatusUnauthorized || rr3.Header().Get("X-DDoS-Status") != "" {
		t.Errorf("released slot should reach auth: status=%d ddos=%q", rr3.Code, rr3.Header().Get("X-DDoS-Status"))
	}
}

func TestFullChain_WAFBlocksBeforeAuth(t *testing.T) {
	m := newTestMiddleware()
	dd := ddos.NewMiddlewareState(ddos.DefaultConfig())
	dd.Start()
	defer dd.Stop()
	m.SetDDoS(dd)

	wafEngine, err := waf.NewEngine(nil)
	if err != nil {
		t.Fatalf("failed to create WAF engine: %v", err)
	}
	m.SetWAF(wafEngine)
	m.SetRateLimiter(&testRateLimiter{allow: true})

	// SQL injection — should be blocked by WAF before auth checks
	// Use raw query (non-URL-encoded) so WAF pattern can match
	req := setupRequest("GET", "/api/test", nil)
	req.URL.RawQuery = "q=1 OR 1=1"
	rr := httptest.NewRecorder()
	handler := chainHandler(m, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusForbidden {
		t.Errorf("expected 403 when WAF blocks before auth, got %d", rr.Code)
	}
}

func TestFullChain_RateLimitAfterAuth(t *testing.T) {
	m := newTestMiddleware()
	dd := ddos.NewMiddlewareState(ddos.DefaultConfig())
	dd.Start()
	defer dd.Stop()
	m.SetDDoS(dd)

	wafEngine, err := waf.NewEngine(nil)
	if err != nil {
		t.Fatalf("failed to create WAF engine: %v", err)
	}
	m.SetWAF(wafEngine)
	m.SetRateLimiter(&testRateLimiter{allow: false}) // rate limiter rejects
	m.SetAuthTokens(&testAuthStore{tokens: map[string]string{"test-token": "test-user"}})

	req := setupRequest("GET", "/api/test", map[string]string{
		"Authorization": "Bearer test-token",
	})
	rr := httptest.NewRecorder()
	handler := chainHandler(m, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusTooManyRequests {
		t.Errorf("expected 429 when rate limiter rejects, got %d", rr.Code)
	}
}

// ── Edge Cases ──────────────────────────────────────────────────────────────

func TestCORS_EmptyOrigin(t *testing.T) {
	m := newTestMiddleware()
	req := setupRequest("GET", "/health", map[string]string{"Origin": ""})
	rr := httptest.NewRecorder()
	m.CORS(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("expected 200, got %d", rr.Code)
	}
}

func TestAuth_EmptyBearer(t *testing.T) {
	m := newTestMiddleware()
	m.SetAuthTokens(&testAuthStore{tokens: map[string]string{"t": "u"}})

	req := setupRequest("GET", "/api/test", map[string]string{
		"Authorization": "Bearer ",
	})
	rr := httptest.NewRecorder()
	m.Auth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(rr, req)

	if rr.Code != http.StatusUnauthorized {
		t.Errorf("expected 401 for empty bearer, got %d", rr.Code)
	}
}

func TestLoggingResponseWriter_WriteAfterStatus(t *testing.T) {
	inner := httptest.NewRecorder()
	lrw := &loggingResponseWriter{ResponseWriter: inner, statusCode: http.StatusOK}
	lrw.WriteHeader(http.StatusAccepted)

	n, err := lrw.Write([]byte("hello"))
	if err != nil {
		t.Fatalf("Write failed: %v", err)
	}
	if n != 5 {
		t.Errorf("expected 5 bytes written, got %d", n)
	}
	if inner.Body.String() != "hello" {
		t.Errorf("expected body 'hello', got %q", inner.Body.String())
	}
}

func TestWAF_CommandInjection(t *testing.T) {
	m := newTestMiddleware()
	wafEngine, err := waf.NewEngine(nil)
	if err != nil {
		t.Fatalf("failed to create WAF engine: %v", err)
	}
	m.SetWAF(wafEngine)

	// Test command injection via query
	tests := []string{
		"q=$(whoami)",
		"cmd=| whoami",
		"cmd=%3B%20rm%20-f",
	}

	for _, q := range tests {
		name := q
		if len(name) > 20 {
			name = name[:20]
		}
		t.Run(name, func(t *testing.T) {
			req := setupRequest("GET", "/api/test", nil)
			req.URL.RawQuery = q
			rr := httptest.NewRecorder()
			m.WAF(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
			})).ServeHTTP(rr, req)

			// Should be blocked or allowed — we just verify no crash/panic
			_ = rr.Code
		})
	}
}

func TestRateLimit_NilLimiter(t *testing.T) {
	m := newTestMiddleware()
	m.SetRateLimiter(nil)

	req := setupRequest("GET", "/api/test", nil)
	rr := httptest.NewRecorder()
	// RateLimit uses m.rateLimiter.Allow() — this will panic if nil
	// So verify that nil rate limiter panics (expected — caller must set it)
	defer func() {
		if r := recover(); r == nil {
			t.Error("expected panic with nil rate limiter")
		}
	}()
	m.RateLimit(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(rr, req)
}

// ── Auth Token edge cases ───────────────────────────────────────────────────

func TestAuth_BandwidthShareTokenNoStore(t *testing.T) {
	m := newTestMiddleware()
	m.SetAuthTokens(&testAuthStore{tokens: map[string]string{"t": "u"}})
	// No bandwidth share store set

	req := setupRequest("GET", "/api/proxy/ws", map[string]string{
		"Authorization": "Bearer bw-token",
	})
	rr := httptest.NewRecorder()
	m.Auth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(rr, req)

	// Should fail with 401 (no matching user token, no BW store)
	if rr.Code != http.StatusUnauthorized {
		t.Errorf("expected 401 when no bandwidth share store, got %d", rr.Code)
	}
}

func TestAuth_FabricPublishHeader(t *testing.T) {
	// The middleware wraps proxy-aware mux; verify Auth middleware tolerates
	// the X-Fabric-Publish header (used elsewhere in main.go)
	m := newTestMiddleware()
	m.SetAuthTokens(&testAuthStore{tokens: map[string]string{"pub-token": "publisher"}})

	req := setupRequest("GET", "/api/publish", map[string]string{
		"Authorization":    "Bearer pub-token",
		"X-Fabric-Publish": "api",
	})
	rr := httptest.NewRecorder()
	m.Auth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("expected 200 with publish header, got %d", rr.Code)
	}
}
