// Package middleware provides HTTP middleware for the Nexus Fabric Core server.
package middleware

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"

	"github.com/omega-vps/nexus/internal/auth"
	"strings"
	"time"

	"github.com/omega-vps/nexus/internal/ddos"
	"github.com/omega-vps/nexus/internal/mlbridge"
	"github.com/omega-vps/nexus/internal/waf"
)

// Key is a context key type for request-scoped values set by middleware.
type Key = auth.ContextKey

const (
	// ContextKeyUser is set by apiAuthMiddleware after successful auth.
	ContextKeyUser = auth.ContextKeyUser
)

// AuthTokenStore is the interface the auth middleware needs.
type AuthTokenStore interface {
	UserFor(bearer string) (string, bool)
	Verify(bearer string) bool
}

// RateLimiter is the interface the rate-limit middleware needs.
type RateLimiter interface {
	Allow(key string) bool
}

// BandwidthShareStore is the interface for bandwidth share token verification.
type BandwidthShareStore interface {
	Verify(bearer string) bool
}

// Middleware holds the dependencies for all HTTP middleware.
type Middleware struct {
	allowedOrigins  []string
	rateLimiter     RateLimiter
	authTokens      AuthTokenStore
	bandwidthShares BandwidthShareStore
	ddosEngine      *ddos.MiddlewareState
	wafEngine       *waf.Engine
	wafMLClient     *mlbridge.Client
}

// New creates a Middleware with the given dependencies.
func New() *Middleware { return &Middleware{} }

// SetAllowedOrigins sets the list of allowed CORS origins.
func (m *Middleware) SetAllowedOrigins(origins []string) { m.allowedOrigins = origins }

// SetRateLimiter sets the rate limiter.
func (m *Middleware) SetRateLimiter(rl RateLimiter) { m.rateLimiter = rl }

// SetAuthTokens sets the auth token store.
func (m *Middleware) SetAuthTokens(ats AuthTokenStore) { m.authTokens = ats }

// SetBandwidthShares sets the bandwidth share token store.
func (m *Middleware) SetBandwidthShares(bss BandwidthShareStore) { m.bandwidthShares = bss }

// SetDDoS sets the DDoS protection engine.
func (m *Middleware) SetDDoS(d *ddos.MiddlewareState) { m.ddosEngine = d }

// SetWAF sets the Web Application Firewall engine.
func (m *Middleware) SetWAF(w *waf.Engine) { m.wafEngine = w }

// SetWAFMLClient sets the optional ML Engine client for ML-enhanced WAF scoring.
// When set, requests that pass regex WAF are additionally scored by the ML model.
func (m *Middleware) SetWAFMLClient(c *mlbridge.Client) { m.wafMLClient = c }

// CORS returns a middleware that adds CORS headers.
func (m *Middleware) CORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin != "" {
			allowed := false
			if m.allowedOrigins == nil {
				u, err := url.Parse(origin)
				allowed = err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host == r.Host
			} else {
				for _, candidate := range m.allowedOrigins {
					if origin == candidate {
						allowed = true
						break
					}
				}
			}
			if !allowed {
				http.Error(w, "origin not allowed", http.StatusForbidden)
				return
			}
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Add("Vary", "Origin")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
			w.Header().Set("Access-Control-Allow-Credentials", "true")
			w.Header().Set("Access-Control-Max-Age", "86400")
		}
		if r.Method == "OPTIONS" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// RateLimit returns a middleware that rate-limits per client IP.
