// Package security implements the Security Architecture (Roadmap Part 9).
//
// Design rules:
//   - Never invent cryptography, authentication, or key exchange.
//   - Use modern, battle-tested standards.
//   - Never store secrets in plaintext.
//   - Every session must expire.
//   - Replay protection is mandatory.
//   - Authenticate before allocation (anti-amplification).
//   - Fail securely, never insecurely.
//
// Architecture:
//
//	Client → Authenticator → Session Manager → Security Context
//	           │                  │                  │
//	           ↓                  ↓                  ↓
//	    Token Auth          Session ID         Immutable Context
//	    Rate Limiting       Expiry              Capabilities
//	    Replay Protection   Resume Token        Trust Level
//
// Security Context is shared read-only throughout the system.
// Created once, validated once, never modified.
package security

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"sync"
	"time"
)

// ── Constants ──

const (
	// TokenBytes is the length of auth tokens in bytes.
	TokenBytes = 32

	// SessionIDBytes is the length of session IDs.
	SessionIDBytes = 16

	// DefaultSessionTTL is how long a session remains valid.
	DefaultSessionTTL = 1 * time.Hour

	// MaxRatePerIP is the default rate limit per IP (requests/second).
	MaxRatePerIP = 100

	// MaxRatePerUser is the default rate limit per user.
	MaxRatePerUser = 500

	// MaxPendingHandshakes is the anti-amplification limit.
	MaxPendingHandshakes = 50

	// MaxSessionsPerUser limits concurrent sessions.
	MaxSessionsPerUser = 10
)

// ── Security Context ──

// TrustLevel represents how much the system trusts this connection.
// Per Part 9 engineering review: every subsystem receives one immutable Security Context.
type TrustLevel int

const (
	TrustNone        TrustLevel = 0 // unauthenticated
	TrustLow         TrustLevel = 1 // token-authenticated, low confidence
	TrustMedium      TrustLevel = 2 // authenticated, normal operation
	TrustHigh        TrustLevel = 3 // authenticated + known device profile
	TrustCritical    TrustLevel = 4 // admin/manual override
)

func (t TrustLevel) String() string {
	switch t {
	case TrustNone:
		return "none"
	case TrustLow:
		return "low"
	case TrustMedium:
		return "medium"
	case TrustHigh:
		return "high"
	case TrustCritical:
		return "critical"
	default:
		return "unknown"
	}
}

// CapabilityFlags is a bitmap of supported/negotiated features.
// Per roadmap Part 16 §6: Capability Bitmap → Intersection → Enabled Features.
type CapabilityFlags uint64

const (
	CapCompression   CapabilityFlags = 1 << 0
	CapMigration     CapabilityFlags = 1 << 1
	CapResume        CapabilityFlags = 1 << 2
	CapECN           CapabilityFlags = 1 << 3
	CapGSO           CapabilityFlags = 1 << 4
	CapZeroCopy      CapabilityFlags = 1 << 5
	CapEncryption    CapabilityFlags = 1 << 6
	CapMultipath     CapabilityFlags = 1 << 7
)

func (cf CapabilityFlags) Has(flag CapabilityFlags) bool {
	return cf&flag != 0
}

// SecurityContext is the immutable security state shared across all subsystems.
// Created once during authentication. Read-only throughout its lifetime.
type SecurityContext struct {
	// Identity.
	SessionID    string        `json:"session_id"`
	UserID       string        `json:"user_id"`
	DeviceID     string        `json:"device_id"`

	// Auth state.
	Authenticated bool         `json:"authenticated"`
	AuthMethod    string        `json:"auth_method"` // "token", "cert", "password"
	TrustLevel    TrustLevel    `json:"trust_level"`

	// Capabilities negotiated at handshake.
	LocalCaps     CapabilityFlags `json:"local_caps"`
	RemoteCaps    CapabilityFlags `json:"remote_caps"`
	EnabledCaps   CapabilityFlags `json:"enabled_caps"` // intersection

	// Session limits.
	CreatedAt     time.Time     `json:"created_at"`
	ExpiresAt     time.Time     `json:"expires_at"`

	// References (never store secrets themselves).
	TokenRef      string        `json:"token_ref,omitempty"`   // token hash prefix
	KeyRef        string        `json:"key_ref,omitempty"`     // key identifier

	// Immutable — never modified after creation.
}

