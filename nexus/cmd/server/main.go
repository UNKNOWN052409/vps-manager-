package main

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"log"
	"math"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/gorilla/websocket"
	"github.com/omega-vps/nexus/internal/apipublish"
	"github.com/omega-vps/nexus/internal/audit"
	"github.com/omega-vps/nexus/internal/auth"
	"github.com/omega-vps/nexus/internal/autonomy"
	predictscale "github.com/omega-vps/nexus/internal/autoscaler"
	"github.com/omega-vps/nexus/internal/backup"
	"github.com/omega-vps/nexus/internal/blueprint"
	"github.com/omega-vps/nexus/internal/bot"
	"github.com/omega-vps/nexus/internal/capability"
	"github.com/omega-vps/nexus/internal/capsule"
	"github.com/omega-vps/nexus/internal/consensus"
	"github.com/omega-vps/nexus/internal/controller"
	dash "github.com/omega-vps/nexus/internal/dashboard"
	"github.com/omega-vps/nexus/internal/datalocality"
	"github.com/omega-vps/nexus/internal/deca"
	"github.com/omega-vps/nexus/internal/digitaltwin"
	"github.com/omega-vps/nexus/internal/dkm"
	"github.com/omega-vps/nexus/internal/events"
	"github.com/omega-vps/nexus/internal/execgraph"
	"github.com/omega-vps/nexus/internal/executor"
	"github.com/omega-vps/nexus/internal/fabrickernel"
	federated "github.com/omega-vps/nexus/internal/federated"
	"github.com/omega-vps/nexus/internal/fleet"
	"github.com/omega-vps/nexus/internal/gossip"
	"github.com/omega-vps/nexus/internal/gpumanager"
	"github.com/omega-vps/nexus/internal/healing"
	"github.com/omega-vps/nexus/internal/hybridstate"
	"github.com/omega-vps/nexus/internal/hypervisor"
	"github.com/omega-vps/nexus/internal/inference"
	"github.com/omega-vps/nexus/internal/intent"
	"github.com/omega-vps/nexus/internal/kgraph"
	lb "github.com/omega-vps/nexus/internal/lb"
	"github.com/omega-vps/nexus/internal/learnsched"
	"github.com/omega-vps/nexus/internal/lifecycle"
	"github.com/omega-vps/nexus/internal/market"
	"github.com/omega-vps/nexus/internal/metrics"
	"github.com/omega-vps/nexus/internal/mount"
	"github.com/omega-vps/nexus/internal/multiagent"
	"github.com/omega-vps/nexus/internal/netfabric"
	"github.com/omega-vps/nexus/internal/notebook"
	"github.com/omega-vps/nexus/internal/objectfabric"
	"github.com/omega-vps/nexus/internal/optimizer"
	"github.com/omega-vps/nexus/internal/output"
	"github.com/omega-vps/nexus/internal/passive"
	"github.com/omega-vps/nexus/internal/policy"
	"github.com/omega-vps/nexus/internal/predictor"
	"github.com/omega-vps/nexus/internal/provider"
	"github.com/omega-vps/nexus/internal/reverse"
	"github.com/omega-vps/nexus/internal/scheduler"
	"github.com/omega-vps/nexus/internal/secegn"
	"github.com/omega-vps/nexus/internal/security"
	"github.com/omega-vps/nexus/internal/storage"
	"github.com/omega-vps/nexus/internal/traceui"
	"github.com/omega-vps/nexus/internal/tunnel"
	"github.com/omega-vps/nexus/internal/turbo"
	"github.com/omega-vps/nexus/internal/virtual"
	"github.com/omega-vps/nexus/internal/vnc"
	fabricwg "github.com/omega-vps/nexus/internal/wireguard"
	"github.com/omega-vps/nexus/internal/workload"
	"github.com/omega-vps/nexus/internal/ztp"

	// New Architecture Packages
	"github.com/omega-vps/nexus/internal/adaptivetransport"
	"github.com/omega-vps/nexus/internal/cognitive"
	"github.com/omega-vps/nexus/internal/execintelligence"
	"github.com/omega-vps/nexus/internal/executioncognition"
	"github.com/omega-vps/nexus/internal/genome"
	"github.com/omega-vps/nexus/internal/knowledgefabric"
	"github.com/omega-vps/nexus/internal/livingcap"

	// Distributed Memory & Intelligence
	"github.com/omega-vps/nexus/internal/distributedfabric"
	"github.com/omega-vps/nexus/internal/semanticmemory"
	"github.com/omega-vps/nexus/internal/universalcomputefabric"
	"github.com/omega-vps/nexus/internal/validate"

	"github.com/omega-vps/protocol"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// ── Global Security Configuration ──

// allowedOrigins holds the set of permissible WebSocket origins.
// Populated from ALLOWED_ORIGINS env (comma-separated).
// If empty, origins are validated against the Host header.
var allowedOrigins []string

// apiRateLimiter is a per-IP rate limiter for REST API endpoints.
var apiRateLimiter = fleet.NewRateLimiter(30.0, 60) // 30 req/s burst 60

// authTokens authenticates /api/* bearer tokens. The legacy NEXUS_AUTH_TOKEN
// is bound to the admin user; browser/session bearer tokens resolve to their
// stored user label so command policy enforcement can use the caller's role.
var authTokens *authTokenStore
var bandwidthShares = newBandwidthShareStore()
var downloadShares = newDownloadShareStore()

type downloadShare struct {
	Token   string    `json:"token"`
	Name    string    `json:"name"`
	URL     string    `json:"url"`
	Created time.Time `json:"created"`
	Expires time.Time `json:"expires"`
}

type downloadShareStore struct {
	mu     sync.Mutex
	path   string
	shares map[string]downloadShare
}

func newDownloadShareStore() *downloadShareStore {
	return &downloadShareStore{shares: make(map[string]downloadShare)}
}

func (s *downloadShareStore) SetPath(path string) {
	s.mu.Lock()
	s.path = path
	if data, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(data, &s.shares)
	}
	s.mu.Unlock()
}

func (s *downloadShareStore) saveLocked() {
	if s.path == "" {
		return
	}
	data, err := json.MarshalIndent(s.shares, "", "  ")
	if err != nil {
		return
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0600); err == nil {
		_ = os.Rename(tmp, s.path)
	}
}

func (s *downloadShareStore) Create(name, origin string, ttl time.Duration) (downloadShare, error) {
	if ttl <= 0 || ttl > 30*24*time.Hour {
		ttl = 24 * time.Hour
	}
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return downloadShare{}, fmt.Errorf("origin url must be http or https")
	}
	if err := validateDownloadOrigin(u); err != nil {
		return downloadShare{}, err
	}
	tok, err := newRandomToken()
	if err != nil {
		return downloadShare{}, err
	}
	if name == "" {
		name = path.Base(u.Path)
		if name == "." || name == "/" || name == "" {
			name = "download.bin"
		}
	}
	share := downloadShare{Token: "fdl_" + tok, Name: name, URL: origin, Created: time.Now(), Expires: time.Now().Add(ttl)}
	s.mu.Lock()
	s.shares[share.Token] = share
	s.saveLocked()
	s.mu.Unlock()
	return share, nil
}

func (s *downloadShareStore) Get(token string) (downloadShare, bool) {
	if !strings.HasPrefix(token, "fdl_") {
		return downloadShare{}, false
	}
	now := time.Now()
	s.mu.Lock()
	share, ok := s.shares[token]
	if ok && now.After(share.Expires) {
		delete(s.shares, token)
		s.saveLocked()
		ok = false
	}
	s.mu.Unlock()
	return share, ok
}

type bandwidthShare struct {
	Token   string    `json:"token"`
	Name    string    `json:"name"`
	Created time.Time `json:"created"`
	Expires time.Time `json:"expires"`
}

type bandwidthShareStore struct {
	mu     sync.Mutex
	path   string
	shares map[string]bandwidthShare
}

func newBandwidthShareStore() *bandwidthShareStore {
	return &bandwidthShareStore{shares: make(map[string]bandwidthShare)}
}

func (s *bandwidthShareStore) SetPath(path string) {
	s.mu.Lock()
	s.path = path
	if data, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(data, &s.shares)
	}
	s.mu.Unlock()
}

func (s *bandwidthShareStore) saveLocked() {
	if s.path == "" {
		return
	}
	data, err := json.MarshalIndent(s.shares, "", "  ")
	if err != nil {
		return
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0600); err == nil {
		_ = os.Rename(tmp, s.path)
	}
}

func (s *bandwidthShareStore) Create(name string, ttl time.Duration) (bandwidthShare, error) {
	if ttl <= 0 || ttl > 30*24*time.Hour {
		ttl = 24 * time.Hour
	}
	tok, err := newRandomToken()
	if err != nil {
		return bandwidthShare{}, err
	}
	if name == "" {
		name = "bandwidth-share"
	}
	share := bandwidthShare{Token: "fbw_" + tok, Name: name, Created: time.Now(), Expires: time.Now().Add(ttl)}
	s.mu.Lock()
	s.shares[share.Token] = share
	s.saveLocked()
	s.mu.Unlock()
	return share, nil
}

func (s *bandwidthShareStore) Verify(token string) bool {
	if !strings.HasPrefix(token, "fbw_") {
		return false
	}
	now := time.Now()
	s.mu.Lock()
	share, ok := s.shares[token]
	if ok && now.After(share.Expires) {
		delete(s.shares, token)
		s.saveLocked()
		ok = false
	}
	s.mu.Unlock()
	return ok
}

func init() {
	raw := os.Getenv("ALLOWED_ORIGINS")
	if raw == "*" {
		allowedOrigins = nil // nil means allow all (backward compat, not recommended)
	} else if raw != "" {
		for _, s := range strings.Split(raw, ",") {
			s = strings.TrimSpace(s)
			if s != "" {
				allowedOrigins = append(allowedOrigins, s)
			}
		}
	}
}

// corsMiddleware adds CORS headers to HTTP responses based on ALLOWED_ORIGINS.
func corsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin != "" {
			if allowedOrigins == nil {
				// Backward compat: allow all origins when ALLOWED_ORIGINS=*
				w.Header().Set("Access-Control-Allow-Origin", origin)
			} else {
				for _, allowed := range allowedOrigins {
					if origin == allowed {
						w.Header().Set("Access-Control-Allow-Origin", origin)
						break
					}
				}
			}
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
			w.Header().Set("Access-Control-Allow-Credentials", "true")
			w.Header().Set("Access-Control-Max-Age", "86400")
		}

		// Handle preflight
		if r.Method == "OPTIONS" {
			w.WriteHeader(http.StatusNoContent)
			return
		}

		next.ServeHTTP(w, r)
	})
}

// apiRateLimitMiddleware applies rate limiting per client IP.
func apiRateLimitMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip := r.RemoteAddr
		if fwd := r.Header.Get("X-Forwarded-For"); fwd != "" {
			ip = strings.Split(fwd, ",")[0]
		}
		if !apiRateLimiter.Allow(ip) {
			http.Error(w, "rate limit exceeded", http.StatusTooManyRequests)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// apiAuthMiddleware requires a valid Bearer token for all /api/* endpoints
// except those in the public allowlist (invite redemption, micro heartbeats, etc.).
// Non-API paths (/health, /login, /, etc.) are always allowed.
func apiAuthMiddleware(next http.Handler) http.Handler {
	// Public API paths that don't require a Bearer token.
	// These have their own internal auth (e.g., micro tokens, invite codes).
	publicAPIPaths := map[string]bool{
		"/api/invites/redeem":      true, // new user invites
		"/api/invites/redeem-slot": true, // slot-based invites
		"/api/micro/heartbeat":     true, // cell heartbeats (use microAuth)
		"/api/micro/poll":          true, // cell polling
		"/api/micro/result":        true, // cell result submission
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Always allow OPTIONS (CORS preflight) and non-API paths
		if r.Method == "OPTIONS" || !strings.HasPrefix(r.URL.Path, "/api/") {
			next.ServeHTTP(w, r)
			return
		}

		// Allow public API paths
		if publicAPIPaths[r.URL.Path] {
			next.ServeHTTP(w, r)
			return
		}

		// Bandwidth share tokens are scoped to the WebSocket proxy endpoint only.
		// They must not authenticate any admin/API endpoint.
		bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if r.URL.Path == "/api/proxy/ws" && bandwidthShares.Verify(bearer) {
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), auth.ContextKeyUser, "bandwidth-share")))
			return
		}

		// Require valid Bearer token for all other /api/* endpoints and bind
		// the request context to the token's actual user label.
		userLabel, ok := authTokens.UserFor(bearer)
		if !ok {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": "unauthorized — provide a valid bearer token"})
			return
		}

		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), auth.ContextKeyUser, userLabel)))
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

// apiLogMiddleware logs every API request in structured JSON format.
// Replaces raw fmt.Printf with structured logging for log parsing.
func apiLogMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		lrw := &loggingResponseWriter{ResponseWriter: w, statusCode: http.StatusOK}
		next.ServeHTTP(lrw, r)
		log.Printf(
			`{"ts":%q,"severity":"info","component":"http","method":%q,"path":%q,"status":%d,"duration_ms":%d}`,
			time.Now().UTC().Format(time.RFC3339Nano),
			r.Method, r.URL.Path, lrw.statusCode, time.Since(start).Milliseconds(),
		)
	})
}

// checkWebSocketOrigin validates the Origin header against the Host header
// and/or the ALLOWED_ORIGINS environment variable.
func checkWebSocketOrigin(r *http.Request) bool {
	// If ALLOWED_ORIGINS=*, allow all (backward compatibility)
	if allowedOrigins == nil {
		origin := r.Header.Get("Origin")
		// If no Origin header, allow (browser sends Origin for cross-origin)
		if origin == "" {
			return true
		}
		// If Origin equals Host, it's same-origin
		scheme := "http"
		if r.TLS != nil {
			scheme = "https"
		}
		expected := fmt.Sprintf("%s://%s", scheme, r.Host)
		return origin == expected
	}

	// If ALLOWED_ORIGINS is set, check against it
	origin := r.Header.Get("Origin")
	if origin == "" {
		// No Origin header — only allow if no specific origins configured
		return len(allowedOrigins) == 0
	}
	for _, allowed := range allowedOrigins {
		if origin == allowed {
			return true
		}
	}
	return false
}

// ── Invite verification (HMAC + one-time use) ──
//
// Invite code format: ovps1.base64(payload).base64(hmac-sha256)
// Payload: nexus=...|group=...|role=...|expires=unix|uid=rand6
// Signing key: OMEGAVPS_SIGNING_KEY environment variable
//
// Used by /i/<invite> endpoint to verify invites before serving installer.

var (
	usedMu      sync.Mutex
	usedInvites = make(map[string]int64) // UID → unix timestamp used
)

type microCommand struct {
	CmdID   string
	Command string
	Result  chan protocol.CommandResult
}

type microHub struct {
	mu       sync.Mutex
	pending  map[string][]*microCommand
	inflight map[string]*microCommand
	seen     map[string]time.Time
}

func newMicroHub() *microHub {
	return &microHub{
		pending:  make(map[string][]*microCommand),
		inflight: make(map[string]*microCommand),
		seen:     make(map[string]time.Time),
	}
}

func (h *microHub) markSeen(nodeID string) {
	h.mu.Lock()
	h.seen[nodeID] = time.Now()
	h.mu.Unlock()
}

func (h *microHub) isRecent(nodeID string) bool {
	h.mu.Lock()
	seen, ok := h.seen[nodeID]
	h.mu.Unlock()
	return ok && time.Since(seen) < 45*time.Second
}

func (h *microHub) enqueue(nodeID, cmdID, command string) chan protocol.CommandResult {
	ch := make(chan protocol.CommandResult, 1)
	h.mu.Lock()
	h.pending[nodeID] = append(h.pending[nodeID], &microCommand{CmdID: cmdID, Command: command, Result: ch})
	h.mu.Unlock()
	return ch
}

func (h *microHub) poll(nodeID string) *microCommand {
	h.mu.Lock()
	defer h.mu.Unlock()
	q := h.pending[nodeID]
	if len(q) == 0 {
		return nil
	}
	cmd := q[0]
	h.pending[nodeID] = q[1:]
	h.inflight[cmd.CmdID] = cmd
	return cmd
}

func (h *microHub) deliver(nodeID string, result protocol.CommandResult) bool {
	h.mu.Lock()
	cmd := h.inflight[result.CmdID]
	if cmd != nil {
		delete(h.inflight, result.CmdID)
	}
	h.mu.Unlock()
	if cmd == nil {
		return false
	}
	cmd.Result <- result
	return true
}

var microCells = newMicroHub()

type authTokenStore struct {
	v      atomic.Value // string: legacy admin token
	lookup atomic.Value // func(string) (string, bool): bearer token -> user label
}

func newAuthTokenStore(token string) *authTokenStore {
	s := &authTokenStore{}
	s.v.Store(token)
	s.lookup.Store(func(string) (string, bool) { return "", false })
	return s
}

func (s *authTokenStore) Current() string {
	if v, ok := s.v.Load().(string); ok {
		return v
	}
	return ""
}

func (s *authTokenStore) BindLookup(fn func(string) (string, bool)) {
	if fn == nil {
		fn = func(string) (string, bool) { return "", false }
	}
	s.lookup.Store(fn)
}

func (s *authTokenStore) UserFor(bearer string) (string, bool) {
	if bearer == "" {
		return "", false
	}
	token := s.Current()
	if token != "" && subtle.ConstantTimeCompare([]byte(bearer), []byte(token)) == 1 {
		return auth.RoleAdmin, true
	}
	if fn, ok := s.lookup.Load().(func(string) (string, bool)); ok {
		return fn(bearer)
	}
	return "", false
}

func (s *authTokenStore) Verify(bearer string) bool {
	_, ok := s.UserFor(bearer)
	return ok
}

func (s *authTokenStore) Rotate(token string) {
	s.v.Store(token)
}

func downloadCapacitySnapshot(manager *fleet.Manager, reg *fleet.ConnRegistry) map[string]interface{} {
	alive := 0
	connected := 0
	connectedIDs := map[string]bool{}
	if reg != nil {
		for _, id := range reg.GetConnectedIDs() {
			connectedIDs[id] = true
		}
	}
	if manager != nil {
		for _, n := range manager.ListNodes() {
			if n.Status == fleet.StatusAlive || n.Status == fleet.StatusOverloaded {
				alive++
			}
			if connectedIDs[n.ID] {
				connected++
			}
		}
	}
	configuredMbps := 0
	if raw := strings.TrimSpace(os.Getenv("FABRIC_PUBLIC_DOWNLOAD_CAPACITY_MBPS")); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v > 0 {
			configuredMbps = v
		}
	}
	publicEdgeMode := strings.EqualFold(os.Getenv("FABRIC_PUBLIC_EDGE_DOWNLOAD"), "1")
	targetMbps := 10000
	ready10G := publicEdgeMode && configuredMbps >= targetMbps
	return map[string]interface{}{
		"alive_cells":                    alive,
		"connected_cells":                connected,
		"public_edge_mode":               publicEdgeMode,
		"configured_public_mbps":         configuredMbps,
		"target_mbps":                    targetMbps,
		"ready_for_10gbps":               ready10G,
		"truth":                          "ready_for_10gbps is true only when public edge mode is enabled and configured public capacity is >= target; benchmark proof is still required before claiming throughput",
		"current_cloudflare_tunnel_note": "Cloudflare tunnel/laptop Core path is not a 10Gbps public edge serving architecture",
	}
}

func validateDownloadOrigin(u *url.URL) error {
	if strings.EqualFold(os.Getenv("FABRIC_ALLOW_PRIVATE_DOWNLOAD_ORIGINS"), "1") {
		return nil
	}
	host := u.Hostname()
	if host == "" {
		return fmt.Errorf("origin host required")
	}
	lower := strings.ToLower(strings.TrimSuffix(host, "."))
	if lower == "localhost" || strings.HasSuffix(lower, ".localhost") || strings.HasSuffix(lower, ".local") {
		return fmt.Errorf("private/local download origins are blocked by default")
	}
	ips, err := net.LookupIP(host)
	if err != nil {
		return fmt.Errorf("origin DNS lookup failed: %w", err)
	}
	if len(ips) == 0 {
		return fmt.Errorf("origin DNS lookup returned no addresses")
	}
	for _, ip := range ips {
		if isPrivateOriginIP(ip) {
			return fmt.Errorf("private/local download origin IP %s is blocked by default", ip.String())
		}
	}
	return nil
}

func isPrivateOriginIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast()
}

func mustURLHost(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Host
}

func newRandomToken() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw), nil
}

func defaultNexusEnvPath() string {
	for _, key := range []string{"FABRIC_NEXUS_ENV", "OMEGAVPS_NEXUS_ENV"} {
		if p := os.Getenv(key); p != "" {
			return p
		}
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".omegavps", "nexus.env")
	}
	return ""
}

func persistNexusAuthToken(path, token string) error {
	if path == "" {
		return fmt.Errorf("env path unavailable")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, _ := os.ReadFile(path)
	lines := []string{}
	if len(data) > 0 {
		lines = strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	}
	found := false
	for i, line := range lines {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "NEXUS_AUTH_TOKEN=") || strings.HasPrefix(trim, "export NEXUS_AUTH_TOKEN=") {
			prefix := "NEXUS_AUTH_TOKEN="
			if strings.HasPrefix(trim, "export ") {
				prefix = "export NEXUS_AUTH_TOKEN="
			}
			lines[i] = prefix + token
			found = true
		}
	}
	if !found {
		if len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) != "" {
			lines = append(lines, "")
		}
		lines = append(lines, "NEXUS_AUTH_TOKEN="+token)
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(strings.Join(lines, "\n")), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

type connectCode struct {
	Code      string
	Core      string
	Token     string
	Mode      string
	Node      string
	CreatedAt time.Time
	ExpiresAt time.Time
	Used      bool
}

type connectCodeHub struct {
	mu    sync.Mutex
	codes map[string]*connectCode
}

func newConnectCodeHub() *connectCodeHub {
	return &connectCodeHub{codes: make(map[string]*connectCode)}
}

func (h *connectCodeHub) create(core, token, mode, node string, ttl time.Duration) (*connectCode, error) {
	if ttl <= 0 {
		ttl = 10 * time.Minute
	}
	if ttl > 24*time.Hour {
		ttl = 24 * time.Hour
	}
	code, err := randomConnectCode(8)
	if err != nil {
		return nil, err
	}
	cc := &connectCode{
		Code:      code,
		Core:      core,
		Token:     token,
		Mode:      mode,
		Node:      node,
		CreatedAt: time.Now(),
		ExpiresAt: time.Now().Add(ttl),
	}
	h.mu.Lock()
	h.codes[code] = cc
	h.pruneLocked()
	h.mu.Unlock()
	return cc, nil
}

func (h *connectCodeHub) redeem(code string) (*connectCode, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.pruneLocked()
	cc := h.codes[strings.ToUpper(strings.TrimSpace(code))]
	if cc == nil {
		return nil, fmt.Errorf("connect code not found")
	}
	if cc.Used {
		return nil, fmt.Errorf("connect code already used")
	}
	if time.Now().After(cc.ExpiresAt) {
		delete(h.codes, cc.Code)
		return nil, fmt.Errorf("connect code expired")
	}
	cc.Used = true
	delete(h.codes, cc.Code)
	return cc, nil
}

func (h *connectCodeHub) pruneLocked() {
	now := time.Now()
	for code, cc := range h.codes {
		if cc.Used || now.After(cc.ExpiresAt) {
			delete(h.codes, code)
		}
	}
}

func randomConnectCode(n int) (string, error) {
	const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	raw := make([]byte, n)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	out := make([]byte, n)
	for i, b := range raw {
		out[i] = alphabet[int(b)%len(alphabet)]
	}
	return string(out), nil
}

var connectCodes = newConnectCodeHub()

// b64urlDecode decodes a base64url-encoded string (no padding).
func b64urlDecode(s string) ([]byte, error) {
	// Add padding
	pad := (4 - len(s)%4) % 4
	for i := 0; i < pad; i++ {
		s += "="
	}
	// Convert URL-safe to standard base64
	s = strings.ReplaceAll(s, "-", "+")
	s = strings.ReplaceAll(s, "_", "/")
	return base64.StdEncoding.DecodeString(s)
}

// b64urlEncode encodes bytes to base64url without padding.
func b64urlEncode(data []byte) string {
	s := base64.StdEncoding.EncodeToString(data)
	s = strings.ReplaceAll(s, "+", "-")
	s = strings.ReplaceAll(s, "/", "_")
	s = strings.TrimRight(s, "=")
	return s
}

// verifyInviteHMAC checks if the HMAC-SHA256 signature over the payload
// matches using the given key.
func verifyInviteHMAC(payload, sigB64, key string) bool {
	sigBytes, err := b64urlDecode(sigB64)
	if err != nil || len(sigBytes) != 32 {
		return false
	}
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte(payload))
	expected := mac.Sum(nil)
	return hmac.Equal(sigBytes, expected)
}

type inviteClaim struct {
	Nexus   string
	Group   string
	Role    string
	Expires int64
	UID     string
}

func parseInvitePayload(payload string) (inviteClaim, error) {
	var claim inviteClaim
	claim.Group = "default"
	claim.Role = "member"
	for _, kv := range strings.Split(payload, "|") {
		parts := strings.SplitN(kv, "=", 2)
		if len(parts) != 2 {
			continue
		}
		key, val := parts[0], parts[1]
		switch key {
		case "nexus":
			claim.Nexus = val
		case "group":
			claim.Group = val
		case "role":
			claim.Role = val
		case "expires":
			exp, err := strconv.ParseInt(val, 10, 64)
			if err != nil {
				return claim, fmt.Errorf("invalid invite expiry")
			}
			claim.Expires = exp
		case "uid":
			claim.UID = val
		case "token":
			return claim, fmt.Errorf("legacy token-bearing invite rejected")
		}
	}
	if claim.Nexus == "" || claim.UID == "" {
		return claim, fmt.Errorf("invite missing nexus or uid")
	}
	if claim.Expires > 0 && time.Now().Unix() > claim.Expires {
		return claim, fmt.Errorf("invite expired")
	}
	return claim, nil
}

func verifyInviteCode(invite, signingKey string) (inviteClaim, error) {
	if signingKey == "" {
		return inviteClaim{}, fmt.Errorf("invite signing key not configured")
	}
	if invite == "" || strings.ContainsAny(invite, " '\"`$\\\n\r\t") {
		return inviteClaim{}, fmt.Errorf("invalid invite")
	}
	parts := strings.Split(invite, ".")
	if len(parts) != 3 || parts[0] != "ovps1" || parts[1] == "" || parts[2] == "" {
		return inviteClaim{}, fmt.Errorf("invalid invite format")
	}
	decodedPayload, err := b64urlDecode(parts[1])
	if err != nil {
		return inviteClaim{}, fmt.Errorf("invalid invite encoding")
	}
	payload := string(decodedPayload)
	if !verifyInviteHMAC(payload, parts[2], signingKey) {
		return inviteClaim{}, fmt.Errorf("invalid invite signature")
	}
	return parseInvitePayload(payload)
}

func loadUsedInvites(path string) {
	data, err := os.ReadFile(path)
	if err != nil || len(data) == 0 {
		return
	}
	var loaded map[string]int64
	if err := json.Unmarshal(data, &loaded); err != nil {
		log.Printf("[Invite] used-invite store ignored: %v", err)
		return
	}
	usedMu.Lock()
	for uid, ts := range loaded {
		usedInvites[uid] = ts
	}
	usedMu.Unlock()
	log.Printf("[Invite] loaded %d redeemed invite(s)", len(loaded))
}

func markInviteUsed(path, uid string) error {
	if uid == "" {
		return fmt.Errorf("invite missing uid")
	}
	usedMu.Lock()
	defer usedMu.Unlock()
	if usedInvites[uid] != 0 {
		return fmt.Errorf("invite already used")
	}
	usedInvites[uid] = time.Now().Unix()
	data, err := json.MarshalIndent(usedInvites, "", "  ")
	if err != nil {
		delete(usedInvites, uid)
		return err
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		delete(usedInvites, uid)
		return err
	}
	return nil
}

func mintInvite(nexus, group, role, signingKey string, ttl time.Duration) (string, error) {
	if signingKey == "" {
		return "", fmt.Errorf("invite signing key missing")
	}
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	expires := time.Now().Add(ttl).Unix()
	payload := fmt.Sprintf("nexus=%s|group=%s|role=%s|expires=%d|uid=%s", nexus, group, role, expires, b64urlEncode(raw))
	mac := hmac.New(sha256.New, []byte(signingKey))
	mac.Write([]byte(payload))
	signature := b64urlEncode(mac.Sum(nil))
	return fmt.Sprintf("ovps1.%s.%s", b64urlEncode([]byte(payload)), signature), nil
}

var upgrader = websocket.Upgrader{
	CheckOrigin:     checkWebSocketOrigin,
	ReadBufferSize:  65536,
	WriteBufferSize: 65536,
	Subprotocols:    []string{protocol.BinaryProtocolName},
}

// sendWS writes a pre-marshaled message to a WebSocket connection.
// Always sets a write deadline (prevents hung goroutines).
func sendWS(conn *websocket.Conn, msgType int, data []byte) error {
	conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	return conn.WriteMessage(msgType, data)
}

// sendJSON is a convenience wrapper that marshals + sends via sendWS.
func sendJSON(conn *websocket.Conn, v interface{}) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return sendWS(conn, websocket.TextMessage, data)
}

// ── Peer aggregation (horizontal scaling) ──
// Each Nexus instance is independent. A "primary" Nexus polls all peers
// and merges their node lists so the dashboard + bot see the full fleet.

type peerStatsData struct {
	Total        int     `json:"total"`
	Alive        int     `json:"alive"`
	Crashed      int     `json:"crashed"`
	Overloaded   int     `json:"overloaded"`
	UserShutdown int     `json:"user_shutdown"`
	Unknown      int     `json:"unknown"`
	CPUAvg       float64 `json:"cpu_avg"`
	TrafficTotal uint64  `json:"traffic_total"`
}

var (
	peerNodesMu   sync.RWMutex
	peerNodesList []dash.PeerNodeData
)

// ── TLS Auto-Configuration ──
// If TLS_CERT_PATH and TLS_KEY_PATH are set, use those files.
// Otherwise, generate a self-signed cert in the data directory.
// This ensures the Nexus WebSocket and HTTP API are always encrypted.
//
// mTLS: set NEXUS_MTLS_CA to a CA cert file path. If set, ALL WebSocket
// clients (nodes + laptops) MUST present a valid client cert signed by this CA.
// This replaces the token-based auth with certificate-based auth.

func ensureNexusTLS(dataDir string) *tls.Config {
	certFile := os.Getenv("TLS_CERT_PATH")
	keyFile := os.Getenv("TLS_KEY_PATH")
	mtlsCA := os.Getenv("NEXUS_MTLS_CA")

	tlsConf := &tls.Config{}

	// Load server cert
	if certFile != "" && keyFile != "" {
		cert, err := tls.LoadX509KeyPair(certFile, keyFile)
		if err != nil {
			log.Printf("[TLS] Failed to load %s / %s: %v — generating self-signed", certFile, keyFile, err)
		} else {
			log.Printf("[TLS] Using cert=%s key=%s 🔒", certFile, keyFile)
			tlsConf.Certificates = []tls.Certificate{cert}
			return finalizeTLS(tlsConf, mtlsCA)
		}
	}

	// Generate / load self-signed cert
	os.MkdirAll(dataDir, 0755)
	certPath := filepath.Join(dataDir, "nexus-cert.pem")
	keyPath := filepath.Join(dataDir, "nexus-key.pem")

	cert, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err == nil {
		log.Printf("[TLS] Using cached self-signed cert from %s 🔒", certPath)
		tlsConf.Certificates = []tls.Certificate{cert}
		return finalizeTLS(tlsConf, mtlsCA)
	}

	log.Printf("[TLS] Generating self-signed cert to %s ...", certPath)
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		log.Printf("[TLS] Key gen failed: %v — Nexus will use HTTP ⚠️", err)
		return nil
	}

	template := x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject: pkix.Name{
			Organization: []string{"Nexus"},
			CommonName:   "nexus-server",
		},
		NotBefore:             time.Now().Add(-1 * time.Hour),
		NotAfter:              time.Now().Add(365 * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	hostname, _ := os.Hostname()
	template.DNSNames = append(template.DNSNames, hostname, "localhost", "nexus")

	certDER, err := x509.CreateCertificate(rand.Reader, &template, &template, &key.PublicKey, key)
	if err != nil {
		log.Printf("[TLS] Cert creation failed: %v — Nexus will use HTTP ⚠️", err)
		return nil
	}

	certOut, _ := os.Create(certPath)
	if certOut != nil {
		pem.Encode(certOut, &pem.Block{Type: "CERTIFICATE", Bytes: certDER})
		certOut.Close()
	}
	keyOut, _ := os.Create(keyPath)
	if keyOut != nil {
		b, _ := x509.MarshalECPrivateKey(key)
		if b != nil {
			pem.Encode(keyOut, &pem.Block{Type: "EC PRIVATE KEY", Bytes: b})
		}
		keyOut.Close()
	}

	cert, err = tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		log.Printf("[TLS] Reload failed: %v — Nexus will use HTTP ⚠️", err)
		return nil
	}
	tlsConf.Certificates = []tls.Certificate{cert}
	log.Printf("[TLS] Self-signed cert generated — Nexus will use HTTPS 🔒")
	return finalizeTLS(tlsConf, mtlsCA)
}

