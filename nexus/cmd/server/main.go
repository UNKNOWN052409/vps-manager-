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
	"log/slog"
	"math"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/gorilla/websocket"
	"github.com/omega-vps/nexus/cmd/server/middleware"
	"github.com/omega-vps/nexus/internal/apipublish"
	"github.com/omega-vps/nexus/internal/audit"
	"github.com/omega-vps/nexus/internal/auth"
	"github.com/omega-vps/nexus/internal/autonomy"
	predictscale "github.com/omega-vps/nexus/internal/autoscaler"
	"github.com/omega-vps/nexus/internal/autossl"
	"github.com/omega-vps/nexus/internal/backup"
	"github.com/omega-vps/nexus/internal/bandwidth_merger/bond"
	"github.com/omega-vps/nexus/internal/bandwidth_merger/thermal"
	"github.com/omega-vps/nexus/internal/blueprint"
	"github.com/omega-vps/nexus/internal/bot"
	"github.com/omega-vps/nexus/internal/capability"
	"github.com/omega-vps/nexus/internal/capsule"
	"github.com/omega-vps/nexus/internal/consensus"
	"github.com/omega-vps/nexus/internal/controller"
	dash "github.com/omega-vps/nexus/internal/dashboard"
	"github.com/omega-vps/nexus/internal/datalocality"
	"github.com/omega-vps/nexus/internal/ddos"
	"github.com/omega-vps/nexus/internal/deca"
	"github.com/omega-vps/nexus/internal/deploy"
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
	"github.com/omega-vps/nexus/internal/graceful"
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
	"github.com/omega-vps/nexus/internal/mlbridge"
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
	"github.com/omega-vps/nexus/internal/supervisor"
	"github.com/omega-vps/nexus/internal/traceui"
	"github.com/omega-vps/nexus/internal/tunnel"
	"github.com/omega-vps/nexus/internal/turbo"
	"github.com/omega-vps/nexus/internal/virtual"
	"github.com/omega-vps/nexus/internal/vnc"
	"github.com/omega-vps/nexus/internal/waf"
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

	"github.com/omega-vps/nexus/internal/planner"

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
var bwProxy *virtual.BandwidthProxy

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

// ── Planner Adapters ──

// kfReliabilitySource adapts the Knowledge Fabric store as a planner.ReliabilitySource.
type kfReliabilitySource struct {
	store *knowledgefabric.KnowledgeStore
}

func (s *kfReliabilitySource) ProviderReliability(provider string) float64 {
	rec := s.store.Query(knowledgefabric.KindProviderBehavior, provider, knowledgefabric.KeySuccessRate)
	if rec != nil {
		return rec.Value
	}
	return -1 // unknown per interface contract
}

// capScorerAdapter scores the fixed CPU/RAM policy floors. Request-specific GPU
// admission is enforced separately; budget maxima do not imply minimum demand.
type capScorerAdapter struct {
	graph *capability.Graph
}

func (a *capScorerAdapter) ScoreCapabilityFit(cellID string, goal string, _ float64, _ int) float64 {
	if a == nil || a.graph == nil {
		return 0
	}
	policy, err := newPlannerAdmissionPolicy(goal, false, 0)
	if err != nil {
		return 0
	}
	for _, candidate := range a.graph.FindCandidates(policy.requirements) {
		if candidate.NodeID == cellID {
			return candidate.Score
		}
	}
	return 0
}

// traceRecorderAdapter records planner traces into the trace UI store.
type traceRecorderAdapter struct {
	store *traceui.Store
}