// Valid returns true if the context is authenticated and not expired.
func (sc *SecurityContext) Valid() bool {
	if !sc.Authenticated {
		return false
	}
	if time.Now().After(sc.ExpiresAt) {
		return false
	}
	return true
}

// HasCapability returns true if the negotiated capabilities include the flag.
func (sc *SecurityContext) HasCapability(flag CapabilityFlags) bool {
	return sc.EnabledCaps.Has(flag)
}

// Expired returns true if the session has expired.
func (sc *SecurityContext) Expired() bool {
	return time.Now().After(sc.ExpiresAt)
}

// TimeRemaining returns duration until expiry.
func (sc *SecurityContext) TimeRemaining() time.Duration {
	return time.Until(sc.ExpiresAt)
}

// ── Token Authentication ──
// Per roadmap §5: API Token recommended. 32-byte random hex.
// Per roadmap §12: Replay protection via nonce + timestamp.

// GenerateToken creates a cryptographically random 32-byte hex token.
// Uses crypto/rand — never invent random generation.
func GenerateToken() (string, error) {
	buf := make([]byte, TokenBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("security: token generation: %w", err)
	}
	return hex.EncodeToString(buf), nil
}

// GenerateSessionID creates a short session identifier.
func GenerateSessionID() (string, error) {
	buf := make([]byte, SessionIDBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("security: session ID generation: %w", err)
	}
	return hex.EncodeToString(buf), nil
}