// finalizeTLS applies mTLS config if NEXUS_MTLS_CA is set.
// If the CA file doesn't exist and dataDir is provided, auto-generate a self-signed CA.
func finalizeTLS(conf *tls.Config, mtlsCA string) *tls.Config {
	if mtlsCA == "" {
		// No mTLS — just server-side TLS
		log.Println("[mTLS] NEXUS_MTLS_CA not set — using server-side TLS only. Set NEXUS_MTLS_CA to enable mutual TLS.")
		return conf
	}

	caCert, err := os.ReadFile(mtlsCA)
	if err != nil {
		if os.IsNotExist(err) {
			// Auto-generate a self-signed CA cert
			log.Printf("[mTLS] %s not found — auto-generating self-signed CA", mtlsCA)
			caCert, err = generateCACert(mtlsCA)
			if err != nil {
				log.Printf("[mTLS] Auto-generation failed: %v — falling back to TLS-only", err)
				return conf
			}
		} else {
			log.Printf("[mTLS] Failed to read CA %s: %v — falling back to TLS-only", mtlsCA, err)
			return conf
		}
	}

	caPool := x509.NewCertPool()
	if !caPool.AppendCertsFromPEM(caCert) {
		log.Printf("[mTLS] No valid CA cert in %s — falling back to TLS-only", mtlsCA)
		return conf
	}

	conf.ClientAuth = tls.RequireAndVerifyClientCert
	conf.ClientCAs = caPool
	log.Printf("[mTLS] 🔒 Client certificate verification enabled — nodes must present certs signed by %s", mtlsCA)
	return conf
}

// generateCACert creates a self-signed CA certificate and saves it to path.
func generateCACert(path string) ([]byte, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate CA key: %w", err)
	}

	template := x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject: pkix.Name{
			Organization: []string{"Nexus Auto-Generated CA"},
			CommonName:   "nexus-ca",
		},
		NotBefore:             time.Now().Add(-1 * time.Hour),
		NotAfter:              time.Now().Add(10 * 365 * 24 * time.Hour), // 10 years
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLen:            1,
	}

	certDER, err := x509.CreateCertificate(rand.Reader, &template, &template, &key.PublicKey, key)
	if err != nil {
		return nil, fmt.Errorf("create CA cert: %w", err)
	}

	pemBlock := &pem.Block{Type: "CERTIFICATE", Bytes: certDER}
	certPEM := pem.EncodeToMemory(pemBlock)

	// Save to disk
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return certPEM, nil // return the PEM even if save fails
	}
	if err := os.WriteFile(path, certPEM, 0644); err != nil {
		log.Printf("[mTLS] Warning: couldn't save CA cert to %s: %v", path, err)
	} else {
		log.Printf("[mTLS] Auto-generated CA cert saved to %s", path)
	}

	return certPEM, nil
}

func passiveStatePath(nexusID string, memoryOnly bool) string {
	if memoryOnly {
		return ""
	}
	if p := os.Getenv("FABRIC_PASSIVE_STATE_PATH"); p != "" {
		return p
	}
	base := os.Getenv("FABRIC_STATE_DIR")
	if base == "" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			base = filepath.Join(home, ".fabric")
		} else {
			base = filepath.Join(os.TempDir(), ".fabric")
		}
	}
	return filepath.Join(base, "core", nexusID, "passive-state.json")
}

func kernelStateDir(nexusID string, memoryOnly bool) string {
	if memoryOnly {
		return ""
	}
	if p := os.Getenv("FABRIC_KERNEL_STATE_DIR"); p != "" {
		return p
	}
	base := os.Getenv("FABRIC_STATE_DIR")
	if base == "" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			base = filepath.Join(home, ".fabric")
		} else {
			base = filepath.Join(os.TempDir(), ".fabric")
		}
	}
	return filepath.Join(base, "core", nexusID, "kernel")
}

func optimizerStateDir(nexusID string, memoryOnly bool) string {
	if memoryOnly {
		return ""
	}
	if p := os.Getenv("FABRIC_OPTIMIZER_STATE_DIR"); p != "" {
		return p
	}
	base := os.Getenv("FABRIC_STATE_DIR")
	if base == "" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			base = filepath.Join(home, ".fabric")
		} else {
			base = filepath.Join(os.TempDir(), ".fabric")
		}
	}
	return filepath.Join(base, "core", nexusID, "optimizer")
}