func (m *Middleware) RateLimit(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip := auth.ClientIP(r)
		if !m.rateLimiter.Allow(ip) {
			http.Error(w, "rate limit exceeded", http.StatusTooManyRequests)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// Auth returns a middleware requiring a valid Bearer token for /api/* endpoints.
func (m *Middleware) Auth(next http.Handler) http.Handler {
	publicAPIPaths := map[string]bool{
		"/api/invites/redeem":      true,
		"/api/invites/redeem-slot": true,
		"/api/micro/heartbeat":     true,
		"/api/micro/poll":          true,
		"/api/micro/result":        true,
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "OPTIONS" || !strings.HasPrefix(r.URL.Path, "/api/") {
			next.ServeHTTP(w, r)
			return
		}
		if publicAPIPaths[r.URL.Path] {
			next.ServeHTTP(w, r)
			return
		}
		bearer := auth.BearerToken(r)
		if r.URL.Path == "/api/proxy/ws" && m.bandwidthShares != nil && m.bandwidthShares.Verify(bearer) {
			ctx := auth.WithPrincipal(r.Context(), auth.Principal{Label: "bandwidth-share", Role: auth.RoleGuest})
			next.ServeHTTP(w, r.WithContext(ctx))
			return
		}
		principal := auth.Principal{}
		ok := false
		if store, typed := m.authTokens.(interface {
			PrincipalFor(string) (auth.Principal, bool)
		}); typed {
			principal, ok = store.PrincipalFor(bearer)
		} else if m.authTokens != nil {
			principal.Label, ok = m.authTokens.UserFor(bearer)
			principal.Role = auth.RoleGuest
			if principal.Label == auth.RoleAdmin {
				principal.Role = auth.RoleAdmin
			}
		}
		if !ok {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": "unauthorized"})
			return
		}
		if requiresAdministrator(r) && principal.Role != auth.RoleAdmin {
			http.Error(w, "administrator permission required", http.StatusForbidden)
			return
		}
		ctx := auth.WithPrincipal(r.Context(), principal)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// loggingResponseWriter captures the HTTP status code for structured logging.
type loggingResponseWriter struct {
	http.ResponseWriter
	statusCode int
}

func (lrw *loggingResponseWriter) WriteHeader(code int) {
	lrw.statusCode = code
	lrw.ResponseWriter.WriteHeader(code)
}

func (lrw *loggingResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hijacker, ok := lrw.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, fmt.Errorf("wrapped response writer does not support hijacking")
	}
	return hijacker.Hijack()
}

func (lrw *loggingResponseWriter) Flush() {
	if flusher, ok := lrw.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

// Log returns a middleware that logs every request in structured JSON format.
func (m *Middleware) Log(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		lrw := &loggingResponseWriter{ResponseWriter: w, statusCode: http.StatusOK}
		next.ServeHTTP(lrw, r)
		slog.Info("HTTP request",
			"method", r.Method,
			"path", r.URL.Path,
			"status", lrw.statusCode,
			"duration_ms", time.Since(start).Milliseconds(),
		)
	})
}

// ddosResponseWriter keeps a request lease until the handler returns, or
// transfers it to a successfully hijacked connection until that connection closes.
type ddosResponseWriter struct {
	http.ResponseWriter
	lease    *ddos.ConnectionLease
	hijacked net.Conn
}

func (w *ddosResponseWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *ddosResponseWriter) Flush() {
	_ = w.FlushError()
}

func (w *ddosResponseWriter) FlushError() error {
	return http.NewResponseController(w.ResponseWriter).Flush()
}

func (w *ddosResponseWriter) Push(target string, opts *http.PushOptions) error {
	if pusher, ok := w.ResponseWriter.(http.Pusher); ok {
		return pusher.Push(target, opts)
	}
	return http.ErrNotSupported
}

func (w *ddosResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	conn, rw, err := http.NewResponseController(w.ResponseWriter).Hijack()
	if err != nil {
		return nil, nil, err
	}
	w.hijacked = &ddosConn{Conn: conn, lease: w.lease}
	return w.hijacked, rw, nil
}

func (w *ddosResponseWriter) finish() {
	if w.hijacked == nil {
		w.lease.Release()
	}
}

func (w *ddosResponseWriter) abort() {
	if w.hijacked != nil {
		_ = w.hijacked.Close()
	} else {
		w.lease.Release()
	}
}

type ddosConn struct {
	net.Conn
	lease *ddos.ConnectionLease
}

func (c *ddosConn) Close() error {
	defer c.lease.Release()
	return c.Conn.Close()
}

// DDoS returns a middleware that checks each request against the DDoS protection
// engine. Suspicious IPs get blocked or challenged before reaching application logic.
func (m *Middleware) DDoS(next http.Handler) http.Handler {
	if m.ddosEngine == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip := auth.ClientIP(r)
		ip = ddos.ExtractIP(ip)

		result, lease := m.ddosEngine.BeginRequest(ip)
		owned := &ddosResponseWriter{ResponseWriter: w, lease: lease}
		completed := false
		defer func() {
			if !completed {
				owned.abort()
				return
			}
			owned.finish()
		}()
		w = owned

		// Feed request volume into anomaly detector for ML-augmented analysis
		// Content-Length approximates request size; feeds EWMA volume detector
		// When statistical anomaly exceeds 3-sigma, ML engine confirms (if wired)
		if r.ContentLength > 0 {
			m.ddosEngine.RecordTrafficVolume(ip, float64(r.ContentLength))
		}

		switch result.Action {
		case ddos.ActionBlock:
			w.Header().Set("X-DDoS-Status", "blocked")
			w.Header().Set("Retry-After", "900")
			http.Error(w, "request blocked by DDoS protection", http.StatusForbidden)
			return
		case ddos.ActionRateLimit:
			w.Header().Set("X-DDoS-Status", "rate_limited")
			w.Header().Set("Retry-After", "1")
			http.Error(w, "rate limit exceeded", http.StatusTooManyRequests)
			return
		case ddos.ActionChallenge:
			challenge := m.ddosEngine.IssueChallenge(ip)
			w.Header().Set("X-DDoS-Status", "challenge")
			w.Header().Set("X-PoW-Prefix", challenge.Prefix)
			w.Header().Set("X-PoW-Difficulty", fmt.Sprintf("%d", challenge.Difficulty))
			w.WriteHeader(http.StatusPreconditionRequired)
			json.NewEncoder(w).Encode(map[string]interface{}{
				"error":      "proof-of-work required",
				"prefix":     challenge.Prefix,
				"difficulty": challenge.Difficulty,
			})
			return
		default:
			next.ServeHTTP(w, r)
		}
		completed = true
	})
}