// TokenHash returns a SHA-256 hash of the token for secure storage.
// Never store raw tokens — per roadmap §25: Never store passwords/private keys/plaintext tokens.
func TokenHash(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

// TokenPrefix returns the first 8 chars of a token for logging/identification.
// Per roadmap §23: Log authentication events, never passwords or tokens.
func TokenPrefix(token string) string {
	if len(token) < 8 {
		return token
	}
	return token[:8]
}

// ── Replay Protection ──
// Per roadmap §12: Attacker captures packet → replays later → receiver detects → reject.

// NonceTracker prevents replay of previously-seen nonces.
// Uses sliding window of recent nonces. Old entries auto-expire.
type NonceTracker struct {
	mu       sync.Mutex
	window   map[string]time.Time // nonce → timestamp
	maxAge   time.Duration
	maxSize  int
}

// NewNonceTracker creates a nonce tracker with 5-minute window, 10000 max entries.
func NewNonceTracker() *NonceTracker {
	return &NonceTracker{
		window:  make(map[string]time.Time),
		maxAge:  5 * time.Minute,
		maxSize: 10000,
	}
}

// Seen checks if a nonce has been seen before. Returns true if already seen (replay).
// On first sight, records it and returns false.
func (nt *NonceTracker) Seen(nonce string) bool {
	nt.mu.Lock()
	defer nt.mu.Unlock()

	// Cleanup expired entries.
	if len(nt.window) >= nt.maxSize {
		nt.evict()
	}

	if _, exists := nt.window[nonce]; exists {
		return true // replay detected
	}

	nt.window[nonce] = time.Now()
	return false
}

// evict removes entries older than maxAge.
func (nt *NonceTracker) evict() {
	cutoff := time.Now().Add(-nt.maxAge)
	for k, v := range nt.window {
		if v.Before(cutoff) {
			delete(nt.window, k)
		}
	}
}

// Size returns the current number of tracked nonces.
func (nt *NonceTracker) Size() int {
	nt.mu.Lock()
	defer nt.mu.Unlock()
	return len(nt.window)
}

// ── Session Manager ──
// Per roadmap §7: Generate Secure Session → Assign Session ID → Assign Resume Token → Start Transfer.

// Session holds active session state.
type Session struct {
	ID           string          `json:"id"`
	UserID       string          `json:"user_id"`
	SecurityCtx  *SecurityContext `json:"-"`
	ResumeToken  string          `json:"resume_token,omitempty"`
	CreatedAt    time.Time       `json:"created_at"`
	LastActive   time.Time       `json:"last_active"`
	IP           string          `json:"ip"`
	UserAgent    string          `json:"user_agent,omitempty"`
}

// SessionManager creates, tracks, and expires sessions.
type SessionManager struct {
	mu       sync.Mutex
	sessions map[string]*Session // sessionID → session
	userSess map[string]int      // userID → session count
	ttl      time.Duration
	maxPerUser int
}

// NewSessionManager creates a session manager with default TTL.
func NewSessionManager() *SessionManager {
	return &SessionManager{
		sessions:   make(map[string]*Session),
		userSess:   make(map[string]int),
		ttl:        DefaultSessionTTL,
		maxPerUser: MaxSessionsPerUser,
	}
}

// Create establishes a new authenticated session.
// Returns the session and its immutable SecurityContext.
// Per roadmap §7: Authenticated User → Generate Secure Session.
func (sm *SessionManager) Create(userID, ip, userAgent string, capabilities CapabilityFlags) (*Session, *SecurityContext, error) {
	sm.mu.Lock()
	defer sm.mu.Unlock()

	// Enforce per-user session limit (roadmap §19: Connection Limits).
	if sm.userSess[userID] >= sm.maxPerUser {
		// Evict oldest session for this user.
		sm.evictOldestUserSession(userID)
	}

	sessionID, err := GenerateSessionID()
	if err != nil {
		return nil, nil, err
	}

	resumeToken, err := GenerateToken()
	if err != nil {
		return nil, nil, err
	}

	now := time.Now()
	ctx := &SecurityContext{
		SessionID:     sessionID,
		UserID:        userID,
		Authenticated: true,
		AuthMethod:    "token",
		TrustLevel:    TrustMedium,
		LocalCaps:     capabilities,
		RemoteCaps:    capabilities,
		EnabledCaps:   capabilities,
		CreatedAt:     now,
		ExpiresAt:     now.Add(sm.ttl),
		TokenRef:      TokenPrefix(resumeToken),
	}

	sess := &Session{
		ID:          sessionID,
		UserID:      userID,
		SecurityCtx: ctx,
		ResumeToken: resumeToken,
		CreatedAt:   now,
		LastActive:  now,
		IP:          ip,
		UserAgent:   userAgent,
	}

	sm.sessions[sessionID] = sess
	sm.userSess[userID]++

	return sess, ctx, nil
}

// Lookup returns a session by ID. Returns nil if not found or expired.
func (sm *SessionManager) Lookup(sessionID string) (*Session, *SecurityContext) {
	sm.mu.Lock()
	defer sm.mu.Unlock()

	sess, ok := sm.sessions[sessionID]
	if !ok {
		return nil, nil
	}

	// Check expiry.
	if time.Since(sess.LastActive) > sm.ttl {
		delete(sm.sessions, sessionID)
		sm.userSess[sess.UserID]--
		return nil, nil
	}

	sess.LastActive = time.Now()
	return sess, sess.SecurityCtx
}

// Revoke terminates a session. Called on logout or security event.
func (sm *SessionManager) Revoke(sessionID string) {
	sm.mu.Lock()
	defer sm.mu.Unlock()

	if sess, ok := sm.sessions[sessionID]; ok {
		delete(sm.sessions, sessionID)
		sm.userSess[sess.UserID]--
	}
}

// RevokeUser terminates all sessions for a user.
func (sm *SessionManager) RevokeUser(userID string) int {
	sm.mu.Lock()
	defer sm.mu.Unlock()

	count := 0
	for id, sess := range sm.sessions {
		if sess.UserID == userID {
			delete(sm.sessions, id)
			count++
		}
	}
	delete(sm.userSess, userID)
	return count
}

// Count returns the number of active sessions.
func (sm *SessionManager) Count() int {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	return len(sm.sessions)
}

// Cleanup removes expired sessions. Returns count removed.
// Per roadmap §24: Self-cleaning — everything cleans itself.
func (sm *SessionManager) Cleanup() int {
	sm.mu.Lock()
	defer sm.mu.Unlock()

	now := time.Now()
	count := 0
	for id, sess := range sm.sessions {
		if now.After(sess.LastActive.Add(sm.ttl)) {
			delete(sm.sessions, id)
			sm.userSess[sess.UserID]--
			count++
		}
	}
	return count
}

// evictOldestUserSession removes the oldest session for a user.
func (sm *SessionManager) evictOldestUserSession(userID string) {
	var oldestID string
	var oldestTime time.Time
	for id, sess := range sm.sessions {
		if sess.UserID == userID {
			if oldestID == "" || sess.LastActive.Before(oldestTime) {
				oldestID = id
				oldestTime = sess.LastActive
			}
		}
	}
	if oldestID != "" {
		delete(sm.sessions, oldestID)
		sm.userSess[userID]--
	}
}

// ── Anti-Amplification / Rate Limiter ──
// Per roadmap §17: Unknown client → limit server response → authenticate → remove limit.

// RateLimiter implements sliding-window rate limiting per IP/user.
type RateLimiter struct {
	mu      sync.Mutex
	ipLimit map[string]*rateEntry
	userLimit map[string]*rateEntry
	maxIP   int
	maxUser int
	window  time.Duration
}

type rateEntry struct {
	count    int
	windowStart time.Time
}

// NewRateLimiter creates a rate limiter with default limits.
// Per roadmap §18: Protect CPU, Memory, Network.
func NewRateLimiter() *RateLimiter {
	return &RateLimiter{
		ipLimit:   make(map[string]*rateEntry),
		userLimit: make(map[string]*rateEntry),
		maxIP:     MaxRatePerIP,
		maxUser:   MaxRatePerUser,
		window:    1 * time.Second,
	}
}

// AllowIP checks if an IP is within rate limits.
func (rl *RateLimiter) AllowIP(ip string) bool {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	return rl.allow(rl.ipLimit, ip, rl.maxIP)
}

// AllowUser checks if a user is within rate limits.
func (rl *RateLimiter) AllowUser(userID string) bool {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	return rl.allow(rl.userLimit, userID, rl.maxUser)
}

// Allow checks both IP and user limits.
func (rl *RateLimiter) Allow(ip, userID string) bool {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	if !rl.allow(rl.ipLimit, ip, rl.maxIP) {
		return false
	}
	if userID != "" && !rl.allow(rl.userLimit, userID, rl.maxUser) {
		return false
	}
	return true
}

func (rl *RateLimiter) allow(store map[string]*rateEntry, key string, max int) bool {
	entry, exists := store[key]
	now := time.Now()

	if !exists || now.Sub(entry.windowStart) > rl.window {
		store[key] = &rateEntry{count: 1, windowStart: now}
		return true
	}

	if entry.count >= max {
		return false
	}

	entry.count++
	return true
}

// ResetIP removes rate limit tracking for an IP (called after successful auth).
func (rl *RateLimiter) ResetIP(ip string) {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	delete(rl.ipLimit, ip)
}

// Cleanup removes stale rate limit entries.
func (rl *RateLimiter) Cleanup() int {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	now := time.Now()
	count := 0
	for k, v := range rl.ipLimit {
		if now.Sub(v.windowStart) > rl.window*2 {
			delete(rl.ipLimit, k)
			count++
		}
	}
	for k, v := range rl.userLimit {
		if now.Sub(v.windowStart) > rl.window*2 {
			delete(rl.userLimit, k)
			count++
		}
	}
	return count
}

// ── Secure Logger ──
// Per roadmap §23: Log authentication events, failures, security alerts.
// Never log passwords, private keys, session secrets, payload data.

// SecurityEvent represents a security-relevant event for audit logging.
type SecurityEvent struct {
	Type      string    `json:"type"`
	Severity  string    `json:"severity"` // "info", "warn", "error", "critical"
	Message   string    `json:"message"`
	SessionID string    `json:"session_id,omitempty"`
	UserID    string    `json:"user_id,omitempty"`
	IP        string    `json:"ip,omitempty"`
	Timestamp time.Time `json:"timestamp"`
}

// SecureLogger records security events without exposing sensitive data.
type SecureLogger struct {
	mu       sync.Mutex
	events   []SecurityEvent
	maxSize  int
	callback func(SecurityEvent)
}

// NewSecureLogger creates a logger with ring-buffer storage (max 1000 events).
func NewSecureLogger() *SecureLogger {
	return &SecureLogger{
		maxSize: 1000,
	}
}

// OnEvent registers a callback for real-time security event handling.
func (sl *SecureLogger) OnEvent(fn func(SecurityEvent)) {
	sl.mu.Lock()
	defer sl.mu.Unlock()
	sl.callback = fn
}

// Log records a security event.
func (sl *SecureLogger) Log(eventType, severity, message string, fields map[string]string) {
	e := SecurityEvent{
		Type:      eventType,
		Severity:  severity,
		Message:   message,
		Timestamp: time.Now(),
	}

	if fields != nil {
		e.SessionID = fields["session_id"]
		e.UserID = fields["user_id"]
		e.IP = fields["ip"]
	}

	sl.mu.Lock()
	sl.events = append(sl.events, e)
	if len(sl.events) > sl.maxSize {
		sl.events = sl.events[len(sl.events)-sl.maxSize:]
	}
	cb := sl.callback
	sl.mu.Unlock()

	if cb != nil {
		cb(e)
	}
}

// AuthSuccess logs a successful authentication.
func (sl *SecureLogger) AuthSuccess(userID, sessionID, ip string) {
	sl.Log("auth", "info", "authentication successful", map[string]string{
		"user_id":    userID,
		"session_id": sessionID,
		"ip":         ip,
	})
}

// AuthFailure logs a failed authentication attempt.
func (sl *SecureLogger) AuthFailure(reason, ip string) {
	sl.Log("auth", "warn", fmt.Sprintf("authentication failed: %s", reason), map[string]string{
		"ip": ip,
	})
}

// RateLimit logs a rate limit exceeded event.
func (sl *SecureLogger) RateLimit(ip, userID string) {
	sl.Log("ratelimit", "warn", "rate limit exceeded", map[string]string{
		"user_id": userID,
		"ip":      ip,
	})
}

// SecurityAlert logs a critical security event.
func (sl *SecureLogger) SecurityAlert(eventType, message, sessionID string) {
	sl.Log(eventType, "critical", message, map[string]string{
		"session_id": sessionID,
	})
}

// Recent returns the most recent N events.
func (sl *SecureLogger) Recent(n int) []SecurityEvent {
	sl.mu.Lock()
	defer sl.mu.Unlock()
	if n <= 0 || n > len(sl.events) {
		n = len(sl.events)
	}
	return sl.events[len(sl.events)-n:]
}

// ── Cipher Selection ──
// Per roadmap §9: Prefer ChaCha20-Poly1305 on devices without AES acceleration.
// Prefer AES-256-GCM when hardware acceleration is available.

// CipherSuite represents an encryption algorithm choice.
type CipherSuite int

const (
	CipherAES256GCM      CipherSuite = 0
	CipherChaCha20Poly1305 CipherSuite = 1
)

func (c CipherSuite) String() string {
	switch c {
	case CipherAES256GCM:
		return "AES-256-GCM"
	case CipherChaCha20Poly1305:
		return "ChaCha20-Poly1305"
	default:
		return "unknown"
	}
}

// SelectCipher returns the appropriate cipher based on platform capabilities.
// Per roadmap §9: Selection depends on platform capabilities, not a fixed preference.
func SelectCipher(hasAESHardware bool) CipherSuite {
	if hasAESHardware {
		return CipherAES256GCM
	}
	return CipherChaCha20Poly1305
}

// ── Secure Token Storage ──
// Per roadmap §25: Use OS secure storage where available.
// This provides a cross-platform interface; platform adapters provide the actual store.

// SecureStore is the interface for platform-specific secure storage.
// Implementations should use OS keychain (macOS), Credential Manager (Windows),
// Secret Service (Linux), or encrypted file as fallback.
type SecureStore interface {
	// Store saves a secret identified by key. key should be a short identifier, value is the secret.
	Store(key, value string) error

	// Load retrieves a secret by key.
	Load(key string) (string, error)

	// Delete removes a secret.
	Delete(key string) error
}

// MemorySecureStore is an in-memory implementation for testing.
// NOT for production — secrets remain in process memory.
type MemorySecureStore struct {
	mu   sync.Mutex
	data map[string]string
}

func NewMemorySecureStore() *MemorySecureStore {
	return &MemorySecureStore{data: make(map[string]string)}
}

func (m *MemorySecureStore) Store(key, value string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.data[key] = value
	return nil
}

func (m *MemorySecureStore) Load(key string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.data[key]
	if !ok {
		return "", fmt.Errorf("security: key %q not found in secure store", key)
	}
	return v, nil
}

func (m *MemorySecureStore) Delete(key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.data, key)
	return nil
}