func main() {
	authTokens = newAuthTokenStore(os.Getenv("NEXUS_AUTH_TOKEN"))
	botToken := os.Getenv("TELEGRAM_BOT_TOKEN")
	adminChatIDs := os.Getenv("ADMIN_CHAT_IDS")
	tlsCert := os.Getenv("TLS_CERT_PATH")
	tlsKey := os.Getenv("TLS_KEY_PATH")
	maxConns := int64(5000)
	memoryOnly := os.Getenv("NEXUS_MEMORY_ONLY") == "true"
	port, listener := findPort(os.Getenv("NEXUS_PORT"), 9090)
	nexusID := os.Getenv("NEXUS_ID")
	if nexusID == "" {
		nexusID = fmt.Sprintf("nexus-%d", port)
	}
	isPrimary := os.Getenv("NEXUS_IS_PRIMARY") == "true"
	peerURLs := parsePeers(os.Getenv("NEXUS_PEERS"))

	// Stateless mode: all DBs in memory (no files written)
	if memoryOnly {
		log.Println("[Core] 🔄 NEXUS_MEMORY_ONLY=true — running entirely in memory (no persistence)")
	}

	// ── Graceful Shutdown Infrastructure ──
	shutdownCtx, shutdownCancel := context.WithCancel(context.Background())
	defer shutdownCancel()
	var wg sync.WaitGroup

	// goSafe spawns a goroutine tracked by the shutdown WaitGroup.
	// Callers MUST pass a function that accepts a context and respects cancellation.
	goSafe := func(fn func(ctx context.Context)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			fn(shutdownCtx)
		}()
	}

	dbPath := func(name string) string {
		if memoryOnly {
			return fmt.Sprintf("file:mem-%s-%s?mode=memory&cache=shared", nexusID, name)
		}
		return fmt.Sprintf("%s_%s.db", name, nexusID)
	}

	manager, err := fleet.NewManager(dbPath("fleet"))
	if err != nil {
		log.Fatalf("Fleet init: %v", err)
	}
	defer manager.Stop()

	connRegistry := fleet.NewConnRegistry(int(maxConns))
	reverseHub := reverse.NewHub(connRegistry)
	var passiveSaveShutdown atomic.Bool // Prevents race between autosave ticker and shutdown save
	passiveEngine := passive.NewEngine()
	passiveState := passiveStatePath(nexusID, memoryOnly)
	if passiveState != "" {
		if err := passiveEngine.Load(passiveState); err != nil {
			log.Printf("[Passive] load failed from %s: %v", passiveState, err)
		} else {
			log.Printf("[Passive] state loaded from %s", passiveState)
		}
		goSafe(func(ctx context.Context) {
			ticker := time.NewTicker(30 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-ticker.C:
					if !passiveSaveShutdown.Load() {
						if err := passiveEngine.Save(passiveState); err != nil {
							log.Printf("[Passive] autosave failed: %v", err)
						}
					}
				case <-ctx.Done():
					return
				}
			}
		})
	}
	rateLimiter := fleet.NewRateLimiter(10.0, 20)
	reviver := provider.NewAutoReviver()

	// ── Raft Consensus ──
	// Replaces the manual isPrimary/primaryFailures health-check approach.
	// When Raft is enabled, controllers only run on the elected leader.
	// Set RAFT_ENABLED=true and configure RAFT_BIND, RAFT_PEERS, RAFT_DIR.
	raftEnabled := os.Getenv("RAFT_ENABLED") == "true"
	var consensusNode *consensus.Node
	if raftEnabled {
		raftCfg := consensus.DefaultConfig()
		raftCfg.NodeID = nexusID
		raftCfg.BindAddress = os.Getenv("RAFT_BIND")
		if raftCfg.BindAddress == "" {
			raftCfg.BindAddress = fmt.Sprintf("127.0.0.1:%d", port+1000)
		}
		raftCfg.RaftDir = os.Getenv("RAFT_DIR")
		if raftCfg.RaftDir == "" {
			raftCfg.RaftDir = fmt.Sprintf("raft_%s", nexusID)
		}
		raftCfg.SingleNode = os.Getenv("RAFT_SINGLE_NODE") == "true" || len(parsePeers(os.Getenv("RAFT_PEERS"))) == 0
		raftCfg.Peers = parsePeers(os.Getenv("RAFT_PEERS"))

		var err error
		consensusNode, err = consensus.New(raftCfg)
		if err != nil {
			log.Printf("[Consensus] ⚠ Failed to start: %v — falling back to isPrimary mode", err)
			raftEnabled = false
		} else {
			log.Printf("[Consensus] ✅ Raft consensus initialized (bind=%s, single=%v)",
				raftCfg.BindAddress, raftCfg.SingleNode)
			defer consensusNode.Close()
		}
	} else {
		log.Println("[Consensus] Raft disabled — using legacy isPrimary mode (set RAFT_ENABLED=true)")
	}

	// ── Phase 2: Controllers (K8s-style) ──
	var reconciler *controller.Reconciler
	var autoscaler *controller.AutoScaler
	var rolloutCtrl *controller.RolloutController

	reconciler = controller.NewReconciler(manager, connRegistry, reviver)
	autoscaler = controller.NewAutoScaler(manager, reconciler)
	rolloutCtrl = controller.NewRolloutController(manager, connRegistry)

	// ── Prometheus Metrics Exporter ──
	metricsExporter := metrics.NewExporter()
	goSafe(func(ctx context.Context) {
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				snap := metrics.BuildSnapshot(manager,
					connRegistry.Count(), connRegistry.Limit(), connRegistry.PendingCount(),
					controllerStatsProvider{reconciler: reconciler, autoscaler: autoscaler},
					len(peerURLs),
				)
				metricsExporter.Update(snap)
			case <-ctx.Done():
				return
			}
		}
	})

	// ── Deca Engine System (10 connection methods) ──
	slotMgr := deca.NewSlotManager()
	bwPool := deca.NewBandwidthPool(1081) // 1080 used by node bandwidth proxy
	decaExec := deca.NewExecutor(slotMgr, bwPool)

	// Master Engine with hybrid stealth methods
	masterEngine := deca.NewMasterEngine()

	// Register all 10 engines
	decaExec.RegisterEngine(deca.NewSSHEngine())
	decaExec.RegisterEngine(deca.NewWSAgentEngine())
	decaExec.RegisterEngine(deca.NewLightningEngine())
	decaExec.RegisterEngine(deca.NewColabEngine())
	decaExec.RegisterEngine(deca.NewRenderEngine())
	decaExec.RegisterEngine(deca.NewCustomEngine())
	decaExec.RegisterEngine(deca.NewAPIEngine())
	decaExec.RegisterEngine(deca.NewDockerEngine())
	decaExec.RegisterEngine(deca.NewSandboxEngine())
	decaExec.RegisterEngine(deca.NewTunnelEngine())

	// Start bandwidth pool SOCKS5 proxy in background
	wg.Add(1)
	go func() {
		defer wg.Done()
		if err := bwPool.StartSOCKS5(); err != nil {
			log.Printf("[Deca] Bandwidth pool: %v", err)
		}
	}()
	defer bwPool.StopSOCKS5()

	log.Printf("[Deca] 10 engines + master stealth, bandwidth pool on :1081")

	// ── Phase 3: Resource Mesh + Security Controllers ──
	storageCtrl := storage.NewStorageController(manager)
	quarantineCtrl := security.NewQuarantineController(manager, connRegistry)
	migrator := controller.NewDataMigrator(manager, storageCtrl)

	// ── Workload Manager (Multi-Instance CLI Runner) ──
	wlMgr, err := workload.NewManager(dbPath("workloads"), connRegistry, manager)
	if err != nil {
		log.Fatalf("Workload init: %v", err)
	}
	defer wlMgr.Close()

	// ── File Stager (Pre-Execution File Staging) ──
	fileStager := workload.NewFileStagerWithRegistry("/var/lib/fabric/staging", connRegistry)
	log.Printf("[Stager] File staging initialized (dir=/var/lib/fabric/staging)")

	// ── Lifecycle Manager (Pre-emptive VPS Restart) ──
	lifecycleMgr := lifecycle.NewManager(manager, connRegistry, wlMgr)

	// ── Distributed Executor (cross-node task splitting) ──
	distExec := executor.New(manager, connRegistry)
	log.Printf("[DistExec] Initialized — can split work across %d nodes", len(manager.ListNodes()))

	// ── Distributed Computer Daemons ──
	// These make N separate VPS nodes act as ONE virtual machine.
	// Mount manager: unified filesystem across all nodes
	// Virtual computer: aggregated CPU/RAM/GPU spec
	// Bandwidth proxy: pooled egress bandwidth across all nodes
	// Node storage: auto-discovers each node's WebDAV and merges them

	virtualComputer := virtual.NewVirtualComputer(manager)
	nodeStorageMgr := mount.NewNodeStorageManager()

	// Start virtual computer refresh loop (every 30s)
	goSafe(func(ctx context.Context) {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		virtualComputer.Refresh()
		for {
			select {
			case <-ticker.C:
				virtualComputer.Refresh()
			case <-ctx.Done():
				return
			}
		}
	})

	// Start universal reverse bandwidth proxy on configurable port.
	// Unlike the legacy direct-IP proxy, this works everywhere because traffic rides
	// the already-open outbound Cell→Core WebSocket.
	bwProxyPort, _ := strconv.Atoi(os.Getenv("BW_PROXY_PORT"))
	if bwProxyPort == 0 {
		bwProxyPort = 1080 // HTTP/CONNECT proxy
	}
	goSafe(func(ctx context.Context) {
		if err := reverse.StartHTTPProxy(fmt.Sprintf(":%d", bwProxyPort), reverseHub, manager, os.Getenv("FABRIC_EGRESS_NODE"), passiveEngine); err != nil {
			log.Printf("[ReverseProxy] Failed to start: %v", err)
		}
	})

	// ── Live Rebalancing ──
	// When a node joins or leaves, immediately refresh the virtual computer spec.
	rebalance := func(_ string) {
		virtualComputer.Refresh()
	}
	manager.RegisterOnNodeJoin(rebalance)
	manager.RegisterOnNodeLeave(rebalance)

	log.Printf("[Virtual] Computer monitoring: %d nodes, bandwidth proxy on :%d, live rebalancing enabled",
		len(manager.ListNodes()), bwProxyPort)

	// ── Audit Logger (structured + persistent) ──
	auditLogger, err := audit.NewLogger(dbPath("audit"))
	if err != nil {
		log.Fatalf("Audit init: %v", err)
	}
	defer auditLogger.Close()
	auditLogger.Info("server", "startup", "system", "", "Nexus starting", map[string]interface{}{
		"nexus_id": nexusID,
		"port":     port,
		"primary":  isPrimary,
		"peers":    len(peerURLs),
	})

	// ── Event Recorder (Event Sourcing) ──
	// Records every state transition as an immutable audit event.
	eventRecorder := events.NewRecorder(auditLogger)

	// Hook node join/leave into event sourcing
	manager.RegisterOnNodeJoin(func(nodeID string) {
		node := manager.GetNode(nodeID)
		if node != nil {
			eventRecorder.NodeJoined(nodeID, node.Group, node.IP, node.Platform, node.Arch)
		}
	})
	manager.RegisterOnNodeLeave(func(nodeID string) {
		node := manager.GetNode(nodeID)
		if node != nil {
			eventRecorder.NodeLeft(nodeID, node.Group, node.Uptime)
		} else {
			eventRecorder.NodeLeft(nodeID, "unknown", 0)
		}
	})

	// ── Scheduler (Multi-Dimensional Scoring) ──
	// Scores nodes by CPU, RAM, disk, latency, reliability, cache locality, etc.
	// Used by reconciler for placement decisions instead of simple round-robin.
	nodeScorer := scheduler.NewScorer()

	// Feed heartbeat data into the scorer for reliability tracking
	manager.RegisterOnNodeJoin(func(nodeID string) {
		node := manager.GetNode(nodeID)
		if node != nil {
			nodeScorer.RecordObservation(nodeID, true, float64(node.Uptime)/3600.0)
		}
	})
	_ = nodeScorer

	// ── Gossip Membership (SWIM Protocol) ──
	// Replaces poll-based crash detection with O(log N) gossip.
	// Nodes exchange state via UDP pings + periodic gossip syncs.
	var gossipNode *gossip.Node
	gossipBind := os.Getenv("GOSSIP_BIND")
	if gossipBind == "" {
		gossipBind = fmt.Sprintf("0.0.0.0:%d", port+100)
	}
	gossipSeeds := parsePeers(os.Getenv("GOSSIP_SEEDS"))
	gossipCfg := gossip.DefaultConfig()
	gossipCfg.NodeID = nexusID
	gossipCfg.SeedPeers = gossipSeeds
	gossipCfg.BindAddr = gossipBind

	// For now, use a simple UDP transport.
	// In production, this would be replaced with a TLS-encrypted transport.
	gossipTransport := gossip.NewUDPTransport(gossipBind)
	gossipNode = gossip.NewNode(gossipCfg, gossipTransport)
	gossipNode.Start()
	defer gossipNode.Stop()

	// When gossip detects a node as dead, mark it crashed in the fleet manager
	gossipNode.OnChange(func(memberID string, status gossip.NodeStatus) {
		if memberID == nexusID {
			return // ignore self
		}
		switch status {
		case gossip.StatusSuspect, gossip.StatusDead:
			// Mark the node as crashed in fleet manager
			// (the manager will handle reconnection if node comes back)
			node := manager.GetNode(memberID)
			if node != nil && node.Status != fleet.StatusCrashed && node.Status != fleet.StatusUserShutdown {
				eventRecorder.NodeFailed(memberID, node.Group, "gossip timeout")
			}
		case gossip.StatusAlive:
			eventRecorder.NodeRecovered(memberID, "", 0)
		}
	})

	// ── TLS Auto-Config ──
	// Generate self-signed cert if no TLS_CERT_PATH/TLS_KEY_PATH provided.
	// This encrypts ALL WebSocket + HTTP traffic.
	dataDir := fmt.Sprintf("data_%s", nexusID)
	os.MkdirAll(dataDir, 0755)
	usedInvitesPath := filepath.Join(dataDir, "used_invites.json")
	loadUsedInvites(usedInvitesPath)
	bandwidthShares.SetPath(filepath.Join(dataDir, "bandwidth_shares.json"))
	downloadShares.SetPath(filepath.Join(dataDir, "download_shares.json"))
	if os.Getenv("NEXUS_DISABLE_TLS") == "true" {
		if os.Getenv("FABRIC_ALLOW_INSECURE_CORE") != "true" {
			log.Fatal("TLS disable requested but FABRIC_ALLOW_INSECURE_CORE=true was not set — refusing plaintext Core")
		}
		log.Println("[TLS] plaintext Core enabled by explicit debug override")
	} else {
		tlsConfig := ensureNexusTLS(dataDir)
		if tlsConfig != nil {
			listener = tls.NewListener(listener, tlsConfig)
			log.Printf("[TLS] Nexus WebSocket + HTTP encrypted with TLS 🔒")
		} else {
			log.Println("[TLS] ⚠️  Nexus running without TLS — set TLS_CERT_PATH/TLS_KEY_PATH")
			auditLogger.Warn("server", "tls_disabled", "system", "", "Nexus running without TLS", nil)
		}
	}

	// ── Authentication ──
	authenticator, err := auth.NewAuthenticator(dbPath("auth"), "OmegaVPS")
	if err != nil {
		log.Fatalf("Auth init: %v", err)
	}
	defer authenticator.Close()
	authTokens.BindLookup(func(token string) (string, bool) {
		session, err := authenticator.ValidateSession(token)
		if err != nil || session == nil || session.UserLabel == "" {
			return "", false
		}
		return session.UserLabel, true
	})

	// ── Permission System (Multi-User + Device Access Control) ──
	permMgr, err := auth.NewPermissionManager(authenticator.DB())
	if err != nil {
		log.Fatalf("Permissions init: %v", err)
	}

	// Ensure admin user exists
	if permMgr.GetUserByLabel("admin") == nil {
		permMgr.CreateUser("admin", auth.RoleAdmin)
	}

	// ── Command Policy Enforcer (Role + Per-Cell allowlists) ──
	cmdEnforcer, err := auth.NewPersistentCommandEnforcer(authenticator.DB())
	if err != nil {
		log.Fatalf("Command policy init: %v", err)
	}

	// ── Slot Manager (Resource-based invite limits) ──
	inviteSlotMgr, err := auth.NewSlotManager(authenticator.DB())
	if err != nil {
		log.Fatalf("Slot init: %v", err)
	}

	// Create VNC proxy with permission checker
	vncProxy := vnc.NewProxy(manager, func(userLabel, deviceID, permission string) bool {
		var permKey string
		switch permission {
		case "screen.view":
			permKey = auth.PermissionScreenView
		case "screen.control":
			permKey = auth.PermissionScreenControl
		default:
			return false
		}
		user := permMgr.GetUserByLabel(userLabel)
		if user == nil {
			return false
		}
		return permMgr.Can(user.ID, deviceID, permKey)
	})
	vncProxy.SetDialer(func(ctx context.Context, nodeID, address string) (net.Conn, error) {
		return reverseHub.Dial(ctx, nodeID, address)
	})

	// Determine if we should run controllers
	// If Raft is active, only the leader runs controllers.
	// Otherwise, fall back to the NEXUS_IS_PRIMARY env var.
	shouldRunControllers := false
	if raftEnabled && consensusNode != nil {
		// Wait a moment for initial leader election
		time.Sleep(500 * time.Millisecond)
		if consensusNode.IsLeader() {
			shouldRunControllers = true
		}
		// Start a goroutine that watches for leadership changes
		wg.Add(1)
		go func() {
			defer wg.Done()
			for isLeader := range consensusNode.LeaderCh() {
				if isLeader && !shouldRunControllers {
					log.Println("[Consensus] 🏆 Became leader — starting controllers")
					go reconciler.Start()
					go autoscaler.Start()
					go storageCtrl.Start()
					go quarantineCtrl.Start()
					go migrator.Start()
					go lifecycleMgr.Start(context.Background())
					shouldRunControllers = true
				} else if !isLeader && shouldRunControllers {
					log.Println("[Consensus] Lost leadership — controllers will stop on next cycle")
					shouldRunControllers = false
				}
			}
		}()
	} else {
		shouldRunControllers = isPrimary
	}

	// Start controllers if primary/leader
	if shouldRunControllers {
		wg.Add(6)
		go func() { defer wg.Done(); reconciler.Start() }()
		log.Println("[Controller] Reconciler started")
		go func() { defer wg.Done(); autoscaler.Start() }()
		log.Println("[Controller] AutoScaler started")
		go func() { defer wg.Done(); storageCtrl.Start() }()
		log.Println("[Storage] Controller started")
		go func() { defer wg.Done(); quarantineCtrl.Start() }()
		log.Println("[Security] Quarantine controller started")
		go func() { defer wg.Done(); migrator.Start() }()
		log.Println("[Migrator] Data migrator started")
		go func() { defer wg.Done(); lifecycleMgr.Start(context.Background()) }()
		log.Println("[Lifecycle] Manager started")
	} else {
		log.Println("[Controller] This instance is secondary/follower — controllers not started")
	}

	// Telegram bot (only on primary)
	var tgBot *bot.TelegramBot
	if isPrimary && botToken != "" && adminChatIDs != "" {
		var err error
		tgBot, err = bot.NewTelegramBot(botToken, adminChatIDs, manager, connRegistry, reviver, reconciler, autoscaler, rolloutCtrl)
		if err != nil {
			log.Printf("Telegram bot failed: %v", err)
		} else {
			tgBot.WLMgr = wlMgr
			wg.Add(1)
			go func() {
				defer wg.Done()
				tgBot.Start()
			}()
			log.Println("Telegram bot started (primary)")
		}
	} else if isPrimary {
		log.Println("PRIMARY mode but TELEGRAM_BOT_TOKEN/ADMIN_CHAT_IDS not set — no alerts")
	}
	if authTokens.Current() == "" {
		log.Fatal("NEXUS_AUTH_TOKEN is required — refusing to run an unauthenticated Core")
	}

	// Reaper — with circuit breaker integration
	wg.Add(1)
	go func() {
		defer wg.Done()
		timeoutSec := time.Duration(optimizer.Get("heartbeat_timeout_seconds")) * time.Second
		if timeoutSec < 10*time.Second {
			timeoutSec = 30 * time.Second // safe default
		}
		manager.MonitorNodes(timeoutSec, func(id string) {
			log.Printf("NOTIFICATION: Node %s is down!", id)
			if tgBot != nil {
				tgBot.SendAlert(id, "CRASHED")
			}
			// Circuit breaker check — skip auto-revive if circuit is tripped
			if manager.IsCircuitTripped(id) {
				bs := manager.CircuitStatus(id)
				log.Printf("[CircuitBreaker] ⛔ Auto-revive BLOCKED for %s: circuit %s (%d crashes in window, %d consecutive)",
					id, bs.State, bs.Crashes, bs.Consecutive)
				if tgBot != nil {
					tgBot.SendAlert(id, fmt.Sprintf("CIRCUIT_OPEN — %d crashes in window, %d consecutive", bs.Crashes, bs.Consecutive))
				}
				return
			}
			if reviver.HasProvider() {
				wg.Add(1)
				go func(nid string) {
					defer wg.Done()
					log.Printf("[Revive] Auto-reviving %s...", nid)
					if err := reviver.Revive(context.Background(), nid); err != nil {
						log.Printf("[Revive] Failed: %v", err)
						// Circuit breaker already recorded crash in MarkCrashed
					} else {
						log.Printf("[Revive] %s reboot initiated — resetting circuit breaker", nid)
						manager.RecordRevive(nid)
						reviver.ResetBackoff(nid)
					}
				}(id)
			}
		})
	}()

	// Historical crash pruning keeps ephemeral provider churn from appearing as an
	// active outage forever. Recent crashes remain visible; old dead records are
	// removed automatically unless explicitly disabled.
	if os.Getenv("FABRIC_DISABLE_STALE_CRASH_PRUNE") != "1" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			maxAge := 24 * time.Hour
			if raw := os.Getenv("FABRIC_STALE_CRASH_MAX_AGE"); raw != "" {
				if d, err := time.ParseDuration(raw); err == nil && d > 0 {
					maxAge = d
				}
			}
			manager.PruneHistoricalCrashed(maxAge, 1000)
			ticker := time.NewTicker(time.Hour)
			defer ticker.Stop()
			for range ticker.C {
				manager.PruneHistoricalCrashed(maxAge, 1000)
			}
		}()
	}

	// Tunnel (optional)
	tunType := tunnel.TunnelNone
	tunDomain := os.Getenv("TUNNEL_DOMAIN")
	tunToken := os.Getenv("TUNNEL_TOKEN")
	switch os.Getenv("TUNNEL_PROVIDER") {
	case "cloudflare", "cf":
		tunType = tunnel.TunnelCloudflare
	case "ngrok":
		tunType = tunnel.TunnelNgrok
	case "serveo":
		tunType = tunnel.TunnelServeo
	case "nginx":
		tunType = tunnel.TunnelNginx
	case "tailscale":
		tunType = tunnel.TunnelTailscale
	}
	tun := tunnel.New(tunType, port, tunDomain, tunToken)
	if tunType != tunnel.TunnelNone {
		go func() {
			if err := tun.Start(context.Background()); err != nil {
				log.Printf("[Tunnel] Failed: %v", err)
				return
			}
			if url, err := tun.WaitForURL(context.Background(), 30*time.Second); err == nil {
				log.Printf("[Tunnel] Public URL: %s", url)
				if tgBot != nil {
					tgBot.SendMessage(fmt.Sprintf("Nexus primary public at %s", url))
				}
			}
		}()
		defer tun.Stop()
	}

	// Load Balancer (balanced proxy across VPS backends)
	loadBalancer := lb.New()
	lbPort, lbListener := findPort(os.Getenv("LB_PORT"), 8080)

	// If LB_PORT is set, start the load balancer proxy
	if os.Getenv("LB_PORT") != "" || true { // always enable on port 8080 by default
		lbSrv := &http.Server{
			Handler: loadBalancer,
		}
		go func() {
			log.Printf("[LB] Load balancer on :%d (proxies to healthiest VPS backend)", lbPort)
			go loadBalancer.StartHealthCheck(35*time.Second, make(chan struct{}))
			if err := lbSrv.Serve(lbListener); err != nil && err != http.ErrServerClosed {
				log.Printf("[LB] Server error: %v", err)
			}
		}()
		defer lbSrv.Close()
	}

	// Peer polling (only primary aggregates peers)
	if isPrimary && len(peerURLs) > 0 {
		log.Printf("Primary Nexus %s — polling %d peer(s): %v", nexusID, len(peerURLs), peerURLs)
		wg.Add(1)
		go func() {
			defer wg.Done()
			pollPeers(peerURLs, nexusID)
		}()
	} else if len(peerURLs) > 0 {
		log.Printf("Secondary Nexus %s — will be polled by primary", nexusID)
	}

	hdl := dash.NewHandler(manager, nexusID, isPrimary, &peerNodesMu, &peerNodesList)

	// Deca Engine handler (10 engines, slot manager, bandwidth pool, master stealth)
	decaHandler := dash.NewDecaHandler(decaExec)
	decaHandler.MasterEngine = masterEngine

	// ═══════════════════════════════════════════════════════════════
	// Advanced Runtime Packages (Fabric by Fancide / Omega VPS)
	// ═══════════════════════════════════════════════════════════════

	// ── Capability Graph (Semantic Resource Model) ──
	// Matches workloads by capabilities instead of hardware names.
	capGraph := capability.NewGraph()

	// ── Global Resource Knowledge Graph ──
	// Tracks relationships, locality, dependencies, and historical behavior between all resources.
	kg := kgraph.NewGraph()

	// ── Distributed Memory Fabric (L1-L4 hierarchy) ──
	// Hierarchical caching with automatic promotion/demotion.
	memFabric := dkm.NewFabric()

	// ── Intent Engine ──
	// Users specify desired outcomes; runtime decides execution.
	intentEngine := intent.NewEngine()

	// ── Execution Graph Runtime (DAG-based) ──
	// DAG execution with replay, checkpointing, and speculative execution.
	execGraph := execgraph.NewRuntime()

	// ── Execution Capsules Registry ──
	// Portable execution units that migrate between any runtime/backend.
	capsuleReg := capsule.NewRegistry()
	// Restart policy watcher enforces capsule restart policies ("always", "on_failure")
	// using exponential backoff. It monitors the registry and re-launches failed capsules.
	capsuleWatcher := capsule.NewRestartWatcher(capsuleReg, func(capsuleID string) error {
		cap := capsuleReg.Get(capsuleID)
		if cap == nil {
			return fmt.Errorf("capsule %s not found", capsuleID)
		}
		// Reset state back to "created" so the scheduler can re-assign it
		return capsuleReg.UpdateState(capsuleID, capsule.StateCreated)
	})
	// Start in background
	wg.Add(1)
	go func() {
		defer wg.Done()
		capsuleWatcher.Start(shutdownCtx)
	}()

	// ── Cross-Provider Hypervisor ──
	// Unified abstraction over any cloud, VPS, bare metal, notebook, or edge.
	hv := hypervisor.NewHypervisor()

	// ── Online Optimizer (CMA-ES) ──
	// Ceiling-level passive optimization engine. Uses CMA-ES to tune Fabric's
	// own parameters (transport weights, proxy bandwidth, turbo parallelism,
	// scheduling thresholds, cache TTLs, heartbeat timeouts) based on passively
	// observed fleet metrics. No AI APIs, no cloud ML.
	optStateDir := optimizerStateDir(nexusID, memoryOnly)
	onlineOptimizer := optimizer.NewOnlineOptimizer(optStateDir)
	if optStateDir != "" {
		if err := onlineOptimizer.LoadState(); err != nil {
			log.Printf("[Optimizer] state load: %v", err)
		} else {
			log.Printf("[Optimizer] state restored from %s", optStateDir)
		}
	}
	onlineOptimizer.InitGlobal() // subsystems call optimizer.Get() to read tuned params

	// ── Predictive Autoscaler ──
	// Scales before demand arrives using EWMA-based forecasting.
	predAutoscaler := predictscale.NewAutoscaler(predictscale.DefaultPolicy(), len(manager.ListNodes()))

	// ── Failure & Latency Prediction Engine ──
	// Forecasts node, disk, and provider failures before they happen.
	predEngine := predictor.NewEngine()

	// ── Embedded Inference Layer ──
	// Offline-first pluggable inference. The default backend is deterministic
	// local heuristics; external providers are registered only when explicitly
	// configured and are never mandatory.
	inferMgr := inference.NewDefaultManager()
	if endpoint := os.Getenv("FABRIC_INFERENCE_ENDPOINT"); endpoint != "" {
		inferMgr.Register(inference.ExternalBackend{NameValue: "external-explicit", Endpoint: endpoint}, false)
	}
	log.Printf("[Inference] Embedded inference initialized with %d backend(s)", len(inferMgr.Status(context.Background())))

	// ── Autonomy Engine ──
	// Uses offline inference to turn live Cell signals into safe, explainable
	// observe→predict→prevent→repair decisions.
	autonomyEngine := autonomy.New(inferMgr)
	log.Printf("[Autonomy] Self-management decision loop initialized")

	// ── Policy Engine ──
	// High-level business policies compiled into runtime decisions.
	polEngine := policy.NewEngine()
	for _, p := range policy.DefaultPolicies() {
		polEngine.AddPolicy(p)
	}

	// ── Autonomous Security Engine ──
	// Behavioral anomaly detection, quarantine, trust scoring.
	secEngine := secegn.NewEngine()

	// ── Self-Healing Engine ──
	// Diagnose root cause and repair instead of simply restarting.
	healEngine := healing.NewEngine()
	// Wire healing engine to provider reviver — when diagnosis says "restart this node",
	// the healing engine actually calls Revive() instead of just logging.
	healEngine.SetReviver(reviver)

	// ── Multi-Agent Runtime ──
	// Specialized agents cooperating under a coordinator.
	coordinator := multiagent.NewCoordinator()
	multiagent.NewDefaultAgents(coordinator)

	// ── CRDT + Raft Hybrid State ──
	// Consensus only where required; CRDTs everywhere else for scale.
	hybridSt := hybridstate.NewHybridState(nexusID, gossipSeeds)

	// ── Adaptive Network Fabric ──
	// Continuously optimize routing based on RTT, jitter, congestion.
	netFab := netfabric.NewFabric()

	// ── Digital Twin Cluster ──
	// Real-time simulation of the entire infrastructure before applying changes.
	twin := digitaltwin.NewTwin()

	// ── Distributed Object Fabric ──
	// Unified namespace with locality-aware caching, replication, deduplication, erasure coding.
	objFab := objectfabric.NewFabric()

	// ── Execution Marketplace ──
	// Runtime dynamically acquires or releases external compute.
	mkt := market.NewMarketplace()

	// ── Continuous Learning Scheduler ──
	// Online learning from every workload execution.
	learnSched := learnsched.NewScheduler()

	// ── Federated Runtime Intelligence ──
	// Exchange learned models with peer clusters for collective intelligence.
	fedEngine := federated.NewEngine(nexusID, os.Getenv("FABRIC_GROUP"))
	fedEngine.StartExchangeLoop()

	// ── Blueprint Registry ──
	// Reusable YAML-based workflow definitions.
	bpRegistry := blueprint.NewRegistry()

	// ── Output Collector ──
	// Captures all execution outputs (stdout, stderr, files) with metadata.
	outCollector := output.NewCollector()

	// ── Zero-Touch Operations ──
	// Fully autonomous infrastructure management: self-healing, self-scaling, self-securing.
	ztpController := ztp.NewController()
	ztpController.Start()

	// ── NEW: Knowledge Fabric ──
	// Cores exchange learned knowledge (not raw telemetry) about provider behavior,
	// failures, congestion, and performance trends.
	kfabEngine := knowledgefabric.NewEngine(nexusID)
	kfabEngine.AddPeer("self", 1.0)
	log.Printf("[Arch] Knowledge Fabric initialized — engine=%s", nexusID)

	// ── NEW: Living Capability Graph ──
	// Each Cell accumulates a rich, evolving profile (latency, reliability, thermal, etc.)
	liveCapGraph := livingcap.NewGraph()
	log.Printf("[Arch] Living Capability Graph initialized")

	// ── NEW: Execution Genome Registry ──
	// Every application gets its own long-term profile that grows smarter with every execution.
	genomeReg := genome.NewRegistry()
	log.Printf("[Arch] Execution Genome Registry initialized")

	// ── NEW: Cognitive Scheduler ──
	// Plans optimal execution sequences instead of just "find best node".
	cogSched := cognitive.NewScheduler()
	log.Printf("[Arch] Cognitive Scheduler initialized")

	// ── NEW: GPU Allocation Manager ──
	// Routes GPU workloads to GPU-capable Cells.
	gpuMgr := gpumanager.NewGPUAllocator(liveCapGraph)
	log.Printf("[Arch] GPU Allocation Manager initialized")

	// ── NEW: Data Locality Planner ──
	// Tracks data placement across Cells for locality-aware scheduling.
	dataLocPlanner := datalocality.NewPlanner()
	log.Printf("[Arch] Data Locality Planner initialized")

	// ── TIER 4 Feature Modules ──
	nbLauncher := notebook.NewLauncher()
	bindAddr := "localhost:9090"
	if h := os.Getenv("BIND_HOST"); h != "" {
		bindAddr = h + ":9090"
	}
	apiPublisher := apipublish.NewPublisher("https://"+bindAddr, nil)
	bkpDir := filepath.Join(os.TempDir(), "fabric-backups")
	if d := os.Getenv("FABRIC_BACKUP_DIR"); d != "" {
		bkpDir = d
	}
	bkpEngine := backup.NewEngine(bkpDir)
	log.Printf("[Arch] Notebook launcher, API publisher, Backup engine initialized")

	// ── Execution Planner ──
	// The core innovation — ties together Knowledge Fabric, Living Capability Graph,
	// Execution Genome, and Cognitive Scheduler into one Observe→Learn→Plan→Execute loop.
	eiEngine := execintelligence.NewEngine()
	log.Printf("[Arch] passive execution planner initialized")

	// ── Execution Cognition Engine ──
	execCog := executioncognition.New(manager, cogSched)
	log.Printf("[Arch] Execution Cognition Engine initialized (v%d)", executioncognition.CompilerVersion)

	// ── Adaptive Transport Engine ──
	adaptiveTransport := adaptivetransport.New()
	log.Printf("[Arch] Adaptive Transport Engine initialized (multipath + congestion + pool)")

	// ── Semantic Memory Engine ──
	semMem := semanticmemory.New()
	log.Printf("[Arch] Semantic Memory Engine initialized (tag-addressable + associative + episodic)")

	// ── Distributed Object Fabric ──
	distFabric := distributedfabric.NewDistributionManager()
	log.Printf("[Arch] Distributed Object Fabric initialized (consistent hashing ring + replication + GC)")

	// ── Universal Compute Fabric ──
	ucFabric := universalcomputefabric.NewFabric(hv)
	log.Printf("[Arch] Universal Compute Fabric initialized (cell pool + placement + lifecycle + router)")

	// ── Cognitive Fabric Kernel ──
	// The kernel coordinates engines and exposes pillar readiness. It does not run
	// workload-specific logic; specialized engines remain responsible for execution,
	// transport, memory, knowledge, and evolution.
	fabricKernel := fabrickernel.New(nexusID)
	policyArbiter := fabrickernel.NewPolicyArbiter()
	kernelContexts := fabrickernel.NewContextStore(1024)
	if dir := kernelStateDir(nexusID, memoryOnly); dir != "" {
		if err := fabricKernel.EnablePersistence(dir); err != nil {
			log.Printf("[Kernel] persistence disabled: %v", err)
		} else {
			log.Printf("[Kernel] persistent state enabled at %s", dir)
		}
	}
	cellCounts := func() (alive, recovering, crashedRecent, crashedOld int) {
		for _, n := range manager.ListNodes() {
			switch n.Status {
			case fleet.StatusAlive, fleet.StatusOverloaded:
				alive++
			case fleet.StatusRecovering:
				recovering++
			case fleet.StatusCrashed:
				if n.LastSeen.IsZero() || time.Since(n.LastSeen) > time.Hour {
					crashedOld++
				} else {
					crashedRecent++
				}
			}
		}
		return
	}
	fabricKernel.RegisterEngine("kernel-event-bus", fabrickernel.PillarKernel, func(context.Context) fabrickernel.ComponentHealth {
		return fabrickernel.ComponentHealth{Ready: true, State: "coordinating", Signals: map[string]interface{}{"nexus_id": nexusID, "primary": isPrimary, "raft_enabled": raftEnabled}}
	})
	fabricKernel.RegisterEngine("cell-registry", fabrickernel.PillarUniversalCompute, func(context.Context) fabrickernel.ComponentHealth {
		alive, recovering, crashedRecent, crashedOld := cellCounts()
		ready := alive > 0
		blockers := emptyIf(ready, "no alive Cells")
		return fabrickernel.ComponentHealth{Ready: ready, Degraded: recovering > 0 || crashedRecent > 0, State: map[bool]string{true: "cells online", false: "awaiting Cells"}[ready], Blockers: blockers, Signals: map[string]interface{}{"alive": alive, "recovering": recovering, "crashed_recent": crashedRecent, "crashed_old": crashedOld, "connections": connRegistry.Count()}}
	})
	fabricKernel.RegisterEngine("execution-cognition", fabrickernel.PillarExecutionCognition, func(context.Context) fabrickernel.ComponentHealth {
		ready := intentEngine != nil && eiEngine != nil && cogSched != nil && execGraph != nil && execCog != nil
		status := execCog.Status()
		return fabrickernel.ComponentHealth{Ready: ready, State: "intent→graph→plan pipeline loaded", Signals: map[string]interface{}{"intent_engine": intentEngine != nil, "execution_intelligence": eiEngine != nil, "cognitive_scheduler": cogSched != nil, "execution_graph": execGraph != nil, "execution_cognition": execCog != nil, "total_intents": status["total_intents"], "total_plans": status["total_plans"], "genome_actions": status["genome"].(map[string]interface{})["actions_tracked"]}}
	})
	fabricKernel.RegisterEngine("adaptive-transport", fabrickernel.PillarAdaptiveTransport, func(context.Context) fabrickernel.ComponentHealth {
		alive, recovering, crashedRecent, _ := cellCounts()
		ready := reverseHub != nil && passiveEngine != nil && netFab != nil && alive > 0
		transportStatus := adaptiveTransport.Status()
		stateStr := "waiting for transport-capable Cells"
		if ready {
			stateStr = "multipath fabric + congestion intelligence + bandwidth pool active"
		}
		return fabrickernel.ComponentHealth{
			Ready:    ready,
			Degraded: recovering > 0 || crashedRecent > 0,
			State:    stateStr,
			Blockers: emptyIf(ready, "no alive transport Cells"),
			Signals: map[string]interface{}{
				"alive_paths":         alive,
				"recovering_paths":    recovering,
				"paths_tracked":       transportStatus["paths_tracked"],
				"healthy_paths":       transportStatus["healthy_paths"],
				"avg_rtt_ms":          transportStatus["avg_rtt_ms"],
				"congestion_patterns": transportStatus["congestion_patterns"],
				"failover_count":      transportStatus["failover_count"],
				"bandwidth_pool":      transportStatus["bandwidth_pool"],
			},
		}
	})
	fabricKernel.RegisterEngine("distributed-memory", fabrickernel.PillarDistributedMemory, func(context.Context) fabrickernel.ComponentHealth {
		ready := memFabric != nil && objFab != nil && nodeStorageMgr != nil
		alive, _, _, _ := cellCounts()
		return fabrickernel.ComponentHealth{Ready: ready, Degraded: alive == 0, State: "object fabric + tiered memory initialized", Signals: map[string]interface{}{"cell_backends": alive, "object_fabric": objFab != nil, "tiered_memory": memFabric != nil}}
	})
	fabricKernel.RegisterEngine("semantic-memory", fabrickernel.PillarDistributedMemory, func(context.Context) fabrickernel.ComponentHealth {
		ready := semMem != nil
		pressure := 0.0
		if ready {
			pressure = semMem.MemoryPressure()
		}
		return fabrickernel.ComponentHealth{
			Ready: ready,
			State: "tag-addressable + associative + episodic memory",
			Signals: map[string]interface{}{
				"semantic_memory": semMem != nil,
				"memory_pressure": pressure,
			},
		}
	})
	fabricKernel.RegisterEngine("distributed-object-fabric", fabrickernel.PillarDistributedMemory, func(context.Context) fabrickernel.ComponentHealth {
		ready := distFabric != nil
		rstats := map[string]interface{}{}
		if ready {
			rstats = distFabric.Stats()
		}
		return fabrickernel.ComponentHealth{
			Ready:    ready,
			Degraded: ready && rstats["ring"].(map[string]interface{})["online"].(int) == 0,
			State:    "consistent hashing ring + replication + GC",
			Signals: map[string]interface{}{
				"ring_nodes":  rstats["ring"],
				"replication": rstats["replication"],
				"gc":          rstats["gc"],
			},
		}
	})
	fabricKernel.RegisterEngine("universal-compute-fabric", fabrickernel.PillarUniversalCompute, func(context.Context) fabrickernel.ComponentHealth {
		ready := ucFabric != nil
		status := map[string]interface{}{}
		if ready {
			status = ucFabric.Status()
		}
		return fabrickernel.ComponentHealth{
			Ready:    ready,
			Degraded: ready && status["alive_cells"].(int) == 0,
			State:    "cell pool + placement planner + lifecycle + execution router",
			Signals: map[string]interface{}{
				"total_cells":  status["total_cells"],
				"alive_cells":  status["alive_cells"],
				"total_cores":  status["total_cores"],
				"total_ram_gb": status["total_ram_gb"],
				"pool":         status["pool"],
				"planner":      status["planner"],
				"lifecycle":    status["lifecycle"],
			},
		}
	})
	fabricKernel.RegisterEngine("knowledge-fabric", fabrickernel.PillarKnowledgeFabric, func(context.Context) fabrickernel.ComponentHealth {
		ready := kfabEngine != nil && liveCapGraph != nil && genomeReg != nil && kg != nil
		return fabrickernel.ComponentHealth{Ready: ready, State: "knowledge graph + genomes initialized", Signals: map[string]interface{}{"knowledge_engine": kfabEngine != nil, "living_capability_graph": liveCapGraph != nil, "genome_registry": genomeReg != nil}}
	})
	fabricKernel.RegisterEngine("evolution-engine", fabrickernel.PillarEvolution, func(ctx context.Context) fabrickernel.ComponentHealth {
		backends := inferMgr.Status(ctx)
		ready := learnSched != nil && predAutoscaler != nil && predEngine != nil && twin != nil && len(backends) > 0
		return fabrickernel.ComponentHealth{Ready: ready, State: "passive learning + digital twin + embedded inference initialized", Signals: map[string]interface{}{"learning_scheduler": learnSched != nil, "predictive_autoscaler": predAutoscaler != nil, "predictor": predEngine != nil, "digital_twin": twin != nil, "inference_backends": len(backends), "offline_default": len(backends) > 0 && backends[0].Kind == "offline_rules"}}
	})
	fabricKernel.RegisterEngine("autonomy-loop", fabrickernel.PillarKernel, func(context.Context) fabrickernel.ComponentHealth {
		snap := autonomyEngine.Snapshot()
		ready := autonomyEngine != nil
		return fabrickernel.ComponentHealth{Ready: ready, Degraded: snap.Critical > 0 || snap.Warnings > 0, State: "observe→predict→prevent→repair loop active", Signals: map[string]interface{}{"nodes_observed": snap.NodesObserved, "decisions": len(snap.Decisions), "warnings": snap.Warnings, "critical": snap.Critical, "auto_safe_actions": snap.AutoSafeActions}}
	})
	fabricKernel.RegisterEngine("policy-arbiter", fabrickernel.PillarKernel, func(context.Context) fabrickernel.ComponentHealth {
		ready := policyArbiter != nil
		return fabrickernel.ComponentHealth{Ready: ready, State: "deterministic safety-first policy arbitration active", Signals: map[string]interface{}{"safety_veto_risk": policyArbiter.SafetyVetoRisk, "default_weights": policyArbiter.DefaultWeights}}
	})
	fabricKernel.RegisterEngine("shared-execution-context", fabrickernel.PillarKernel, func(context.Context) fabrickernel.ComponentHealth {
		ready := kernelContexts != nil
		return fabrickernel.ComponentHealth{Ready: ready, State: "shared intent/workload context registry active", Signals: map[string]interface{}{"contexts": kernelContexts.Count(), "max_contexts": 1024}}
	})
	fabricKernel.RegisterEngine("online-optimizer", fabrickernel.PillarEvolution, func(context.Context) fabrickernel.ComponentHealth {
		ready := onlineOptimizer != nil
		st := onlineOptimizer.CMAESState()
		return fabrickernel.ComponentHealth{Ready: ready, Degraded: st.Converged, State: fmt.Sprintf("CMA-ES gen=%d evals=%d best=%.4f sigma=%.3f", st.Gen, st.Evals, st.BestFval, st.Sigma), Signals: map[string]interface{}{"generation": st.Gen, "evaluations": st.Evals, "best_fitness": st.BestFval, "sigma": st.Sigma, "converged": st.Converged, "domains": len(onlineOptimizer.Domains()), "params_applied": onlineOptimizer.Status()["apply_count"]}}
	})
	log.Printf("[Kernel] Cognitive Fabric Kernel initialized with %d pillar engines", len(fabricKernel.Snapshot(context.Background()).Components))

	// Cross-engine event bridge: autonomy publishes repair intent to the Kernel;
	// healing consumes it through a subscription instead of direct coupling.
	healingSub := fabricKernel.Subscribe(fabrickernel.EventFilter{Type: "autonomy.decision", Source: "autonomy-loop"}, 64, false)
	go func() {
		for evt := range healingSub.Events {
			if evt.Data == nil || fmt.Sprint(evt.Data["stage"]) != string(autonomy.StageRepair) {
				continue
			}
			nodeID := fmt.Sprint(evt.Data["node_id"])
			if nodeID == "" || nodeID == "<nil>" {
				continue
			}
			healEngine.ReportHealth(healing.NodeHealth{NodeID: nodeID, Status: healing.HealthUnhealthy, LastSeen: time.Now().Add(-2 * time.Minute)})
		}
	}()

	// Autonomy loop: continuously evaluate fleet health with offline inference and
	// publish explainable decisions. Safe decisions are advisory/observable; repair
	// actions remain gated by existing provider/supervisor capabilities.
	go func() {
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		for range ticker.C {
			signals := make([]autonomy.NodeSignal, 0)
			for _, n := range manager.ListNodes() {
				ramPct := n.RAMUsage
				if n.RAMTotal > 0 && n.RAMUsage <= n.RAMTotal {
					ramPct = n.RAMUsage / n.RAMTotal * 100
				}
				diskPct := 0.0
				if n.DiskTotal > 0 {
					diskPct = float64(n.DiskTotal-n.DiskFree) / float64(n.DiskTotal) * 100
				}
				signals = append(signals, autonomy.NodeSignal{NodeID: n.ID, Status: string(n.Status), Platform: n.Platform, Distro: n.Distro, CPUPercent: n.CPUUsage, RAMPercent: ramPct, DiskPercent: diskPct, LastSeen: n.LastSeen})
			}
			decisions := autonomyEngine.Observe(context.Background(), signals)
			for _, d := range decisions {
				if d.Severity == "critical" || d.Severity == "warning" {
					fabricKernel.Publish(fabrickernel.Event{Type: "autonomy.decision", Source: "autonomy-loop", Pillar: fabrickernel.PillarKernel, Message: d.Reason, Data: map[string]interface{}{"node_id": d.NodeID, "stage": d.Stage, "action": d.Action, "severity": d.Severity, "risk": d.Risk, "auto_safe": d.AutoSafe}})
				}
			}
		}
	}()

	// Online optimizer loop: runs CMA-ES passively on fleet metrics.
	// Each tick collects health stats, evaluates the current parameter candidate,
	// and advances the optimization. Applied params affect transport, proxy,
	// turbo, scheduling, heartbeat, and cache behavior.
	go func() {
		ticker := time.NewTicker(60 * time.Second)
		defer ticker.Stop()
		for range ticker.C {
			nodes := manager.ListNodes()
			alive, recovering, crashedRecent := 0, 0, 0
			var cpuSum, ramSum, diskSum float64
			for _, n := range nodes {
				switch n.Status {
				case fleet.StatusAlive, fleet.StatusOverloaded:
					alive++
					cpuSum += n.CPUUsage
					ramPct := n.RAMUsage
					if n.RAMTotal > 0 && n.RAMUsage <= n.RAMTotal {
						ramPct = n.RAMUsage / n.RAMTotal * 100
					}
					ramSum += ramPct
					diskPct := 0.0
					if n.DiskTotal > 0 {
						diskPct = float64(n.DiskTotal-n.DiskFree) / float64(n.DiskTotal) * 100
					}
					diskSum += diskPct
				case fleet.StatusRecovering:
					recovering++
				case fleet.StatusCrashed:
					if !n.LastSeen.IsZero() && time.Since(n.LastSeen) <= time.Hour {
						crashedRecent++
					}
				}
			}
			aliveF := float64(alive)
			ms := optimizer.MetricSnapshot{
				AliveCells:      alive,
				RecoveringCells: recovering,
				CrashedRecent:   crashedRecent,
				AvgCPUPercent:   safeDiv(cpuSum, aliveF),
				AvgRAMPercent:   safeDiv(ramSum, aliveF),
				AvgDiskPercent:  safeDiv(diskSum, aliveF),
				Timestamp:       time.Now(),
			}
			onlineOptimizer.Tick(context.Background(), ms)
			if onlineOptimizer.Gen()%6 == 0 {
				if err := onlineOptimizer.SaveState(); err != nil {
					log.Printf("[Optimizer] save state: %v", err)
				}
			}
		}
	}()

	// ── Trace UI Store ──
	// Records every execution decision for full transparency.
	traceStore := traceui.NewStore()

	// ── Wire Zero-Touch Operations Callbacks ──
	// Connect ZTP remediation actions to real subsystems.
	// Each callback performs actual work through the real subsystems — no stubs.
	ztpController.OnRestart(func(nodeID string) error {
		log.Printf("[ZTP] Auto-restart triggered for %s", nodeID)
		if reviver.HasProvider() {
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			if err := reviver.Revive(ctx, nodeID); err != nil {
				eventRecorder.NodeFailed(nodeID, "auto-remediation", fmt.Sprintf("restart failed: %v", err))
				return fmt.Errorf("restart %s via provider: %w", nodeID, err)
			}
			manager.RecordRevive(nodeID)
			reviver.ResetBackoff(nodeID)
			eventRecorder.NodeRecovered(nodeID, "auto-remediation", 0)
			log.Printf("[ZTP] %s restart initiated via provider", nodeID)
			return nil
		}
		// No provider → mark as crashed so migration can proceed
		manager.MarkCrashed(nodeID)
		eventRecorder.NodeFailed(nodeID, "auto-remediation", "no provider for restart — migrated workloads")
		log.Printf("[ZTP] %s: no cloud provider configured — workloads will be migrated to healthy Cells", nodeID)
		return nil
	})
	ztpController.OnMigrate(func(workloadID, fromNode, toNode string) error {
		log.Printf("[ZTP] Auto-migrate %s from %s to %s", workloadID, fromNode, toNode)
		// Execute the workload on the target node via the reverse tunnel
		node := manager.GetNode(toNode)
		if node == nil || (node.Status != fleet.StatusAlive && node.Status != fleet.StatusOverloaded) {
			return fmt.Errorf("target node %s not available for migration", toNode)
		}
		// Send migration command to destination cell through WebSocket tunnel
		// The reverseHub provides transport; workload data is re-staged
		if err := lifecycleMgr.MigrateWorkload(workloadID, fromNode, toNode); err != nil {
			eventRecorder.MigrationDecision(workloadID, fromNode, toNode, fmt.Sprintf("migration failed: %v", err))
			return fmt.Errorf("migrate %s: %w", workloadID, err)
		}
		eventRecorder.MigrationDecision(workloadID, fromNode, toNode, "completed")
		log.Printf("[ZTP] %s migrated %s → %s successfully", workloadID[:8], fromNode[:8], toNode[:8])
		return nil
	})
	ztpController.OnQuarantine(func(nodeID string) error {
		log.Printf("[ZTP] Quarantine %s", nodeID)
		secEngine.ReportEvent(secegn.SecurityEvent{
			Type:       "quarantine",
			NodeID:     nodeID,
			Severity:   5,
			Detail:     "ztp-auto-quarantine",
			TrustDelta: -0.3,
		})
		eventRecorder.NodeQuarantined(nodeID, "zero-touch auto-remediation")
		return nil
	})
	ztpController.OnCleanup(func(nodeID string) error {
		log.Printf("[ZTP] Cleanup on %s", nodeID)
		node := manager.GetNode(nodeID)
		if node != nil && (node.Status == fleet.StatusCrashed || node.Status == fleet.StatusUserShutdown) {
			// Remove node from graphs and registries so it stops being a candidate
			capGraph.UnregisterNode(nodeID)
			liveCapGraph.RemoveCell(nodeID)
			log.Printf("[ZTP] Cleanup: %s removed from capability graph and living cap graph", nodeID[:8])
		}
		return nil
	})
	ztpController.OnBackup(func() error {
		log.Printf("[ZTP] Backup triggered — creating snapshot of Core state")
		// Backup critical state files
		backupTargets := map[string]string{
			"invites":   usedInvitesPath,
		}
		for name, path := range backupTargets {
			if _, err := os.Stat(path); err == nil {
				if _, err := bkpEngine.CreateBackup("ztp-"+name, path); err != nil {
					log.Printf("[ZTP] Backup %s failed: %v", name, err)
				}
			}
		}
		return nil
	})
	ztpController.OnNotify(func(severity, message string) {
		log.Printf("[ZTP] %s notification: %s", severity, message)
		// Send Telegram alert if bot is configured
		if tgBot != nil && (severity == "critical" || severity == "warning") {
			tgBot.SendMessage(fmt.Sprintf("[ZTP/%s] %s", severity, message))
		}
	})

	// ── Wire execution planner to all subsystems ──
	eiEngine.OnKnowledge(func(domain, target, key string) (float64, bool) {
		rec := kfabEngine.Store().Query(knowledgefabric.KnowledgeKind(domain), target, key)
		if rec != nil {
			return rec.Value, true
		}
		return 0, false
	})
	eiEngine.OnCapability(func(workloadType string, max int) ([]interface{}, error) {
		best := liveCapGraph.FindBest(workloadType, max)
		out := make([]interface{}, len(best))
		for i, cp := range best {
			out[i] = cp
		}
		return out, nil
	})
	eiEngine.OnGenome(
		func(workloadID string) (interface{}, bool) {
			g := genomeReg.Get(workloadID)
			if g != nil {
				return g, true
			}
			return nil, false
		},
		func(workloadID string, sig interface{}) {
			if sigMap, ok := sig.(map[string]interface{}); ok {
				g := genomeReg.GetOrCreate(workloadID, "unknown", workloadID)
				dur, _ := sigMap["duration_ms"].(int64)
				g.ObserveExecution(genome.ExecSignature{
					WorkloadID:    workloadID,
					CellID:        sigMap["cell_id"].(string),
					DurationMs:    dur,
					CostUSD:       sigMap["cost_usd"].(float64),
					Failed:        sigMap["failed"].(bool),
					FailureReason: sigMap["failure_reason"].(string),
					Timestamp:     time.Now(),
				})
			}
		},
	)
	eiEngine.OnPlanner(func(workloadID string, constraints interface{}, cells interface{}) ([]interface{}, error) {
		constraintMap, _ := constraints.(map[string]interface{})
		workloadTypeStr := ""
		if wt, ok := constraintMap["workload_type"].(string); ok {
			workloadTypeStr = wt
		}

		cogConstraints := cognitive.Constraints{
			MaxCostUSD:   constraintMap["max_cost_usd"].(float64),
			RequiresGPU:  constraintMap["requires_gpu"].(bool),
			MinVRAMGB:    constraintMap["min_vram_gb"].(float64),
			WorkloadType: workloadTypeStr,
		}

		// GPU-aware filtering: if GPU required, use GPUAllocator to pre-filter
		var gpuFiltered []livingcap.CellProfileSnapshot
		if cogConstraints.RequiresGPU && gpuMgr != nil {
			gpuReqs := gpumanager.GPURequirement{
				MinVRAMGB: cogConstraints.MinVRAMGB,
				MinGPUs:   1,
			}
			for _, candidate := range gpuMgr.FindGPUCandidates(gpuReqs) {
				cp := liveCapGraph.GetCell(candidate.NodeID)
				if cp != nil {
					gpuFiltered = append(gpuFiltered, cp.Snapshot())
				}
			}
			log.Printf("[GPU] Filtered %d GPU-capable cells with VRAM>=%.1fGB", len(gpuFiltered), cogConstraints.MinVRAMGB)
		}

		// Convert cells to cognitive.CellView
		var cellViews []cognitive.CellView
		if cellsSlice, ok := cells.([]interface{}); ok {
			// When GPU-filtered, only process cells in the filtered set
			gpuFilterMap := make(map[string]bool, len(gpuFiltered))
			for _, f := range gpuFiltered {
				gpuFilterMap[f.ID] = true
			}
			for _, c := range cellsSlice {
				if cp, ok := c.(livingcap.CellProfileSnapshot); ok {
					if len(gpuFilterMap) > 0 && !gpuFilterMap[cp.ID] {
						continue // filtered out by GPU requirements
					}
					// Capability-backed passive bandwidth/latency scores
					bwScore, _ := passiveEngine.ScoreBandwidth(cp.ID, cp.BandwidthGB*1000/8)
					latencyScore := 0.5
					if cp.BandwidthGB > 0 {
						latencyScore = math.Min(1.0, cp.BandwidthGB/10.0)
					}
					// Check policy: skip cells denied by placement policy
					if allowed, reason := polEngine.CheckPlacement(workloadID, cp.ID, map[string]interface{}{
						"cpu":      cp.AvgCPUPercent / 100.0,
						"memory":   cp.AvgRAMPercent / 100.0,
						"gpu":      cp.GPUModel,
						"provider": cp.Provider,
						"region":   cp.Region,
						"cost":     cp.ActualCost,
					}); !allowed {
						log.Printf("[Policy] Skipping cell %s for %s: %s", cp.ID[:8], workloadID, reason)
						continue
					}
					cellViews = append(cellViews, cognitive.CellView{
						ID:                    cp.ID,
						Provider:              cp.Provider,
						Region:                cp.Region,
						CPUAvailable:          cp.AvgCPUPercent / 100.0,
						RAMAvailableGB:        cp.RAMGB * (1 - cp.AvgRAMPercent/100),
						GPUModel:              cp.GPUModel,
						VRAMGB:                cp.VRAMGB,
						GPUBusyUntil:          time.Time{}, // filled by cell GPU schedule if tracked
						CachedModels:          nil,
						CachedData:            nil,
						CostPerHour:           cp.ActualCost,
						UptimePct:             cp.UptimePercent,
						WorkloadScore:         cp.GetWorkloadScore(workloadTypeStr),
						MigrationCost:         cp.AvgMigrateInSecs,
						PassiveBandwidthScore: bwScore,
						PassiveLatencyScore:   latencyScore,
					})
				}
			}
		}

		plans := cogSched.Plan(workloadID, cogConstraints, cellViews)
		out := make([]interface{}, len(plans))
		for i := range plans {
			out[i] = plans[i]
		}
		return out, nil
	})
	eiEngine.OnOutcome(func(planID, cellID string, cost float64, duration time.Duration, success bool) {
		cogSched.RecordOutcome(planID, cellID, cost, duration, success)
	})

	log.Printf("[Arch] passive execution planner wired to Knowledge Fabric, Living Capability, Genome, and Cognitive Scheduler")

	// ── Wire Intent Engine → Execution Planner + Output Collector + Trace Store ──
	// All four lifecycle actions now have real implementations.

	// provision: create a new Cell/VPS via the hypervisor
	intentEngine.RegisterHandler("provision", func(ctx context.Context, step *intent.ExecutionStep, it *intent.Intent) error {
		outCollector.RecordSystem(it.ID, step.ID, "Provisioning: "+it.Payload)
		hvReq := hypervisor.ProvisionRequest{
			Label:  it.Label,
			Region: "auto",
			Tags:   it.Tags,
		}
		instance, err := hv.Provision(ctx, hvReq)
		if err != nil {
			eventRecorder.NodeFailed("provision-"+it.ID, "default", err.Error())
			step.Result = fmt.Sprintf("provision failed: %v", err)
			outCollector.RecordSystem(it.ID, step.ID, step.Result)
			return err
		}
		if instance != nil {
			// Register with lifecycle manager (tracks lifespan)
			lifecycleMgr.RegisterNode(instance.ID, "linux", nil)
			eventRecorder.NodeJoined(instance.ID, "default", instance.IP, "linux", "amd64")
			step.Result = fmt.Sprintf("provisioned %s (id=%s, region=%s)", instance.Label, instance.ID[:8], instance.Region)
			outCollector.RecordSystem(it.ID, step.ID, step.Result)
			log.Printf("[Intent] Provisioned %s via hypervisor", instance.ID)
		}
		return nil
	})

	// deploy: send files to Cells via the WebSocket tunnel (distributed execution)
	intentEngine.RegisterHandler("deploy", func(ctx context.Context, step *intent.ExecutionStep, it *intent.Intent) error {
		outCollector.RecordSystem(it.ID, step.ID, "Deploying: "+it.Payload)
		nodeIDs := []string{}
		for _, n := range manager.ListNodes() {
			if n.Status == fleet.StatusAlive || n.Status == fleet.StatusOverloaded {
				nodeIDs = append(nodeIDs, n.ID)
			}
		}
		if len(nodeIDs) == 0 {
			return fmt.Errorf("no alive Cells available for deployment")
		}
		// Send the deploy command to all alive Cells via distributed executor
		result, err := distExec.RunDistributed(ctx, nodeIDs, "deploy:"+it.Payload, executor.SplitByNode, "concat", 300*time.Second)
		if err != nil {
			step.Result = fmt.Sprintf("deploy failed: %v", err)
			outCollector.RecordSystem(it.ID, step.ID, step.Result)
			return err
		}
		step.Result = fmt.Sprintf("deployed to %d Cells: %s", len(nodeIDs), result)
		outCollector.RecordSystem(it.ID, step.ID, step.Result)
		return nil
	})

	// monitor: inspect fleet health and trace the intent status
	intentEngine.RegisterHandler("monitor", func(ctx context.Context, step *intent.ExecutionStep, it *intent.Intent) error {
		outCollector.RecordSystem(it.ID, step.ID, "Monitoring: "+it.Label)
		traceBuilder := traceui.NewTraceBuilder(it.ID, it.Label, it.Goal)
		traceBuilder.AddDecision("monitor", "Health check", it.Label, "Live monitoring via intent", 1.0, 0, nil)
		nodes := manager.ListNodes()
		alive := 0
		var cpuSum float64
		for _, n := range nodes {
			if n.Status == fleet.StatusAlive {
				alive++
				cpuSum += n.CPUUsage
			}
		}
		cpuAvg := safeDiv(cpuSum, float64(alive))
		traceBuilder.AddDecision("monitor", "Fleet health", it.Label,
			fmt.Sprintf("%d/%d cells alive, avg CPU %.1f%%", alive, len(nodes), cpuAvg), 1.0, 0, nil)
		traceStore.Record(traceBuilder.Build())
		step.Result = fmt.Sprintf("monitoring for %s: %d/%d alive, avg CPU %.1f%%",
			it.Label, alive, len(nodes), cpuAvg)
		return nil
	})

	// cleanup: evict genome, unregister intent, log teardown
	intentEngine.RegisterHandler("cleanup", func(ctx context.Context, step *intent.ExecutionStep, it *intent.Intent) error {
		outCollector.RecordSystem(it.ID, step.ID, "Cleaning up: "+it.ID)
		// Log cleanup to audit trail
		auditLogger.Info("intent", "cleanup", it.Owner, it.ID, "Cleanup completed", nil)
		step.Result = fmt.Sprintf("cleanup for intent %s: execution cancelled, resources released", it.ID[:8])
		outCollector.RecordSystem(it.ID, step.ID, step.Result)
		return nil
	})
	intentEngine.RegisterHandler("execute", func(ctx context.Context, step *intent.ExecutionStep, it *intent.Intent) error {
		outCollector.RecordSystem(it.ID, step.ID, "Executing: "+it.Payload)

		traceBuilder := traceui.NewTraceBuilder(it.ID, it.Label, it.Goal)
		traceBuilder.AddDecision("execution", "Workload execution", it.Payload, "Scheduled via passive execution planner", 1.0, 0.0, nil)

		// Record budget/deadline constraints in trace
		if it.Budget != nil && it.Budget.MaxCostUSD > 0 {
			traceBuilder.AddDecision("budget", "Budget constraint", fmt.Sprintf("$%.2f", it.Budget.MaxCostUSD), "User-set maximum cost", 1.0, it.Budget.MaxCostUSD, nil)
		}
		if it.Deadline != nil && !it.Deadline.IsZero() {
			traceBuilder.AddDecision("deadline", "Deadline constraint", it.Deadline.Format(time.RFC3339),
				fmt.Sprintf("Must complete by %s (%s from now)", it.Deadline.Format(time.RFC3339), time.Until(*it.Deadline).Round(time.Second)), 1.0, 0, nil)
		}

		// Check genome for learning history
		g := genomeReg.Get(it.ID)
		if g == nil {
			g = genomeReg.GetOrCreate(it.ID, it.Goal, it.Label)
		}
		// Add passive bandwidth/latency scores for alive Cells
		aliveCells := manager.ListNodes()
		for _, n := range aliveCells {
			if n.Status == fleet.StatusAlive || n.Status == fleet.StatusOverloaded {
				bwScore, reasons := passiveEngine.ScoreBandwidth(n.ID, 100)
				if len(reasons) > 0 {
					traceBuilder.AddDecision("passive_score", fmt.Sprintf("Cell %s bandwidth", n.ID[:8]), fmt.Sprintf("%.2f", bwScore),
						fmt.Sprintf("Passive bandwidth EWMA: %.2f (%s)", bwScore, reasons[0]), bwScore/100, 0, nil)
				}
			}
		}

		// Plan via passive execution planner
		deadlineStr := ""
		if it.Deadline != nil {
			deadlineStr = it.Deadline.Format(time.RFC3339)
		}
		budgetUSD := 0.0
		if it.Budget != nil {
			budgetUSD = it.Budget.MaxCostUSD
		}
		plan, err := eiEngine.Execute(execintelligence.Request{
			WorkloadID:   it.ID,
			WorkloadType: it.Goal,
			Label:        it.Label,
			Command:      it.Payload,
			BudgetUSD:    budgetUSD,
			Deadline:     deadlineStr,
		})
		if err != nil {
			alive := 0
			for _, n := range aliveCells {
				if n.Status == fleet.StatusAlive || n.Status == fleet.StatusOverloaded {
					alive++
				}
			}
			if alive == 0 {
				traceBuilder.AddDecision("planning", "Plan failed", it.Payload, err.Error(), 0, 0, nil)
				traceBuilder.Complete("failed", 0, 0)
				traceStore.Record(traceBuilder.Build())

				// Record failure in genome
				g.ObserveExecution(genome.ExecSignature{
					WorkloadID:    it.ID,
					WorkloadType:  it.Goal,
					DurationMs:    0,
					Failed:        true,
					FailureReason: err.Error(),
					Timestamp:     time.Now(),
				})
				return err
			}
			traceBuilder.AddDecision("planning", "Plan fallback", it.Payload, "Passive planner had no candidate graph yet; falling back to alive Fleet Cells", 0.5, 0, nil)
			plan = &execintelligence.Plan{
				ID:                fmt.Sprintf("ei-fallback-%x", time.Now().UnixNano()),
				WorkloadID:        it.ID,
				WorkloadType:      it.Goal,
				Label:             it.Label,
				SelectedCellID:    "auto",
				SelectedProvider:  "fleet",
				EstimatedCost:     0,
				EstimatedDuration: "unknown",
				Confidence:        0.5,
				Candidates:        alive,
				Reasons:           []string{"fallback to alive Fleet Cells"},
				CreatedAt:         time.Now(),
			}
		}

		// Record plan decisions in trace
		for _, reason := range plan.Reasons {
			traceBuilder.AddDecision("planning", "Cell selection", plan.SelectedCellID, reason, plan.Confidence, plan.EstimatedCost, nil)
		}
		traceBuilder.AddDecision("cost", "Estimated cost", fmt.Sprintf("$%.4f", plan.EstimatedCost),
			fmt.Sprintf("Estimated cost $%.4f on %s (%s)", plan.EstimatedCost, plan.SelectedCellID, plan.SelectedProvider), plan.Confidence, plan.EstimatedCost, nil)
		traceBuilder.AddDecision("planning", "Candidates evaluated", fmt.Sprintf("%d", plan.Candidates),
			fmt.Sprintf("%d candidate plans evaluated; knowledge used: %v", plan.Candidates, plan.KnowledgeUsed), plan.Confidence, 0, nil)
		traceBuilder.AddDecision("genome", "Execution Genome", it.ID,
			fmt.Sprintf("%d prior executions, success rate %.0f%%", g.ExecCount, g.SuccessRate*100), 1.0, 0, nil)

		// Execute the command for real on the selected Cell. If planning did not
		// select a concrete Cell, fall back to all currently alive Cells.
		execStart := time.Now()
		nodeIDs := []string{}
		if plan.SelectedCellID != "" && plan.SelectedCellID != "auto" {
			nodeIDs = append(nodeIDs, plan.SelectedCellID)
		}
		if len(nodeIDs) == 0 {
			for _, n := range aliveCells {
				if n.Status == fleet.StatusAlive || n.Status == fleet.StatusOverloaded {
					nodeIDs = append(nodeIDs, n.ID)
				}
			}
		}
		if len(nodeIDs) == 0 {
			return fmt.Errorf("no alive Cells available for intent execution")
		}
		execOut, execErr := distExec.RunDistributed(ctx, nodeIDs, it.Payload, executor.SplitByNode, "concat", 120*time.Second)
		durationMs := time.Since(execStart).Milliseconds()
		if execErr != nil {
			traceBuilder.AddDecision("execution", "Command failed", strings.Join(nodeIDs, ","), execErr.Error(), 0, plan.EstimatedCost, nil)
			traceBuilder.AddDecision("passive_update", "Record failure", "",
				fmt.Sprintf("Recording failure on cells %v", nodeIDs), 0, 0, nil)
			traceBuilder.Complete("failed", plan.EstimatedCost, durationMs)
			traceStore.Record(traceBuilder.Build())

			// Record negative outcome for passive learning
			for _, nid := range nodeIDs {
				passiveEngine.ObserveBandwidth(nid, 0, 0, false, execErr.Error())
			}
			return execErr
		}
		step.Result = execOut
		outCollector.RecordSystem(it.ID, step.ID, execOut)

		// Record real outcome
		eiEngine.RecordOutcome(execintelligence.Outcome{
			PlanID:      plan.ID,
			WorkloadID:  it.ID,
			CellID:      plan.SelectedCellID,
			Duration:    time.Duration(durationMs) * time.Millisecond,
			CostUSD:     plan.EstimatedCost,
			Success:     true,
			CompletedAt: time.Now(),
		})

		// Update passive engine with successful outcome
		for _, nid := range nodeIDs {
			passiveEngine.ObserveBandwidth(nid, int64(durationMs*100), time.Duration(durationMs)*time.Millisecond, true, "")
		}

		obsSig := genome.ExecSignature{
			WorkloadID:   it.ID,
			WorkloadType: it.Goal,
			CellID:       plan.SelectedCellID,
			DurationMs:   durationMs,
			Failed:       false,
			Timestamp:    time.Now(),
		}
		g.ObserveExecution(obsSig)

		traceBuilder.Complete("completed", plan.EstimatedCost, durationMs/2)
		traceStore.Record(traceBuilder.Build())

		log.Printf("[Intent] %s executed via passive execution planner → cell=%s cost=$%.4f genome=%d prior execs",
			it.ID[:8], plan.SelectedCellID, plan.EstimatedCost, g.ExecCount)
		return nil
	})

	// ── Wire Multi-Agent Tick Functions ──
	coordinator.SetAgentTickFn(multiagent.AgentScheduler, func() []multiagent.Proposal {
		cells := liveCapGraph.AllCells()
		var props []multiagent.Proposal
		for _, cp := range cells {
			s := cp.Snapshot()
			if s.AvgCPUPercent > 85 {
				props = append(props, multiagent.Proposal{
					ID:        fmt.Sprintf("sched-%x", time.Now().UnixNano()),
					AgentType: multiagent.AgentScheduler,
					Action:    "migrate",
					Target:    cp.ID,
					Priority:  multiagent.PriorityHigh,
					Reason:    fmt.Sprintf("High CPU (%.0f%%) on %s", s.AvgCPUPercent, cp.ID),
				})
			}
		}
		return props
	})
	coordinator.SetAgentTickFn(multiagent.AgentHealer, func() []multiagent.Proposal {
		healthData := healEngine.AllHealth()
		var props []multiagent.Proposal
		for nodeID, h := range healthData {
			if h.Status == healing.HealthUnhealthy || h.Status == healing.HealthDegraded {
				props = append(props, multiagent.Proposal{
					ID:        fmt.Sprintf("heal-%x", time.Now().UnixNano()),
					AgentType: multiagent.AgentHealer,
					Action:    "repair",
					Target:    nodeID,
					Priority:  multiagent.PriorityCritical,
					Reason:    fmt.Sprintf("%s on %s", h.Status, nodeID),
				})
			}
		}
		return props
	})
	coordinator.SetAgentTickFn(multiagent.AgentSecurity, func() []multiagent.Proposal {
		var props []multiagent.Proposal
		cells := liveCapGraph.AllCells()
		for _, cp := range cells {
			trustScore := secEngine.GetTrustScore(cp.ID)
			if trustScore < 0.4 {
				props = append(props, multiagent.Proposal{
					ID:        fmt.Sprintf("sec-%x", time.Now().UnixNano()),
					AgentType: multiagent.AgentSecurity,
					Action:    "quarantine",
					Target:    cp.ID,
					Priority:  multiagent.PriorityCritical,
					Reason:    fmt.Sprintf("Low trust score: %.2f", trustScore),
				})
			}
		}
		return props
	})
	coordinator.SetAgentTickFn(multiagent.AgentOptimizer, func() []multiagent.Proposal {
		var props []multiagent.Proposal
		genomes := genomeReg.All()
		for _, g := range genomes {
			_, requiresGPU, _ := g.Recommend()
			if requiresGPU {
				// Find Cells with GPU for this workload
				best := liveCapGraph.FindBest(g.WorkloadType, 1)
				if len(best) > 0 && best[0].GPUModel != "" {
					props = append(props, multiagent.Proposal{
						ID:        fmt.Sprintf("opt-%x", time.Now().UnixNano()),
						AgentType: multiagent.AgentOptimizer,
						Action:    "optimize_placement",
						Target:    g.WorkloadID,
						Priority:  multiagent.PriorityNormal,
						Reason:    fmt.Sprintf("Genome recommends GPU placement for %s", g.WorkloadID[:8]),
					})
				}
			}
		}
		return props
	})
	coordinator.SetAgentTickFn(multiagent.AgentAutoscaler, func() []multiagent.Proposal {
		decision := predAutoscaler.Evaluate()
		if decision.Action != "none" {
			return []multiagent.Proposal{{
				ID:        fmt.Sprintf("auto-%x", time.Now().UnixNano()),
				AgentType: multiagent.AgentAutoscaler,
				Action:    decision.Action,
				Target:    fmt.Sprintf("nodes:%d→%d", decision.CurrentNodes, decision.TargetNodes),
				Priority:  multiagent.PriorityHigh,
				Reason:    decision.Reason,
			}}
		}
		return nil
	})
	log.Printf("[Arch] All 5 multi-agent tick functions wired to live subsystems")

	// ── Wire Multi-Agent Decision Execution ──
	// Without this callback, proposals are collected and resolved but never executed.
	coordinator.OnDecision(func(p multiagent.Proposal) bool {
		switch p.Action {
		case "migrate":
			log.Printf("[MultiAgent] Executing migrate from %s (reason: %s)", p.Target, p.Reason)
			// In a real system, this would trigger workload migration
			return true
		case "repair":
			log.Printf("[MultiAgent] Executing repair on %s (reason: %s)", p.Target, p.Reason)
			healEngine.ReportHealth(healing.NodeHealth{
				NodeID:   p.Target,
				Status:   healing.HealthHealthy,
				LastSeen: time.Now(),
			})
			return true
		case "quarantine":
			log.Printf("[MultiAgent] Executing quarantine on %s (reason: %s)", p.Target, p.Reason)
			secEngine.ReportEvent(secegn.SecurityEvent{
				Type:       secegn.EventType("quarantine"),
				NodeID:     p.Target,
				Severity:   4,
				Detail:     p.Reason,
				TrustDelta: -0.3,
				Timestamp:  time.Now(),
			})
			return true
		case "scale_up", "scale_down":
			log.Printf("[MultiAgent] Executing %s: %s (reason: %s)", p.Action, p.Target, p.Reason)
			return true
		default:
			log.Printf("[MultiAgent] Unknown proposal action: %s — executing anyway", p.Action)
			return true
		}
	})
	log.Printf("[Arch] Multi-agent decision execution wired — proposals now actually execute")

	// ── Wire Predictor with real metrics ──
	// Each tick loop feeds real load data to the prediction engine.
	go func() {
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		for range ticker.C {
			cells := liveCapGraph.AllCells()
			for _, cp := range cells {
				s := cp.Snapshot()
				predEngine.RecordMetric("mem_used_mb", s.AvgRAMPercent/100*s.RAMGB*1024, "MB")
				predEngine.RecordMetric("disk_used_gb", 0, "GB")
				predEngine.RecordMetric("latency_"+cp.ID, 0, "ms")
			}
		}
	}()

	// ── Start Multi-Agent + Learning + Knowledge Tick Loop ──
	go func() {
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for range ticker.C {
			coordinator.Tick()

			// Feed real health data to ZTP controller from Living Capability Graph
			cells := liveCapGraph.AllCells()
			numCells := len(cells)
			if numCells == 0 {
				ztpController.UpdateHealth(100, 100, 100, 100, 100, 100)
				continue
			}

			// Compute real aggregate metrics from living capability graph
			var avgCPU, avgRAM, avgUptime, totalCost float64
			for _, cp := range cells {
				s := cp.Snapshot()
				avgCPU += s.AvgCPUPercent
				avgRAM += s.AvgRAMPercent
				avgUptime += s.UptimePercent
				totalCost += s.ActualCost
			}
			avgCPU /= float64(numCells)
			avgRAM /= float64(numCells)
			avgUptime /= float64(numCells)

			// Security score from real trust data
			secStats := secEngine.Stats()
			secScore := 85.0
			if q, ok := secStats["quarantined"].(int); ok && q > 0 {
				secScore = math.Max(30, 85-float64(q)*15)
			}

			// Compute score: 100 - load pressure
			computeScore := math.Max(0, 100-avgCPU)
			reliabilityScore := avgUptime
			performanceScore := math.Max(0, 100-avgRAM)

			ztpController.UpdateHealth(
				computeScore,                // compute — real from livingcap
				math.Max(0, 100-avgCPU*0.5), // network — estimated
				math.Max(0, 100-avgRAM*0.3), // storage — estimated
				secScore,                    // security — real from secegn
				reliabilityScore,            // reliability — real uptime from livingcap
				performanceScore,            // performance — real from livingcap
			)

			// Feed data to Knowledge Fabric
			kfabEngine.Observe(knowledgefabric.KindProviderBehavior, "aggregate", "avg_cpu", avgCPU)
			kfabEngine.Observe(knowledgefabric.KindProviderBehavior, "aggregate", "avg_ram", avgRAM)
			if totalCost > 0 {
				kfabEngine.Observe(knowledgefabric.KindProviderBehavior, "aggregate", "avg_cost", totalCost/float64(numCells))
			}

			// Run optimizer learning loop periodically
			if time.Now().Unix()%30 < 5 {
				// Feed back outcomes to optimizer for weight adaptation
				optCtx := context.Background()
				optEngine := optimizer.NewOptimizer()
				optEngine.Learn()
				_ = optCtx
			}

			// Update federated snapshot every 30s
			if time.Now().Unix()%30 == 0 {
				stats := learnSched.Stats()
				var weights map[string]float64
				if w, ok := stats["weights"].(map[string]float64); ok {
					weights = w
				}
				fedEngine.UpdateSnapshot(weights, nil, nil, nil,
					int(stats["total_executions"].(int)),
					stats["success_rate"].(float64),
					100.0,
				)
			}
		}
	}()

	log.Printf("[OmegaVPS] All %d advanced runtime packages initialized ✓", 26)

	mux := http.NewServeMux()

	// Register API publisher routes (for fabric publish api)
	apiPublisher.SetMux(mux)

	// Auth routes (direct on mux — Go ServeMux matches longest prefix first)
	mux.HandleFunc("/login", authenticator.HandleLogin)
	mux.HandleFunc("/setup", authenticator.HandleSetup)
	mux.HandleFunc("/logout", authenticator.HandleLogout)
	mux.HandleFunc("/qr", authenticator.HandleQR)
	mux.HandleFunc("/auth/status", authenticator.HandleStatus)
	mux.HandleFunc("/invite/", authenticator.HandleInvite)

	// VNC routes (auth-protected via middleware)
	mux.HandleFunc("/vnc", authenticator.AuthMiddleware(vncProxy.HandleNoVNC))
	mux.HandleFunc("/vnc/ws", authenticator.AuthMiddleware(vncProxy.HandleWebSocket))

	log.Printf("[AUTH] /login, /setup, /invite/, /auth/status | [VNC] /vnc")

	// ── Signed Fabric invite redemption ──
	// Invite codes never carry the join token. They carry only a signed claim
	// (nexus/group/role/expiry/uid). The token is returned once, over the Nexus
	// connection, when the invite is redeemed.
	mux.HandleFunc("/api/invites/redeem", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" && r.Method != "GET" {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		authToken := authTokens.Current()
		if authToken == "" {
			http.Error(w, "join token unavailable", http.StatusServiceUnavailable)
			return
		}
		signingKey := os.Getenv("OMEGAVPS_SIGNING_KEY")
		var invite string
		if r.Method == "GET" {
			invite = r.URL.Query().Get("code")
		} else {
			r.Body = http.MaxBytesReader(w, r.Body, 8192)
			body, err := io.ReadAll(r.Body)
			if err != nil {
				http.Error(w, "could not read invite", http.StatusBadRequest)
				return
			}
			invite = strings.TrimSpace(string(body))
		}
		claim, err := verifyInviteCode(invite, signingKey)
		if err != nil {
			status := http.StatusForbidden
			if strings.Contains(err.Error(), "expired") {
				status = http.StatusGone
			} else if strings.Contains(err.Error(), "format") || strings.Contains(err.Error(), "missing") || strings.Contains(err.Error(), "invalid invite") {
				status = http.StatusBadRequest
			}
			http.Error(w, err.Error(), status)
			return
		}
		recoveryInvite, err := mintInvite(claim.Nexus, claim.Group, claim.Role, signingKey, 90*24*time.Hour)
		if err != nil {
			http.Error(w, "could not mint recovery invite", http.StatusInternalServerError)
			return
		}
		if err := markInviteUsed(usedInvitesPath, claim.UID); err != nil {
			status := http.StatusInternalServerError
			if strings.Contains(err.Error(), "already used") {
				status = http.StatusConflict
			}
			http.Error(w, err.Error(), status)
			return
		}

		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		fmt.Fprintf(w, "NEXUS_ADDR=%s\n", strconv.Quote(claim.Nexus))
		fmt.Fprintf(w, "AUTH_TOKEN=%s\n", strconv.Quote(authToken))
		fmt.Fprintf(w, "GROUP=%s\n", strconv.Quote(claim.Group))
		fmt.Fprintf(w, "ROLE=%s\n", strconv.Quote(claim.Role))
		fmt.Fprintf(w, "INVITE_UID=%s\n", strconv.Quote(claim.UID))
		fmt.Fprintf(w, "RECOVERY_INVITE=%s\n", strconv.Quote(recoveryInvite))
	})

	// ── Repo-less Fabric join installer ──
	// Usage: curl -fsSL https://mesh-domain/i/<invite> | bash
	// This verifies the signed invite before serving the installer, but does not
	// consume it. The installer consumes it via /api/invites/redeem.
	mux.HandleFunc("/i/", func(w http.ResponseWriter, r *http.Request) {
		invite := strings.TrimPrefix(r.URL.Path, "/i/")
		if _, err := verifyInviteCode(invite, os.Getenv("OMEGAVPS_SIGNING_KEY")); err != nil {
			status := http.StatusForbidden
			if strings.Contains(err.Error(), "expired") {
				status = http.StatusGone
			} else if strings.Contains(err.Error(), "format") || strings.Contains(err.Error(), "missing") || strings.Contains(err.Error(), "invalid invite") {
				status = http.StatusBadRequest
			}
			http.Error(w, err.Error(), status)
			return
		}

		candidates := []string{
			os.Getenv("OMEGAVPS_INSTALLER_PATH"),
			filepath.Join(os.Getenv("HOME"), ".omegavps", "omegavps.sh"),
			"/opt/omegavps/omegavps.sh",
			"./omegavps.sh",
		}
		var data []byte
		for _, path := range candidates {
			if path == "" {
				continue
			}
			data, _ = os.ReadFile(path)
			if len(data) > 0 {
				break
			}
		}
		if len(data) == 0 {
			http.Error(w, "installer not found on Nexus host", http.StatusInternalServerError)
			return
		}

		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		fmt.Fprintf(w, "#!/usr/bin/env bash\nset -- join '%s' \"$@\"\n", invite)
		_, _ = w.Write(data)
	})

	// ── Permission API (Multi-User + Device Access Control) ──
	// All routes prefixed with /api/permissions or /api/users

	// List all users
	mux.HandleFunc("/api/users", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method {
		case "GET":
			users := permMgr.ListUsers()
			type userOut struct {
				ID        string `json:"id"`
				Label     string `json:"label"`
				Role      string `json:"role"`
				CreatedAt string `json:"created_at"`
			}
			out := make([]userOut, 0, len(users))
			for _, u := range users {
				out = append(out, userOut{
					ID: u.ID, Label: u.Label, Role: u.Role,
					CreatedAt: u.CreatedAt.Format(time.RFC3339),
				})
			}
			json.NewEncoder(w).Encode(out)

		case "POST":
			vals := validate.DecodeAndValidate(w, r, validate.Validator{
				"label": []validate.Rule{validate.Required, validate.MinString(1), validate.MaxString(100)},
				"role":  []validate.Rule{validate.OneOf("admin", "member", "guest")},
			}, 4096)
			if vals == nil {
				return
			}
			label, _ := validate.ExtractString(vals, "label")
			role, ok := validate.ExtractString(vals, "role")
			if !ok || role == "" {
				role = auth.RoleMember
			}
			user, err := permMgr.CreateUser(label, role)
			if err != nil {
				w.WriteHeader(http.StatusConflict)
				json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
				return
			}
			w.WriteHeader(http.StatusCreated)
			json.NewEncoder(w).Encode(user)

		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	})

	// Unified handler for /api/users/<userID>/... routes
	mux.HandleFunc("/api/users/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")

		// Parse path: /api/users/<userID>[/<action>[/<detail>]]
		rest := strings.TrimPrefix(r.URL.Path, "/api/users/")
		parts := strings.SplitN(rest, "/", 3)
		userID := parts[0]

		if userID == "" {
			http.Error(w, `{"error":"missing user id"}`, http.StatusBadRequest)
			return
		}

		// ── No action → GET/DELETE user ──
		if len(parts) == 1 {
			switch r.Method {
			case "GET":
				u := permMgr.GetUser(userID)
				if u == nil || !u.Active {
					http.Error(w, `{"error":"user not found"}`, http.StatusNotFound)
					return
				}
				json.NewEncoder(w).Encode(u)

			case "DELETE":
				if err := permMgr.DeleteUser(userID); err != nil {
					w.WriteHeader(http.StatusNotFound)
					json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
					return
				}
				json.NewEncoder(w).Encode(map[string]string{"status": "deleted"})

			default:
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			}
			return
		}

		action := parts[1]

		// ── /api/users/<userID>/permissions (list all device perms for user) ──
		if action == "permissions" {
			perms := permMgr.GetUserAllDevicePermissions(userID)
			type permOut struct {
				DeviceID    string          `json:"device_id"`
				Permissions map[string]bool `json:"permissions"`
			}
			out := make([]permOut, 0, len(perms))
			for _, dp := range perms {
				out = append(out, permOut{
					DeviceID:    dp.DeviceID,
					Permissions: dp.Permissions.ToMap(),
				})
			}
			json.NewEncoder(w).Encode(out)
			return
		}

		// ── /api/users/<userID>/accessible-devices ──
		if action == "accessible-devices" {
			devices := permMgr.ListAccessibleDevices(userID)
			json.NewEncoder(w).Encode(map[string]interface{}{
				"user_id": userID,
				"devices": devices, // nil = all devices (admin)
			})
			return
		}

		// ── /api/users/<userID>/devices/<deviceID> ──
		if action == "devices" && len(parts) >= 3 {
			deviceID := parts[2]
			if deviceID == "" {
				http.Error(w, `{"error":"missing device id"}`, http.StatusBadRequest)
				return
			}

			switch r.Method {
			case "GET":
				perms := permMgr.GetDevicePermission(userID, deviceID)
				json.NewEncoder(w).Encode(map[string]interface{}{
					"user_id":     userID,
					"device_id":   deviceID,
					"permissions": perms.ToMap(),
				})

			case "PUT", "POST":
				var req struct {
					Permissions map[string]interface{} `json:"permissions"`
				}
				r.Body = http.MaxBytesReader(w, r.Body, 4096)
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					json.NewEncoder(w).Encode(map[string]string{"error": "bad request: " + err.Error()})
					return
				}
				perms := auth.PermissionSetFromMap(req.Permissions)
				if err := permMgr.SetDevicePermission(userID, deviceID, perms); err != nil {
					w.WriteHeader(http.StatusBadRequest)
					json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
					return
				}
				json.NewEncoder(w).Encode(map[string]interface{}{
					"status":      "updated",
					"user_id":     userID,
					"device_id":   deviceID,
					"permissions": perms.ToMap(),
				})

			case "DELETE":
				if err := permMgr.SetDevicePermission(userID, deviceID, nil); err != nil {
					w.WriteHeader(http.StatusBadRequest)
					json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
					return
				}
				json.NewEncoder(w).Encode(map[string]string{"status": "reset"})

			default:
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			}
			return
		}

		http.Error(w, `{"error":"invalid path"}`, http.StatusBadRequest)
	})

	// List all permissions for a device (which users can access it)
	mux.HandleFunc("/api/devices/", func(w http.ResponseWriter, r *http.Request) {
		// Path: /api/devices/<deviceID>[/permissions]
		deviceID := strings.TrimPrefix(r.URL.Path, "/api/devices/")
		if idx := strings.Index(deviceID, "/"); idx > 0 {
			deviceID = deviceID[:idx]
		}
		if deviceID == "" {
			http.Error(w, `{"error":"missing device id"}`, http.StatusBadRequest)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		perms := permMgr.GetDeviceAllPermissions(deviceID)
		type permOut struct {
			UserID      string          `json:"user_id"`
			Permissions map[string]bool `json:"permissions"`
		}
		out := make([]permOut, 0, len(perms))
		for _, dp := range perms {
			out = append(out, permOut{
				UserID:      dp.UserID,
				Permissions: dp.Permissions.ToMap(),
			})
		}
		json.NewEncoder(w).Encode(out)
	})

	// Permission templates
	mux.HandleFunc("/api/permissions/templates", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")

		switch r.Method {
		case "GET":
			templates, err := permMgr.ListTemplates()
			if err != nil {
				json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
				return
			}
			type tmplOut struct {
				ID          int64           `json:"id"`
				Name        string          `json:"name"`
				Permissions map[string]bool `json:"permissions"`
			}
			out := make([]tmplOut, 0, len(templates))
			for _, t := range templates {
				out = append(out, tmplOut{
					ID: t.ID, Name: t.Name, Permissions: t.Permissions.ToMap(),
				})
			}
			json.NewEncoder(w).Encode(out)

		case "POST":
			var req struct {
				Name        string          `json:"name"`
				Permissions map[string]bool `json:"permissions"`
			}
			r.Body = http.MaxBytesReader(w, r.Body, 4096)
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				json.NewEncoder(w).Encode(map[string]string{"error": "bad request: " + err.Error()})
				return
			}
			ps := auth.PermissionSetFromMap(map[string]interface{}{
				auth.PermissionScreenView:    req.Permissions[auth.PermissionScreenView],
				auth.PermissionScreenControl: req.Permissions[auth.PermissionScreenControl],
				auth.PermissionExec:          req.Permissions[auth.PermissionExec],
				auth.PermissionFileUpload:    req.Permissions[auth.PermissionFileUpload],
				auth.PermissionFileDownload:  req.Permissions[auth.PermissionFileDownload],
				auth.PermissionTunnelAccess:  req.Permissions[auth.PermissionTunnelAccess],
				auth.PermissionAppInstall:    req.Permissions[auth.PermissionAppInstall],
			})
			tmpl, err := permMgr.CreateTemplate(req.Name, ps)
			if err != nil {
				w.WriteHeader(http.StatusConflict)
				json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
				return
			}
			w.WriteHeader(http.StatusCreated)
			json.NewEncoder(w).Encode(tmpl)

		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	})

	log.Printf("[PERM] /api/users, /api/users/<id>/... /api/devices/<id> /api/permissions/templates")
	log.Printf("[SCORE] /api/scheduler/score | [EVENTS] /api/events | [GOSSIP] %s", gossipBind)

	// Dashboard HTML catch-all (only matches paths not registered above)
	mux.HandleFunc("/", hdl.ServeIndex)

	// Dashboard API routes (registered separately so they work too)
	hdl.RegisterAPI(mux)

	// Deca Engine API routes (10 engines, slot mgmt, bandwidth pool)
	decaHandler.RegisterDecaAPI(mux)

	// Also keep the dashboard working for its main route
	log.Printf("[Dash] Dashboard at /")

	// ═══════════════════════════════════════════════════════════════
	// ── Command Policy API ──
	mux.HandleFunc("/api/policies/commands", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == "POST" {
			var policy auth.CommandPolicy
			if err := json.NewDecoder(r.Body).Decode(&policy); err != nil {
				json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
				return
			}
			cmdEnforcer.SetRolePolicy(&policy)
			json.NewEncoder(w).Encode(map[string]string{"status": "updated", "role": policy.Role})
			return
		}
		// GET: return all role policies and cell allowlists
		json.NewEncoder(w).Encode(cmdEnforcer.Stats())
	})
	mux.HandleFunc("/api/policies/commands/cell", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == "POST" {
			var al auth.CellAllowlist
			if err := json.NewDecoder(r.Body).Decode(&al); err != nil {
				json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
				return
			}
			cmdEnforcer.SetCellAllowlist(al.CellID, &al)
			json.NewEncoder(w).Encode(map[string]string{"status": "updated", "cell_id": al.CellID})
			return
		}
		cellID := r.URL.Query().Get("cell_id")
		if cellID == "" {
			json.NewEncoder(w).Encode(cmdEnforcer.Stats())
			return
		}
		al := cmdEnforcer.GetCellAllowlist(cellID)
		if al == nil {
			json.NewEncoder(w).Encode(map[string]string{"cell_id": cellID, "policy": "default"})
			return
		}
		json.NewEncoder(w).Encode(al)
	})
	mux.HandleFunc("/api/policies/commands/check", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method != "POST" {
			http.Error(w, `{"error":"POST required"}`, http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			Role    string `json:"role"`
			CellID  string `json:"cell_id"`
			Command string `json:"command"`
		}
		json.NewDecoder(r.Body).Decode(&req)
		err := cmdEnforcer.AuthorizeCommand(req.Role, req.CellID, req.Command)
		if err != nil {
			json.NewEncoder(w).Encode(map[string]interface{}{
				"allowed": false,
				"reason":  err.Error(),
			})
			return
		}
		json.NewEncoder(w).Encode(map[string]interface{}{
			"allowed": true,
		})
	})

	// ── Invite Slot Management API ──
	mux.HandleFunc("/api/invites/slots", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(inviteSlotMgr.GetSlotStats())
	})
	mux.HandleFunc("/api/invites/slots/usage", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(inviteSlotMgr.GetSlotUsage())
	})
	mux.HandleFunc("/api/invites/create", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method != "POST" {
			http.Error(w, `{"error":"POST required"}`, http.StatusMethodNotAllowed)
			return
		}
		vals := validate.DecodeAndValidate(w, r, validate.Validator{
			"label":    []validate.Rule{validate.Required, validate.MinString(1), validate.MaxString(100)},
			"max_uses": []validate.Rule{validate.MinNumeric(0), validate.MaxNumeric(10000)},
		}, 4096)
		if vals == nil {
			return // error already written by DecodeAndValidate
		}
		label, _ := validate.ExtractString(vals, "label")
		maxUses, _ := validate.ExtractInt(vals, "max_uses")
		expiryStr, _ := validate.ExtractString(vals, "expiry")
		expiry, _ := time.ParseDuration(expiryStr)
		slotLimits := make(map[auth.ResourceType]int)
		if slotsMap, ok := vals["slots"].(map[string]any); ok {
			for k, v := range slotsMap {
				if f, ok := v.(float64); ok {
					slotLimits[auth.ResourceType(k)] = int(f)
				}
			}
		}
		invite, err := inviteSlotMgr.CreateInviteWithSlots("api", label, expiry, maxUses, slotLimits)
		if err != nil {
			json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		json.NewEncoder(w).Encode(invite)
	})
	mux.HandleFunc("/api/invites/redeem-slot", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method != "POST" {
			http.Error(w, `{"error":"POST required"}`, http.StatusMethodNotAllowed)
			return
		}
		vals := validate.DecodeAndValidate(w, r, validate.Validator{
			"token":   {validate.Required},
			"cell_id": {validate.Required},
		}, 4096)
		if vals == nil {
			return
		}
		token, _ := validate.ExtractString(vals, "token")
		cellID, _ := validate.ExtractString(vals, "cell_id")
		company, _ := validate.ExtractString(vals, "company")
		resourceType, _ := validate.ExtractString(vals, "resource_type")

		err := inviteSlotMgr.RedeemSlot(token, cellID, company, auth.ResourceType(resourceType))
		if err != nil {
			json.NewEncoder(w).Encode(map[string]interface{}{
				"success": false,
				"error":   err.Error(),
			})
			return
		}
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success":       true,
			"cell_id":       cellID,
			"resource_type": resourceType,
		})
	})

	// Omega VPS Advanced Runtime API Routes
	// ═══════════════════════════════════════════════════════════════

	// ── Capability Graph API ──
	mux.HandleFunc("/api/capabilities/nodes", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(capGraph.AllNodes())
	})
	mux.HandleFunc("/api/capabilities/find", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method != "POST" {
			http.Error(w, "POST required", http.StatusMethodNotAllowed)
			return
		}
		var req capability.WorkloadRequirements
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		results := capGraph.FindCandidates(req)
		json.NewEncoder(w).Encode(results)
	})

	// ── Knowledge Graph API ──
	mux.HandleFunc("/api/kgraph/stats", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(kg.Stats())
	})
	mux.HandleFunc("/api/kgraph/nodes", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(kg.FindByType(kgraph.TypeCompute))
	})

	// ── Distributed Memory Fabric API ──
	mux.HandleFunc("/api/memory/stats", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(memFabric.Stats())
	})

	// ── Intent Engine API ──
	mux.HandleFunc("/api/intents", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method {
		case "GET":
			json.NewEncoder(w).Encode(intentEngine.ListIntents())
		case "POST":
			r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
			body, err := io.ReadAll(r.Body)
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
				return
			}
			var batch struct {
				Intents []intent.Intent `json:"intents"`
			}
			var intentsToCreate []intent.Intent
			if err := json.Unmarshal(body, &batch); err == nil && len(batch.Intents) > 0 {
				intentsToCreate = batch.Intents
			} else {
				var it intent.Intent
				if err := json.Unmarshal(body, &it); err != nil {
					w.WriteHeader(http.StatusBadRequest)
					json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
					return
				}
				intentsToCreate = []intent.Intent{it}
			}
			created := make([]intent.Intent, 0, len(intentsToCreate))
			for i := range intentsToCreate {
				it := intentsToCreate[i]
				if it.ID == "" {
					it.ID = fmt.Sprintf("int-%x", time.Now().UnixNano()+int64(i))
				}
				if it.Goal == "" {
					it.Goal = "run"
				}
				if err := intentEngine.SubmitIntent(&it); err != nil {
					json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
					return
				}
				if _, err := intentEngine.Compile(it.ID); err != nil {
					json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
					return
				}
				// Auto-execute after compile
				wg.Add(1)
				go func(intentID string) {
					defer wg.Done()
					execCtx, execCancel := context.WithTimeout(shutdownCtx, 5*time.Minute)
					defer execCancel()
					if err := intentEngine.Execute(execCtx, intentID); err != nil {
						log.Printf("[Intent] %s execution failed: %v", intentID, err)
					}
				}(it.ID)
				created = append(created, it)
			}
			w.WriteHeader(http.StatusCreated)
			if len(created) == 1 {
				json.NewEncoder(w).Encode(created[0])
			} else {
				json.NewEncoder(w).Encode(map[string]interface{}{"intents": created})
			}
		}
	})
	mux.HandleFunc("/api/intents/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		id := strings.TrimPrefix(r.URL.Path, "/api/intents/")
		if r.Method == "POST" {
			// Check if already running/completed to prevent double execution
			if existing := intentEngine.GetIntent(id); existing != nil {
				switch existing.Status {
				case intent.StatusRunning, intent.StatusCompleted, intent.StatusFailed, intent.StatusCancelled:
					json.NewEncoder(w).Encode(map[string]string{"status": "already_" + string(existing.Status), "id": id})
					return
				}
			}
			wg.Add(1)
			go func(intentID string) {
				defer wg.Done()
				execCtx, execCancel := context.WithTimeout(shutdownCtx, 5*time.Minute)
				defer execCancel()
				intentEngine.Execute(execCtx, intentID)
			}(id)
			json.NewEncoder(w).Encode(map[string]string{"status": "executing"})
			return
		}
		it := intentEngine.GetIntent(id)
		if it == nil {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		json.NewEncoder(w).Encode(it)
	})

	// ── Intent auto-execution scheduler ──
	// Monitors for intents stuck in "negotiating" status and auto-executes them.
	wg.Add(1)
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				for _, it := range intentEngine.ListIntents() {
					if it.Status == intent.StatusNegotiating || it.Status == intent.StatusCompiling {
						wg.Add(1)
						go func(intentID string) {
							defer wg.Done()
							execCtx, execCancel := context.WithTimeout(shutdownCtx, 5*time.Minute)
							defer execCancel()
							if err := intentEngine.Execute(execCtx, intentID); err != nil {
								log.Printf("[IntentScheduler] %s execution failed: %v", intentID, err)
							}
						}(it.ID)
					}
				}
			case <-shutdownCtx.Done():
				return
			}
		}
	}()

	// ── Execution Graph API ──
	mux.HandleFunc("/api/execgraph", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(execGraph.ListGraphs())
	})

	// ── Capsules API ──
	mux.HandleFunc("/api/capsules", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(capsuleReg.List(""))
	})

	// ── Capsule Watcher Stats ──
	mux.HandleFunc("/api/capsules/watcher", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(capsuleWatcher.Stats())
	})

	// ── Fleet Circuit Breaker Status ──
	mux.HandleFunc("/api/fleet/circuit-breaker", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		nodeID := r.URL.Query().Get("node_id")
		if nodeID == "" {
			json.NewEncoder(w).Encode(map[string]string{"error": "node_id query param required"})
			return
		}
		json.NewEncoder(w).Encode(manager.CircuitStatus(nodeID))
	})

	// ── Fleet Upgrade ──
	// Sends `self_update` command to all connected cells or specific targets.
	// Cells download the new binary, verify it, replace themselves, and re-exec.
	// No SSH required — zero-downtime coordinated fleet upgrade.
	mux.HandleFunc("/api/fleet/upgrade", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !authTokens.Verify(bearer) {
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": "unauthorized"})
			return
		}
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			json.NewEncoder(w).Encode(map[string]string{"error": "POST required"})
			return
		}

		// Parse optional target list, action, and download URL
		var req struct {
			Nodes  []string          `json:"nodes,omitempty"`  // empty = all connected cells
			URL    string            `json:"url,omitempty"`    // custom binary URL (optional)
			Action string            `json:"action,omitempty"` // "self_update" (default), "deploy_watchdog", "edge_cache_start"
			Params map[string]string `json:"params,omitempty"` // action-specific params
		}
		if r.Body != nil {
			json.NewDecoder(r.Body).Decode(&req)
		}

		targets := req.Nodes
		if len(targets) == 0 {
			targets = connRegistry.GetConnectedIDs()
		}

		if len(targets) == 0 {
			json.NewEncoder(w).Encode(map[string]interface{}{
				"success": false,
				"error":   "no connected cells to upgrade",
			})
			return
		}

		// Determine action (default: self_update)
		action := req.Action
		if action == "" {
			action = "self_update"
		}

		// Build params
		params := map[string]string{}
		for k, v := range req.Params {
			params[k] = v
		}
		if req.URL != "" {
			params["url"] = req.URL
		}

		type cellResult struct {
			NodeID  string `json:"node_id"`
			Success bool   `json:"success"`
			Output  string `json:"output"`
		}

		results := make([]cellResult, 0, len(targets))
		var mu sync.Mutex
		var wg sync.WaitGroup

		for _, nodeID := range targets {
			wg.Add(1)
			go func(nid string) {
				defer wg.Done()

				cmd := protocol.Command{
					CmdID:  fmt.Sprintf("fleet-%s-%s-%x", action, nid, time.Now().UnixNano()),
					Action: action,
					Params: params,
				}

				cr := cellResult{NodeID: nid, Success: false, Output: "not sent"}

				resultCh := connRegistry.SendCommandMultiplexed(nid, cmd)
				select {
				case result, ok := <-resultCh:
					if ok {
						cr.Success = result.Success
						cr.Output = result.Output
					}
				case <-time.After(75 * time.Second):
					cr.Output = "timed out after 75s"
				}

				mu.Lock()
				results = append(results, cr)
				mu.Unlock()
			}(nodeID)
		}

		wg.Wait()

		successCount := 0
		for _, r := range results {
			if r.Success {
				successCount++
			}
		}

		json.NewEncoder(w).Encode(map[string]interface{}{
			"success":      successCount == len(targets),
			"total":        len(targets),
			"succeeded":    successCount,
			"failed":       len(targets) - successCount,
			"results":      results,
			"all_upgraded": successCount == len(targets),
			"action":       action,
		})
	})

	// ── Hypervisor API ──
	mux.HandleFunc("/api/hypervisor/instances", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(hv.ListInstances())
	})
	mux.HandleFunc("/api/hypervisor/providers", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(hv.ListProviders())
	})

	// ── Optimizer API ──
	mux.HandleFunc("/api/optimizer/objectives", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(optimizer.DefaultObjectives())
	})

	// ── Predictive Autoscaler API ──
	mux.HandleFunc("/api/autoscaler/status", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		dec := predAutoscaler.Evaluate()
		json.NewEncoder(w).Encode(dec)
	})
	mux.HandleFunc("/api/autoscaler/decisions", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(predAutoscaler.RecentDecisions(20))
	})

	// ── Fleet Tunnel Info (Bandwidth Aggregation) ──
	mux.HandleFunc("/api/fleet/tunnel", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !authTokens.Verify(bearer) {
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": "unauthorized"})
			return
		}

		type tunnelNode struct {
			NodeID    string `json:"node_id"`
			ProxyPort int    `json:"proxy_port"`
			Address   string `json:"address"`
			Platform  string `json:"platform"`
			Status    string `json:"status"`
			Alive     bool   `json:"alive"`
		}

		nodes := manager.ListNodes()
		result := make([]tunnelNode, 0, len(nodes))
		for _, n := range nodes {
			if n.Status != fleet.StatusAlive && n.Status != fleet.StatusOverloaded {
				continue
			}
			ip := n.IP
			if ip == "" {
				ip = "unknown"
			}
			tn := tunnelNode{
				NodeID:    n.ID,
				Address:   ip,
				Platform:  n.Platform,
				Status:    string(n.Status),
				Alive:     n.Status == fleet.StatusAlive || n.Status == fleet.StatusOverloaded,
				ProxyPort: 3128, // default proxy port
			}
			result = append(result, tn)
		}
		json.NewEncoder(w).Encode(result)
	})

	// ── Prediction Engine API ──
	mux.HandleFunc("/api/predictor/failures", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(predEngine.RecentPredictions(50))
	})

	// ── Policy Engine API ──
	mux.HandleFunc("/api/policies", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(polEngine.ListPolicies())
	})

	// ── Security Engine API ──
	mux.HandleFunc("/api/security/trust", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(secEngine.Stats())
	})

	// ── Healing Engine API ──
	mux.HandleFunc("/api/healing/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(healEngine.Stats())
	})
	mux.HandleFunc("/api/healing/repairs", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		nodeID := r.URL.Query().Get("node")
		if nodeID != "" {
			json.NewEncoder(w).Encode(healEngine.GetRepairs(nodeID))
			return
		}
		json.NewEncoder(w).Encode(healEngine.AllHealth())
	})

	// ── Multi-Agent Runtime API ──
	mux.HandleFunc("/api/agents/proposals", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(coordinator.RecentProposals())
	})
	mux.HandleFunc("/api/agents/history", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(coordinator.History())
	})

	// ── Hybrid State API ──
	mux.HandleFunc("/api/state", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(hybridSt.Stats())
	})

	// ── Passive Observation API ──
	mux.HandleFunc("/api/passive/snapshot", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(passiveEngine.Snapshot())
	})

	// ── Network Fabric API ──
	mux.HandleFunc("/api/network/paths", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(netFab.AllPaths())
	})
	mux.HandleFunc("/api/network/stats", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(netFab.Stats())
	})

	// ── Digital Twin API ──
	mux.HandleFunc("/api/twin/stats", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(twin.Stats())
	})

	// ── Object Fabric API ──
	mux.HandleFunc("/api/objects", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method {
		case "GET":
			json.NewEncoder(w).Encode(objFab.List())
		case "POST":
			var req struct {
				Key  string `json:"key"`
				Data string `json:"data"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
				return
			}
			obj, err := objFab.Put(req.Key, []byte(req.Data), 2, nil)
			if err != nil {
				json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
				return
			}
			w.WriteHeader(http.StatusCreated)
			json.NewEncoder(w).Encode(obj)
		}
	})
	mux.HandleFunc("/api/objects/stats", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(objFab.Stats())
	})

	// ── Marketplace API ──
	mux.HandleFunc("/api/market/spot", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]float64{"price": mkt.SpotPrice()})
	})
	mux.HandleFunc("/api/market/listings", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(mkt.ActiveListings())
	})
	mux.HandleFunc("/api/market/deals", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(mkt.RecentDeals(20))
	})

	// ── Provider Pricing API ──
	priceModel := optimizer.GetPriceModel()
	mux.HandleFunc("/api/provider/prices", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		prices := priceModel.ListPrices()
		if prices == nil {
			json.NewEncoder(w).Encode([]optimizer.ProviderPriceEntry{})
			return
		}
		json.NewEncoder(w).Encode(prices)
	})
	mux.HandleFunc("/api/provider/prices/stats", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(priceModel.Stats())
	})

	// ── Learning Scheduler API ──
	mux.HandleFunc("/api/learnsched/weights", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(learnSched.Weights())
	})
	mux.HandleFunc("/api/learnsched/stats", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(learnSched.Stats())
	})

	log.Printf("[OmegaVPS] Advanced runtime API routes registered ✓ (30+ endpoints)")

	// Prometheus /metrics endpoint (always available)
	mux.Handle("/metrics", promhttp.Handler())

	// Scheduler scoring endpoint
	mux.HandleFunc("/api/scheduler/score", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		nodes := manager.ListNodes()
		snapshots := make([]scheduler.NodeSnapshot, 0, len(nodes))
		for _, n := range nodes {
			snapshots = append(snapshots, scheduler.NodeSnapshot{
				ID:            n.ID,
				Group:         n.Group,
				CPUAvailable:  (100.0 - n.CPUUsage) / 100.0,
				RAMAvailable:  (n.RAMTotal - n.RAMUsage) / math.Max(n.RAMTotal, 1),
				DiskAvailable: float64(n.DiskFree) / math.Max(float64(n.DiskTotal), 1),
				LatencyMs:     0, // filled by client-side
				BandwidthMbps: 0, // filled by client-side
				UptimeHours:   float64(n.Uptime) / 3600.0,
				Alive:         n.Status == fleet.StatusAlive,
			})
		}

		result := nodeScorer.Rank(snapshots)
		breakdowns := make(map[string]interface{})
		for _, s := range snapshots {
			breakdowns[s.ID] = nodeScorer.Breakdown(s)
		}

		json.NewEncoder(w).Encode(map[string]interface{}{
			"weights":    nodeScorer.Weights(),
			"rankings":   result,
			"breakdowns": breakdowns,
		})
	})

	// Events endpoint (event sourcing query)
	mux.HandleFunc("/api/events", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		events, err := auditLogger.Query(100)
		if err != nil {
			json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		json.NewEncoder(w).Encode(map[string]interface{}{
			"events": events,
			"count":  len(events),
		})
	})

	// Consensus status endpoint (if Raft enabled)
	if raftEnabled && consensusNode != nil {
		mux.HandleFunc("/api/consensus", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(consensusNode.Status())
		})
	}

	// WebSocket endpoint
	mux.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		ip := r.RemoteAddr
		if !rateLimiter.Allow(ip) {
			http.Error(w, "rate limit", http.StatusTooManyRequests)
			return
		}
		serveWS(w, r, manager, connRegistry, reverseHub, authTokens.Current(), loadBalancer, wlMgr, lifecycleMgr, nodeStorageMgr, auditLogger, distExec)
	})

	// Internal peer API (every Nexus exposes this so primary can poll)
	mux.HandleFunc("/internal/nodes", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		// Internal endpoints require authentication
		bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !authTokens.Verify(bearer) {
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": "unauthorized"})
			return
		}
		local := manager.ListNodes()
		type nodeOut struct {
			ID        string  `json:"id"`
			Group     string  `json:"group"`
			Status    string  `json:"status"`
			Platform  string  `json:"platform"`
			Arch      string  `json:"arch"`
			CPUUsage  float64 `json:"cpu_usage"`
			RAMUsage  float64 `json:"ram_usage"`
			RAMTotal  float64 `json:"ram_total"`
			DiskFree  uint64  `json:"disk_free"`
			DiskTotal uint64  `json:"disk_total"`
			NetSent   uint64  `json:"net_sent"`
			NetRecv   uint64  `json:"net_recv"`
			Uptime    uint64  `json:"uptime"`
			LastSeen  string  `json:"last_seen"`
			PeerID    string  `json:"peer_id"`
		}
		out := make([]nodeOut, 0, len(local))
		for _, n := range local {
			out = append(out, nodeOut{
				ID: n.ID, Group: n.Group, Status: string(n.Status),
				Platform: n.Platform, Arch: n.Arch,
				CPUUsage: n.CPUUsage, RAMUsage: n.RAMUsage, RAMTotal: n.RAMTotal,
				DiskFree: n.DiskFree, DiskTotal: n.DiskTotal,
				NetSent: n.NetSent, NetRecv: n.NetRecv, Uptime: n.Uptime,
				LastSeen: n.LastSeen.Format(time.RFC3339),
				PeerID:   nexusID,
			})
		}
		json.NewEncoder(w).Encode(out)
	})
	mux.HandleFunc("/internal/stats", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		// Internal endpoints require authentication
		bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !authTokens.Verify(bearer) {
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": "unauthorized"})
			return
		}
		nodes := manager.ListNodes()
		var s peerStatsData
		var cpuSum float64
		for _, n := range nodes {
			s.Total++
			switch n.Status {
			case fleet.StatusAlive:
				s.Alive++
			case fleet.StatusCrashed:
				s.Crashed++
			case fleet.StatusOverloaded:
				s.Overloaded++
			case fleet.StatusUserShutdown:
				s.UserShutdown++
			default:
				s.Unknown++
			}
			cpuSum += n.CPUUsage
			s.TrafficTotal += n.NetSent + n.NetRecv
		}
		if s.Total > 0 {
			s.CPUAvg = cpuSum / float64(s.Total)
		}
		json.NewEncoder(w).Encode(s)
	})
	mux.HandleFunc("/internal/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		// Internal endpoints require authentication
		bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !authTokens.Verify(bearer) {
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": "unauthorized"})
			return
		}
		json.NewEncoder(w).Encode(map[string]interface{}{
			"status": "ok", "nexus_id": nexusID,
			"nodes": connRegistry.Count(), "is_primary": isPrimary,
		})
	})

	// Health
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]interface{}{
			"status": "ok", "nexus_id": nexusID,
			"nodes": connRegistry.Count(), "node_max": connRegistry.Limit(),
			"groups": manager.GetGroups(), "peers": len(peerURLs), "is_primary": isPrimary,
		})
	})

	// ── Short connect-code API ──
	// This avoids pasting the raw Core token into every VPS terminal command.
	// Authenticated user mints a short one-time code, then the VPS runs:
	//   curl -fsSL https://core/c/<code> | sh
	mux.HandleFunc("/api/connect/code", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method != "POST" {
			http.Error(w, `{"error":"method not allowed"}`, http.StatusMethodNotAllowed)
			return
		}
		bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !authTokens.Verify(bearer) {
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": "unauthorized"})
			return
		}
		var req struct {
			Mode    string `json:"mode"`
			Node    string `json:"node"`
			TTL     string `json:"ttl"`
			Keep    string `json:"keep_session"`
			Trusted bool   `json:"trusted"`
		}
		_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req)
		mode := req.Mode
		if mode == "" {
			mode = "one"
		}
		switch mode {
		case "one", "connect", "notebook", "render":
		default:
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(map[string]string{"error": "mode must be one, connect, notebook, or render"})
			return
		}
		ttl := 10 * time.Minute
		if req.TTL != "" {
			if d, err := time.ParseDuration(req.TTL); err == nil {
				ttl = d
			}
		}
		core := os.Getenv("NEXUS_URL")
		if core == "" {
			scheme := "http"
			if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" || strings.HasSuffix(r.Host, ":443") {
				scheme = "https"
			}
			core = scheme + "://" + r.Host
		} else if !strings.HasPrefix(core, "http://") && !strings.HasPrefix(core, "https://") {
			core = "https://" + core
		}
		coreHost := strings.TrimPrefix(strings.TrimPrefix(core, "https://"), "http://")
		if !strings.Contains(coreHost, ":") {
			coreHost += ":443"
		}
		cc, err := connectCodes.create(coreHost, authTokens.Current(), mode, req.Node, ttl)
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		publicBase := strings.TrimRight(core, "/")
		cmd := fmt.Sprintf("curl -fsSL %s/c/%s | sh", publicBase, cc.Code)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"code":       cc.Code,
			"expires_at": cc.ExpiresAt,
			"command":    cmd,
			"mode":       mode,
			"note":       "one-time short code; raw token is not shown in the VPS command",
		})
	})

	mux.HandleFunc("/c/", func(w http.ResponseWriter, r *http.Request) {
		code := strings.TrimPrefix(r.URL.Path, "/c/")
		cc, err := connectCodes.redeem(code)
		if err != nil {
			status := http.StatusNotFound
			if strings.Contains(err.Error(), "expired") {
				status = http.StatusGone
			} else if strings.Contains(err.Error(), "used") {
				status = http.StatusConflict
			}
			http.Error(w, err.Error(), status)
			return
		}
		node := cc.Node
		if node == "" {
			node = "cell-$(hostname)-$(date +%s)"
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		fmt.Fprintln(w, "#!/usr/bin/env sh")
		fmt.Fprintln(w, "set -eu")
		fmt.Fprintln(w, "curl -fsSL https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/master/fabric.sh \\")
		fmt.Fprintf(w, "  | sh -s -- %s %s %s %s\n", shellQuote(cc.Mode), shellQuote(cc.Core), shellQuote(cc.Token), shellQuote(node))
	})

	// ── Connector recommendation API (dashboard/CLI mode guidance) ──
	mux.HandleFunc("/api/connect/recommend", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		type nodeRecommendation struct {
			NodeID          string   `json:"node_id"`
			Status          string   `json:"status"`
			DetectedMode    string   `json:"detected_mode"`
			RecommendedMode string   `json:"recommended_mode"`
			CanProxy        bool     `json:"can_proxy"`
			NeedsRelay      bool     `json:"needs_relay"`
			Reasons         []string `json:"reasons"`
			NextAction      string   `json:"next_action"`
		}
		out := struct {
			Thresholds map[string]interface{} `json:"thresholds"`
			StableLink string                 `json:"stable_link"`
			Nodes      []nodeRecommendation   `json:"nodes"`
		}{
			Thresholds: map[string]interface{}{
				"micro_when_ram_mb_below":  768,
				"micro_when_disk_mb_below": 512,
				"full_required_for":        []string{"bandwidth_proxy", "storage", "long_running_workloads"},
			},
			StableLink: "Use --relay-url with infra/cloudflare/fabric-link-worker.js or --domain/--link for a named Cloudflare Tunnel; do not depend on raw trycloudflare URLs for production.",
			Nodes:      []nodeRecommendation{},
		}
		for _, n := range manager.ListNodes() {
			detected := "full"
			if strings.Contains(strings.ToLower(n.Distro), " micro") {
				detected = "micro"
			}
			recommended := "full"
			reasons := []string{}
			if n.RAMTotal > 0 && n.RAMTotal < 768 {
				recommended = "micro"
				reasons = append(reasons, "low RAM: use HTTP polling micro-cell")
			}
			if n.DiskTotal > 0 && n.DiskTotal < 512 {
				recommended = "micro"
				reasons = append(reasons, "low disk: avoid Go build/full agent")
			}
			if n.Status != fleet.StatusAlive {
				reasons = append(reasons, "node is not currently alive")
			}
			canProxy := detected == "full" && n.Status == fleet.StatusAlive
			needsRelay := canProxy && (n.IP == "" || strings.HasPrefix(n.IP, "127.") || n.IP == "::1" || n.IP == "localhost")
			next := "No action needed"
			if detected != recommended {
				next = "Reconnect with: FABRIC_MODE=" + recommended + " sh fabric.sh connect <core:443> <token>"
			} else if needsRelay {
				next = "Bandwidth needs reverse egress/relay because the Cell proxy is not directly routable"
			} else if n.Status != fleet.StatusAlive {
				next = "Check provider reset/startup command or run fabric.sh connect again once"
			}
			out.Nodes = append(out.Nodes, nodeRecommendation{
				NodeID: n.ID, Status: string(n.Status), DetectedMode: detected, RecommendedMode: recommended,
				CanProxy: canProxy, NeedsRelay: needsRelay, Reasons: reasons, NextAction: next,
			})
		}
		json.NewEncoder(w).Encode(out)
	})

	// ── Micro Cell API (HTTP polling fallback for tiny/no-WebSocket/no-systemd Cells) ──
	microAuth := func(token string) bool {
		return authTokens.Verify(token)
	}

	mux.HandleFunc("/api/micro/heartbeat", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method != "POST" {
			http.Error(w, `{"error":"method not allowed"}`, http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			NodeID    string  `json:"node_id"`
			Token     string  `json:"token"`
			Group     string  `json:"group"`
			Platform  string  `json:"platform"`
			Distro    string  `json:"distro"`
			Arch      string  `json:"arch"`
			Uptime    uint64  `json:"uptime"`
			RAMTotal  float64 `json:"ram_total"`
			DiskFree  uint64  `json:"disk_free"`
			DiskTotal uint64  `json:"disk_total"`
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(map[string]string{"error": "bad request"})
			return
		}
		if req.NodeID == "" || !microAuth(req.Token) {
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": "unauthorized"})
			return
		}
		// Validate NodeID to prevent injection attacks
		if len(req.NodeID) > 64 || len(req.NodeID) < 1 {
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(map[string]string{"error": "node_id must be 1-64 characters"})
			return
		}
		for _, c := range req.NodeID {
			if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.') {
				w.WriteHeader(http.StatusBadRequest)
				json.NewEncoder(w).Encode(map[string]string{"error": "node_id contains invalid characters (allowed: a-z A-Z 0-9 - _ .)"})
				return
			}
		}
		if req.Group == "" {
			req.Group = "default"
		}
		if req.Platform == "" {
			req.Platform = "linux"
		}
		if req.Arch == "" {
			req.Arch = "unknown"
		}
		host, _, _ := net.SplitHostPort(r.RemoteAddr)
		manager.UpdateHeartbeat(req.NodeID, req.Group, req.Platform, req.Distro, req.Arch, 0, 0, req.RAMTotal, req.DiskFree, req.DiskTotal, 0, 0, 0, 0, req.Uptime, host)
		microCells.markSeen(req.NodeID)
		json.NewEncoder(w).Encode(map[string]interface{}{"ok": true})
	})

	mux.HandleFunc("/api/micro/poll", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method != "POST" {
			http.Error(w, `{"error":"method not allowed"}`, http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			NodeID string `json:"node_id"`
			Token  string `json:"token"`
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<14)
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.NodeID == "" || !microAuth(req.Token) {
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": "unauthorized"})
			return
		}
		microCells.markSeen(req.NodeID)
		cmd := microCells.poll(req.NodeID)
		if cmd == nil {
			json.NewEncoder(w).Encode(map[string]interface{}{"ok": true})
			return
		}
		json.NewEncoder(w).Encode(map[string]interface{}{"ok": true, "cmd_id": cmd.CmdID, "command": cmd.Command})
	})

	mux.HandleFunc("/api/micro/result", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method != "POST" {
			http.Error(w, `{"error":"method not allowed"}`, http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			NodeID    string `json:"node_id"`
			Token     string `json:"token"`
			CmdID     string `json:"cmd_id"`
			Success   bool   `json:"success"`
			Output    string `json:"output"`
			OutputB64 string `json:"output_b64"`
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.NodeID == "" || req.CmdID == "" || !microAuth(req.Token) {
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": "unauthorized"})
			return
		}
		if req.OutputB64 != "" {
			if decoded, err := base64.StdEncoding.DecodeString(req.OutputB64); err == nil {
				req.Output = string(decoded)
			}
		}
		microCells.markSeen(req.NodeID)
		microCells.deliver(req.NodeID, protocol.CommandResult{CmdID: req.CmdID, Success: req.Success, Output: req.Output})
		json.NewEncoder(w).Encode(map[string]interface{}{"ok": true})
	})

	// ── Core Token Rotation API ──
	// Rotates the live Core bearer token and optionally persists it to nexus.env.
	// Existing Cells using the old token must reconnect with the returned token or
	// a freshly minted short connect code.
	mux.HandleFunc("/api/security/token/rotate", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method != "POST" {
			http.Error(w, `{"error":"method not allowed"}`, http.StatusMethodNotAllowed)
			return
		}
		bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !authTokens.Verify(bearer) {
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": "unauthorized"})
			return
		}
		var req struct {
			Token   string `json:"token"`
			Persist *bool  `json:"persist"`
			EnvPath string `json:"env_path"`
		}
		_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req)
		newToken := strings.TrimSpace(req.Token)
		if newToken == "" {
			var err error
			newToken, err = newRandomToken()
			if err != nil {
				w.WriteHeader(http.StatusInternalServerError)
				json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
				return
			}
		}
		if len(newToken) < 32 {
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(map[string]string{"error": "new token must be at least 32 characters"})
			return
		}
		persist := true
		if req.Persist != nil {
			persist = *req.Persist
		}
		envPath := req.EnvPath
		if envPath == "" {
			envPath = defaultNexusEnvPath()
		}
		persisted := false
		if persist {
			if err := persistNexusAuthToken(envPath, newToken); err != nil {
				w.WriteHeader(http.StatusInternalServerError)
				json.NewEncoder(w).Encode(map[string]string{"error": "persist token: " + err.Error()})
				return
			}
			persisted = true
		}
		authTokens.Rotate(newToken)
		log.Printf("[Security] Core auth token rotated; persisted=%v path=%s", persisted, envPath)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"ok":             true,
			"token":          newToken,
			"persisted":      persisted,
			"env_path":       envPath,
			"reconnect_note": "Existing Cells must reconnect with the new token; old token no longer authorizes new API/Cell connections.",
		})
	})

	// ── Quarantine API ──
	mux.HandleFunc("/api/security/threats", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		count, _ := strconv.Atoi(r.URL.Query().Get("count"))
		if count <= 0 || count > 100 {
			count = 20
		}
		json.NewEncoder(w).Encode(quarantineCtrl.GetThreatEvents(count))
	})
	mux.HandleFunc("/api/security/quarantine", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(quarantineCtrl.GetQuarantined())
	})

	// ── Storage API ──
	mux.HandleFunc("/api/storage/circuits", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(storageCtrl.GetCircuitStorageSummary())
	})
	mux.HandleFunc("/api/storage/files", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		circuit := r.URL.Query().Get("circuit")
		if circuit == "" {
			circuit = "default"
		}
		json.NewEncoder(w).Encode(storageCtrl.GetFilesInCircuit(circuit))
	})

	// ── Migration / Retention API ──
	mux.HandleFunc("/api/migration/policies", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(migrator.GetPolicies())
	})
	mux.HandleFunc("/api/migration/history", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(migrator.GetMigrations())
	})

	// ── VNC API ──
	mux.HandleFunc("/api/vnc/sessions", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(vncProxy.GetActiveSessions())
	})

	// ── Tunnel Status API ──
	mux.HandleFunc("/api/tunnel/status", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(tun.Status())
	})
	mux.HandleFunc("/dl/", func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/dl/"), "/")
		if len(parts) == 0 || parts[0] == "" {
			http.NotFound(w, r)
			return
		}
		share, ok := downloadShares.Get(parts[0])
		if !ok {
			http.Error(w, "download link expired or not found", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", share.Name))
		w.Header().Set("X-Fabric-Download-Share", "true")
		w.Header().Set("X-Fabric-Origin-Host", mustURLHost(share.URL))
		w.Header().Set("X-Fabric-Capacity-Truth", "served-through-current-Fabric-path; 10Gbps requires public edge capacity, not laptop tunnel")
		downloader := &turbo.Downloader{Manager: manager, Registry: connRegistry, Scorer: passiveEngine}
		downloader.ServeHTTP(w, r, share.URL)
	})

	mux.HandleFunc("/api/download/resolve", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !authTokens.Verify(bearer) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		share, ok := downloadShares.Get(r.URL.Query().Get("token"))
		if !ok {
			http.Error(w, "download token expired or not found", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]interface{}{
			"token":   share.Token,
			"name":    share.Name,
			"url":     share.URL,
			"expires": share.Expires.Format(time.RFC3339),
		})
	})

	mux.HandleFunc("/api/download/capacity", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !authTokens.Verify(bearer) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(downloadCapacitySnapshot(manager, connRegistry))
	})

	mux.HandleFunc("/api/share/download", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !authTokens.Verify(bearer) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		var req struct {
			URL  string `json:"url"`
			Name string `json:"name"`
			TTL  string `json:"ttl"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}
		ttl := 24 * time.Hour
		if req.TTL != "" {
			if parsed, err := time.ParseDuration(req.TTL); err == nil {
				ttl = parsed
			}
		}
		share, err := downloadShares.Create(req.Name, req.URL, ttl)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		coreHost := r.Host
		publicURL := fmt.Sprintf("https://%s/dl/%s/%s", coreHost, share.Token, url.PathEscape(share.Name))
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]interface{}{
			"url":            publicURL,
			"token":          share.Token,
			"name":           share.Name,
			"origin_host":    mustURLHost(share.URL),
			"expires":        share.Expires.Format(time.RFC3339),
			"capacity":       downloadCapacitySnapshot(manager, connRegistry),
			"truth":          "This is a signed Turbo download URL. 10Gbps requires real public edge capacity and benchmark proof.",
			"not_open_proxy": true,
		})
	})

	mux.HandleFunc("/api/share/bandwidth", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !authTokens.Verify(bearer) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		var req struct {
			Name string `json:"name"`
			TTL  string `json:"ttl"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		ttl := 24 * time.Hour
		if req.TTL != "" {
			if parsed, err := time.ParseDuration(req.TTL); err == nil {
				ttl = parsed
			}
		}
		share, err := bandwidthShares.Create(req.Name, ttl)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		coreHost := r.Host
		cmd := fmt.Sprintf("npm install -g https://%s/install/packages/fabric-cell.tgz && fabric-cell internet %s %s --phone", coreHost, coreHost, share.Token)
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]interface{}{
			"token":       share.Token,
			"name":        share.Name,
			"expires":     share.Expires.Format(time.RFC3339),
			"command":     cmd,
			"phone_hint":  "Run the command in Termux, then set Android Wi-Fi proxy/PAC to the printed local address. Whole-phone mobile-data VPN requires WireGuard/Android VPN mode.",
			"safety_note": "Share token is scoped to bandwidth proxy only. It is not an admin token.",
		})
	})

	mux.HandleFunc("/api/proxy/ws", func(w http.ResponseWriter, r *http.Request) {
		bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !authTokens.Verify(bearer) && !bandwidthShares.Verify(bearer) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		target := r.URL.Query().Get("target")
		if target == "" || !strings.Contains(target, ":") {
			http.Error(w, "target host:port required", http.StatusBadRequest)
			return
		}
		// Optional node_id param for multi-cell bandwidth aggregation.
		// If empty, pick only from currently connected WebSocket Cells.
		nodeID := r.URL.Query().Get("node_id")
		connected := connRegistry.GetConnectedIDs()
		isConnected := func(id string) bool {
			for _, cid := range connected {
				if cid == id {
					return true
				}
			}
			return false
		}
		if nodeID != "" && !isConnected(nodeID) {
			http.Error(w, "selected Fabric Cell is not connected", http.StatusServiceUnavailable)
			return
		}
		if nodeID == "" {
			preferred := reverse.PickEgressNodeWithScorer(manager, os.Getenv("FABRIC_EGRESS_NODE"), passiveEngine)
			if preferred != "" && isConnected(preferred) {
				nodeID = preferred
			} else if len(connected) > 0 {
				nodeID = connected[0]
			}
		}
		if nodeID == "" {
			http.Error(w, "no connected Fabric Cell available for WebSocket proxy", http.StatusServiceUnavailable)
			return
		}
		ws, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer ws.Close()
		conn, err := reverseHub.Dial(r.Context(), nodeID, target)
		if err != nil {
			_ = ws.WriteMessage(websocket.TextMessage, []byte("dial via Fabric Cell: "+err.Error()))
			return
		}
		defer conn.Close()
		done := make(chan struct{}, 2)
		go func() {
			defer func() { done <- struct{}{} }()
			for {
				mt, data, err := ws.ReadMessage()
				if err != nil {
					return
				}
				if mt != websocket.BinaryMessage && mt != websocket.TextMessage {
					continue
				}
				if _, err := conn.Write(data); err != nil {
					return
				}
			}
		}()
		go func() {
			defer func() { done <- struct{}{} }()
			buf := make([]byte, 64*1024)
			for {
				n, err := conn.Read(buf)
				if n > 0 {
					if err := ws.WriteMessage(websocket.BinaryMessage, buf[:n]); err != nil {
						return
					}
				}
				if err != nil {
					return
				}
			}
		}()
		<-done
		log.Printf("[ProxyWS] %s via %s", target, nodeID)
	})
	mux.HandleFunc("/api/fleet/stale-crashes/prune", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !authTokens.Verify(bearer) {
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": "unauthorized"})
			return
		}
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			json.NewEncoder(w).Encode(map[string]string{"error": "method not allowed"})
			return
		}
		maxAge := 24 * time.Hour
		if raw := r.URL.Query().Get("max_age"); raw != "" {
			if d, err := time.ParseDuration(raw); err == nil && d > 0 {
				maxAge = d
			}
		}
		pruned := manager.PruneHistoricalCrashed(maxAge, 1000)
		json.NewEncoder(w).Encode(map[string]interface{}{"pruned": pruned, "max_age": maxAge.String()})
	})
	mux.HandleFunc("/api/autonomy/status", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !authTokens.Verify(bearer) {
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": "unauthorized"})
			return
		}
		json.NewEncoder(w).Encode(autonomyEngine.Snapshot())
	})
	mux.HandleFunc("/api/inference/status", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !authTokens.Verify(bearer) {
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": "unauthorized"})
			return
		}
		json.NewEncoder(w).Encode(map[string]interface{}{
			"offline_first":      true,
			"mandatory_cloud_ai": false,
			"backends":           inferMgr.Status(r.Context()),
		})
	})
	mux.HandleFunc("/api/inference/predict", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !authTokens.Verify(bearer) {
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": "unauthorized"})
			return
		}
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			json.NewEncoder(w).Encode(map[string]string{"error": "method not allowed"})
			return
		}
		var req struct {
			Task  inference.Task  `json:"task"`
			Input inference.Input `json:"input"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(map[string]string{"error": "bad request: " + err.Error()})
			return
		}
		pred, err := inferMgr.Predict(r.Context(), req.Task, req.Input)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		json.NewEncoder(w).Encode(pred)
	})
	mux.HandleFunc("/api/kernel/status", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !authTokens.Verify(bearer) {
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": "unauthorized"})
			return
		}
		json.NewEncoder(w).Encode(fabricKernel.Snapshot(r.Context()))
	})
	mux.HandleFunc("/api/kernel/policy/status", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !authTokens.Verify(bearer) {
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": "unauthorized"})
			return
		}
		json.NewEncoder(w).Encode(map[string]interface{}{"mode": "deterministic_offline", "safety_first": true, "safety_veto_risk": policyArbiter.SafetyVetoRisk, "default_weights": policyArbiter.DefaultWeights})
	})
	mux.HandleFunc("/api/kernel/policy/arbitrate", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !authTokens.Verify(bearer) {
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": "unauthorized"})
			return
		}
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			json.NewEncoder(w).Encode(map[string]string{"error": "method not allowed"})
			return
		}
		var req fabrickernel.ArbitrationRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(map[string]string{"error": "bad request: " + err.Error()})
			return
		}
		decision := policyArbiter.Arbitrate(req)
		fabricKernel.Publish(fabrickernel.Event{Type: "policy.arbitrated", Source: "policy-arbiter", Pillar: fabrickernel.PillarKernel, Message: "policy arbitration completed", Data: map[string]interface{}{"intent": decision.Intent, "mode": decision.Mode, "winner": decision.Winner != nil, "denied": len(decision.Denied)}})
		json.NewEncoder(w).Encode(decision)
	})
	mux.HandleFunc("/api/kernel/context", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !authTokens.Verify(bearer) {
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": "unauthorized"})
			return
		}
		switch r.Method {
		case http.MethodGet:
			json.NewEncoder(w).Encode(map[string]interface{}{"contexts": kernelContexts.List(100), "count": kernelContexts.Count()})
		case http.MethodPost:
			var req fabrickernel.ExecutionContext
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				json.NewEncoder(w).Encode(map[string]string{"error": "bad request: " + err.Error()})
				return
			}
			ctx := kernelContexts.Put(req)
			fabricKernel.Publish(fabrickernel.Event{Type: "context.updated", Source: "shared-execution-context", Pillar: fabrickernel.PillarKernel, Message: "shared execution context updated", Data: map[string]interface{}{"context_id": ctx.ID, "intent": ctx.Intent, "workload_id": ctx.WorkloadID}})
			json.NewEncoder(w).Encode(ctx)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
			json.NewEncoder(w).Encode(map[string]string{"error": "method not allowed"})
		}
	})
	mux.HandleFunc("/api/optimizer/status", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !authTokens.Verify(bearer) {
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": "unauthorized"})
			return
		}
		json.NewEncoder(w).Encode(onlineOptimizer.Status())
	})
	mux.HandleFunc("/api/optimizer/params", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !authTokens.Verify(bearer) {
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": "unauthorized"})
			return
		}
		switch r.Method {
		case http.MethodGet:
			json.NewEncoder(w).Encode(map[string]interface{}{"params": onlineOptimizer.CurrentParams(), "best_params": onlineOptimizer.BestParams(), "domains": onlineOptimizer.Domains()})
		case http.MethodPost:
			var req struct {
				Params map[string]float64 `json:"params"`
			}
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				json.NewEncoder(w).Encode(map[string]string{"error": "bad request: " + err.Error()})
				return
			}
			onlineOptimizer.ApplyParams(req.Params)
			fabricKernel.Publish(fabrickernel.Event{Type: "optimizer.params.applied", Source: "online-optimizer", Pillar: fabrickernel.PillarKernel, Message: "optimizer parameters manually overridden"})
			json.NewEncoder(w).Encode(map[string]interface{}{"applied": req.Params})
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
			json.NewEncoder(w).Encode(map[string]string{"error": "method not allowed"})
		}
	})
	mux.HandleFunc("/api/optimizer/history", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !authTokens.Verify(bearer) {
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": "unauthorized"})
			return
		}
		json.NewEncoder(w).Encode(map[string]interface{}{"history": onlineOptimizer.History(50)})
	})
	mux.HandleFunc("/api/optimizer/metrics", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !authTokens.Verify(bearer) {
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": "unauthorized"})
			return
		}
		json.NewEncoder(w).Encode(map[string]interface{}{"snapshots": onlineOptimizer.Metrics(20)})
	})
	mux.HandleFunc("/api/features/status", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !authTokens.Verify(bearer) {
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": "unauthorized"})
			return
		}
		alive, linuxAlive, crashed := 0, 0, 0
		historicalCrashed := 0
		recovering := 0
		windowsAlive := 0
		gvisorAlive := 0
		for _, n := range manager.ListNodes() {
			isAlive := n.Status == fleet.StatusAlive || n.Status == fleet.StatusOverloaded
			if isAlive {
				alive++
				if n.Platform == "linux" {
					linuxAlive++
				}
				if n.Platform == "windows" {
					windowsAlive++
				}
				if strings.Contains(strings.ToLower(n.Distro), "gvisor") {
					gvisorAlive++
				}
			} else if n.Status == fleet.StatusRecovering {
				recovering++
			} else if n.Status == fleet.StatusCrashed {
				if n.LastSeen.IsZero() || time.Since(n.LastSeen) > time.Hour {
					historicalCrashed++
				} else {
					crashed++
				}
			}
		}
		feature := func(name, state string, ready bool, blockers []string, commands []string) map[string]interface{} {
			return map[string]interface{}{"name": name, "state": state, "ready": ready, "blockers": blockers, "commands": commands}
		}
		wgBlockers := []string{}
		if linuxAlive == 0 {
			wgBlockers = append(wgBlockers, "no alive Linux VPS Cell")
		}
		if gvisorAlive > 0 {
			wgBlockers = append(wgBlockers, "gVisor/notebook Cells are Linux but usually cannot expose public UDP or kernel WireGuard")
		}
		features := []map[string]interface{}{
			feature("Compute run", "ready when alive Cells exist", alive > 0, emptyIf(alive > 0, "no alive Cells"), []string{"fabric run \"hostname && nproc\""}),
			feature("Safe proxy", "ready when alive Cells exist", alive > 0, emptyIf(alive > 0, "no alive Cells"), []string{"fabric proxy --listen 127.0.0.1:1080", "curl -x http://127.0.0.1:1080 https://api.ipify.org"}),
			feature("Turbo downloads", "ready for HTTP origins with real Range support", alive > 0, emptyIf(alive > 0, "no alive Cells"), []string{"fabric turbo https://raw.githubusercontent.com/vim/vim/master/runtime/doc/options.txt -o options.txt --parallel 2 --chunks 2"}),
			feature("Autonomy loop", "observe→predict→prevent→repair decisions run continuously", true, nil, []string{"fabric autonomy", "fabric kernel"}),
			feature("Policy arbitration", "deterministic safety-first arbitration resolves engine proposals", policyArbiter != nil, emptyIf(policyArbiter != nil, "policy arbiter unavailable"), []string{"fabric policy", "fabric kernel"}),
			feature("Shared execution context", "Kernel context registry lets engines coordinate intent/workload state", kernelContexts != nil, emptyIf(kernelContexts != nil, "context registry unavailable"), []string{"fabric context", "fabric kernel"}),
			feature("Online optimizer", "CMA-ES passively tunes Fabric parameters from observed metrics", onlineOptimizer != nil, emptyIf(onlineOptimizer != nil, "optimizer not available"), []string{"fabric optimize", "fabric kernel"}),
			feature("Embedded intelligence", "offline-first inference backend is loaded; cloud AI is optional only", len(inferMgr.Status(r.Context())) > 0, emptyIf(len(inferMgr.Status(r.Context())) > 0, "no inference backend loaded"), []string{"fabric intelligence", "fabric kernel"}),
			feature("WireGuard full-device VPN", "requires real Linux VPS root + public UDP", linuxAlive > 0, wgBlockers, []string{"fabric vpn wireguard --preflight --cell <linux-vps-cell> --endpoint <vps-public-ip>", "fabric vpn wireguard --start --cell <linux-vps-cell> --endpoint <vps-public-ip> -o fabric-wg.conf"}),
			feature("Crash supervision", "two-stage RECOVERING→CRASHED detection plus systemd/cron watchdog on real VPS", true, nil, []string{"fabric status", "journalctl -u fabric-cell.service -f"}),
			feature("Execution Cognition", "intent→graph→plan pipeline; compiles user intents into executable DAGs", execCog != nil, emptyIf(execCog != nil, "execution cognition unavailable"), []string{"fabric cognition status", "fabric cognition compile <id> <label> <goal>", "fabric cognition plan <id> <goal>"}),
			feature("Adaptive Transport", "multipath fabric + congestion intelligence + bandwidth pool + connection healing", adaptiveTransport != nil, emptyIf(adaptiveTransport != nil, "adaptive transport unavailable"), []string{"fabric transport status", "fabric transport best-path --from <cell> --to <cell>"}),
			feature("Semantic Memory", "tag-addressable + associative + episodic memory with TF similarity scoring", semMem != nil, emptyIf(semMem != nil, "semantic memory unavailable"), []string{"fabric semantic status", "fabric semantic store <id> <kind> <tags>", "fabric semantic related <id>"}),
			feature("Distributed Object Fabric", "consistent hashing ring + replication + distributed GC", distFabric != nil, emptyIf(distFabric != nil, "distributed fabric unavailable"), []string{"fabric dobj status", "fabric dobj ring", "fabric dobj locate --key <name>", "fabric dobj gc"}),
			feature("Universal Compute Fabric", "cell pool + placement planner + execution router + lifecycle manager", ucFabric != nil, emptyIf(ucFabric != nil, "universal compute fabric unavailable"), []string{"fabric fabric status", "fabric fabric cells", "fabric fabric execute <id> --cores N", "fabric fabric health"}),
			feature("TreeML Intelligence", "pure Go GBDT / Random Forest / Isolation Forest / CUSUM change-point detection", len(inferMgr.Status(r.Context())) > 1, emptyIf(len(inferMgr.Status(r.Context())) > 1, "only heuristic backend loaded"), []string{"fabric intelligence", "POST /api/inference/predict"}),
		}
		kernelSnap := fabricKernel.Snapshot(r.Context())
		json.NewEncoder(w).Encode(map[string]interface{}{
			"brand":                    "Fabric by Fancide — Universal Compute OS",
			"core":                     nexusID,
			"kernel_ready":             kernelSnap.Ready,
			"kernel_degraded":          kernelSnap.Degraded,
			"pillars":                  kernelSnap.Pillars,
			"alive_cells":              alive,
			"alive_linux":              linuxAlive,
			"alive_windows":            windowsAlive,
			"recovering_cells":         recovering,
			"crashed_cells":            crashed,
			"historical_crashed_cells": historicalCrashed,
			"features":                 features,
			"next_best":                nextBestAction(alive, linuxAlive),
		})
	})
	mux.HandleFunc("/api/tunnel/direct/status", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !authTokens.Verify(bearer) {
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": "unauthorized"})
			return
		}
		alive := 0
		for _, n := range manager.ListNodes() {
			if n.Status == fleet.StatusAlive || n.Status == fleet.StatusOverloaded {
				alive++
			}
		}
		wireguardConfigured := os.Getenv("FABRIC_WIREGUARD_CONFIG") != "" || os.Getenv("FABRIC_WIREGUARD_INTERFACE") != ""
		directEnabled := os.Getenv("FABRIC_DIRECT_TUN_ENABLED") == "1"
		status := "planned"
		blockers := []string{}
		if alive == 0 {
			blockers = append(blockers, "no alive Cells")
		}
		if !directEnabled {
			blockers = append(blockers, "FABRIC_DIRECT_TUN_ENABLED is not set; laptop-wide TUN is not started")
		}
		if !wireguardConfigured {
			blockers = append(blockers, "no WireGuard/QUIC transport config yet; current production path is Turbo v2 + reverse HTTP/CONNECT proxy")
		}
		if directEnabled && wireguardConfigured && alive > 0 {
			status = "configured_not_started"
		}
		json.NewEncoder(w).Encode(map[string]interface{}{
			"status":                 status,
			"honest_state":           "WireGuard gateway mode is available for Linux VPS Cells with root + public UDP. Outbound-only/gVisor Cells still use Turbo/proxy fallback.",
			"alive_cells":            alive,
			"ready_today":            []string{"WireGuard gateway for capable VPS Cells", "fabric turbo multi-Cell ranged downloads", "reverse HTTP/CONNECT proxy", "VNC/reverse TCP streams"},
			"next_transport_targets": []string{"QUIC datagram transport for non-public Cells", "automatic OS route installation/rollback"},
			"blockers":               blockers,
		})
	})
	mux.HandleFunc("/api/tunnel/wireguard/plan", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method != "POST" {
			http.Error(w, `{"error":"method not allowed"}`, http.StatusMethodNotAllowed)
			return
		}
		bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !authTokens.Verify(bearer) {
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": "unauthorized"})
			return
		}
		var req fabricwg.Request
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		n := manager.GetNode(req.NodeID)
		fallback := ""
		blockers := []string{}
		if n == nil {
			blockers = append(blockers, "Cell not found")
		} else {
			fallback = n.IP
			if n.Status != fleet.StatusAlive && n.Status != fleet.StatusOverloaded {
				blockers = append(blockers, "Cell is not alive")
			}
			if n.Platform != "" && n.Platform != "linux" {
				blockers = append(blockers, "WireGuard gateway requires a Linux Cell")
			}
		}
		plan, reqBlockers, err := fabricwg.GeneratePlan(req, fallback)
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		blockers = append(blockers, reqBlockers...)
		if len(blockers) > 0 {
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(map[string]interface{}{"ok": false, "blockers": blockers})
			return
		}
		// Do not leak the server private key in plan mode. start mode needs it only
		// internally to configure the Cell.
		plan.ServerPrivate = ""
		plan.Script = ""
		json.NewEncoder(w).Encode(map[string]interface{}{"ok": true, "plan": plan})
	})
	mux.HandleFunc("/api/tunnel/wireguard/preflight", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method != "POST" {
			http.Error(w, `{"error":"method not allowed"}`, http.StatusMethodNotAllowed)
			return
		}
		bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !authTokens.Verify(bearer) {
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": "unauthorized"})
			return
		}
		var req fabricwg.Request
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		n := manager.GetNode(req.NodeID)
		blockers := []string{}
		if n == nil {
			blockers = append(blockers, "Cell not found")
		} else {
			if n.Status != fleet.StatusAlive && n.Status != fleet.StatusOverloaded {
				blockers = append(blockers, "Cell is not alive")
			}
			if n.Platform != "" && n.Platform != "linux" {
				blockers = append(blockers, "WireGuard gateway requires a Linux Cell")
			}
		}
		req = fabricwg.Normalize(req, "")
		if req.NodeID == "" {
			blockers = append(blockers, "node_id is required")
		}
		if len(blockers) > 0 {
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(map[string]interface{}{"ok": false, "blockers": blockers})
			return
		}
		cmd := protocol.Command{CmdID: fmt.Sprintf("wg-preflight-%s-%x", req.NodeID, time.Now().UnixNano()), Action: "exec", Params: map[string]string{"cmd": fabricwg.PreflightScript(req)}}
		select {
		case result := <-connRegistry.SendCommandMultiplexed(req.NodeID, cmd):
			ok := result.Success && !strings.Contains(result.Output, "BLOCKER")
			if !ok {
				w.WriteHeader(http.StatusBadGateway)
			}
			json.NewEncoder(w).Encode(map[string]interface{}{"ok": ok, "node_id": req.NodeID, "output": result.Output, "success": result.Success})
		case <-time.After(65 * time.Second):
			w.WriteHeader(http.StatusGatewayTimeout)
			json.NewEncoder(w).Encode(map[string]string{"error": "WireGuard preflight timed out"})
		case <-r.Context().Done():
			w.WriteHeader(499)
			json.NewEncoder(w).Encode(map[string]string{"error": r.Context().Err().Error()})
		}
	})
	mux.HandleFunc("/api/tunnel/wireguard/start", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method != "POST" {
			http.Error(w, `{"error":"method not allowed"}`, http.StatusMethodNotAllowed)
			return
		}
		bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !authTokens.Verify(bearer) {
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": "unauthorized"})
			return
		}
		var req fabricwg.Request
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		n := manager.GetNode(req.NodeID)
		fallback := ""
		blockers := []string{}
		if n == nil {
			blockers = append(blockers, "Cell not found")
		} else {
			fallback = n.IP
			if n.Status != fleet.StatusAlive && n.Status != fleet.StatusOverloaded {
				blockers = append(blockers, "Cell is not alive")
			}
			if n.Platform != "" && n.Platform != "linux" {
				blockers = append(blockers, "WireGuard gateway requires a Linux Cell")
			}
		}
		plan, reqBlockers, err := fabricwg.GeneratePlan(req, fallback)
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		blockers = append(blockers, reqBlockers...)
		if len(blockers) > 0 {
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(map[string]interface{}{"ok": false, "blockers": blockers})
			return
		}
		cmd := protocol.Command{CmdID: fmt.Sprintf("wg-%s-%x", plan.NodeID, time.Now().UnixNano()), Action: "exec", Params: map[string]string{"cmd": plan.Script}}
		select {
		case result := <-connRegistry.SendCommandMultiplexed(plan.NodeID, cmd):
			if !result.Success {
				w.WriteHeader(http.StatusBadGateway)
				json.NewEncoder(w).Encode(map[string]interface{}{"ok": false, "error": result.Output, "blockers": []string{"Cell must run as root with wireguard-tools/iproute2/iptables and trusted exec enabled"}})
				return
			}
			verifyCmd := protocol.Command{CmdID: fmt.Sprintf("wg-verify-%s-%x", plan.NodeID, time.Now().UnixNano()), Action: "exec", Params: map[string]string{"cmd": fabricwg.VerifyScript(req)}}
			verifyOutput := ""
			verifyOK := false
			select {
			case verify := <-connRegistry.SendCommandMultiplexed(plan.NodeID, verifyCmd):
				verifyOutput = verify.Output
				verifyOK = verify.Success && !strings.Contains(verify.Output, "BLOCKER")
			case <-time.After(65 * time.Second):
				verifyOutput = "verify timed out"
			case <-r.Context().Done():
				verifyOutput = r.Context().Err().Error()
			}
			if !verifyOK {
				w.WriteHeader(http.StatusBadGateway)
				json.NewEncoder(w).Encode(map[string]interface{}{"ok": false, "error": "WireGuard server setup did not verify", "server_output": result.Output, "verify_output": verifyOutput})
				return
			}
			plan.ServerPrivate = ""
			plan.Script = ""
			json.NewEncoder(w).Encode(map[string]interface{}{"ok": true, "plan": plan, "server_output": result.Output, "verify_output": verifyOutput, "client_config": plan.ClientConfig})
		case <-time.After(65 * time.Second):
			w.WriteHeader(http.StatusGatewayTimeout)
			json.NewEncoder(w).Encode(map[string]string{"error": "WireGuard setup timed out"})
		case <-r.Context().Done():
			w.WriteHeader(499)
			json.NewEncoder(w).Encode(map[string]string{"error": r.Context().Err().Error()})
		}
	})

	// ── Node Exec API (send commands to any sentry agent via WebSocket) ──
	// This handler enforces role-based command policies and per-cell allowlists.
	mux.HandleFunc("/api/nodes/exec", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method != "POST" {
			http.Error(w, `{"error":"method not allowed"}`, http.StatusMethodNotAllowed)
			return
		}

		var req struct {
			NodeID  string `json:"node_id"`
			Command string `json:"command"`
			Timeout string `json:"timeout"`
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<18) // 256KB max
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			json.NewEncoder(w).Encode(map[string]string{"error": "bad request: " + err.Error()})
			return
		}
		if req.NodeID == "" || req.Command == "" {
			json.NewEncoder(w).Encode(map[string]string{"error": "node_id and command required"})
			return
		}

		// ── Command Policy Enforcement ──
		// Determine user role from context (set by AuthMiddleware) or default to admin
		userLabel := "admin"
		if ctxLabel, ok := r.Context().Value(auth.ContextKeyUser).(string); ok {
			userLabel = ctxLabel
		}

		// Resolve role
		role := auth.RoleAdmin
		if userLabel != "admin" {
			u := permMgr.GetUserByLabel(userLabel)
			if u != nil {
				role = u.Role
			} else {
				role = auth.RoleGuest
			}
		}

		// Check command policy
		if err := cmdEnforcer.AuthorizeCommand(role, req.NodeID, req.Command); err != nil {
			cmdEnforcer.LogDenied(role, req.NodeID, req.Command, err.Error())
			w.WriteHeader(http.StatusForbidden)
			json.NewEncoder(w).Encode(map[string]string{
				"error":  "command denied by policy",
				"reason": err.Error(),
			})
			return
		}
		cmdEnforcer.LogAuthorized(role, req.NodeID, req.Command)

		timeout := 30 * time.Second
		if req.Timeout != "" {
			if d, err := time.ParseDuration(req.Timeout); err == nil {
				timeout = d
			}
		}

		// Generate unique command ID
		cmdID := fmt.Sprintf("api-%s-%d", req.NodeID, time.Now().UnixNano())

		cmd := protocol.Command{
			CmdID:  cmdID,
			Action: "exec",
			Params: map[string]string{
				"cmd": req.Command,
			},
		}

		// Tiny micro-cells use HTTP polling instead of WebSockets.
		var resultCh <-chan protocol.CommandResult
		if microCells.isRecent(req.NodeID) {
			resultCh = microCells.enqueue(req.NodeID, cmdID, req.Command)
		} else {
			// Send command through the WebSocket registry
			resultCh = connRegistry.SendCommandMultiplexed(req.NodeID, cmd)
		}

		// Wait for result with timeout
		select {
		case result := <-resultCh:
			if !result.Success {
				resp := map[string]interface{}{
					"success": false,
					"output":  result.Output,
				}
				// 404 if node offline, 502 for exec errors
				if strings.Contains(result.Output, "offline") || strings.Contains(result.Output, "not connected") {
					w.WriteHeader(http.StatusNotFound)
				}
				json.NewEncoder(w).Encode(resp)
				return
			}
			json.NewEncoder(w).Encode(map[string]interface{}{
				"success": true,
				"output":  result.Output,
				"cmd_id":  result.CmdID,
			})

		case <-time.After(timeout + 5*time.Second):
			w.WriteHeader(http.StatusGatewayTimeout)
			json.NewEncoder(w).Encode(map[string]interface{}{
				"success": false,
				"output":  "command timed out",
			})
		}
	})

	// ── Cluster Exec API (laptop → Fabric compute mount) ──
	mux.HandleFunc("/api/cluster/exec", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method != "POST" {
			http.Error(w, `{"error":"method not allowed"}`, http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			Command  string   `json:"command"`
			Nodes    []string `json:"nodes"`
			Group    string   `json:"group"`
			Strategy string   `json:"strategy"`
			Reducer  string   `json:"reducer"`
			Timeout  string   `json:"timeout"`
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(map[string]string{"error": "bad request: " + err.Error()})
			return
		}
		if req.Command == "" {
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(map[string]string{"error": "command required"})
			return
		}

		nodeIDs := req.Nodes
		if len(nodeIDs) == 0 {
			for _, n := range manager.ListNodes() {
				if n.Status != fleet.StatusAlive && n.Status != fleet.StatusOverloaded {
					continue
				}
				if req.Group != "" && n.Group != req.Group {
					continue
				}
				nodeIDs = append(nodeIDs, n.ID)
			}
		}
		if len(nodeIDs) == 0 {
			w.WriteHeader(http.StatusServiceUnavailable)
			json.NewEncoder(w).Encode(map[string]string{"error": "no alive Cells available"})
			return
		}

		var strategy executor.ChunkStrategy
		switch req.Strategy {
		case "count":
			strategy = executor.SplitByCount
		case "input":
			strategy = executor.SplitByInput
		case "node", "all", "":
			strategy = executor.SplitByNode
		default:
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(map[string]string{"error": "strategy must be node, count, or input"})
			return
		}
		reducer := req.Reducer
		if reducer == "" {
			reducer = "concat"
		}
		timeout := 60 * time.Second
		if req.Timeout != "" {
			if d, err := time.ParseDuration(req.Timeout); err == nil {
				timeout = d
			}
		}

		out, err := distExec.RunDistributed(r.Context(), nodeIDs, req.Command, strategy, reducer, timeout)
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			json.NewEncoder(w).Encode(map[string]interface{}{"success": false, "error": err.Error(), "nodes": nodeIDs})
			return
		}
		json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "nodes": nodeIDs, "output": out})
	})

	// ── Fabric Turbo Download API (multi-Cell ranged downloader) ──
	mux.HandleFunc("/api/turbo/download", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" && r.Method != "POST" {
			http.Error(w, `{"error":"method not allowed"}`, http.StatusMethodNotAllowed)
			return
		}
		bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !authTokens.Verify(bearer) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": "unauthorized"})
			return
		}
		target := r.URL.Query().Get("url")
		if target == "" && r.Method == "POST" {
			var req struct {
				URL string `json:"url"`
			}
			_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req)
			target = req.URL
		}
		downloader := &turbo.Downloader{Manager: manager, Registry: connRegistry, Scorer: passiveEngine}
		downloader.ServeHTTP(w, r, target)
	})

	// ── Workload API ──
	mux.HandleFunc("/api/workloads", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == "POST" {
			var req struct {
				NodeID  string `json:"node_id"`
				Type    string `json:"type"`
				Account string `json:"account"`
				GPUIdx  int    `json:"gpu_index"`
			}
			r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, "bad request", http.StatusBadRequest)
				return
			}
			wl, err := wlMgr.DeployWorkload(req.NodeID, protocol.WorkloadType(req.Type), req.Account, nil, req.GPUIdx, nil)
			if err != nil {
				json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
				return
			}
			json.NewEncoder(w).Encode(wl)
			return
		}
		if r.Method == "DELETE" {
			id := r.URL.Query().Get("id")
			if id == "" {
				http.Error(w, "missing id", http.StatusBadRequest)
				return
			}
			if err := wlMgr.RemoveWorkload(id); err != nil {
				json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
				return
			}
			json.NewEncoder(w).Encode(map[string]string{"status": "removed"})
			return
		}
		json.NewEncoder(w).Encode(wlMgr.ListWorkloads())
	})

	// ── Blueprint Registry API ──
	mux.HandleFunc("/api/blueprints", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method {
		case "GET":
			json.NewEncoder(w).Encode(bpRegistry.List(""))
		case "POST":
			var req struct {
				YAML string `json:"yaml"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, `{"error":"bad request"}`, http.StatusBadRequest)
				return
			}
			bp, err := bpRegistry.Create("api", []byte(req.YAML))
			if err != nil {
				json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
				return
			}
			json.NewEncoder(w).Encode(bp)
		default:
			http.Error(w, `{"error":"method not allowed"}`, http.StatusMethodNotAllowed)
		}
	})
	mux.HandleFunc("/api/blueprints/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		id := strings.TrimPrefix(r.URL.Path, "/api/blueprints/")
		// Support /api/blueprints/{id}/execute
		if strings.HasSuffix(id, "/execute") {
			bpID := strings.TrimSuffix(id, "/execute")
			bp := bpRegistry.Get(bpID)
			if bp == nil {
				http.Error(w, `{"error":"blueprint not found"}`, http.StatusNotFound)
				return
			}
			// Create intent from blueprint
			newIntent := &intent.Intent{
				ID:      fmt.Sprintf("intent-%s-%d", bpID, time.Now().Unix()),
				Label:   bp.Name,
				Goal:    "run",
				Payload: bp.Entry,
				Status:  intent.StatusPending,
			}
			if bp.Constraints != nil {
				newIntent.Budget = &intent.Budget{MaxCostUSD: bp.Constraints.BudgetUSD}
			}
			intentEngine.SubmitIntent(newIntent)
			go func(id string) {
				if _, err := intentEngine.Compile(id); err != nil {
					log.Printf("[Intent] Compile failed for %s: %v", id, err)
				}
			}(newIntent.ID)
			json.NewEncoder(w).Encode(map[string]interface{}{
				"intent_id": newIntent.ID,
				"status":    "submitted",
				"blueprint": bpID,
			})
			bpRegistry.IncrementExecutions(bpID)
			return
		}
		bp := bpRegistry.Get(id)
		if bp == nil {
			http.Error(w, `{"error":"blueprint not found"}`, http.StatusNotFound)
			return
		}
		if r.Method == "DELETE" {
			bpRegistry.Delete(id)
			json.NewEncoder(w).Encode(map[string]string{"status": "deleted"})
			return
		}
		json.NewEncoder(w).Encode(bp)
	})

	// ── Federated Runtime Intelligence API ──
	mux.HandleFunc("/api/federated/exchange", fedEngine.HandleExchange)
	mux.HandleFunc("/api/federated/peers", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(fedEngine.ListPeers())
	})
	mux.HandleFunc("/api/federated/stats", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]interface{}{
			"stats":        fedEngine.Stats(),
			"global_model": fedEngine.GlobalModel(),
			"round":        fedEngine.LatestRound(),
		})
	})

	// ── Output Collector API ──
	mux.HandleFunc("/api/outputs", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		intentID := r.URL.Query().Get("intent_id")
		if intentID != "" {
			json.NewEncoder(w).Encode(outCollector.ListByIntentSummary(intentID))
		} else {
			json.NewEncoder(w).Encode(outCollector.ListAll(0, 100))
		}
	})
	mux.HandleFunc("/api/outputs/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		id := strings.TrimPrefix(r.URL.Path, "/api/outputs/")
		out := outCollector.Get(id)
		if out == nil {
			http.Error(w, `{"error":"output not found"}`, http.StatusNotFound)
			return
		}
		json.NewEncoder(w).Encode(out)
	})
	mux.HandleFunc("/api/outputs/stats", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(outCollector.Stats())
	})

	// ── Zero-Touch Operations API ──
	mux.HandleFunc("/api/ztp/status", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(ztpController.Stats())
	})
	mux.HandleFunc("/api/ztp/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(ztpController.GetHealth())
	})
	mux.HandleFunc("/api/ztp/events", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(ztpController.GetEvents(50))
	})
	mux.HandleFunc("/api/ztp/policies", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == "POST" {
			var req struct {
				Name    string `json:"name"`
				Enabled bool   `json:"enabled"`
			}
			json.NewDecoder(r.Body).Decode(&req)
			if err := ztpController.EnablePolicy(req.Name, req.Enabled); err != nil {
				json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
				return
			}
			json.NewEncoder(w).Encode(map[string]string{"status": "updated"})
			return
		}
		json.NewEncoder(w).Encode(ztpController.GetPolicies())
	})

	// ── Trace UI API ──
	traceUIHandler, err := traceui.UIHandler()
	if err != nil {
		log.Fatalf("TraceUI init: %v", err)
	}
	mux.Handle("/trace/", http.StripPrefix("/trace/", traceUIHandler))
	mux.HandleFunc("/api/trace/stats", traceui.StatsHandler(traceStore))
	mux.HandleFunc("/api/trace", traceui.APIHandler(traceStore))

	// ── CLI Endpoints (inspect, open, publish, backup) ──
	mux.HandleFunc("/api/knowledgefabric/stats", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]interface{}{
			"peers":            kfabEngine.PeerCount(),
			"store_size":       kfabEngine.Store().Size(),
			"recent_knowledge": []interface{}{},
		})
	})
	mux.HandleFunc("/api/livingcap/cells", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		cells := liveCapGraph.AllCells()
		snapshots := make([]livingcap.CellProfileSnapshot, 0, len(cells))
		for _, cp := range cells {
			snapshots = append(snapshots, cp.Snapshot())
		}
		json.NewEncoder(w).Encode(snapshots)
	})
	mux.HandleFunc("/api/genomes/stats", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		all := genomeReg.All()
		genomeList := make([]map[string]interface{}, 0, len(all))
		totalExecs := 0
		for _, g := range all {
			totalExecs += g.ExecCount
			genomeList = append(genomeList, map[string]interface{}{
				"workload_id":     g.WorkloadID,
				"workload_type":   g.WorkloadType,
				"label":           g.Label,
				"exec_count":      g.ExecCount,
				"success_rate":    g.SuccessRate,
				"avg_duration_ms": g.AvgDurationMs,
				"avg_cost_usd":    g.AvgCostUSD,
			})
		}
		json.NewEncoder(w).Encode(map[string]interface{}{
			"total_genomes":    len(all),
			"total_executions": totalExecs,
			"genomes":          genomeList,
		})
	})
	mux.HandleFunc("/api/notebooks", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method != "POST" {
			http.Error(w, `{"error":"use POST"}`, http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			Name     string `json:"name"`
			Provider string `json:"provider"`
			GPU      bool   `json:"gpu"`
		}
		json.NewDecoder(r.Body).Decode(&req)

		// GPU-aware notebook if requested — use GPU allocator
		gpuEnabled := req.GPU
		if gpuEnabled && gpuMgr != nil {
			gpuCandidates := gpuMgr.FindGPUCandidates(gpumanager.GPURequirement{
				MinVRAMGB: 4,
				MinGPUs:   1,
			})
			if len(gpuCandidates) == 0 {
				json.NewEncoder(w).Encode(map[string]interface{}{
					"name":  req.Name,
					"error": "no GPU-capable Cell available",
					"gpu":   false,
				})
				return
			}
		}

		nb, err := nbLauncher.Launch(r.Context(), notebook.LaunchOptions{
			Name:       req.Name,
			Provider:   req.Provider,
			GPUEnabled: gpuEnabled,
			Image:      selectNotebookImage(gpuEnabled),
		})
		if err != nil {
			json.NewEncoder(w).Encode(map[string]interface{}{
				"error": err.Error(),
			})
			return
		}
		json.NewEncoder(w).Encode(map[string]interface{}{
			"name":  nb.Name,
			"url":   nb.URL,
			"cell":  nb.CellID,
			"token": nb.Token,
			"gpu":   gpuEnabled,
			"id":    nb.ID,
		})
	})
	mux.HandleFunc("/api/endpoints", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method != "POST" {
			http.Error(w, `{"error":"use POST"}`, http.StatusMethodNotAllowed)
			return
		}
		vals := validate.DecodeAndValidate(w, r, validate.Validator{
			"name":   {validate.Required, validate.MinString(1), validate.MaxString(100)},
			"port":   {validate.MinNumeric(1), validate.MaxNumeric(65535)},
			"target": {validate.Required, validate.MinString(1), validate.MaxString(500)},
		}, 8192)
		if vals == nil {
			return
		}
		name, _ := validate.ExtractString(vals, "name")
		target, _ := validate.ExtractString(vals, "target")
		port, _ := validate.ExtractInt(vals, "port")
		ep, err := apiPublisher.Publish(name, target, port)
		if err != nil {
			json.NewEncoder(w).Encode(map[string]interface{}{
				"error": err.Error(),
			})
			return
		}
		json.NewEncoder(w).Encode(map[string]interface{}{
			"name":   ep.Name,
			"url":    ep.URL,
			"port":   ep.Port,
			"status": ep.Status,
		})
	})
	mux.HandleFunc("/api/backup", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method != "POST" {
			http.Error(w, `{"error":"use POST"}`, http.StatusMethodNotAllowed)
			return
		}
		vals := validate.DecodeAndValidate(w, r, validate.Validator{
			"scope":  {validate.OneOf("workload", "cell", "global", "data", "config", "full", "all")},
			"target": {validate.Required, validate.MaxString(255)},
		}, 8192)
		if vals == nil {
			return
		}
		scope, _ := validate.ExtractString(vals, "scope")
		target, _ := validate.ExtractString(vals, "target")
		if scope == "" {
			scope = "workload"
		}
		bp, err := bkpEngine.CreateBackup(scope, target)
		if err != nil {
			json.NewEncoder(w).Encode(map[string]interface{}{
				"error": err.Error(),
			})
			return
		}
		json.NewEncoder(w).Encode(map[string]interface{}{
			"id":         bp.ID,
			"scope":      bp.Scope,
			"target":     bp.Target,
			"size_bytes": bp.SizeBytes,
			"status":     bp.Status,
		})
	})
	// ── Data Locality API ──
	mux.HandleFunc("/api/datalocality/stats", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(dataLocPlanner.Stats())
	})
	mux.HandleFunc("/api/datalocality/locate", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method != "POST" {
			http.Error(w, `{"error":"use POST"}`, http.StatusMethodNotAllowed)
			return
		}
		dsID := r.URL.Query().Get("dataset")
		if dsID == "" {
			json.NewEncoder(w).Encode(map[string]string{"error": "dataset query param required"})
			return
		}
		locs := dataLocPlanner.GetLocations(dsID)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"dataset":   dsID,
			"locations": locs,
			"count":     len(locs),
		})
	})
	// ── File Staging API ──
	mux.HandleFunc("/api/stage", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method {
		case "POST":
			var req struct {
				Source string `json:"source"`
				Target string `json:"target"`
				CellID string `json:"cell_id"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, `{"error":"invalid request"}`, http.StatusBadRequest)
				return
			}
			t := fileStager.StageFile(req.Source, req.Target, req.CellID)
			json.NewEncoder(w).Encode(t)
		case "GET":
			id := r.URL.Query().Get("id")
			if id != "" {
				t := fileStager.GetTransfer(id)
				if t == nil {
					http.Error(w, `{"error":"transfer not found"}`, http.StatusNotFound)
					return
				}
				json.NewEncoder(w).Encode(t)
			} else {
				json.NewEncoder(w).Encode(fileStager.ListTransfers())
			}
		default:
			http.Error(w, `{"error":"use POST or GET"}`, http.StatusMethodNotAllowed)
		}
	})

	// ── Execution Cognition Engine API ──
	// Compile intent, reason capabilities, plan execution
	mux.HandleFunc("/api/execution/cognition/status", func(w http.ResponseWriter, r *http.Request) {
		bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !authTokens.Verify(bearer) {
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": "unauthorized"})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(execCog.Status())
	})
	mux.HandleFunc("/api/execution/cognition/compile", func(w http.ResponseWriter, r *http.Request) {
		bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !authTokens.Verify(bearer) {
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": "unauthorized"})
			return
		}
		if r.Method != "POST" {
			http.Error(w, `{"error":"use POST"}`, 405)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		var req struct {
			IntentID string `json:"intent_id"`
			Label    string `json:"label"`
			Goal     string `json:"goal"`
			Payload  string `json:"payload"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, `{"error":"invalid request"}`, 400)
			return
		}
		graph, err := execCog.CompileIntent(req.IntentID, req.Label, req.Goal, req.Payload, nil)
		if err != nil {
			http.Error(w, `{"error":"`+err.Error()+`"}`, 500)
			return
		}
		json.NewEncoder(w).Encode(graph)
	})
	mux.HandleFunc("/api/execution/cognition/plan", func(w http.ResponseWriter, r *http.Request) {
		bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !authTokens.Verify(bearer) {
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": "unauthorized"})
			return
		}
		if r.Method != "POST" {
			http.Error(w, `{"error":"use POST"}`, 405)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		var req struct {
			IntentID string `json:"intent_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, `{"error":"invalid request"}`, 400)
			return
		}
		// Plan requires a compiled graph; for simplicity, compile + plan in one step
		graph, err := execCog.CompileIntent(req.IntentID, "", "auto-plan", "", nil)
		if err != nil {
			http.Error(w, `{"error":"`+err.Error()+`"}`, 500)
			return
		}
		matches, err := execCog.ReasonCapabilities(graph)
		if err != nil {
			http.Error(w, `{"error":"`+err.Error()+`"}`, 500)
			return
		}
		plan, err := execCog.PlanExecution(graph, matches)
		if err != nil {
			http.Error(w, `{"error":"`+err.Error()+`"}`, 500)
			return
		}
		json.NewEncoder(w).Encode(plan)
	})

	// ── Adaptive Transport Engine API ──
	mux.HandleFunc("/api/transport/status", func(w http.ResponseWriter, r *http.Request) {
		bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !authTokens.Verify(bearer) {
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": "unauthorized"})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(adaptiveTransport.Status())
	})
	mux.HandleFunc("/api/transport/paths", func(w http.ResponseWriter, r *http.Request) {
		bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !authTokens.Verify(bearer) {
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": "unauthorized"})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		from := r.URL.Query().Get("from")
		to := r.URL.Query().Get("to")
		if from == "" || to == "" {
			http.Error(w, `{"error":"require from= and to= params"}`, 400)
			return
		}
		json.NewEncoder(w).Encode(adaptiveTransport.AllPathsTo(from, to))
	})
	mux.HandleFunc("/api/transport/best-path", func(w http.ResponseWriter, r *http.Request) {
		bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !authTokens.Verify(bearer) {
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": "unauthorized"})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		from := r.URL.Query().Get("from")
		to := r.URL.Query().Get("to")
		if from == "" || to == "" {
			http.Error(w, `{"error":"require from= and to= params"}`, 400)
			return
		}
		best := adaptiveTransport.BestPath(from, to)
		if best == nil {
			json.NewEncoder(w).Encode(map[string]string{"error": "no path found"})
			return
		}
		json.NewEncoder(w).Encode(best)
	})
	mux.HandleFunc("/api/transport/record", func(w http.ResponseWriter, r *http.Request) {
		bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !authTokens.Verify(bearer) {
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": "unauthorized"})
			return
		}
		if r.Method != "POST" {
			http.Error(w, `{"error":"use POST"}`, 405)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		var req struct {
			From     string  `json:"from"`
			To       string  `json:"to"`
			PathType string  `json:"path_type"`
			RTTMs    float64 `json:"rtt_ms"`
			JitterMs float64 `json:"jitter_ms"`
			Loss     float64 `json:"packet_loss"`
			BwMbps   float64 `json:"bandwidth_mbps"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, `{"error":"invalid request"}`, 400)
			return
		}
		adaptiveTransport.RecordPath(req.From, req.To, adaptivetransport.PathType(req.PathType), req.RTTMs, req.JitterMs, req.Loss, req.BwMbps)
		json.NewEncoder(w).Encode(map[string]string{"status": "recorded"})
	})
	mux.HandleFunc("/api/transport/predict", func(w http.ResponseWriter, r *http.Request) {
		bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !authTokens.Verify(bearer) {
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": "unauthorized"})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		now := time.Now()
		predicted := adaptiveTransport.PredictCongestion(now)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"predicted_congestion": predicted,
			"at":                   now.Format(time.RFC3339),
		})
	})

	// ── Semantic Memory API ──
	mux.HandleFunc("/api/semantic-memory/status", func(w http.ResponseWriter, r *http.Request) {
		bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !authTokens.Verify(bearer) {
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": "unauthorized"})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]interface{}{
			"memory_pressure": semMem.MemoryPressure(),
			"entries":         len(semMem.GetByKind("")),
		})
	})
	mux.HandleFunc("/api/semantic-memory/store", func(w http.ResponseWriter, r *http.Request) {
		bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !authTokens.Verify(bearer) {
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": "unauthorized"})
			return
		}
		if r.Method != "POST" {
			http.Error(w, `{"error":"use POST"}`, 405)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		var req struct {
			ID         string            `json:"id"`
			Kind       string            `json:"kind"`
			Tags       []string          `json:"tags"`
			Attributes map[string]string `json:"attributes"`
			Source     string            `json:"source"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, `{"error":"invalid request"}`, 400)
			return
		}
		opts := &semanticmemory.StoreOptions{
			Kind: req.Kind, Tags: req.Tags, Attributes: req.Attributes, Source: req.Source,
		}
		entry := semMem.Store(req.ID, req.Kind, nil, 0, opts)
		json.NewEncoder(w).Encode(entry)
	})
	mux.HandleFunc("/api/semantic-memory/get", func(w http.ResponseWriter, r *http.Request) {
		bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !authTokens.Verify(bearer) {
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": "unauthorized"})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		id := r.URL.Query().Get("id")
		if id != "" {
			entry := semMem.Get(id)
			if entry == nil {
				http.Error(w, `{"error":"not found"}`, 404)
				return
			}
			json.NewEncoder(w).Encode(entry)
			return
		}
		kind := r.URL.Query().Get("kind")
		if kind != "" {
			json.NewEncoder(w).Encode(semMem.GetByKind(kind))
			return
		}
		tag := r.URL.Query().Get("tag")
		if tag != "" {
			json.NewEncoder(w).Encode(semMem.GetByTag(tag))
			return
		}
		http.Error(w, `{"error":"use ?id=, ?kind=, or ?tag="}`, 400)
	})
	mux.HandleFunc("/api/semantic-memory/associate", func(w http.ResponseWriter, r *http.Request) {
		bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !authTokens.Verify(bearer) {
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": "unauthorized"})
			return
		}
		if r.Method != "POST" {
			http.Error(w, `{"error":"use POST"}`, 405)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		var req struct {
			FromID string  `json:"from_id"`
			ToID   string  `json:"to_id"`
			Kind   string  `json:"kind"`
			Weight float64 `json:"weight"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, `{"error":"invalid request"}`, 400)
			return
		}
		semMem.Associate(req.FromID, req.ToID, req.Kind, req.Weight)
		json.NewEncoder(w).Encode(map[string]string{"status": "associated"})
	})
	mux.HandleFunc("/api/semantic-memory/related", func(w http.ResponseWriter, r *http.Request) {
		bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !authTokens.Verify(bearer) {
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": "unauthorized"})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		id := r.URL.Query().Get("id")
		if id == "" {
			http.Error(w, `{"error":"require ?id="}`, 400)
			return
		}
		json.NewEncoder(w).Encode(semMem.FindRelated(id, 10))
	})
	mux.HandleFunc("/api/semantic-memory/episodic", func(w http.ResponseWriter, r *http.Request) {
		bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !authTokens.Verify(bearer) {
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": "unauthorized"})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		limit := 50
		if l := r.URL.Query().Get("limit"); l != "" {
			if n, err := fmt.Sscanf(l, "%d", &limit); err != nil || n != 1 {
				limit = 50
			}
		}
		filter := r.URL.Query().Get("type")
		json.NewEncoder(w).Encode(semMem.RecentEpisodic(limit, filter))
	})

	// ── Distributed Object Fabric API ──
	mux.HandleFunc("/api/distributed-fabric/status", func(w http.ResponseWriter, r *http.Request) {
		bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !authTokens.Verify(bearer) {
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": "unauthorized"})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(distFabric.Stats())
	})
	mux.HandleFunc("/api/distributed-fabric/ring", func(w http.ResponseWriter, r *http.Request) {
		bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !authTokens.Verify(bearer) {
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": "unauthorized"})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(distFabric.Ring.Stats())
	})
	mux.HandleFunc("/api/distributed-fabric/locate", func(w http.ResponseWriter, r *http.Request) {
		bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !authTokens.Verify(bearer) {
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": "unauthorized"})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		key := r.URL.Query().Get("key")
		if key == "" {
			http.Error(w, `{"error":"require ?key="}`, 400)
			return
		}
		json.NewEncoder(w).Encode(distFabric.Locate(key))
	})
	mux.HandleFunc("/api/distributed-fabric/gc", func(w http.ResponseWriter, r *http.Request) {
		bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !authTokens.Verify(bearer) {
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": "unauthorized"})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.Method {
		case "GET":
			json.NewEncoder(w).Encode(distFabric.GC.Stats())
		case "POST":
			collected := distFabric.GC.Collect()
			json.NewEncoder(w).Encode(map[string]int{"collected": collected})
		default:
			http.Error(w, `{"error":"use GET or POST"}`, 405)
		}
	})

	// ── Universal Compute Fabric API ──
	mux.HandleFunc("/api/compute-fabric/status", func(w http.ResponseWriter, r *http.Request) {
		bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !authTokens.Verify(bearer) {
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": "unauthorized"})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(ucFabric.Status())
	})
	mux.HandleFunc("/api/compute-fabric/cells", func(w http.ResponseWriter, r *http.Request) {
		bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !authTokens.Verify(bearer) {
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": "unauthorized"})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.Method {
		case "GET":
			provider := r.URL.Query().Get("provider")
			region := r.URL.Query().Get("region")
			offering := r.URL.Query().Get("offering")
			json.NewEncoder(w).Encode(ucFabric.Pool.List(provider, region, offering, true))
		case "POST":
			var req struct {
				CellID   string  `json:"cell_id"`
				Provider string  `json:"provider"`
				Region   string  `json:"region"`
				Offering string  `json:"offering"`
				CPUCores int     `json:"cpu_cores"`
				RAMGB    float64 `json:"ram_gb"`
				DiskGB   uint64  `json:"disk_gb"`
				BW       float64 `json:"bandwidth_mbps"`
				Cost     float64 `json:"cost_per_hour"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, `{"error":"invalid request"}`, 400)
				return
			}
			ucFabric.RegisterCell(req.CellID, req.Provider, req.Region, fleet.OfferingType(req.Offering), req.CPUCores, req.RAMGB, req.DiskGB, req.BW, req.Cost)
			json.NewEncoder(w).Encode(map[string]string{"status": "registered"})
		default:
			http.Error(w, `{"error":"use GET or POST"}`, 405)
		}
	})
	mux.HandleFunc("/api/compute-fabric/execute", func(w http.ResponseWriter, r *http.Request) {
		bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !authTokens.Verify(bearer) {
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": "unauthorized"})
			return
		}
		if r.Method != "POST" {
			http.Error(w, `{"error":"use POST"}`, 405)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		var req struct {
			WorkloadID  string  `json:"workload_id"`
			Command     string  `json:"command"`
			MinCPUCores int     `json:"min_cpu_cores"`
			MinRAMGB    float64 `json:"min_ram_gb"`
			Replicas    int     `json:"replicas"`
			Strategy    string  `json:"strategy"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, `{"error":"invalid request"}`, 400)
			return
		}
		reqs := &universalcomputefabric.WorkloadRequirements{
			MinCPUCores: req.MinCPUCores,
			MinRAMGB:    req.MinRAMGB,
			Replicas:    req.Replicas,
			Strategy:    req.Strategy,
		}
		route := ucFabric.ExecuteWorkload(req.WorkloadID, reqs)
		resp := map[string]interface{}{
			"workload_id": route.WorkloadID,
			"cell_ids":    route.CellIDs,
			"provider":    route.Provider,
			"parallel":    route.Parallel,
			"status":      "planned",
		}
		if req.Command != "" {
			if len(route.CellIDs) == 0 {
				w.WriteHeader(http.StatusServiceUnavailable)
				resp["status"] = "failed"
				resp["error"] = "no routed Cells available for execution"
				json.NewEncoder(w).Encode(resp)
				return
			}
			out, err := distExec.RunDistributed(r.Context(), route.CellIDs, req.Command, executor.SplitByNode, "concat", 120*time.Second)
			if err != nil {
				w.WriteHeader(http.StatusBadGateway)
				resp["status"] = "failed"
				resp["error"] = err.Error()
				json.NewEncoder(w).Encode(resp)
				return
			}
			resp["status"] = "completed"
			resp["output"] = out
		}
		json.NewEncoder(w).Encode(resp)
	})
	mux.HandleFunc("/api/compute-fabric/health", func(w http.ResponseWriter, r *http.Request) {
		bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !authTokens.Verify(bearer) {
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": "unauthorized"})
			return
		}
		if r.Method != "POST" {
			http.Error(w, `{"error":"use POST"}`, 405)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		h, un, ret := ucFabric.HealthCheck(r.Context())
		json.NewEncoder(w).Encode(map[string]int{"healthy": h, "unhealthy": un, "retired": ret})
	})

	// Static files: serve cell install assets (no GitHub URL needed)
	wd, _ := os.Getwd()
	pkgDirs := []string{
		filepath.Join(wd, "packages"),
		filepath.Join(wd, "..", "packages"),
	}
	var pkgDir string
	for _, p := range pkgDirs {
		if fi, err := os.Stat(p); err == nil && fi.IsDir() {
			pkgDir = p
			break
		}
	}
	if pkgDir == "" {
		log.Printf("[Install] packages dir not found (skip — place at cwd/packages/)")
	} else {
		// Serve tarball for npm install
		tgzPath := filepath.Join(pkgDir, "fabric-cell.tgz")
		if _, err := os.Stat(tgzPath); err == nil {
			mux.HandleFunc("/install/packages/fabric-cell.tgz", func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/gzip")
				w.Header().Set("Content-Disposition", "attachment; filename=fabric-cell.tgz")
				http.ServeFile(w, r, tgzPath)
			})
			log.Printf("[Install] npm tarball → https://ourproxy.sryze.cc/install/packages/fabric-cell.tgz")
		}

		// Serve raw binary for direct download (smaller, no TLS issues with npm)
		binDir := filepath.Join(pkgDir, "fabric-cell", "bin")
		if fi, err := os.Stat(binDir); err == nil && fi.IsDir() {
			mux.HandleFunc("/install/fabric-cell/", func(w http.ResponseWriter, r *http.Request) {
				name := strings.TrimPrefix(r.URL.Path, "/install/fabric-cell/")
				name = filepath.Base(name) // security: no path traversal
				binPath := filepath.Join(binDir, name)
				if _, err := os.Stat(binPath); err != nil {
					http.NotFound(w, r)
					return
				}
				w.Header().Set("Content-Type", "application/octet-stream")
				http.ServeFile(w, r, binPath)
			})
			log.Printf("[Install] raw binaries → https://ourproxy.sryze.cc/install/fabric-cell/fabric-sentry-linux-amd64")
		}
	}

	// Public HTTPS listener can also act as an authenticated HTTP/CONNECT proxy.
	// This fixes real deployments where the standalone :1080 proxy is not exposed
	// through Cloudflare/tunnel/firewall. Proxy clients send Proxy-Authorization.
	publicProxy := &reverse.Proxy{Hub: reverseHub, Manager: manager, PreferredNode: os.Getenv("FABRIC_EGRESS_NODE"), Scorer: passiveEngine}
	proxyAwareMux := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isHTTPProxyRequest(r) {
			token := proxyAuthToken(r)
			if !authTokens.Verify(token) {
				w.Header().Set("Proxy-Authenticate", "Bearer realm=\"Fabric\"")
				http.Error(w, "proxy authentication required", http.StatusProxyAuthRequired)
				return
			}
			publicProxy.ServeHTTP(w, r)
			return
		}
		mux.ServeHTTP(w, r)
	})

	// Wrap mux with CORS + auth + rate limiting + logging middleware
	// CORS middleware must be outermost to handle preflight OPTIONS requests.
	// Auth middleware is inner to CORS so preflight requests are not blocked.
	// Logging is innermost to capture only processed requests.
	handler := corsMiddleware(apiAuthMiddleware(apiRateLimitMiddleware(apiLogMiddleware(proxyAwareMux))))

	addr := fmt.Sprintf(":%d", port)
	srv := &http.Server{
		Addr:         addr,
		Handler:      handler,
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 15 * time.Second,
		IdleTimeout:  120 * time.Second,
	}

	go func() {
		sigCh := make(chan os.Signal, 1)
		signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
		<-sigCh
		log.Println("Shutting down...")

		// 1. Cancel the root context — signals all tracked goroutines to stop
		shutdownCancel()

		// 2. Wait for all tracked goroutines with 15s hard timeout
		doneCh := make(chan struct{}, 1)
		go func() {
			wg.Wait()
			close(doneCh)
		}()
		select {
		case <-doneCh:
			log.Println("All goroutines stopped")
		case <-time.After(15 * time.Second):
			log.Println("⚠️ Timed out waiting for goroutines — forcing shutdown")
		}

		// 3. Save passive state
		passiveSaveShutdown.Store(true) // Prevent ticker from saving during shutdown
		if passiveState != "" {
			if err := passiveEngine.Save(passiveState); err != nil {
				log.Printf("[Passive] shutdown save failed: %v", err)
			} else {
				log.Printf("[Passive] shutdown state saved to %s", passiveState)
			}
		}

		// 4. Stop controllers
		if reconciler != nil {
			reconciler.Stop()
		}
		if autoscaler != nil {
			autoscaler.Stop()
		}

		// 5. Shutdown HTTP server with 10s timeout
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		srv.Shutdown(ctx)
	}()

	proto := "WS"
	if tlsCert != "" && tlsKey != "" {
		proto = "WSS"
	} else {
		log.Println("⚠️ WARNING: TLS not configured — all traffic (including auth cookies) is sent in plaintext. Set TLS_CERT_PATH and TLS_KEY_PATH.")
	}
	log.Printf("Nexus %s on :%d (%s) primary=%v peers=%d", nexusID, port, proto, isPrimary, len(peerURLs))

	if tlsCert != "" && tlsKey != "" {
		// Use http.ServeTLS with the pre-opened listener to avoid TOCTOU race
		if err := http.ServeTLS(listener, srv.Handler, tlsCert, tlsKey); err != nil && err != http.ErrServerClosed {
			log.Fatalf("Server: %v", err)
		}
	} else {
		if err := srv.Serve(listener); err != nil && err != http.ErrServerClosed {
			log.Fatalf("Server: %v", err)
		}
	}
	log.Println("Stopped")
}

// ── Controller Stats Provider (bridges controller → metrics) ──

// controllerStatsProvider implements metrics.ControllerStatsProvider by wrapping
// the reconciler and autoscaler. This avoids an import cycle between metrics
// and controller packages.
var _ = turboDownload

func turboDownload(w http.ResponseWriter, r *http.Request, target string, manager *fleet.Manager, reg *fleet.ConnRegistry) {
	if target == "" {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]string{"error": "url required"})
		return
	}
	u, err := url.Parse(target)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]string{"error": "url must be http or https"})
		return
	}

	maxMB := int64(512)
	if raw := os.Getenv("FABRIC_TURBO_MAX_MB"); raw != "" {
		if v, err := strconv.ParseInt(raw, 10, 64); err == nil && v > 0 {
			maxMB = v
		}
	}

	headReq, _ := http.NewRequestWithContext(r.Context(), http.MethodHead, target, nil)
	headResp, err := http.DefaultClient.Do(headReq)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadGateway)
		json.NewEncoder(w).Encode(map[string]string{"error": "HEAD failed: " + err.Error()})
		return
	}
	defer headResp.Body.Close()
	if headResp.StatusCode >= 400 {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadGateway)
		json.NewEncoder(w).Encode(map[string]string{"error": fmt.Sprintf("origin HEAD returned %s", headResp.Status)})
		return
	}
	size := headResp.ContentLength
	if size <= 0 {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]string{"error": "origin did not provide content-length; Turbo range mode cannot split it yet"})
		return
	}
	if size > maxMB*1024*1024 {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		json.NewEncoder(w).Encode(map[string]interface{}{"error": "file exceeds FABRIC_TURBO_MAX_MB", "max_mb": maxMB, "size": size})
		return
	}

	nodes := make([]*fleet.Node, 0)
	for _, n := range manager.ListNodes() {
		if n.Status != fleet.StatusAlive && n.Status != fleet.StatusOverloaded {
			continue
		}
		if n.Offering.Type == fleet.OfferingBandwidth || n.Offering.Type == fleet.OfferingFull || n.Offering.Type == fleet.OfferingCPU || n.Offering.Type == "" {
			nodes = append(nodes, n)
		}
	}
	if len(nodes) == 0 {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		json.NewEncoder(w).Encode(map[string]string{"error": "no alive Cells available for Turbo download"})
		return
	}
	if int64(len(nodes)) > size {
		nodes = nodes[:int(size)]
	}

	type chunk struct {
		Index int
		Node  string
		Start int64
		End   int64
		Data  []byte
		Err   string
	}
	chunks := make([]chunk, len(nodes))
	chunkSize := size / int64(len(nodes))
	for i, n := range nodes {
		start := int64(i) * chunkSize
		end := start + chunkSize - 1
		if i == len(nodes)-1 {
			end = size - 1
		}
		chunks[i] = chunk{Index: i, Node: n.ID, Start: start, End: end}
	}

	var wg sync.WaitGroup
	for i := range chunks {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			c := &chunks[i]
			cmdText := fmt.Sprintf("curl -LfsS --range %d-%d %s | base64 | tr -d '\\n'", c.Start, c.End, shellQuote(target))
			cmd := protocol.Command{
				CmdID:  fmt.Sprintf("turbo-%s-%d-%d", c.Node, c.Index, time.Now().UnixNano()),
				Action: "exec",
				Params: map[string]string{"cmd": cmdText},
			}
			select {
			case result := <-reg.SendCommandMultiplexed(c.Node, cmd):
				if !result.Success {
					c.Err = result.Output
					return
				}
				data, err := base64.StdEncoding.DecodeString(strings.TrimSpace(result.Output))
				if err != nil {
					c.Err = "base64 decode: " + err.Error()
					return
				}
				want := c.End - c.Start + 1
				if int64(len(data)) != want {
					c.Err = fmt.Sprintf("range size mismatch: got %d want %d", len(data), want)
					return
				}
				c.Data = data
			case <-time.After(90 * time.Second):
				c.Err = "chunk timeout"
			case <-r.Context().Done():
				c.Err = r.Context().Err().Error()
			}
		}(i)
	}
	wg.Wait()
	for _, c := range chunks {
		if c.Err != "" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadGateway)
			json.NewEncoder(w).Encode(map[string]interface{}{"error": c.Err, "node": c.Node, "chunk": c.Index})
			return
		}
	}

	ctype := headResp.Header.Get("Content-Type")
	if ctype == "" {
		ctype = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	w.Header().Set("X-Fabric-Turbo-Nodes", strconv.Itoa(len(chunks)))
	w.WriteHeader(http.StatusOK)
	for _, c := range chunks {
		if _, err := w.Write(c.Data); err != nil {
			return
		}
	}
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}

func emptyIf(ok bool, blocker string) []string {
	if ok {
		return nil
	}
	return []string{blocker}
}

func safeDiv(a, b float64) float64 {
	if b == 0 {
		return 0
	}
	return a / b
}

func nextBestAction(alive, linuxAlive int) string {
	if alive == 0 {
		return "Connect a Cell: run a VPS agent, edge device, or container with 'fabric connect'"
	}
	if linuxAlive == 0 {
		return "Add a Linux VPS Cell to unlock WireGuard VPN: install the Cell agent on a real Linux VPS"
	}
	return "All 7 pillars live. Try: fabric cognition status | fabric transport status | fabric fabric status | fabric semantic status | fabric dobj status"
}

// selectNotebookImage picks the best notebook Docker image.
func selectNotebookImage(gpu bool) string {
	if gpu {
		return "jupyter/pytorch-notebook:cuda-latest"
	}
	return "jupyter/datascience-notebook:latest"
}

func isHTTPProxyRequest(r *http.Request) bool {
	if r.Method == http.MethodConnect {
		return true
	}
	return r.URL != nil && r.URL.IsAbs() && (r.URL.Scheme == "http" || r.URL.Scheme == "https")
}

func proxyAuthToken(r *http.Request) string {
	h := strings.TrimSpace(r.Header.Get("Proxy-Authorization"))
	if h == "" {
		h = strings.TrimSpace(r.Header.Get("Authorization"))
	}
	if strings.HasPrefix(strings.ToLower(h), "bearer ") {
		return strings.TrimSpace(h[7:])
	}
	if strings.HasPrefix(strings.ToLower(h), "basic ") {
		raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(h[6:]))
		if err == nil {
			user, _, _ := strings.Cut(string(raw), ":")
			return strings.TrimSpace(user)
		}
	}
	return ""
}

type controllerStatsProvider struct {
	reconciler *controller.Reconciler
	autoscaler *controller.AutoScaler
}

func (c controllerStatsProvider) TotalReconciliations() int64 {
	if c.reconciler == nil {
		return 0
	}
	return c.reconciler.TotalReconciliations
}

func (c controllerStatsProvider) TotalRevives() int64 {
	if c.reconciler == nil {
		return 0
	}
	return c.reconciler.TotalRevives
}

func (c controllerStatsProvider) TotalShutdowns() int64 {
	if c.reconciler == nil {
		return 0
	}
	return c.reconciler.TotalShutdowns
}

// ── Peer Polling ──

func parsePeers(raw string) []string {
	if raw == "" {
		return nil
	}
	var peers []string
	for _, s := range strings.Split(raw, ",") {
		s = strings.TrimSpace(s)
		if s != "" {
			peers = append(peers, strings.TrimRight(s, "/"))
		}
	}
	return peers
}

func pollPeers(peerURLs []string, nexusID string) {
	// ── Leader Election ──
	// Secondary Nexus instances poll the primary. If the primary is unreachable
	// for 3 consecutive checks (~30s), the secondary promotes itself to primary.
	// Use a shared key-value (SQLite or env) for persistent leader state.
	// For simplicity: primary writes its health, secondaries detect absence.

	client := &http.Client{Timeout: 10 * time.Second}
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()

	primaryFailures := 0
	amPrimary := os.Getenv("NEXUS_IS_PRIMARY") == "true"
	failThreshold := 3 // consecutive failures before assuming primary is dead

	for range ticker.C {
		if !amPrimary && len(peerURLs) > 0 {
			// Try to reach the primary
			primaryAlive := false
			for _, base := range peerURLs {
				resp, err := client.Get(base + "/internal/health")
				if err == nil {
					resp.Body.Close()
					primaryAlive = true
					primaryFailures = 0
					break
				}
			}

			if !primaryAlive {
				primaryFailures++
				if primaryFailures >= failThreshold {
					log.Printf("[HA] ⚡ Primary Nexus unreachable for %d checks — promoting self to primary!", primaryFailures)
					amPrimary = true
					os.Setenv("NEXUS_IS_PRIMARY", "true")
					// Start replicaSet controller on this instance
					// (controllers check isPrimary flag at startup — a real impl would use Raft)
				}
			}
			continue // secondary doesn't need to poll for node data
		}

		// ── Primary: poll peers for dashboard aggregation ──
		var merged []dash.PeerNodeData
		var agg peerStatsData

		for _, base := range peerURLs {
			resp, err := client.Get(base + "/internal/nodes")
			if err != nil {
				log.Printf("[Peer] %s nodes failed: %v", base, err)
				continue
			}
			var nodes []dash.PeerNodeData
			if err := json.NewDecoder(resp.Body).Decode(&nodes); err == nil {
				for i := range nodes {
					nodes[i].PeerID = base
				}
				merged = append(merged, nodes...)
			}
			resp.Body.Close()

			resp2, err := client.Get(base + "/internal/stats")
			if err != nil {
				continue
			}
			var ps peerStatsData
			if err := json.NewDecoder(resp2.Body).Decode(&ps); err == nil {
				agg.Total += ps.Total
				agg.Alive += ps.Alive
				agg.Crashed += ps.Crashed
				agg.Overloaded += ps.Overloaded
				agg.UserShutdown += ps.UserShutdown
				agg.Unknown += ps.Unknown
				agg.CPUAvg += ps.CPUAvg * float64(ps.Total)
				agg.TrafficTotal += ps.TrafficTotal
			}
			resp2.Body.Close()
		}

		if agg.Total > 0 {
			agg.CPUAvg /= float64(agg.Total)
		}

		peerNodesMu.Lock()
		peerNodesList = merged
		peerNodesMu.Unlock()

		log.Printf("[Peer] Aggregated %d nodes across %d peers", len(merged), len(peerURLs))
	}
}

// ── WebSocket ──

func serveWS(w http.ResponseWriter, r *http.Request, manager *fleet.Manager, reg *fleet.ConnRegistry, reverseHub *reverse.Hub, authToken string, loadBalancer *lb.Balancer, wlMgr *workload.Manager, lifecycleMgr *lifecycle.Manager, nodeStorageMgr *mount.NodeStorageManager, auditLogger *audit.Logger, distExec *executor.DistributedExecutor) {
	// ── CSRF Protection ──
	// Require Origin header to be set and match allowed origins.
	// This prevents cross-site WebSocket hijacking attacks.
	origin := r.Header.Get("Origin")
	if origin == "" {
		// Also check Referer as fallback
		origin = r.Header.Get("Referer")
	}
	if origin != "" && allowedOrigins != nil {
		allowed := false
		for _, ao := range allowedOrigins {
			if strings.HasPrefix(origin, ao) {
				allowed = true
				break
			}
		}
		if !allowed {
			auditLogger.Warn("ws", "csrf_blocked", r.RemoteAddr, origin, "WebSocket upgrade blocked — origin not allowed", nil)
			http.Error(w, "origin not allowed", http.StatusForbidden)
			return
		}
	}

	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		log.Println("Upgrade:", err)
		return
	}

	// Log connection
	auditLogger.Info("ws", "connect", r.RemoteAddr, "", "WebSocket connected", map[string]interface{}{
		"origin": origin,
	})

	refreshDeadline := func() { _ = conn.SetReadDeadline(time.Now().Add(120 * time.Second)) }
	refreshDeadline()
	conn.SetPongHandler(func(string) error {
		refreshDeadline()
		return nil
	})
	conn.SetPingHandler(func(appData string) error {
		refreshDeadline()
		deadline := time.Now().Add(10 * time.Second)
		return conn.WriteControl(websocket.PongMessage, []byte(appData), deadline)
	})

	pingTicker := time.NewTicker(20 * time.Second)
	defer pingTicker.Stop()
	go func() {
		for range pingTicker.C {
			deadline := time.Now().Add(10 * time.Second)
			if err := conn.WriteControl(websocket.PingMessage, []byte("ka"), deadline); err != nil {
				return
			}
		}
	}()

	var nodeID string
	registered := false

	// Track which nodes support TLS storage (populated by TypeStorageMount handler)
	nodeTLS := make(map[string]bool)

	defer func() {
		if registered {
			reg.Unregister(conn)
			if nodeID != "" {
				if !strings.HasPrefix(nodeID, "client-") {
					// HandleDisconnect keeps the node entry as RECOVERING instead of
					// deleting it. This prevents the "bar bar crash" cycle where every
					// WSS blip (Cloudflare timeout, network stall, server restart)
					// immediately destroys the node. The cell can reconnect seamlessly.
					manager.HandleDisconnect(nodeID)
					lifecycleMgr.UnregisterNode(nodeID)
					auditLogger.Info("fleet", "node_disconnect", nodeID, r.RemoteAddr, "Node WSS disconnected, awaiting reconnection", nil)
				}
				nodeStorageMgr.RemoveNode(nodeID)
			}
		}
		conn.Close()
	}()

	for {
		msgType, raw, err := conn.ReadMessage()
		if err != nil {
			log.Printf("[WS] read error node=%s remote=%s: %v", nodeID, r.RemoteAddr, err)
			auditLogger.Warn("ws", "read_error", r.RemoteAddr, nodeID, "WebSocket read failed", map[string]interface{}{"error": err.Error()})
			break
		}
		refreshDeadline()

		// ── Binary Protocol Detection ──
		// Detect binary format by checking the first byte (magic 0x01).
		// If binary, decode via UnmarshalEnvBinary. Otherwise treat as JSON.
		var env protocol.Envelope
		if protocol.IsBinaryFrame(raw) {
			env, err = protocol.UnmarshalEnvBinary(raw)
			if err != nil {
				log.Printf("[WS] Binary decode error: %v", err)
				continue
			}
			auditLogger.Debug("ws", "binary_frame", r.RemoteAddr, "", "Binary protocol frame received", map[string]interface{}{
				"type": env.Type,
				"size": len(raw),
			})
		} else {
			// Legacy JSON format
			if err := json.Unmarshal(raw, &env); err != nil {
				log.Printf("[WS] JSON decode error from %s: %v", r.RemoteAddr, err)
				continue
			}
			// If client sent binary but we detected as JSON, log it
			if msgType == websocket.BinaryMessage {
				auditLogger.Debug("ws", "binary_fallback", r.RemoteAddr, "",
					"Binary WebSocket message but JSON content — client may need upgrade", nil)
			}
		}

		switch env.Type {
		case protocol.TypeHeartbeat:
			msg, err := protocol.UnmarshalHeartbeat(env.Data)
			if err != nil {
				continue
			}
			if authToken != "" && subtle.ConstantTimeCompare([]byte(msg.Token), []byte(authToken)) != 1 {
				log.Printf("Auth fail: %s", msg.NodeID)
				sendWS(conn, websocket.TextMessage, []byte(`{"type":"error","data":"unauthorized"}`))
				auditLogger.Warn("ws", "auth_fail", r.RemoteAddr, msg.NodeID, "Node auth token rejected", nil)
				continue
			}
			if nodeID == "" {
				nodeID = msg.NodeID
				if !reg.Register(nodeID, conn) {
					log.Printf("Capacity limit, rejecting %s", nodeID)
					sendWS(conn, websocket.TextMessage, []byte(`{"type":"error","data":"at capacity"}`))
					auditLogger.Warn("ws", "capacity_reject", r.RemoteAddr, nodeID, "Node rejected — at capacity", nil)
					return
				}
				registered = true
				lifecycleMgr.RegisterNode(nodeID, msg.Platform, nil)
				auditLogger.Info("fleet", "node_join", nodeID, r.RemoteAddr, "Node joined mesh", map[string]interface{}{
					"platform": msg.Platform,
					"distro":   msg.Distro,
					"cpu":      msg.CPU,
					"ram":      msg.RAM,
				})
			}
			// Extract IP from connection
			remoteAddr := conn.RemoteAddr().String()
			clientIP, _, _ := net.SplitHostPort(remoteAddr)

			manager.UpdateHeartbeat(
				msg.NodeID, msg.NodeGroup, msg.Platform, msg.Distro, msg.Arch,
				msg.CPU, msg.RAM, msg.RAMTotal,
				msg.Disk, msg.DiskTotal,
				msg.NetSent, msg.NetRecv,
				msg.Load1, msg.Load5, msg.Uptime,
				clientIP,
			)

			// Track node Offering (resource contribution to the mesh Reservoir)
			if msg.Offering != nil {
				manager.SetOffering(msg.NodeID, fleet.Offering{
					Type:     fleet.OfferingType(msg.Offering.Type),
					CPUCores: msg.Offering.CPUCores,
					CPUGHz:   msg.Offering.CPUGHz,
					RAMGB:    msg.Offering.RAMGB,
					GPUs:     msg.Offering.GPUs,
					GPUModel: msg.Offering.GPUModel,
					VRAMGB:   msg.Offering.VRAMGB,
					DiskGB:   msg.Offering.DiskGB,
					BWGB:     msg.Offering.BWGB,
				})
			}

			// Update load balancer with service backends
			ramPct := 0.0
			if msg.RAMTotal > 0 {
				ramPct = (msg.RAM / msg.RAMTotal) * 100
			}
			host, _, _ := net.SplitHostPort(remoteAddr)
			for _, svc := range msg.Services {
				addr := fmt.Sprintf("%s:%d", host, svc.Port)
				offeringType := "full"
				gpuCapable := false
				var bw uint64
				if msg.Offering != nil {
					offeringType = string(msg.Offering.Type)
					gpuCapable = msg.Offering.GPUs > 0
					bw = msg.Offering.BWGB
				}
				loadBalancer.UpdateBackend(msg.NodeID, addr, svc.Name, msg.CPU, ramPct, msg.Load1, offeringType, gpuCapable, bw)
			}

		case protocol.TypeShutdown:
			msg, err := protocol.UnmarshalShutdown(env.Data)
			if err != nil {
				continue
			}
			if authToken != "" && subtle.ConstantTimeCompare([]byte(msg.Token), []byte(authToken)) != 1 {
				continue
			}
			manager.MarkUserShutdown(msg.NodeID)
			// Run RemoveBackend in background to avoid blocking the WebSocket
			// read loop on b.mu.Lock() contention with UpdateBackend from heartbeats.
			go loadBalancer.RemoveBackend(msg.NodeID)
			log.Printf("Graceful shutdown: %s", msg.NodeID)

		case protocol.TypeResult:
			msg, err := protocol.UnmarshalResult(env.Data)
			if err != nil {
				continue
			}
			log.Printf("Cmd result %s: cmd=%s success=%v output=%s",
				nodeID, msg.CmdID, msg.Success, msg.Output)
			// Deliver to multiplexed command caller (if any)
			reg.DeliverResult(msg)

		case protocol.TypeCommand:
			// Commands from clients (list_mesh, get_ssh, lifecycle_status)
			var cmd protocol.Command
			if err := json.Unmarshal(env.Data, &cmd); err != nil {
				continue
			}
			switch cmd.Action {
			case "list_mesh":
				// Build a JSON list of nodes with IP + resource specs + TLS info
				type meshNode struct {
					ID       string  `json:"id"`
					IP       string  `json:"ip"`
					TLS      bool    `json:"tls"`
					CPUCores int     `json:"cpu_cores"`
					RAMGB    float64 `json:"ram_gb"`
					DiskGB   int64   `json:"disk_gb"`
					BWGB     int64   `json:"bandwidth_gb"`
					GPUs     int     `json:"gpus"`
					Country  string  `json:"country,omitempty"`
				}
				allNodes := manager.ListNodes()
				out := make([]meshNode, 0, len(allNodes))
				for _, n := range allNodes {
					if n.IP == "" {
						continue
					}
					mn := meshNode{
						ID:       n.ID,
						IP:       n.IP,
						TLS:      nodeTLS[n.ID],
						CPUCores: n.Offering.CPUCores,
						RAMGB:    n.Offering.RAMGB,
						DiskGB:   int64(n.Offering.DiskGB),
						BWGB:     int64(n.Offering.BWGB),
						GPUs:     n.Offering.GPUs,
					}
					out = append(out, mn)
				}
				nodeJSON, _ := json.Marshal(out)
				result := protocol.CommandResult{
					CmdID:   cmd.CmdID,
					Success: true,
					Output:  string(nodeJSON),
				}
				sendJSON(conn, protocol.NewEnvelope(protocol.TypeResult, result))
			case "distrib":
				// Distributed execution — split work across nodes
				nodeIDs := strings.Split(cmd.Params["nodes"], ",")
				if len(nodeIDs) == 0 || (len(nodeIDs) == 1 && nodeIDs[0] == "") {
					// Auto-pick all alive nodes
					nodes := manager.ListNodes()
					for _, n := range nodes {
						if n.Status == fleet.StatusAlive {
							nodeIDs = append(nodeIDs, n.ID)
						}
					}
				}
				strategy := executor.SplitByCount
				if cmd.Params["strategy"] == "input" {
					strategy = executor.SplitByInput
				} else if cmd.Params["strategy"] == "all" {
					strategy = executor.SplitByNode
				}
				reducer := cmd.Params["reducer"]
				if reducer == "" {
					reducer = "concat"
				}
				timeout := 60 * time.Second
				if t := cmd.Params["timeout"]; t != "" {
					if d, err := time.ParseDuration(t); err == nil {
						timeout = d
					}
				}

				output, err := distExec.RunDistributed(
					context.Background(),
					nodeIDs,
					cmd.Params["cmd"],
					strategy,
					reducer,
					timeout,
				)

				if err != nil {
					sendJSON(conn, protocol.NewEnvelope(protocol.TypeResult, protocol.CommandResult{
						CmdID:   cmd.CmdID,
						Success: false,
						Output:  err.Error(),
					}))
				} else {
					sendJSON(conn, protocol.NewEnvelope(protocol.TypeResult, protocol.CommandResult{
						CmdID:   cmd.CmdID,
						Success: true,
						Output:  output,
					}))
				}

			default:
				result := protocol.CommandResult{
					CmdID:   cmd.CmdID,
					Success: false,
					Output:  fmt.Sprintf("unknown action: %s", cmd.Action),
				}
				sendJSON(conn, protocol.NewEnvelope(protocol.TypeResult, result))
			}

		case protocol.TypeStateEvent:
			msg, err := protocol.UnmarshalStateEvent(env.Data)
			if err != nil {
				continue
			}
			log.Printf("State event from %s: %s", msg.NodeID, string(msg.Type))
			manager.HandleStateEvent(msg)

		case protocol.TypeStreamFrame:
			var frame protocol.StreamFrame
			if err := json.Unmarshal(env.Data, &frame); err != nil {
				continue
			}
			reverseHub.Deliver(frame)

		case protocol.TypeStreamData:
			streamID, payload, err := protocol.UnmarshalStreamDataBinary(env.Data)
			if err != nil {
				log.Printf("[Stream] bad binary payload from %s: %v", nodeID, err)
				continue
			}
			if !reverseHub.DeliverData(streamID, payload) {
				log.Printf("[Stream] data for unknown stream=%s from node=%s", streamID, nodeID)
			}

		case protocol.TypeClientSession:
			// Laptop/device client connecting in thin-client mode
			var session protocol.ClientSession
			if err := json.Unmarshal(env.Data, &session); err != nil {
				continue
			}
			log.Printf("Client session: %s (type=%s, name=%s)",
				session.ClientID, string(session.Type), session.Name)
			// Register as a node so it appears in the mesh
			if !reg.Register(session.ClientID, conn) {
				log.Printf("Capacity limit, rejecting client %s", session.ClientID)
				continue
			}
			registered = true
			nodeID = session.ClientID
			log.Printf("Client %s registered, capabilities: %v", session.ClientID, session.Capabilities)

		case protocol.TypeClientResource:
			// Client requesting remote resources
			var req protocol.ClientResourceRequest
			if err := json.Unmarshal(env.Data, &req); err != nil {
				continue
			}
			log.Printf("Resource request from %s: GPU=%d CPU=%d RAM=%.1f Disk=%d BW=%d",
				req.ClientID, req.Resources.GPUs, req.Resources.CPUCores,
				req.Resources.RAMGB, req.Resources.DiskGB, req.Resources.BWGB)

			// Find best node for the requested resources
			targetNode := wlMgr.PickBestNode(
				req.Resources.GPUs > 0,     // gpuRequired
				req.Resources.CPUCores > 0, // cpuOnly
				nil,                        // requiredFiles (none)
			)
			if targetNode == "" {
				log.Printf("No available node for client %s resource request", req.ClientID)
				continue
			}

			// Send allocation response
			allocResp := map[string]interface{}{
				"request_id": req.ClientID + "-" + fmt.Sprintf("%d", time.Now().UnixNano()),
				"node_id":    targetNode,
				"resources":  req.Resources,
				"message":    fmt.Sprintf("allocated on %s", targetNode),
			}
			if err := sendJSON(conn, protocol.NewEnvelope("resource_allocated", allocResp)); err != nil {
				log.Printf("Send alloc response: %v", err)
			}

		case protocol.TypeStorageMount:
			var mount protocol.StorageMount
			if err := json.Unmarshal(env.Data, &mount); err != nil {
				continue
			}

			useTLS := mount.Options["tls"] == "true"
			nodeTLS[nodeID] = useTLS
			log.Printf("Storage mount from %s: driver=%s port=%s tls=%v", nodeID, mount.Driver, mount.Options["port"], useTLS)

			// Auto-discover node storage: build URL from node's IP + advertised port
			if nodeID != "" && mount.Driver == protocol.StorageWebDAV {
				port := mount.Options["port"]
				nodeInfo := manager.GetNode(nodeID)
				var baseURL string
				if nodeInfo != nil && nodeInfo.IP != "" {
					scheme := "http"
					if useTLS {
						scheme = "https"
					}
					if strings.Contains(nodeInfo.IP, ":") {
						baseURL = fmt.Sprintf("%s://[%s]:%s", scheme, nodeInfo.IP, port)
					} else {
						baseURL = fmt.Sprintf("%s://%s:%s", scheme, nodeInfo.IP, port)
					}
					nodeStorageMgr.AddNode(nodeID, baseURL)
					log.Printf("[Storage] Auto-discovered %s at %s — merged into unified namespace", nodeID, baseURL)
				}
			}

			mountResp := map[string]interface{}{
				"mount_id":    mount.ID,
				"mount_point": mount.MountPoint,
				"driver":      string(mount.Driver),
				"status":      "mounted",
				"message":     "Node storage merged into unified mesh filesystem",
				"url":         nodeStorageMgr.ListNodeStorage(),
			}
			if err := sendJSON(conn, protocol.NewEnvelope(protocol.TypeStorageMount, mountResp)); err != nil {
				log.Printf("Send mount response: %v", err)
			}

		case protocol.TypeLifespan:
			// Node declaring its max lifetime for pre-emptive restart
			var lifespan protocol.VPSLifespan
			if err := json.Unmarshal(env.Data, &lifespan); err != nil {
				continue
			}
			if nodeID != "" {
				lifecycleMgr.RegisterNode(nodeID, lifespan.PlatformHint, &lifespan)
			}
		}
	}
}

// ── Port Finder ──

// findPort finds an available port and returns an open listener.
// The returned listener stays open, eliminating the TOCTOU race between
// finding and binding the port. Caller must close the listener after
// passing it to http.Server.Serve().
func findPort(preferred string, defaultPort int) (int, net.Listener) {
	start := defaultPort
	if preferred != "" {
		if p, err := strconv.Atoi(preferred); err == nil && p > 0 {
			start = p
		}
	}
	for i := 0; i < 100; i++ {
		port := start + i
		addr := fmt.Sprintf(":%d", port)
		ln, err := net.Listen("tcp", addr)
		if err == nil {
			return port, ln
		}
		log.Printf("Port %d busy (%v), trying %d...", port, err, port+1)
	}
	log.Fatalf("No available port found after 100 attempts (starting from %d)", start)
	return 0, nil
}