// WAF returns a middleware that inspects each request against the Web
// Application Firewall rule set. Blocks requests matching OWASP Top 10
// attack patterns (SQL injection, XSS, path traversal, etc.).
//
// When an ML client is configured via SetWAFMLClient, requests that pass
// the regex WAF are additionally scored by the ML model. If the ML model
// classifies the request as an attack with sufficient confidence, it is
// also blocked.
func (m *Middleware) WAF(next http.Handler) http.Handler {
	if m.wafEngine == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		uri := r.URL.RequestURI()
		results := m.wafEngine.InspectAll(uri, uri, "")
		if m.wafEngine.IsBlocked(results) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			json.NewEncoder(w).Encode(map[string]interface{}{
				"error":   "request blocked by WAF",
				"matches": results,
			})
			return
		}

		// ML-enhanced WAF scoring: if ML client is configured, score the
		// request body (or full URI if no body). Block if ML detects attack
		// with sufficient probability.
		if m.wafMLClient != nil {
			body, err := io.ReadAll(r.Body)
			if err == nil {
				r.Body = io.NopCloser(bytes.NewBuffer(body))

				requestStr := uri
				if len(body) > 0 {
					requestStr = string(body)
				}

				resp, err := m.wafMLClient.PredictWAF(mlbridge.WAFRequest{
					Request: requestStr,
				})
				if err != nil {
					// ML unavailable — log and fall through to regex result
					slog.Warn("WAF ML client unavailable, falling back to regex",
						slog.String("error", err.Error()),
						slog.String("uri", uri),
					)
				} else if resp.IsAttack && resp.Probability >= 0.7 {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusForbidden)
					json.NewEncoder(w).Encode(map[string]interface{}{
						"error":         "request blocked by WAF (ML)",
						"ml_score":      resp.Probability,
						"ml_confidence": resp.Confidence,
					})
					return
				}
			}
		}

		next.ServeHTTP(w, r)
	})
}

// CheckWebSocketOrigin validates the Origin header for WebSocket connections.
func (m *Middleware) CheckWebSocketOrigin(r *http.Request) bool {
	if m.allowedOrigins == nil {
		origin := r.Header.Get("Origin")
		if origin == "" {
			return true
		}
		scheme := "http"
		if r.TLS != nil {
			scheme = "https"
		}
		expected := fmt.Sprintf("%s://%s", scheme, r.Host)
		return origin == expected
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		return len(m.allowedOrigins) == 0
	}
	for _, allowed := range m.allowedOrigins {
		if origin == allowed {
			return true
		}
	}
	return false
}