// ── Anti-Amplification (Handshake Gating) ──
// Per roadmap §17: Unknown client → limit server response → authenticate → remove limit.

// HandshakeGate limits pending handshakes to prevent amplification attacks.
type HandshakeGate struct {
	mu             sync.Mutex
	pending        map[string]time.Time // IP → start time
	maxPending     int
	handshakeTimeout time.Duration
}

// NewHandshakeGate creates a gate with default limits.
func NewHandshakeGate() *HandshakeGate {
	return &HandshakeGate{
		pending:          make(map[string]time.Time),
		maxPending:       MaxPendingHandshakes,
		handshakeTimeout: 10 * time.Second,
	}
}

// TryAcquire attempts to start a handshake for an IP.
// Returns false if the IP already has a pending handshake or limit reached.
func (hg *HandshakeGate) TryAcquire(ip string) bool {
	hg.mu.Lock()
	defer hg.mu.Unlock()

	// Cleanup stale entries.
	now := time.Now()
	for k, v := range hg.pending {
		if now.Sub(v) > hg.handshakeTimeout {
			delete(hg.pending, k)
		}
	}

	if _, exists := hg.pending[ip]; exists {
		return false // already pending
	}

	if len(hg.pending) >= hg.maxPending {
		return false // global limit
	}

	hg.pending[ip] = now
	return true
}