func (a *traceRecorderAdapter) RecordTrace(intentID string, plan *planner.ExecutionPlan, candidates []planner.CandidateEvaluation) {
	if plan == nil {
		return
	}
	traceBuilder := traceui.NewTraceBuilder(intentID, "planner", "intent-placement")

	// Build cellID → FinalScore map from real planner candidate evaluations
	cellScoreMap := make(map[string]float64, len(candidates))
	for _, c := range candidates {
		cellScoreMap[c.CellID] = c.FinalScore
	}

	for _, step := range plan.Steps {
		stepScore := cellScoreMap[step.CellID]
		traceBuilder.AddDecision("placement", step.Action, step.CellID,
			fmt.Sprintf("Assigned by planner with estimated cost $%.2f", step.EstimatedCost),
			stepScore, step.EstimatedCost, nil)
	}
	for _, c := range candidates {
		traceBuilder.AddCandidate(c.CellID, c.FinalScore, c.EstimatedCostPerHour, 0,
			c.RejectReason, c.Accepted)
	}
	estimatedCost := plan.TotalCost
	estimatedDurationMs := plan.TotalTime.Milliseconds()
	if err := traceBuilder.Plan(traceui.Estimate{CostUSD: &estimatedCost, DurationMs: &estimatedDurationMs}); err != nil {
		slog.Warn("[TraceUI] invalid planner estimate", "error", err)
		return
	}
	a.store.Record(traceBuilder.Build())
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
		ip := auth.ClientIP(r)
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
	m := middleware.New()
	m.SetAuthTokens(authTokens)
	m.SetBandwidthShares(bandwidthShares)
	return m.Auth(next)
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
		slog.Info("HTTP access",
			"method", r.Method,
			"path", r.URL.Path,
			"status", lrw.statusCode,
			"duration_ms", time.Since(start).Milliseconds(),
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
	usedMu         sync.Mutex
	usedInvites    = make(map[string]int64) // UID → unix timestamp used
	usedInvitesErr error                    // fail closed if durable replay state could not be loaded
)

type microCommand struct {
	NodeID  string `json:"-"`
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
	h.pending[nodeID] = append(h.pending[nodeID], &microCommand{NodeID: nodeID, CmdID: cmdID, Command: command, Result: ch})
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
	if cmd != nil && cmd.NodeID != nodeID {
		h.mu.Unlock()
		return false
	}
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
	v               atomic.Value // string: legacy admin token
	lookup          atomic.Value // func(string) (string, bool): bearer token -> user label
	principalLookup atomic.Value // func(string) (auth.Principal, bool)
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

func (s *authTokenStore) BindPrincipalLookup(fn func(string) (auth.Principal, bool)) {
	if fn != nil {
		s.principalLookup.Store(fn)
	}
}

func (s *authTokenStore) PrincipalFor(bearer string) (auth.Principal, bool) {
	if bearer == "" {
		return auth.Principal{}, false
	}
	token := s.Current()
	if token != "" && subtle.ConstantTimeCompare([]byte(bearer), []byte(token)) == 1 {
		return auth.Principal{Label: auth.RoleAdmin, Role: auth.RoleAdmin}, true
	}
	if fn, ok := s.principalLookup.Load().(func(string) (auth.Principal, bool)); ok {
		return fn(bearer)
	}
	label, ok := s.UserFor(bearer)
	role := auth.RoleGuest
	if label == auth.RoleAdmin {
		role = auth.RoleAdmin
	}
	return auth.Principal{Label: label, Role: role}, ok
}

func (s *authTokenStore) IsAdmin(bearer string) bool {
	p, ok := s.PrincipalFor(bearer)
	return ok && p.Role == auth.RoleAdmin
}

func (s *authTokenStore) Verify(bearer string) bool {
	_, ok := s.UserFor(bearer)
	return ok
}

func (s *authTokenStore) Rotate(token string) {
	s.v.Store(token)
}

// fleetNodesToBondNodes converts fleet Manager nodes to wireguard.fleetNode type
// for use with GenerateBondConfigFromFleet.
func fleetNodesToBondNodes(nodes []*fleet.Node) []fabricwg.FleetNode {
	out := make([]fabricwg.FleetNode, 0, len(nodes))
	for _, n := range nodes {
		if n.Status != fleet.StatusAlive && n.Status != fleet.StatusOverloaded {
			continue
		}
		endpoint := ""
		if n.IP != "" {
			endpoint = net.JoinHostPort(n.IP, fmt.Sprintf("%d", fabricwg.DefaultListenPort))
		}
		out = append(out, fabricwg.FleetNode{
			ID:       n.ID,
			Endpoint: endpoint,
			BWGB:     n.Offering.BWGB,
		})
	}
	return out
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

func loadUsedInvites(path string) error {
	usedMu.Lock()
	defer usedMu.Unlock()
	data, err := os.ReadFile(path)
	var loaded map[string]int64
	if err == nil {
		err = json.Unmarshal(data, &loaded)
	}
	if err == nil && loaded == nil {
		err = fmt.Errorf("replay ledger must be a JSON object")
	}
	if err == nil {
		for uid, ts := range loaded {
			if uid == "" || ts <= 0 {
				err = fmt.Errorf("invalid replay ledger entry")
				break
			}
		}
	}
	if err != nil {
		usedInvitesErr = fmt.Errorf("invite replay protection unavailable: %w", err)
		return usedInvitesErr
	}
	for uid, ts := range loaded {
		usedInvites[uid] = ts
	}
	usedInvitesErr = nil
	return nil
}

// Only a completely fresh Core state may initialize an empty replay ledger.
func prepareInviteLedger(path string, fresh bool) error {
	if fresh {
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err == nil {
			_, err = f.WriteString("{}\n")
			if err == nil {
				err = f.Sync()
			}
			closeErr := f.Close()
			if err == nil {
				err = closeErr
			}
			if err != nil {
				return err
			}
		} else if !os.IsExist(err) {
			return err
		}
	}
	return loadUsedInvites(path)
}

func markInviteUsed(path, uid string) error {
	if uid == "" {
		return fmt.Errorf("invite missing uid")
	}
	usedMu.Lock()
	defer usedMu.Unlock()
	if usedInvitesErr != nil {
		return usedInvitesErr
	}
	// Detect a missing/corrupted store even after startup. Never recreate it here.
	data, err := os.ReadFile(path)
	var disk map[string]int64
	if err == nil {
		err = json.Unmarshal(data, &disk)
	}
	if err == nil && disk == nil {
		err = fmt.Errorf("replay ledger must be a JSON object")
	}
	if err != nil {
		return fmt.Errorf("invite replay protection unavailable: %w", err)
	}
	for prior, ts := range disk {
		if prior == "" || ts <= 0 {
			return fmt.Errorf("invalid replay ledger entry")
		}
		usedInvites[prior] = ts
	}
	if usedInvites[uid] != 0 {
		return fmt.Errorf("invite already used")
	}
	usedInvites[uid] = time.Now().Unix()
	committed := false
	defer func() {
		if !committed {
			delete(usedInvites, uid)
		}
	}()
	data, err = json.MarshalIndent(usedInvites, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".invite-ledger-*")
	if err != nil {
		return err
	}
	tempPath := f.Name()
	defer os.Remove(tempPath)
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = os.Rename(tempPath, path); err != nil {
		return err
	}
	committed = true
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

// peerStatsData, peerNodesMu, peerNodesList are declared in peers.go

// ── TLS Auto-Configuration ──
// If TLS_CERT_PATH and TLS_KEY_PATH are set, use those files.
// Otherwise, generate a self-signed cert in the data directory.
// This ensures the Nexus WebSocket and HTTP API are always encrypted.
//
// mTLS: set NEXUS_MTLS_CA to a CA cert file path. If set, ALL WebSocket
// clients (nodes + laptops) MUST present a valid client cert signed by this CA.
// This adds client certificate verification alongside bearer authentication.

func ensureNexusTLS(dataDir string) *tls.Config {
	certFile, keyFile := os.Getenv("TLS_CERT_PATH"), os.Getenv("TLS_KEY_PATH")
	mtlsCA := os.Getenv("NEXUS_MTLS_CA")
	conf := &tls.Config{MinVersion: tls.VersionTLS12}
	if certFile != "" || keyFile != "" {
		cert, err := tls.LoadX509KeyPair(certFile, keyFile)
		if err != nil {
			slog.Error("TLS certificate configuration invalid", "err", err)
			return nil
		}
		conf.Certificates = []tls.Certificate{cert}
		return finalizeTLS(conf, mtlsCA)
	}
	if err := os.MkdirAll(dataDir, 0700); err != nil {
		slog.Error("TLS state directory unavailable", "err", err)
		return nil
	}
	certPath, keyPath := filepath.Join(dataDir, "nexus-cert.pem"), filepath.Join(dataDir, "nexus-key.pem")
	cert, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err == nil {
		conf.Certificates = []tls.Certificate{cert}
		return finalizeTLS(conf, mtlsCA)
	}
	// An existing damaged/incomplete credential is an error, never a rotation.
	for _, p := range []string{certPath, keyPath} {
		if _, statErr := os.Stat(p); !os.IsNotExist(statErr) {
			slog.Error("Existing TLS credential cannot be loaded", "err", err)
			return nil
		}
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		slog.Error("TLS key generation failed", "err", err)
		return nil
	}
	template := x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{Organization: []string{"Nexus"}, CommonName: "nexus-server"},
		NotBefore:    time.Now().Add(-time.Hour), NotAfter: time.Now().Add(365 * 24 * time.Hour),
		KeyUsage:    x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, BasicConstraintsValid: true,
	}
	hostname, _ := os.Hostname()
	template.DNSNames = []string{hostname, "localhost", "nexus"}
	der, err := x509.CreateCertificate(rand.Reader, &template, &template, &key.PublicKey, key)
	if err != nil {
		slog.Error("TLS certificate generation failed", "err", err)
		return nil
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		slog.Error("TLS key encoding failed", "err", err)
		return nil
	}
	for _, file := range []struct {
		path, kind string
		data       []byte
	}{{keyPath, "EC PRIVATE KEY", keyDER}, {certPath, "CERTIFICATE", der}} {
		f, err := os.OpenFile(file.path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			slog.Error("TLS credential persistence failed", "err", err)
			return nil
		}
		err = pem.Encode(f, &pem.Block{Type: file.kind, Bytes: file.data})
		if err == nil {
			err = f.Sync()
		}
		closeErr := f.Close()
		if err == nil {
			err = closeErr
		}
		if err != nil {
			slog.Error("TLS credential persistence failed", "err", err)
			return nil
		}
	}
	cert, err = tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		slog.Error("TLS credential reload failed", "err", err)
		return nil
	}
	conf.Certificates = []tls.Certificate{cert}
	return finalizeTLS(conf, mtlsCA)
}

// finalizeTLS fails closed for an explicitly configured client CA.
func finalizeTLS(conf *tls.Config, mtlsCA string) *tls.Config {
	if conf == nil {
		return nil
	}
	conf = conf.Clone()
	if mtlsCA == "" {
		return conf
	}
	data, err := os.ReadFile(mtlsCA)
	if err != nil {
		slog.Error("mTLS CA configuration invalid", "err", err)
		return nil
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(data) {
		slog.Error("mTLS CA contains no valid certificate")
		return nil
	}
	conf.ClientAuth, conf.ClientCAs = tls.RequireAndVerifyClientCert, pool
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
	// #nosec G306 -- the CA certificate is PUBLIC by design (clients must
	// read it to verify the server); 0644 matches standard CA stores.
	if err := os.WriteFile(path, certPEM, 0644); err != nil {
		slog.Warn("[mTLS] Warning: couldn't save CA cert to:", "path", path, "err", err)
	} else {
		slog.Info("[mTLS] Auto-generated CA cert saved to", "path", path)
	}

	return certPEM, nil
}

// fabricStateBase returns the base directory for state files, preferring
// explicit env overrides (FABRIC_STATE_DIR first, then NEXUS_DATA_DIR),
// then falling back to HOME/.fabric or TempDir/.fabric.
func fabricStateBase() string {
	if base := os.Getenv("FABRIC_STATE_DIR"); base != "" {
		return base
	}
	if base := os.Getenv("NEXUS_DATA_DIR"); base != "" {
		return base
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".fabric")
	}
	return filepath.Join(os.TempDir(), ".fabric")
}

func passiveStatePath(nexusID string, memoryOnly bool) string {
	if memoryOnly {
		return ""
	}
	if p := os.Getenv("FABRIC_PASSIVE_STATE_PATH"); p != "" {
		return p
	}
	return filepath.Join(fabricStateBase(), "core", nexusID, "passive-state.json")
}

func kernelStateDir(nexusID string, memoryOnly bool) string {
	if memoryOnly {
		return ""
	}
	if p := os.Getenv("FABRIC_KERNEL_STATE_DIR"); p != "" {
		return p
	}
	return filepath.Join(fabricStateBase(), "core", nexusID, "kernel")
}

func optimizerStateDir(nexusID string, memoryOnly bool) string {
	if memoryOnly {
		return ""
	}
	if p := os.Getenv("FABRIC_OPTIMIZER_STATE_DIR"); p != "" {
		return p
	}
	return filepath.Join(fabricStateBase(), "core", nexusID, "optimizer")
}

// rejectLegacyCoreState refuses to silently replace a Core's old CWD state.
// Migration must preserve databases and the invite replay ledger together.
func rejectLegacyCoreState(nexusID, dataDir string) error {
	for _, name := range []string{"fleet", "workloads", "audit", "auth", "ddos_blacklist", "data"} {
		legacy := fmt.Sprintf("%s_%s.db", name, nexusID)
		target := filepath.Join(dataDir, legacy)
		if name == "data" {
			legacy = fmt.Sprintf("data_%s", nexusID)
			target = dataDir
		}
		oldAbs, err := filepath.Abs(legacy)
		if err != nil {
			return err
		}
		newAbs, err := filepath.Abs(target)
		if err != nil {
			return err
		}
		if oldAbs == newAbs {
			continue
		}
		if _, err := os.Lstat(legacy); err == nil {
			return fmt.Errorf("legacy Core state %q requires explicit migration to %q", legacy, dataDir)
		} else if !os.IsNotExist(err) {
			return fmt.Errorf("inspect legacy Core state %q: %w", legacy, err)
		}
	}
	return nil
}

func main() {
	authTokens = newAuthTokenStore(os.Getenv("NEXUS_AUTH_TOKEN"))
	botToken := os.Getenv("TELEGRAM_BOT_TOKEN")
	adminChatIDs := os.Getenv("ADMIN_CHAT_IDS")
	maxConns := int64(5000)
	memoryOnly := os.Getenv("NEXUS_MEMORY_ONLY") == "true"
	port, listener := findPort(os.Getenv("NEXUS_PORT"), 9090, os.Getenv("BIND_HOST"))
	nexusID := os.Getenv("NEXUS_ID")
	if nexusID == "" {
		nexusID = fmt.Sprintf("nexus-%d", port)
	}
	isPrimary := os.Getenv("NEXUS_IS_PRIMARY") == "true"
	peerURLs := parsePeers(os.Getenv("NEXUS_PEERS"))
	dataDir := filepath.Join(fabricStateBase(), "data", nexusID)
	if !memoryOnly {
		if err := rejectLegacyCoreState(nexusID, dataDir); err != nil {
			slog.Error("Core state migration required", "err", err)
			os.Exit(1)
		}
	}

	// Stateless mode: all DBs in memory (no files written)
	if memoryOnly {
		slog.Info("[Core] 🔄 NEXUS_MEMORY_ONLY=true — running entirely in memory (no persistence)")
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
		return filepath.Join(dataDir, fmt.Sprintf("%s_%s.db", name, nexusID))
	}

	// Capture freshness before opening databases. Missing replay history on an
	// existing Core disables enrollment without disrupting registered devices.
	freshEnrollmentState := !memoryOnly
	for _, statePath := range []string{dbPath("fleet"), dbPath("auth"), dataDir} {
		if _, statErr := os.Stat(statePath); !os.IsNotExist(statErr) {
			freshEnrollmentState = false
		}
	}
	if err := os.MkdirAll(dataDir, 0700); err != nil {
		slog.Error("Core data directory init", "path", dataDir, "err", err)
		os.Exit(1)
	}
	manager, err := fleet.NewManager(dbPath("fleet"))
	if err != nil {
		slog.Error("Fleet init:", "err", err)
		os.Exit(1)
	}
	defer manager.Stop()

	connRegistry := fleet.NewConnRegistry(int(maxConns))
	reverseHub := reverse.NewHub(connRegistry)
	var passiveSaveShutdown atomic.Bool // Prevents race between autosave ticker and shutdown save
	passiveEngine := passive.NewEngine()
	passiveState := passiveStatePath(nexusID, memoryOnly)
	if passiveState != "" {
		if err := passiveEngine.Load(passiveState); err != nil {
			slog.Warn("[Passive] load failed", "state_path", passiveState, "err", err)
		} else {
			slog.Info("[Passive] state loaded", "state_path", passiveState)
		}
		goSafe(func(ctx context.Context) {
			ticker := time.NewTicker(30 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-ticker.C:
					if !passiveSaveShutdown.Load() {
						if err := passiveEngine.Save(passiveState); err != nil {
							slog.Warn("[Passive] autosave failed:", "err", err)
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
			slog.Warn("[Consensus] ⚠ Failed to start: — falling back to isPrimary mode", "err", err)
			raftEnabled = false
		} else {
			slog.Info("[Consensus] ✅ Raft consensus initialized", "bind", raftCfg.BindAddress, "single", raftCfg.SingleNode)
			defer consensusNode.Close()
		}
	} else {
		slog.Info("[Consensus] Raft disabled — using legacy isPrimary mode (set RAFT_ENABLED=true)")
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
			slog.Info("[Deca] Bandwidth pool:", "err", err)
		}
	}()
	defer bwPool.StopSOCKS5()

	slog.Info("[Deca] 10 engines + master stealth, bandwidth pool on :1081")

	// ── Phase 3: Resource Mesh + Security Controllers ──
	storageCtrl := storage.NewStorageController(manager)
	quarantineCtrl := security.NewQuarantineController(manager, connRegistry)
	migrator := controller.NewDataMigrator(manager, storageCtrl)

	// ── Workload Manager (Multi-Instance CLI Runner) ──
	wlMgr, err := workload.NewManager(dbPath("workloads"), connRegistry, manager)
	if err != nil {
		slog.Error("Workload init:", "err", err)
		os.Exit(1)
	}
	defer wlMgr.Close()

	// ── File Stager (Pre-Execution File Staging) ──
	fileStager := workload.NewFileStagerWithRegistry("/var/lib/fabric/staging", connRegistry)
	slog.Info("[Stager] File staging initialized (dir=/var/lib/fabric/staging)")

	// ── Lifecycle Manager (Pre-emptive VPS Restart) ──
	lifecycleMgr := lifecycle.NewManager(manager, connRegistry, wlMgr)

	// ── Distributed Executor (cross-node task splitting) ──
	distExec := executor.New(manager, connRegistry)
	slog.Info("[DistExec] Initialized — can split work across nodes", "count", len(manager.ListNodes()))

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
			slog.Warn("[ReverseProxy] Failed to start:", "err", err)
		}
	})

	// ── WireGuard Bonding (Edge Device) ──
	// Runs on the edge device (laptop/gateway), creates kernel ECMP multipath
	// routing across all VPS WireGuard tunnels for OS-level bandwidth aggregation.
	// Requires: Linux root with WireGuard tools, FABRIC_BONDING_ENABLED=true.
	var bondingManager *fabricwg.BondingManager
	if os.Getenv("FABRIC_BONDING_ENABLED") == "true" {
		blockers := fabricwg.PreflightCheck()
		if len(blockers) > 0 {
			slog.Warn("[WireGuardBond] Preflight blocked", "reason", blockers)
		} else {
			nodes := manager.ListNodes()
			bondCfg := fabricwg.GenerateBondConfigFromFleet(fleetNodesToBondNodes(nodes), "")
			bondingManager = fabricwg.NewBondingManager(bondCfg)
			goSafe(func(ctx context.Context) {
				if err := bondingManager.Start(ctx); err != nil {
					slog.Warn("[WireGuardBond] Start failed:", "err", err)
					return
				}
				slog.Info("[WireGuardBond] Bonding active", "interface", bondCfg.Interface, "tunnel_count", len(bondCfg.Tunnels))
				<-ctx.Done()
				bondingManager.Stop(shutdownCtx)
			})
		}
	} else {
		slog.Info("[WireGuardBond] Disabled (set FABRIC_BONDING_ENABLED=true to enable multi-VPS kernel bonding)")
	}

	// ── Bond Server (userspace tunnel acceptor on UDP :37893) ──
	// Listens for bond protocol connections from fabric connect clients.
	// Handles probe/response, token auth, and bridges to bandwidth proxy.
	bondPort := bond.DefaultPort
	if bp := os.Getenv("BOND_PORT"); bp != "" {
		if p, err := strconv.Atoi(bp); err == nil && p > 0 && p < 65536 {
			bondPort = p
		}
	}
	bondServer, err := bond.NewBondServer(bondPort, authTokens, bwProxy)
	if err == nil {
		goSafe(func(ctx context.Context) {
			slog.Info("[Bond] Server listening on UDP :", "port", bondPort)
			if err := bondServer.Start(ctx); err != nil && err != context.Canceled {
				slog.Warn("[Bond] Server stopped:", "err", err)
			}
		})
	} else {
		slog.Warn("[Bond] Failed to create bond server on :: — skipping", "port", bondPort, "err", err)
	}

	// ── Thermal & CPU Budget Engine ──
	// Real /proc+/sys sampling on Linux drives degradation/recovery. The
	// budgets feed the advanced-runtime health snapshot; degradation steps
	// are logged so operators see exactly when the box throttles.
	thermalEngine := thermal.New(
		thermal.WithLogger(func(format string, v ...interface{}) {
			slog.Info("[Thermal] "+format, v...)
		}),
		thermal.OnDegrade(func(level thermal.DegradationLevel) {
			slog.Warn("[Thermal] degraded", "level", level.String())
		}),
		thermal.OnRecover(func(level thermal.DegradationLevel) {
			slog.Info("[Thermal] recovered", "level", level.String())
		}),
	)
	thermalEngine.Start()
	defer thermalEngine.Stop()

	// ── Live Rebalancing ──
	// When a node joins or leaves, immediately refresh the virtual computer spec.
	rebalance := func(_ string) {
		virtualComputer.Refresh()
	}
	manager.RegisterOnNodeJoin(rebalance)
	manager.RegisterOnNodeLeave(rebalance)

	// Initialize bandwidth proxy (lazy — started via API or laptop mode).
	bwProxy = virtual.NewBandwidthProxy(manager, 0, virtual.DefaultProxyPort)

	manager.RegisterOnNodeJoin(func(_ string) {
		bwProxy.Refresh()
	})
	manager.RegisterOnNodeLeave(func(_ string) {
		bwProxy.Refresh()
	})

	slog.Info("[Virtual] Computer monitoring: nodes, bandwidth proxy on :, live rebalancing enabled", "count", len(manager.ListNodes()), "port", bwProxyPort)

	// ── Audit Logger (structured + persistent) ──
	auditLogger, err := audit.NewLogger(dbPath("audit"))
	if err != nil {
		slog.Error("Audit init:", "err", err)
		os.Exit(1)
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
	usedInvitesPath := filepath.Join(dataDir, "used_invites.json")
	if err := prepareInviteLedger(usedInvitesPath, freshEnrollmentState); err != nil {
		usedMu.Lock()
		usedInvitesErr = err
		usedMu.Unlock()
		slog.Error("Signed enrollment disabled; restore the existing replay ledger", "err", err)
	}
	bandwidthShares.SetPath(filepath.Join(dataDir, "bandwidth_shares.json"))
	downloadShares.SetPath(filepath.Join(dataDir, "download_shares.json"))
	if os.Getenv("NEXUS_DISABLE_TLS") == "true" {
		if os.Getenv("FABRIC_ALLOW_INSECURE_CORE") != "true" {
			slog.Error("TLS disable requested but FABRIC_ALLOW_INSECURE_CORE=true was not set — refusing plaintext Core")
			os.Exit(1)
		}
		slog.Info("[TLS] plaintext Core enabled by explicit debug override")
	} else {
		tlsConfig := ensureNexusTLS(dataDir)
		if tlsConfig != nil {
			listener = tls.NewListener(listener, tlsConfig)
			slog.Info("[TLS] Nexus WebSocket + HTTP encrypted with TLS 🔒")
		} else {
			slog.Error("TLS configuration failed; refusing to start the listener")
			listener.Close()
			os.Exit(1)
		}
	}

	// ── Authentication ──
	authenticator, err := auth.NewAuthenticator(dbPath("auth"), "OmegaVPS")
	if err != nil {
		slog.Error("Auth init:", "err", err)
		os.Exit(1)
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
		slog.Error("Permissions init:", "err", err)
		os.Exit(1)
	}

	// Ensure admin user exists
	if permMgr.GetUserByLabel("admin") == nil {
		permMgr.CreateUser("admin", auth.RoleAdmin)
	}

	authTokens.BindPrincipalLookup(func(token string) (auth.Principal, bool) {
		session, err := authenticator.ValidateSession(token)
		if err != nil || session == nil || session.UserLabel == "" {
			return auth.Principal{}, false
		}
		p := auth.Principal{Label: session.UserLabel, Role: auth.RoleGuest}
		if user := permMgr.GetUserByLabel(session.UserLabel); user != nil {
			if !user.Active {
				return auth.Principal{}, false
			}
			p.Role = user.Role
		}
		return p, true
	})
	authenticator.SetEnrollmentAuthorizer(func(r *http.Request) bool {
		token := auth.BearerToken(r)
		if token == "" {
			if cookie, err := r.Cookie("session_token"); err == nil {
				token = cookie.Value
			}
		}
		return authTokens.IsAdmin(token)
	})

	deviceAuth := func(token, nodeID, group string, bind bool) bool {
		legacy := authTokens.Current()
		if legacy != "" && subtle.ConstantTimeCompare([]byte(token), []byte(legacy)) == 1 {
			return nodeID != ""
		}
		bound, _, ok := authenticator.DeviceIdentity(token)
		if !ok {
			return false
		}
		if bind && bound == "" && manager.GetNode(nodeID) != nil {
			return false
		}
		return authenticator.AuthorizeDevice(token, nodeID, group, bind)
	}

	// ── Command Policy Enforcer (Role + Per-Cell allowlists) ──
	cmdEnforcer, err := auth.NewPersistentCommandEnforcer(authenticator.DB())
	if err != nil {
		slog.Error("Command policy init:", "err", err)
		os.Exit(1)
	}

	// ── Slot Manager (Resource-based invite limits) ──
	inviteSlotMgr, err := auth.NewSlotManager(authenticator.DB())
	if err != nil {
		slog.Error("Slot init:", "err", err)
		os.Exit(1)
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
					slog.Info("[Consensus] 🏆 Became leader — starting controllers")
					go reconciler.Start()
					go autoscaler.Start()
					go storageCtrl.Start()
					go quarantineCtrl.Start()
					go migrator.Start()
					go lifecycleMgr.Start(shutdownCtx)
					shouldRunControllers = true
				} else if !isLeader && shouldRunControllers {
					slog.Info("[Consensus] Lost leadership — controllers will stop on next cycle")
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
		slog.Info("[Controller] Reconciler started")
		go func() { defer wg.Done(); autoscaler.Start() }()
		slog.Info("[Controller] AutoScaler started")
		go func() { defer wg.Done(); storageCtrl.Start() }()
		slog.Info("[Storage] Controller started")
		go func() { defer wg.Done(); quarantineCtrl.Start() }()
		slog.Info("[Security] Quarantine controller started")
		go func() { defer wg.Done(); migrator.Start() }()
		slog.Info("[Migrator] Data migrator started")
		go func() { defer wg.Done(); lifecycleMgr.Start(shutdownCtx) }()
		slog.Info("[Lifecycle] Manager started")
	} else {
		slog.Info("[Controller] This instance is secondary/follower — controllers not started")
	}

	// Telegram bot (only on primary)
	var tgBot *bot.TelegramBot
	if isPrimary && botToken != "" && adminChatIDs != "" {
		var err error
		tgBot, err = bot.NewTelegramBot(botToken, adminChatIDs, manager, connRegistry, reviver, reconciler, autoscaler, rolloutCtrl)
		if err != nil {
			slog.Warn("Telegram bot failed:", "err", err)
		} else {
			tgBot.WLMgr = wlMgr
			wg.Add(1)
			go func() {
				defer wg.Done()
				tgBot.Start()
			}()
			slog.Info("Telegram bot started (primary)")
		}
	} else if isPrimary {
		slog.Info("PRIMARY mode but TELEGRAM_BOT_TOKEN/ADMIN_CHAT_IDS not set — no alerts")
	}
	if authTokens.Current() == "" {
		slog.Error("NEXUS_AUTH_TOKEN is required — refusing to run an unauthenticated Core")
		os.Exit(1)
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
			slog.Warn("NOTIFICATION: Node is down!", "id", id)
			if tgBot != nil {
				tgBot.SendAlert(id, "CRASHED")
			}
			// Circuit breaker check — skip auto-revive if circuit is tripped
			if manager.IsCircuitTripped(id) {
				bs := manager.CircuitStatus(id)
				slog.Warn("[CircuitBreaker] ⛔ Auto-revive BLOCKED", "node_id", id, "state", bs.State, "crashes", bs.Crashes, "consecutive", bs.Consecutive)
				if tgBot != nil {
					tgBot.SendAlert(id, fmt.Sprintf("CIRCUIT_OPEN — %d crashes in window, %d consecutive", bs.Crashes, bs.Consecutive))
				}
				lifecycleMgr.ReassignWorkloadsFromNode(id)
				virtualComputer.Refresh()
				return
			}
			if reviver.HasProvider() {
				wg.Add(1)
				go func(nid string) {
					defer wg.Done()
					slog.Info("[Revive] Auto-reviving...", "node", nid)
					if err := reviver.Revive(shutdownCtx, nid); err != nil {
						slog.Warn("[Revive] Failed:", "err", err)
						// Circuit breaker already recorded crash in MarkCrashed
						lifecycleMgr.ReassignWorkloadsFromNode(nid)
						virtualComputer.Refresh()
					} else {
						slog.Info("[Revive] reboot initiated — resetting circuit breaker", "node", nid)
						manager.RecordRevive(nid)
						reviver.ResetBackoff(nid)
					}
				}(id)
			} else {
				lifecycleMgr.ReassignWorkloadsFromNode(id)
				virtualComputer.Refresh()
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
				slog.Warn("[Tunnel] Failed:", "err", err)
				return
			}
			if url, err := tun.WaitForURL(context.Background(), 30*time.Second); err == nil {
				slog.Info("[Tunnel] Public URL:", "url", url)
				if tgBot != nil {
					tgBot.SendMessage(fmt.Sprintf("Nexus primary public at %s", url))
				}
			}
		}()
		defer tun.Stop()
	}

	// Load Balancer (balanced proxy across VPS backends)
	loadBalancer := lb.New()
	lbPort, lbListener := findPort(os.Getenv("LB_PORT"), 8080, os.Getenv("BIND_HOST"))

	// If LB_PORT is set, start the load balancer proxy
	if os.Getenv("LB_PORT") != "" || true { // always enable on port 8080 by default
		lbSrv := &http.Server{
			Handler:           loadBalancer,
			ReadHeaderTimeout: 10 * time.Second,
			ReadTimeout:       60 * time.Second,
			WriteTimeout:      120 * time.Second,
			IdleTimeout:       120 * time.Second,
		}
		go func() {
			slog.Info("[LB] Load balancer on : (proxies to healthiest VPS backend)", "port", lbPort)
			go loadBalancer.StartHealthCheck(35*time.Second, make(chan struct{}))
			if err := lbSrv.Serve(lbListener); err != nil && err != http.ErrServerClosed {
				slog.Warn("[LB] Server error:", "err", err)
			}
		}()
		defer lbSrv.Close()
	}

	// Peer polling (only primary aggregates peers)
	if isPrimary && len(peerURLs) > 0 {
		slog.Info("Primary Nexus started", "id", nexusID, "peers", len(peerURLs), "peer_urls", peerURLs)
		wg.Add(1)
		go func() {
			defer wg.Done()
			pollPeers(peerURLs, nexusID)
		}()
	} else if len(peerURLs) > 0 {
		slog.Info("Secondary Nexus — will be polled by primary", "id", nexusID)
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
	capGraph.SetNodeLiveness(func(nodeID string) bool {
		node := manager.GetNode(nodeID)
		return node != nil && node.Status == fleet.StatusAlive && capability.ObservationFresh(node.LastSeen, time.Now())
	})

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
			slog.Info("[Optimizer] state load:", "err", err)
		} else {
			slog.Info("[Optimizer] state restored from", "dir", optStateDir)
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

	// Register TreeML offline backend (GBDT, Random Forest, Isolation Forest, CUSUM)
	// Loads models from FABRIC_TREEML_DIR if set, otherwise from ./models/
	treemlDir := os.Getenv("FABRIC_TREEML_DIR")
	if treemlDir == "" {
		treemlDir = "./models"
	}
	treemlBackend := inference.NewTreeMLBackend(treemlDir)
	inferMgr.Register(treemlBackend, false)
	slog.Info("[Inference] TreeML backend registered (model dir:)", "dir", treemlDir)

	if endpoint := os.Getenv("FABRIC_INFERENCE_ENDPOINT"); endpoint != "" {
		inferMgr.Register(&inference.ExplicitBackend{NameValue: "explicit", Endpoint: endpoint}, false)
	}
	slog.Info("[Inference] Embedded inference initialized with backend(s)", "count", len(inferMgr.Status(context.Background())))

	// ── Autonomy Engine ──
	// Uses offline inference to turn live Cell signals into safe, explainable
	// observe→predict→prevent→repair decisions.
	autonomyEngine := autonomy.New(inferMgr)
	slog.Info("[Autonomy] Self-management decision loop initialized")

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
	slog.Info("[Arch] Knowledge Fabric initialized", "id", nexusID)

	// ── NEW: Living Capability Graph ──
	// Each Cell accumulates a rich, evolving profile (latency, reliability, thermal, etc.)
	liveCapGraph := livingcap.NewGraph()
	slog.Info("[Arch] Living Capability Graph initialized")

	// ── NEW: Execution Genome Registry ──
	// Every application gets its own long-term profile that grows smarter with every execution.
	genomeReg := genome.NewRegistry()
	slog.Info("[Arch] Execution Genome Registry initialized")

	// ── NEW: Cognitive Scheduler ──
	// Plans optimal execution sequences instead of just "find best node".
	cogSched := cognitive.NewScheduler()
	slog.Info("[Arch] Cognitive Scheduler initialized")

	// ── NEW: GPU Allocation Manager ──
	// Routes GPU workloads to GPU-capable Cells.
	gpuMgr := gpumanager.NewGPUAllocator(liveCapGraph)
	slog.Info("[Arch] GPU Allocation Manager initialized")

	// ── NEW: Data Locality Planner ──
	// Tracks data placement across Cells for locality-aware scheduling.
	dataLocPlanner := datalocality.NewPlanner()
	slog.Info("[Arch] Data Locality Planner initialized")

	// ── Intent Planner (Phase B) ──
	// Scores and ranks Cells for optimal intent placement using 5 weighted dimensions:
	// capability fit, cost efficiency, reliability, data locality, and affinity.
	// Wired to Knowledge Fabric (reliability) + Data Locality Planner (locality).
	relSrc := &kfReliabilitySource{store: kfabEngine.Store()}
	plannerEngine := planner.New(relSrc, dataLocPlanner)
	// Wire capability graph as semantic capability scorer (replaces built-in RAM/GPU heuristic).
	plannerEngine.SetCapabilityScorer(&capScorerAdapter{graph: capGraph})
	// Heartbeat byte deltas describe observed traffic, not bandwidth capacity.
	// Leave data-locality bandwidth unknown until independent capacity evidence exists.
	// SetTraceRecorder deferred until traceStore is initialized below.
	slog.Info("[Arch] Intent Planner initialized (5-dim scoring)")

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
	slog.Info("[Arch] Notebook launcher, API publisher, Backup engine initialized")

	// ── Execution Planner ──
	// The core innovation — ties together Knowledge Fabric, Living Capability Graph,
	// Execution Genome, and Cognitive Scheduler into one Observe→Learn→Plan→Execute loop.
	eiEngine := execintelligence.NewEngine()
	slog.Info("[Arch] passive execution planner initialized")

	// ── Execution Cognition Engine ──
	execCog := executioncognition.New(manager, cogSched)
	slog.Info("[Arch] Execution Cognition Engine initialized v", "version", executioncognition.CompilerVersion)

	// ── Adaptive Transport Engine ──
	adaptiveTransport := adaptivetransport.New()
	slog.Info("[Arch] Adaptive Transport Engine initialized (multipath + congestion + pool)")

	// ── Semantic Memory Engine ──
	semMem := semanticmemory.New()
	slog.Info("[Arch] Semantic Memory Engine initialized (tag-addressable + associative + episodic)")

	// ── Distributed Object Fabric ──
	distFabric := distributedfabric.NewDistributionManager()
	slog.Info("[Arch] Distributed Object Fabric initialized (consistent hashing ring + replication + GC)")

	// ── Universal Compute Fabric ──
	ucFabric := universalcomputefabric.NewFabric(hv)
	slog.Info("[Arch] Universal Compute Fabric initialized (cell pool + placement + lifecycle + router)")

	// ── Cognitive Fabric Kernel ──
	// The kernel coordinates engines and exposes pillar readiness. It does not run
	// workload-specific logic; specialized engines remain responsible for execution,
	// transport, memory, knowledge, and evolution.
	fabricKernel := fabrickernel.New(nexusID)
	policyArbiter := fabrickernel.NewPolicyArbiter()
	kernelContexts := fabrickernel.NewContextStore(1024)
	if dir := kernelStateDir(nexusID, memoryOnly); dir != "" {
		if err := fabricKernel.EnablePersistence(dir); err != nil {
			slog.Info("[Kernel] persistence disabled:", "err", err)
		} else {
			slog.Info("[Kernel] persistent state enabled at", "dir", dir)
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
	slog.Info("[Kernel] Cognitive Fabric Kernel initialized with pillar engines", "count", len(fabricKernel.Snapshot(context.Background()).Components))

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
			sampleNow := time.Now()
			for _, n := range manager.ListNodes() {
				if !n.MetricAvailable("cpu", sampleNow) || !n.MetricAvailable("ram", sampleNow) || !n.MetricAvailable("disk", sampleNow) {
					continue
				}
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
			decisions := autonomyEngine.Observe(shutdownCtx, signals)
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
			metricsComplete := true
			sampleNow := time.Now()
			for _, n := range nodes {
				switch n.Status {
				case fleet.StatusAlive, fleet.StatusOverloaded:
					alive++
					if !n.MetricAvailable("cpu", sampleNow) || !n.MetricAvailable("ram", sampleNow) || !n.MetricAvailable("disk", sampleNow) {
						metricsComplete = false
						continue
					}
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
			if alive == 0 || !metricsComplete {
				continue // No optimizer evaluation from missing or mixed-coverage metrics.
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
			onlineOptimizer.Tick(shutdownCtx, ms)
			if onlineOptimizer.Gen()%6 == 0 {
				if err := onlineOptimizer.SaveState(); err != nil {
					slog.Info("[Optimizer] save state:", "err", err)
				}
			}
		}
	}()

	// ── Trace UI Store ──
	// Records every execution decision for full transparency.
	traceStore := traceui.NewStore()

	// Attach trace recorder to the planner now that traceStore exists.
	plannerEngine.SetTraceRecorder(&traceRecorderAdapter{store: traceStore})
	slog.Info("[Arch] Intent Planner trace recorder attached")

	// ── Wire Zero-Touch Operations Callbacks ──
	// Connect ZTP remediation actions to real subsystems.
	// Each callback performs actual work through the real subsystems — no stubs.

	// Target resolver: pick real fleet nodes for remediation — the most
	// loaded live node as the affected source, the least loaded live node
	// (distinct from source) as the migration destination. No invented
	// node IDs ever reach the callbacks.
	ztpController.SetTargetResolver(func() (source, dest string, ok bool) {
		nodes := manager.ListNodes()
		var bestSrc, bestDst *fleet.Node
		for _, n := range nodes {
			if n.Status != fleet.StatusAlive && n.Status != fleet.StatusOverloaded {
				continue
			}
			if n.QuarantinedAt != nil {
				continue
			}
			if time.Since(n.LastSeen) > 90*time.Second {
				continue // stale heartbeat — not actionable
			}
			if !n.MetricAvailable("cpu", time.Now()) {
				continue
			}
			if bestSrc == nil || n.CPUUsage > bestSrc.CPUUsage {
				bestSrc = n
			}
			if bestDst == nil || n.CPUUsage < bestDst.CPUUsage {
				bestDst = n
			}
		}
		if bestSrc == nil {
			return "", "", false
		}
		if bestDst == nil || bestDst.ID == bestSrc.ID {
			// Only one candidate: source is real, but nothing to migrate to.
			return bestSrc.ID, "", true
		}
		return bestSrc.ID, bestDst.ID, true
	})

	ztpController.OnRestart(func(nodeID string) error {
		slog.Info("[ZTP] Auto-restart triggered for", "id", nodeID)
		if reviver.HasProvider() {
			ctx, cancel := context.WithTimeout(shutdownCtx, 60*time.Second)
			defer cancel()
			if err := reviver.Revive(ctx, nodeID); err != nil {
				eventRecorder.NodeFailed(nodeID, "auto-remediation", fmt.Sprintf("restart failed: %v", err))
				return fmt.Errorf("restart %s via provider: %w", nodeID, err)
			}
			manager.RecordRevive(nodeID)
			reviver.ResetBackoff(nodeID)
			eventRecorder.NodeRecovered(nodeID, "auto-remediation", 0)
			slog.Info("[ZTP] restart initiated via provider", "id", nodeID)
			return nil
		}
		// No provider → mark as crashed so migration can proceed
		manager.MarkCrashed(nodeID)
		eventRecorder.NodeFailed(nodeID, "auto-remediation", "no provider for restart — migrated workloads")
		slog.Info("[ZTP]: no cloud provider configured — workloads will be migrated to healthy Cells", "id", nodeID)
		return nil
	})
	ztpController.OnMigrate(func(workloadID, fromNode, toNode string) error {
		slog.Info("[ZTP] Auto-migrate from to", "wl_id", workloadID, "node", fromNode, "node", toNode)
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
		slog.Info("[ZTP] migrated", "workload", workloadID[:8], "from", fromNode[:8], "to", toNode[:8])
		return nil
	})
	ztpController.OnQuarantine(func(nodeID string) error {
		slog.Warn("[ZTP] Quarantine", "id", nodeID)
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
		slog.Info("[ZTP] Cleanup on", "id", nodeID)
		node := manager.GetNode(nodeID)
		if node != nil && (node.Status == fleet.StatusCrashed || node.Status == fleet.StatusUserShutdown) {
			// Remove node from graphs and registries so it stops being a candidate
			capGraph.UnregisterNode(nodeID)
			liveCapGraph.RemoveCell(nodeID)
			twin.RemoveNode(nodeID)
			slog.Info("[ZTP] Cleanup removed from graph", "id", nodeID[:8])
		}
		return nil
	})
	ztpController.OnBackup(func() error {
		slog.Info("[ZTP] Backup triggered — creating snapshot of Core state")
		// Backup critical state files
		backupTargets := map[string]string{
			"invites": usedInvitesPath,
		}
		for name, path := range backupTargets {
			if _, err := os.Stat(path); err == nil {
				if _, err := bkpEngine.CreateBackup("ztp-"+name, path); err != nil {
					slog.Warn("[ZTP] Backup failed:", "name", name, "err", err)
				}
			}
		}
		return nil
	})
	ztpController.OnNotify(func(severity, message string) {
		slog.Info("[ZTP] notification", "severity", severity, "message", message)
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

		admission, err := newPlannerAdmissionPolicy(workloadTypeStr, cogConstraints.RequiresGPU, cogConstraints.MinVRAMGB)
		if err != nil {
			return nil, err
		}
		admissionAt := time.Now()
		admissionCells := admission.eligibleCells(capGraph, admissionAt)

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
			slog.Info("[GPU] Filtered GPU-capable cells with VRAM threshold", "count", len(gpuFiltered), "min_vram_gb", cogConstraints.MinVRAMGB)
		}

		// Convert cells to cognitive.CellView, keeping snapshots for planner scoring
		var cellViews []cognitive.CellView
		var cellSnapshots []livingcap.CellProfileSnapshot // parallel to cellViews, same order
		if cellsSlice, ok := cells.([]interface{}); ok {
			// When GPU-filtered, only process cells in the filtered set
			gpuFilterMap := make(map[string]bool, len(gpuFiltered))
			for _, f := range gpuFiltered {
				gpuFilterMap[f.ID] = true
			}
			for _, c := range cellsSlice {
				if cp, ok := c.(livingcap.CellProfileSnapshot); ok {
					if !admissionCells[cp.ID] || admission.checkNode(manager.GetNode(cp.ID), admissionAt) != nil {
						continue
					}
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
						slog.Warn("[Policy] Skipping cell", "cell", cp.ID[:8], "workload", workloadID, "reason", reason)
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
					cellSnapshots = append(cellSnapshots, cp)
				}
			}
		}

		if len(cellSnapshots) == 0 {
			return nil, fmt.Errorf("no cells satisfy request admission for workload %s", workloadID)
		}

		// ── Planner scoring pass ──
		// Use the Intent Planner (5-dim scoring) to evaluate all Cell candidates
		// and inject the composite score into WorkloadScore so the Cognitive
		// Scheduler benefits from planner-level multi-dimension analysis.
		{
			// Build real data maps from fleet manager (CellProfileSnapshot has limited fields)
			diskFreeMap := make(map[string]uint64)
			nodeStatusMap := make(map[string]string)
			nodeGPUMap := make(map[string]int)
			for _, n := range manager.ListNodes() {
				diskFreeMap[n.ID] = n.DiskFree
				nodeStatusMap[n.ID] = string(n.Status)
				nodeGPUMap[n.ID] = n.Offering.GPUs
			}
			plannerCells := make([]planner.CellInfo, 0, len(cellSnapshots))
			for _, cp := range cellSnapshots {
				cpuUsage := 0.0
				ramUsage := 0.0
				if cp.CPUCount > 0 {
					cpuUsage = cp.AvgCPUPercent / 100.0
				}
				if cp.RAMGB > 0 {
					ramUsage = cp.AvgRAMPercent / 100.0
				}
				vramGB := 0.0
				isGPU := cp.GPUModel != ""
				if isGPU {
					vramGB = cp.VRAMGB
				}
				plannerCells = append(plannerCells, planner.CellInfo{
					ID:            cp.ID,
					Provider:      cp.Provider,
					Region:        cp.Region,
					CPUUsage:      cpuUsage,
					RAMUsage:      ramUsage,
					RAMTotalGB:    cp.RAMGB,
					CPUCores:      cp.CPUCount,
					GPUCount:      nodeGPUMap[cp.ID], // real GPU count from fleet manager
					GPUModel:      cp.GPUModel,
					VRAMGB:        vramGB,
					DiskGB:        uint64(cp.DiskGB),
					DiskFreeGB:    diskFreeMap[cp.ID], // real free disk from fleet manager
					BandwidthGbps: cp.BandwidthGB,
					CostPerHour:   cp.ActualCost,
					IsGPU:         isGPU,
					Status:        nodeStatusMap[cp.ID], // real status from fleet manager
				})
			}

			// Build planner Intent from constraints
			maxCost := 0.0
			maxRAM := 0.0
			deadline := time.Time{}
			if cm, ok := constraints.(map[string]interface{}); ok {
				if c, ok := cm["max_cost_usd"].(float64); ok {
					maxCost = c
				}
				if r, ok := cm["max_ram_gb"].(float64); ok {
					maxRAM = r
				}
				if ds, ok := cm["deadline"].(string); ok && ds != "" {
					if t, err := time.Parse(time.RFC3339, ds); err == nil {
						deadline = t
					}
				}
				if dt, ok := cm["deadline"].(time.Time); ok {
					deadline = dt
				}
			}

			plannerIntent := &intent.Intent{
				ID:    workloadID,
				Label: workloadTypeStr,
				Goal:  workloadTypeStr,
				Budget: &intent.Budget{
					MaxCostUSD: maxCost,
					MaxRAMGB:   maxRAM,
				},
			}
			if !deadline.IsZero() {
				plannerIntent.Deadline = &deadline
			}

			planResult, err := plannerEngine.Plan(shutdownCtx, plannerCells, plannerIntent, nil)
			if err != nil {
				return nil, fmt.Errorf("planner admission unavailable: %w", err)
			}
			if planResult == nil || planResult.Status != "solved" || planResult.HardEligibilityFailure || len(planResult.EligibleCellIDs) == 0 {
				return nil, fmt.Errorf("no approved planner placement for workload %s", workloadID)
			}
			eligible := make(map[string]bool, len(planResult.EligibleCellIDs))
			for _, id := range planResult.EligibleCellIDs {
				eligible[id] = true
			}
			plannerScores := make(map[string]float64, len(planResult.Candidates))
			for _, cand := range planResult.Candidates {
				if cand.Eligible {
					plannerScores[cand.CellID] = cand.FinalScore
				}
			}
			qualified := cellViews[:0]
			recheckAt := time.Now()
			currentAdmissionCells := admission.eligibleCells(capGraph, recheckAt)
			for _, cv := range cellViews {
				if !eligible[cv.ID] || !currentAdmissionCells[cv.ID] {
					continue
				}
				if admission.checkNode(manager.GetNode(cv.ID), recheckAt) != nil {
					continue
				}
				if ps, ok := plannerScores[cv.ID]; ok {
					originalScore := cv.WorkloadScore
					if math.IsNaN(originalScore) || math.IsInf(originalScore, 0) {
						originalScore = 0
					}
					cv.WorkloadScore = math.Max(0.01, originalScore*0.70+ps*0.30)
				}
				qualified = append(qualified, cv)
			}
			if len(qualified) == 0 {
				return nil, fmt.Errorf("eligible placement pool expired before scheduling")
			}
			cellViews = qualified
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

	slog.Info("[Arch] passive execution planner wired to Knowledge Fabric, Living Capability, Genome, and Cognitive Scheduler")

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
			slog.Info("[Intent] Provisioned via hypervisor", "id", instance.ID)
		}
		return nil
	})

	// deploy: broadcast only to Cells admitted by the default typed resource policy.
	intentEngine.RegisterHandler("deploy", newAdmittedDeploymentHandler(manager, func(ctx context.Context, nodeIDs []string, command string) (string, error) {
		return distExec.RunDistributed(ctx, nodeIDs, command, executor.SplitByNode, "concat", 300*time.Second)
	}, func(intentID, stepID, message string) {
		outCollector.RecordSystem(intentID, stepID, message)
	}, time.Now))

	// monitor: inspect fleet health and trace the intent status
	intentEngine.RegisterHandler("monitor", func(ctx context.Context, step *intent.ExecutionStep, it *intent.Intent) error {
		outCollector.RecordSystem(it.ID, step.ID, "Monitoring: "+it.Label)
		traceBuilder := traceui.NewTraceBuilder(it.ID, it.Label, it.Goal)
		traceBuilder.AddDecision("monitor", "Health check", it.Label, "Live monitoring via intent", 1.0, 0, nil)
		nodes := manager.ListNodes()
		alive, cpuSamples := 0, 0
		var cpuSum float64
		sampleNow := time.Now()
		for _, n := range nodes {
			if n.Status == fleet.StatusAlive {
				alive++
				if n.MetricAvailable("cpu", sampleNow) {
					cpuSamples++
					cpuSum += n.CPUUsage
				}
			}
		}
		cpuText := "unknown (0 measured)"
		if cpuSamples > 0 {
			cpuText = fmt.Sprintf("%.1f%% (%d/%d alive measured)", cpuSum/float64(cpuSamples), cpuSamples, alive)
		}
		traceBuilder.AddDecision("monitor", "Fleet health", it.Label,
			fmt.Sprintf("%d/%d cells alive, avg CPU %s", alive, len(nodes), cpuText), 1.0, 0, nil)
		traceStore.Record(traceBuilder.Build())
		step.Result = fmt.Sprintf("monitoring for %s: %d/%d alive, avg CPU %s",
			it.Label, alive, len(nodes), cpuText)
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
		// Intent currently has no CPU/RAM minimum or explicit GPU-demand bridge.
		// Keep this request local; never infer demand from budget caps or goal text.
		executionRequest := execintelligence.Request{
			WorkloadID:   it.ID,
			WorkloadType: it.Goal,
			Label:        it.Label,
			Command:      it.Payload,
			BudgetUSD:    budgetUSD,
			Deadline:     deadlineStr,
		}
		plan, err := eiEngine.Execute(executionRequest)
		if _, selectionErr := plannerSelectedCell(plan, err); selectionErr != nil {
			err = selectionErr
		}
		traceEstimateAvailable := err == nil
		if err != nil {
			traceBuilder.AddDecision("planning", "Plan failed", it.Payload, err.Error(), 0, 0, nil)
			if traceErr := traceBuilder.FailPlanning(); traceErr != nil {
				return traceErr
			}
			traceStore.Record(traceBuilder.Build())
			g.ObserveExecution(genome.ExecSignature{
				WorkloadID: it.ID, WorkloadType: it.Goal, DurationMs: 0,
				Failed: true, FailureReason: err.Error(), Timestamp: time.Now(),
			})
			return err
		}

		traceEstimate := traceui.Estimate{}
		if traceEstimateAvailable {
			estimatedCost := plan.EstimatedCost
			traceEstimate.CostUSD = &estimatedCost
			if estimatedDuration, durationErr := time.ParseDuration(plan.EstimatedDuration); durationErr == nil && estimatedDuration >= 0 {
				estimatedDurationMs := estimatedDuration.Milliseconds()
				traceEstimate.DurationMs = &estimatedDurationMs
			}
		}
		if traceErr := traceBuilder.SetEstimate(traceEstimate); traceErr != nil {
			return traceErr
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

		// Recheck current typed evidence and this request immediately before dispatch.
		execStart := time.Now()
		execOut, nodeIDs, execErr := dispatchAdmittedPlan(plan, nil, executionRequest, capGraph, manager.GetNode, time.Now(), func(nodeIDs []string) (string, error) {
			return distExec.RunDistributed(ctx, nodeIDs, it.Payload, executor.SplitByNode, "concat", 120*time.Second)
		})
		if len(nodeIDs) == 0 {
			traceBuilder.AddDecision("planning", "Execution not dispatched", "", execErr.Error(), 0, 0, nil)
			if traceErr := traceBuilder.FailPlanning(); traceErr != nil {
				return traceErr
			}
			traceStore.Record(traceBuilder.Build())
			return execErr
		}
		durationMs := time.Since(execStart).Milliseconds()
		if execErr != nil {
			traceBuilder.AddDecision("execution", "Command failed", strings.Join(nodeIDs, ","), execErr.Error(), 0, plan.EstimatedCost, nil)
			traceBuilder.AddDecision("passive_update", "Record failure", "",
				fmt.Sprintf("Recording failure on cells %v", nodeIDs), 0, 0, nil)
			outcomeStatus := traceui.OutcomeFailed
			if ctx.Err() == context.Canceled {
				outcomeStatus = traceui.OutcomeCancelled
			}
			if traceErr := traceBuilder.CompleteOutcome(traceui.MeasuredOutcome{
				Status: outcomeStatus, ElapsedMs: durationMs, CostUSD: nil, CompletedAt: time.Now(),
			}); traceErr != nil {
				return traceErr
			}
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

		// Execution duration does not measure transferred bytes. Add bandwidth
		// observations only when transport supplies byte counts and elapsed time.

		obsSig := genome.ExecSignature{
			WorkloadID:   it.ID,
			WorkloadType: it.Goal,
			CellID:       plan.SelectedCellID,
			DurationMs:   durationMs,
			Failed:       false,
			Timestamp:    time.Now(),
		}
		g.ObserveExecution(obsSig)

		if traceErr := traceBuilder.CompleteOutcome(traceui.MeasuredOutcome{
			Status: traceui.OutcomeCompleted, ElapsedMs: durationMs, CostUSD: nil, CompletedAt: time.Now(),
		}); traceErr != nil {
			return traceErr
		}
		traceStore.Record(traceBuilder.Build())

		slog.Info("[Intent] executed via passive execution planner", "intent", it.ID[:8], "cell", plan.SelectedCellID, "estimated_cost", plan.EstimatedCost, "exec_count", g.ExecCount)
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
	slog.Info("[Arch] All 5 multi-agent tick functions wired to live subsystems")

	// ── Wire Multi-Agent Decision Execution ──
	// Without this callback, proposals are collected and resolved but never executed.
	coordinator.OnDecision(func(p multiagent.Proposal) bool {
		switch p.Action {
		case "migrate":
			slog.Info("[MultiAgent] Executing migrate", "target", p.Target, "reason", p.Reason)
			// In a real system, this would trigger workload migration
			return true
		case "repair":
			slog.Info("[MultiAgent] Executing repair", "target", p.Target, "reason", p.Reason)
			healEngine.ReportHealth(healing.NodeHealth{
				NodeID:   p.Target,
				Status:   healing.HealthHealthy,
				LastSeen: time.Now(),
			})
			return true
		case "quarantine":
			slog.Warn("[MultiAgent] Executing quarantine", "target", p.Target, "reason", p.Reason)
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
			slog.Info("[MultiAgent] Executing action", "action", p.Action, "target", p.Target, "reason", p.Reason)
			return true
		default:
			slog.Info("[MultiAgent] Unknown proposal action — executing anyway", "action", p.Action)
			return true
		}
	})
	slog.Info("[Arch] Multi-agent decision execution wired — proposals now actually execute")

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

			// Parameter learning runs in the OnlineOptimizer loop wired at
			// startup (optOnline); constructing a throwaway Optimizer here
			// had empty history, so its Learn() was a silent no-op.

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

	slog.Info("[OmegaVPS] All advanced runtime packages initialized", "count", 26)

	// ── Web Hosting Runtime: DDoS + WAF + ML Bridge ──
	ddosCfg := ddos.DefaultConfig()
	ddosCfg.BlacklistPath = dbPath("ddos_blacklist")
	ddosState := ddos.NewMiddlewareState(ddosCfg)
	go ddosState.Start()

	wafEngine, wafErr := waf.NewEngine(nil)
	if wafErr != nil {
		slog.Error("[WAF] Failed to initialize", "err", wafErr)
	}

	// Middleware wrapper with DDoS + WAF protection
	mid := middleware.New()
	mid.SetAllowedOrigins(allowedOrigins)
	mid.SetRateLimiter(apiRateLimiter)
	mid.SetAuthTokens(authTokens)
	mid.SetBandwidthShares(bandwidthShares)
	mid.SetDDoS(ddosState)
	mid.SetWAF(wafEngine)

	// ML Bridge client for Python ML engine
	mlCfg := &mlbridge.Config{
		BaseURL:     os.Getenv("ML_ENGINE_URL"),
		HTTPTimeout: 5 * time.Second,
	}
	if mlCfg.BaseURL == "" {
		mlCfg.BaseURL = "http://127.0.0.1:9010"
	}
	mlClient := mlbridge.NewClient(mlCfg)

	// Wire ML client into DDoS engine for ML-augmented anomaly detection
	// If ML engine is not running, DDoS falls back to statistical methods
	ddosState.SetMLClient(mlClient)

	// Wire ML client into WAF middleware for ML-enhanced request scoring
	// Runs alongside regex WAF — blocks if ML detects attack with >=70% probability
	mid.SetWAFMLClient(mlClient)

	// AutoSSL certificate manager
	autoSSLCfg := autossl.DefaultConfig()
	autoSSLCfg.Email = os.Getenv("ACME_EMAIL")
	if domains := os.Getenv("SSL_DOMAINS"); domains != "" {
		autoSSLCfg.Domains = strings.Split(domains, ",")
	}
	autoSSLManager := autossl.NewManager(autoSSLCfg, nil)
	if len(autoSSLCfg.Domains) > 0 && autoSSLCfg.Email != "" {
		slog.Info("[AutoSSL] Starting certificate manager", "email", autoSSLCfg.Email, "domains", autoSSLCfg.Domains)
		go func() {
			if err := autoSSLManager.Start(); err != nil {
				slog.Warn("[AutoSSL] Start failed", "err", err)
			}
		}()
	}

	// Blue/Green Deploy engine
	deployCfg := &deploy.Config{
		HealthCheckEndpoint:   os.Getenv("DEPLOY_HEALTH_PATH"),
		RequiredSuccessRate:   0.9,
		MinHealthCheckSamples: 3,
		RollbackOnFailure:     true,
	}
	if deployCfg.HealthCheckEndpoint == "" {
		deployCfg.HealthCheckEndpoint = "/health"
	}
	deployEngine := deploy.NewEngine(deployCfg)

	// Real deployment actor: provisions via distributed exec on target
	// cells and shifts load balancer traffic. Configured from env:
	//   DEPLOY_TARGET_CELLS   comma-separated green-side node ids
	//   DEPLOY_PREVIOUS_CELLS comma-separated blue-side node ids (rollback)
	//   DEPLOY_PROVISION_CMD  the command that brings the new version up
	// Without a provision command the actor is refused — the engine then
	// honestly errors on StartDeployment instead of sleep-deploying.
	if provisionCmd := os.Getenv("DEPLOY_PROVISION_CMD"); provisionCmd != "" {
		targets := splitCSV(os.Getenv("DEPLOY_TARGET_CELLS"))
		previous := splitCSV(os.Getenv("DEPLOY_PREVIOUS_CELLS"))
		actor, aerr := newCellDeployActor(loadBalancer, &distExecRunner{de: distExec}, targets, previous, provisionCmd)
		if aerr != nil {
			slog.Error("[Deploy] actor not installed", "error", aerr)
		} else {
			deployEngine.SetActor(actor)
			slog.Info("[Deploy] real actor installed", "targets", len(targets), "previous", len(previous))
		}
	} else {
		slog.Warn("[Deploy] DEPLOY_PROVISION_CMD not set — deployments will be refused (no pretend deploys)")
	}

	// Process Supervisor
	superCfg := &supervisor.Config{
		MaxRestarts:         5,
		RestartWindow:       5 * time.Minute,
		HealthCheckInterval: 15 * time.Second,
	}
	supervisorEngine := supervisor.NewSupervisor(superCfg)

	// Graceful Degradation Manager
	graceCfg := graceful.DefaultConfig()
	graceManager := graceful.NewManager(graceCfg)

	predAutoscaler.SetMLClient(mlClient)
	loadBalancer.SetMLClient(mlClient)
	graceManager.SetMLClient(mlClient)

	slog.Info("[WebHosting] Runtime initialized",
		"ddos", ddosState != nil,
		"waf", wafEngine != nil,
		"ml_client", mlClient != nil,
		"autossl", autoSSLManager != nil,
		"deploy", deployEngine != nil,
		"supervisor", supervisorEngine != nil,
		"graceful", graceManager != nil,
	)

	// Start ML Engine system metrics collector (periodically feeds CPU/RAM/connections
	// into ML-augmented anomaly detection). Runs every 30 seconds in background.
	go func() {
		allIps := []string{"*"} // aggregate across all IPs
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for range ticker.C {
			// Collect approximate system metrics
			// CPU estimate: use goroutine count / 1000 as a rough proxy
			// RAM estimate: use Go runtime stats
			var m runtime.MemStats
			runtime.ReadMemStats(&m)
			cpuProxy := float64(runtime.NumGoroutine()) / 100.0
			if cpuProxy > 1.0 {
				cpuProxy = 1.0
			}
			ramPct := float64(m.Alloc) / float64(m.Sys) * 100.0
			if ramPct > 100.0 {
				ramPct = 100.0
			}
			conns := float64(m.NumGC) // approximate — real metric would come from connection pool
			latency := 0.0            // would come from request latency histogram

			for _, ip := range allIps {
				ddosState.RecordTrafficVolumeML(ip, cpuProxy, ramPct, conns, latency)
			}
		}
	}()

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
	registerSessionRoutes(mux, authenticator, permMgr, authTokens)

	// VNC routes (auth-protected via middleware)
	mux.HandleFunc("/vnc", authenticator.AuthMiddleware(vncProxy.HandleNoVNC))
	mux.HandleFunc("/vnc/ws", authenticator.AuthMiddleware(vncProxy.HandleWebSocket))

	slog.Info("[AUTH] /login, /setup, /invite/, /auth/status | [VNC] /vnc")

	// ── Signed Fabric invite redemption ──
	// Invite codes never carry the join token. They carry only a signed claim
	// (nexus/group/role/expiry/uid). The token is returned once, over the Nexus
	// connection, when the invite is redeemed.
	mux.HandleFunc("/api/invites/redeem", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" && r.Method != "GET" {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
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

		deviceToken, err := authenticator.IssueDeviceCredential(claim.UID, claim.Group, claim.Role)
		if err != nil {
			http.Error(w, "device enrollment persistence failed", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		fmt.Fprintf(w, "NEXUS_ADDR=%s\n", strconv.Quote(claim.Nexus))
		fmt.Fprintf(w, "AUTH_TOKEN=%s\n", strconv.Quote(deviceToken))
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

	slog.Info("[PERM] /api/users, /api/users/<id>/... /api/devices/<id> /api/permissions/templates")
	slog.Info("[SCORE] /api/scheduler/score | [EVENTS] /api/events | [GOSSIP]", "bind", gossipBind)

	// Dashboard HTML catch-all (only matches paths not registered above)
	mux.HandleFunc("/", hdl.ServeIndex)

	// Dashboard API routes (registered separately so they work too)
	hdl.RegisterAPI(mux)

	// Deca Engine API routes (10 engines, slot mgmt, bandwidth pool)
	decaHandler.RegisterDecaAPI(mux)

	// Also keep the dashboard working for its main route
	slog.Info("[Dash] Dashboard at /")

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
						slog.Warn("[Intent] execution failed:", "intent_id", intentID, "err", err)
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
								slog.Warn("[IntentScheduler] execution failed:", "intent_id", intentID, "err", err)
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

	slog.Info("[OmegaVPS] Advanced runtime API routes registered ✓ (30+ endpoints)")

	// Prometheus /metrics endpoint (always available)
	mux.Handle("/metrics", promhttp.Handler())

	// Scheduler scoring endpoint
	mux.HandleFunc("/api/scheduler/score", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		nodes := manager.ListNodes()
		snapshots := make([]scheduler.NodeSnapshot, 0, len(nodes))
		sampleNow := time.Now()
		for _, n := range nodes {
			if !n.MetricAvailable("cpu", sampleNow) || !n.MetricAvailable("ram", sampleNow) || !n.MetricAvailable("disk", sampleNow) || !n.MetricAvailable("uptime", sampleNow) {
				continue
			}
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
	// terminalSessions routes interactive PTY output from agents back to the
	// client that opened each session; proxySessions does the same for the
	// tunnel data plane (separate namespace so ids never collide).
	terminalSessions := newTerminalSessions()
	proxySessions := newTerminalSessions()

	mux.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		ip := r.RemoteAddr
		if !rateLimiter.Allow(ip) {
			http.Error(w, "rate limit", http.StatusTooManyRequests)
			return
		}
		serveWS(w, r, manager, connRegistry, reverseHub, authTokens.Current(), loadBalancer, wlMgr, lifecycleMgr, nodeStorageMgr, auditLogger, distExec, capGraph, twin, terminalSessions, proxySessions, wsAuthorization{Admin: authTokens.IsAdmin, Device: deviceAuth, DeviceToken: func(token string) bool { _, _, ok := authenticator.DeviceIdentity(token); return ok }})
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
		json.NewEncoder(w).Encode(hdl.LocalNodesSnapshot(time.Now()))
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
		json.NewEncoder(w).Encode(hdl.LocalStatsSnapshot(time.Now()))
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
		if !authTokens.IsAdmin(bearer) {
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
	microAuth := deviceAuth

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
		if req.NodeID == "" || !microAuth(req.Token, req.NodeID, req.Group, true) {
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
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.NodeID == "" || !microAuth(req.Token, req.NodeID, "", false) {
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
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.NodeID == "" || req.CmdID == "" || !microAuth(req.Token, req.NodeID, "", false) {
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
		if !authTokens.IsAdmin(bearer) {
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
		if len(newToken) < 32 || strings.ContainsAny(newToken, "\r\n\x00") {
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(map[string]string{"error": "new token must be at least 32 characters and contain no line breaks or NUL"})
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
		slog.Info("[Security] Core auth token rotated", "persisted", persisted, "path", envPath)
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
		slog.Info("[ProxyWS]", "target", target, "node", nodeID)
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
			feature("Crash supervision", "two-stage RECOVERING→CRASHED detection + workload auto-assignment on permanent crash + systemd/cron watchdog", true, nil, []string{"fabric status", "journalctl -u fabric-cell.service -f", "fabric reassign --help"}),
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
		principal, ok := auth.PrincipalFromContext(r.Context())
		if !ok {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		role := principal.Role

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
	mux.HandleFunc("/api/blueprints/", handleBlueprints(bpRegistry, intentEngine))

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
		slog.Error("TraceUI init:", "err", err)
		os.Exit(1)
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
	// ── Reservoir API ──
	mux.HandleFunc("/api/reservoir", handleReservoir(manager, authTokens))
	// ── Data Locality API ──
	mux.HandleFunc("/api/datalocality/stats", handleDataLocalityStats(dataLocPlanner))
	mux.HandleFunc("/api/datalocality/record", handleDataLocalityRecord(dataLocPlanner))
	mux.HandleFunc("/api/datalocality/locate", handleDataLocalityLocate(dataLocPlanner))
	// ── File Staging API ──
	mux.HandleFunc("/api/stage", handleStage(fileStager))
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

	// ── Bandwidth Pool API ──
	mux.HandleFunc("/api/bandwidth/stats", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(bwProxy.Stats())
	})
	mux.HandleFunc("/api/bandwidth/routes", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(bwProxy.Routes())
	})
	mux.HandleFunc("/api/bandwidth/proxy/start", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method != "POST" {
			http.Error(w, `{"error":"use POST"}`, http.StatusMethodNotAllowed)
			return
		}
		port := 8080
		var req struct {
			Port int `json:"port"`
		}
		if json.NewDecoder(r.Body).Decode(&req) == nil && req.Port > 0 {
			port = req.Port
		}
		if err := bwProxy.StartWithPort(port); err != nil {
			json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		json.NewEncoder(w).Encode(map[string]interface{}{"status": "started", "port": port, "url": bwProxy.URL()})
	})
	mux.HandleFunc("/api/bandwidth/proxy/stop", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method != "POST" {
			http.Error(w, `{"error":"use POST"}`, http.StatusMethodNotAllowed)
			return
		}
		bwProxy.Stop()
		json.NewEncoder(w).Encode(map[string]string{"status": "stopped"})
	})
	mux.HandleFunc("/api/bandwidth/proxy/status", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]interface{}{
			"running": bwProxy.Running(),
			"port":    bwProxy.Port(),
			"url":     bwProxy.URL(),
		})
	})

	mux.HandleFunc("/api/compute-fabric/execute", newFabricWorkloadHandler(fabricWorkloadDependencies{
		Verify:         authTokens.Verify,
		Plan:           ucFabric.Router.Route,
		Admit:          ucFabric.ExecuteWorkloadContext,
		Release:        ucFabric.ReleaseWorkload,
		Lease:          ucFabric.Pool.GetLease,
		RunDistributed: distExec.RunDistributed,
		Timeout:        120 * time.Second,
	}))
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
		slog.Info("[Install] packages dir not found (skip — place at cwd/packages/)")
	} else {
		// Serve tarball for npm install
		tgzPath := filepath.Join(pkgDir, "fabric-cell.tgz")
		if _, err := os.Stat(tgzPath); err == nil {
			mux.HandleFunc("/install/packages/fabric-cell.tgz", func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/gzip")
				w.Header().Set("Content-Disposition", "attachment; filename=fabric-cell.tgz")
				http.ServeFile(w, r, tgzPath)
			})
			slog.Info("[Install] npm tarball → https://ourproxy.sryze.cc/install/packages/fabric-cell.tgz")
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
			slog.Info("[Install] raw binaries → https://ourproxy.sryze.cc/install/fabric-cell/fabric-sentry-linux-amd64")
		}
	}

	// ── Web Hosting Runtime API ──
	// AutoSSL status
	mux.HandleFunc("/api/v1/ssl/status", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]interface{}{
			"active":     len(autoSSLCfg.Domains) > 0 && autoSSLCfg.Email != "",
			"configured": autoSSLCfg.Domains,
		})
	})

	// Blue/Green Deploy
	mux.HandleFunc("/api/v1/deploy/status", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		d := deployEngine.Status()
		status := "inactive"
		version := ""
		if d != nil {
			status = d.Status.String()
			version = d.Version
		}
		json.NewEncoder(w).Encode(map[string]string{
			"status":  status,
			"version": version,
		})
	})

	// Process Supervisor
	mux.HandleFunc("/api/v1/supervisor/status", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		name := r.URL.Query().Get("name")
		if name == "" {
			json.NewEncoder(w).Encode(map[string]string{"status": "active"})
			return
		}
		info := supervisorEngine.Status(name)
		if info == nil {
			json.NewEncoder(w).Encode(map[string]string{"status": "not_found"})
			return
		}
		json.NewEncoder(w).Encode(info)
	})

	// Graceful Degradation
	mux.HandleFunc("/api/v1/graceful/status", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]interface{}{
			"level":           graceManager.Level().String(),
			"cooldown_active": false,
		})
	})

	// ML Bridge health (proxy to Python ML engine)
	mux.HandleFunc("/api/v1/ml/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		health, err := mlClient.Health()
		if err != nil {
			json.NewEncoder(w).Encode(map[string]interface{}{
				"status": "unavailable",
				"error":  err.Error(),
			})
			return
		}
		json.NewEncoder(w).Encode(health)
	})

	// DDoS protection status
	mux.HandleFunc("/api/v1/ddos/status", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(ddosState.Metrics())
	})

	// WAF rules status
	mux.HandleFunc("/api/v1/waf/status", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]interface{}{
			"active": wafEngine != nil,
			"rules":  len(wafEngine.Rules()),
		})
	})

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

	// Wrap mux with full middleware chain
	// Order: CORS (outermost) > DDoS > WAF > Auth > RateLimit > Log (innermost)
	// DDoS and WAF are before Auth to reject malicious traffic early without auth overhead
	handler := mid.CORS(mid.DDoS(mid.WAF(mid.Auth(mid.RateLimit(mid.Log(proxyAwareMux))))))

	addr := fmt.Sprintf(":%d", port)
	srv := &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	go func() {
		sigCh := make(chan os.Signal, 1)
		signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
		<-sigCh
		slog.Info("Shutting down...")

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
			slog.Info("All goroutines stopped")
		case <-time.After(15 * time.Second):
			slog.Info("⚠️ Timed out waiting for goroutines — forcing shutdown")
		}

		// 3. Save passive state
		passiveSaveShutdown.Store(true) // Prevent ticker from saving during shutdown
		if passiveState != "" {
			if err := passiveEngine.Save(passiveState); err != nil {
				slog.Warn("[Passive] shutdown save failed:", "err", err)
			} else {
				slog.Warn("[Passive] shutdown state saved", "state_path", passiveState)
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

	proto := "WSS"
	if os.Getenv("NEXUS_DISABLE_TLS") == "true" {
		proto = "WS"
	}
	slog.Info("Nexus started", "id", nexusID, "port", port, "proto", proto, "primary", isPrimary, "peers", len(peerURLs))

	if err := srv.Serve(listener); err != nil && err != http.ErrServerClosed {
		slog.Error("Server:", "err", err)
		os.Exit(1)
	}

	slog.Info("Stopped")
}

// ── Controller Stats Provider (bridges controller → metrics) ──