// Release removes an IP from pending state (after auth success/failure).
func (hg *HandshakeGate) Release(ip string) {
	hg.mu.Lock()
	defer hg.mu.Unlock()
	delete(hg.pending, ip)
}

// Pending returns the number of active pending handshakes.
func (hg *HandshakeGate) Pending() int {
	hg.mu.Lock()
	defer hg.mu.Unlock()
	return len(hg.pending)
}

// ── Forward Secrecy Marker ──
// Per roadmap §11: Compromise of Session B must NOT expose Session A.
// ForwardSecrecy is a marker indicating a session uses ephemeral keys.
type ForwardSecrecy struct {
	SessionKeyID string    `json:"session_key_id"`
	CreatedAt    time.Time `json:"created_at"`
	Ephemeral    bool      `json:"ephemeral"`
}

// NewForwardSecrecy creates a forward secrecy marker with a random ephemeral key ID.
func NewForwardSecrecy() *ForwardSecrecy {
	buf := make([]byte, 8)
	rand.Read(buf)
	return &ForwardSecrecy{
		SessionKeyID: hex.EncodeToString(buf),
		CreatedAt:    time.Now(),
		Ephemeral:    true,
	}
}

// ── Secure Configuration ──
// Per roadmap §22: Never enable debug mode in production.
// Never expose internal statistics without authentication.

// Config holds security-relevant configuration.
// Per roadmap §22: No unsafe defaults.
type Config struct {
	// DebugMode must be false in production.
	DebugMode bool `json:"debug_mode"`

	// ExposeStats requires authentication when true.
	ExposeStats bool `json:"expose_stats"`

	// AllowedVersions restricts which protocol versions are accepted.
	AllowedVersions []int `json:"allowed_versions"`

	// MinCipherSuite enforces minimum encryption standard.
	MinCipherSuite CipherSuite `json:"min_cipher_suite"`

	// RateLimitIP and RateLimitUser enable rate limiting.
	RateLimitIP   bool `json:"rate_limit_ip"`
	RateLimitUser bool `json:"rate_limit_user"`

	// SessionTTL overrides the default session lifetime.
	SessionTTL time.Duration `json:"session_ttl"`
}

// DefaultConfig returns a production-safe configuration.
// Per roadmap §22: Never allow unsafe defaults.
func DefaultConfig() *Config {
	return &Config{
		DebugMode:      false,
		ExposeStats:    false,
		AllowedVersions: []int{1},
		MinCipherSuite: CipherChaCha20Poly1305,
		RateLimitIP:    true,
		RateLimitUser:  true,
		SessionTTL:     DefaultSessionTTL,
	}
}

// Validate checks the config for unsafe settings.
// Per roadmap §24: Never continue with unknown security state.
func (c *Config) Validate() error {
	if c.DebugMode {
		return fmt.Errorf("security: debug mode is not allowed in production")
	}
	if c.SessionTTL <= 0 {
		return fmt.Errorf("security: session TTL must be positive")
	}
	if len(c.AllowedVersions) == 0 {
		return fmt.Errorf("security: at least one protocol version must be allowed")
	}
	return nil
}

// ── Integrity Verification ──
// Per roadmap §16: Transport Integrity = TLS/QUIC. Payload Integrity = BLAKE3.
// For Phase 2, we use SHA-256 as a widely-available alternative.
// Future phase: switch to BLAKE3 for performance.

// VerifyIntegrity checks data integrity using HMAC-SHA256.
// Uses HMAC (keyed) rather than plain hash to prevent extension attacks.
func VerifyIntegrity(key, data, expectedMAC []byte) bool {
	mac := hmac.New(sha256.New, key)
	mac.Write(data)
	computed := mac.Sum(nil)
	return hmac.Equal(computed, expectedMAC)
}

// ComputeMAC computes an HMAC-SHA256 for integrity verification.
func ComputeMAC(key, data []byte) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write(data)
	return mac.Sum(nil)
}

// ── Byte Counter for Anti-Amplification ──
// Per roadmap §17: Limit server response size for unauthenticated clients.

// AmplificationGuard limits response bytes for unauthenticated clients.
type AmplificationGuard struct {
	mu            sync.Mutex
	untrusted     map[string]int64 // IP → bytes already sent
	authenticated map[string]bool   // IP → authenticated
	maxBytes      int64             // max response bytes before auth
}

// NewAmplificationGuard creates a guard that limits unauthenticated responses.
// Per roadmap §17: Authenticate before allocation.
func NewAmplificationGuard() *AmplificationGuard {
	return &AmplificationGuard{
		untrusted:     make(map[string]int64),
		authenticated: make(map[string]bool),
		maxBytes:      4096, // 4 KB max before authentication
	}
}

// AllowResponse checks if we can send more bytes to an IP.
// Authenticated IPs have no limit.
func (ag *AmplificationGuard) AllowResponse(ip string, bytes int64) bool {
	ag.mu.Lock()
	defer ag.mu.Unlock()

	if ag.authenticated[ip] {
		return true
	}

	sent := ag.untrusted[ip]
	if sent+bytes > ag.maxBytes {
		return false
	}
	ag.untrusted[ip] = sent + bytes
	return true
}

// Authenticated removes the byte limit for a verified IP.
func (ag *AmplificationGuard) Authenticated(ip string) {
	ag.mu.Lock()
	defer ag.mu.Unlock()
	delete(ag.untrusted, ip)
	ag.authenticated[ip] = true
}

// Reset clears all tracking (for testing or reconfiguration).
func (ag *AmplificationGuard) Reset() {
	ag.mu.Lock()
	defer ag.mu.Unlock()
	ag.untrusted = make(map[string]int64)
}

// ── Helpers ──

// min returns the smaller of two ints.
func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// Ensure unused import satisfaction.
var _ = math.Max
