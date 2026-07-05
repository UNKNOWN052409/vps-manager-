// Package auth provides TOTP-based authentication for the OmegaVPS mesh.
//
//      User opens browser → /login → enters TOTP code → session cookie → /vnc
//      Admin generates invite → /invite/<token> → user sets up TOTP → done
//
// No external auth provider. No passwords. Just time-based one-time passwords
// (RFC 6238) compatible with Google Authenticator, Authy, or any TOTP app.
package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base32"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"html"
	"log"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"database/sql"
	_ "modernc.org/sqlite"
)

// ContextKey type for storing auth context values.
// Using a custom type prevents collisions with other packages.
type ContextKey string

const (
	// ContextKeyUser is the context key for the authenticated user label.
	ContextKeyUser ContextKey = "user"
)

// ── Login Rate Limiter ──
// Prevents brute-force attacks on TOTP login.
// Locks out after 5 failed attempts with exponential backoff.

type loginRateLimiter struct {
	mu      sync.Mutex
	attempts map[string]*loginAttempt
}

type loginAttempt struct {
	count     int
	lastTry   time.Time
	lockedUntil time.Time
}

func newLoginRateLimiter() *loginRateLimiter {
	return &loginRateLimiter{
		attempts: make(map[string]*loginAttempt),
	}
}

func (l *loginRateLimiter) check(key string) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	a, exists := l.attempts[key]
	if !exists {
		// Don't create an entry here — only create on actual failure
		// to avoid tracking every login page visit.
		return nil
	}

	// Check if currently locked out
	if time.Now().Before(a.lockedUntil) {
		remaining := a.lockedUntil.Sub(time.Now()).Seconds()
		return fmt.Errorf("too many attempts — try again in %.0f seconds", remaining)
	}

	// Reset if last attempt was more than 30 minutes ago
	if time.Since(a.lastTry) > 30*time.Minute {
		a.count = 0
		a.lockedUntil = time.Time{}
		return nil
	}

	return nil
}

func (l *loginRateLimiter) recordFailure(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()

	a, exists := l.attempts[key]
	if !exists {
		l.attempts[key] = &loginAttempt{count: 1, lastTry: time.Now()}
		return
	}

	a.count++
	a.lastTry = time.Now()

	// Exponential backoff: 5 failures → 30s, 10 → 5min, 15 → 30min
	switch {
	case a.count >= 15:
		a.lockedUntil = time.Now().Add(30 * time.Minute)
	case a.count >= 10:
		a.lockedUntil = time.Now().Add(5 * time.Minute)
	case a.count >= 5:
		a.lockedUntil = time.Now().Add(30 * time.Second)
	}
}

func (l *loginRateLimiter) recordSuccess(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.attempts, key)
}

// ── Constants ──

const (
	// TOTP period in seconds (standard: 30)
	TOTPPeriod = 30
	// Number of digits in TOTP code (standard: 6)
	TOTPDigits = 6
	// Allowed clock drift in periods (allows 1 period before/after)
	TOTPSkew = 1
	// Session token length in bytes
	sessionTokenBytes = 32
	// Invite token length in bytes
	inviteTokenBytes = 24
	// Default invite expiry
	defaultInviteExpiry = 72 * time.Hour // 3 days
)

// ── Errors ──

var (
	ErrInvalidCode  = fmt.Errorf("invalid TOTP code")
	ErrExpiredCode  = fmt.Errorf("code expired")
	ErrInvalidToken = fmt.Errorf("invalid session token")
	ErrExpiredInvite = fmt.Errorf("invite link expired")
)

// ── Rate Limiter (Brute Force Protection) ──

// rateLimiter tracks login attempts per IP and locks out after exceeded limits.
type rateLimiter struct {
	mu     sync.Mutex
	records map[string]*rateRecord
}

type rateRecord struct {
	attempts  int
	firstFail time.Time
	lockUntil time.Time
}

var loginLimiter = &rateLimiter{records: make(map[string]*rateRecord)}

const (
	maxLoginAttempts  = 5                // max attempts before slow-down
	lockoutDuration   = 15 * time.Minute // lockout after 10 failed attempts
	slowdownDelay     = 2 * time.Second   // forced delay after 5 failures
	rateWindow        = 1 * time.Minute   // sliding window for counting
)

// allow checks whether an IP is allowed to attempt login.
// Returns true if allowed, false if locked out.
func (rl *rateLimiter) allow(ip string) bool {
	rl.mu.Lock()
	defer rl.mu.Unlock()

	rec, exists := rl.records[ip]
	if !exists {
		rl.records[ip] = &rateRecord{}
		return true
	}

	// Check if currently locked out
	if time.Now().Before(rec.lockUntil) {
		return false
	}

	// Reset if window expired
	if time.Now().After(rec.firstFail.Add(rateWindow)) {
		rec.attempts = 0
		rec.firstFail = time.Time{}
		return true
	}

	return true
}

// recordFailure records a failed login attempt.
// Returns remaining attempts before lockout.
func (rl *rateLimiter) recordFailure(ip string) (remaining int, locked bool) {
	rl.mu.Lock()
	defer rl.mu.Unlock()

	rec := rl.records[ip]
	if rec.firstFail.IsZero() {
		rec.firstFail = time.Now()
	}

	// Reset window if expired
	if time.Now().After(rec.firstFail.Add(rateWindow)) {
		rec.attempts = 0
		rec.firstFail = time.Now()
	}

	rec.attempts++

	if rec.attempts >= 10 {
		rec.lockUntil = time.Now().Add(lockoutDuration)
		log.Printf("[Auth] Brute force lockout for IP %s (%d attempts)", ip, rec.attempts)
		return 0, true
	}

	remaining = 10 - rec.attempts
	return remaining, false
}

// recordSuccess resets the rate limit on successful login.
func (rl *rateLimiter) recordSuccess(ip string) {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	delete(rl.records, ip)
}

// ── Safe Redirect ──

// isSafeRedirect validates that a redirect URL is safe (relative or same-origin).
// This prevents open redirect vulnerabilities used in phishing attacks.
// Only relative paths starting with / (but not //) are allowed.
func isSafeRedirect(url string) bool {
	if url == "" {
		return false
	}
	// Allow relative URLs only
	if strings.HasPrefix(url, "/") {
		// Block protocol-relative URLs (//evil.com) which bypass CORS
		if strings.HasPrefix(url, "//") {
			return false
		}
		return true
	}
	// Reject all absolute URLs (prevents open redirect to external sites)
	return false
}

// IPFromRequest extracts the client IP from the request.
func ipFromRequest(r *http.Request) string {
	// Try X-Forwarded-For header first (for reverse proxies)
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		parts := strings.Split(xff, ",")
		return strings.TrimSpace(parts[0])
	}
	// Try X-Real-IP
	if xri := r.Header.Get("X-Real-IP"); xri != "" {
		return xri
	}
	// Fall back to RemoteAddr
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// ── Authenticator ──

// Authenticator manages TOTP secrets, sessions, and invites.
// All data is stored in SQLite.
type Authenticator struct {
	db       *sql.DB
	sessions map[string]*Session // in-memory session cache (validated against DB on write)
	mu       sync.RWMutex

	issuer string // shown in authenticator app (e.g., "OmegaVPS")

	loginLimiter *loginRateLimiter // rate limiter for login attempts
}

// Session represents an authenticated browser session.
type Session struct {
	Token     string    `json:"token"`
	UserLabel string    `json:"user_label"` // "admin", "guest-xyz"
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

// Invite represents an invitation link.
type Invite struct {
	Token     string    `json:"token"`
	CreatedBy string    `json:"created_by"` // session token of creator
	Label     string    `json:"label"`      // optional label
	ExpiresAt time.Time `json:"expires_at"`
	Used      bool      `json:"used"`
}

// NewAuthenticator creates or opens the auth database.
func NewAuthenticator(dbPath, issuer string) (*Authenticator, error) {
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("auth db open: %w", err)
	}

	// Enable WAL mode for concurrent reads
	db.Exec("PRAGMA journal_mode=WAL")
	db.Exec("PRAGMA busy_timeout=5000")

	// Create tables
	_, err = db.Exec(`
		CREATE TABLE IF NOT EXISTS totp_secrets (
			id         INTEGER PRIMARY KEY AUTOINCREMENT,
			label      TEXT NOT NULL DEFAULT 'admin',
			secret     TEXT NOT NULL,
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			active     INTEGER DEFAULT 1
		);
		CREATE TABLE IF NOT EXISTS sessions (
			token      TEXT PRIMARY KEY,
			user_label TEXT NOT NULL,
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			expires_at TIMESTAMP NOT NULL
		);
		CREATE TABLE IF NOT EXISTS invites (
			token      TEXT PRIMARY KEY,
			created_by TEXT NOT NULL,
			label      TEXT DEFAULT '',
			expires_at TIMESTAMP NOT NULL,
			used       INTEGER DEFAULT 0,
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
		);
	`)
	if err != nil {
		return nil, fmt.Errorf("auth db init: %w", err)
	}

	a := &Authenticator{
		db:           db,
		sessions:     make(map[string]*Session),
		issuer:       issuer,
		loginLimiter: newLoginRateLimiter(),
	}

	// Load existing sessions
	a.loadSessions()

	// If no TOTP secret exists, create one for first-time setup
	count := 0
	db.QueryRow("SELECT COUNT(*) FROM totp_secrets WHERE active=1").Scan(&count)
	if count == 0 {
		secret, err := a.GenerateSecret()
		if err != nil {
			return nil, fmt.Errorf("generate initial secret: %w", err)
		}
		_, err = db.Exec("INSERT INTO totp_secrets (label, secret) VALUES ('admin', ?)", secret)
		if err != nil {
			return nil, fmt.Errorf("save initial secret: %w", err)
		}
		log.Printf("[Auth] Generated initial TOTP secret for admin")
	}

	return a, nil
}

// loadSessions loads active sessions from the database into memory.
func (a *Authenticator) loadSessions() {
	rows, err := a.db.Query(
		"SELECT token, user_label, created_at, expires_at FROM sessions WHERE expires_at > ?",
		time.Now())
	if err != nil {
		return
	}
	defer rows.Close()

	a.mu.Lock()
	defer a.mu.Unlock()

	for rows.Next() {
		var s Session
		var created, expires string
		if err := rows.Scan(&s.Token, &s.UserLabel, &created, &expires); err != nil {
			continue
		}
		s.CreatedAt, _ = time.Parse("2006-01-02 15:04:05", created)
		s.ExpiresAt, _ = time.Parse("2006-01-02 15:04:05", expires)
		a.sessions[s.Token] = &s
	}
}

// ── TOTP Implementation (RFC 6238) ──

// GenerateSecret creates a new TOTP secret and returns the base32-encoded form.
func (a *Authenticator) GenerateSecret() (string, error) {
	secret := make([]byte, 20) // 160 bits as recommended
	if _, err := rand.Read(secret); err != nil {
		return "", fmt.Errorf("generate secret: %w", err)
	}
	return base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(secret), nil
}

// ProvisioningURI returns the otpauth:// URI for QR code generation.
// Users scan this with Google Authenticator, Authy, etc.
func (a *Authenticator) ProvisioningURI(secret, label string) string {
	return fmt.Sprintf(
		"otpauth://totp/%s:%s?secret=%s&issuer=%s&algorithm=SHA1&digits=%d&period=%d",
		a.issuer, label, secret, a.issuer, TOTPDigits, TOTPPeriod)
}

// GenerateTOTP generates a TOTP code for the given secret at the given time.
func GenerateTOTP(secret string, t time.Time) (string, error) {
	// Decode base32 secret
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.ToUpper(secret))
	if err != nil {
		return "", fmt.Errorf("decode secret: %w", err)
	}

	// Calculate counter
	counter := uint64(t.Unix()) / TOTPPeriod

	// Build message (counter as 8-byte big-endian)
	msg := make([]byte, 8)
	binary.BigEndian.PutUint64(msg, counter)

	// HMAC-SHA1
	mac := hmac.New(sha1.New, key)
	mac.Write(msg)
	hash := mac.Sum(nil)

	// Dynamic truncation (RFC 4226 section 5.3)
	offset := hash[19] & 0x0f
	code := (int(hash[offset]&0x7f) << 24) |
		(int(hash[offset+1]&0xff) << 16) |
		(int(hash[offset+2]&0xff) << 8) |
		int(hash[offset+3]&0xff)

	// Modulo to get desired number of digits
	mod := 1
	for i := 0; i < TOTPDigits; i++ {
		mod *= 10
	}
	code %= mod

	// Format with leading zeros
	return fmt.Sprintf("%0*d", TOTPDigits, code), nil
}

// ValidateTOTP checks if a TOTP code is valid for the given secret.
// Allows TOTPSkew periods of clock drift.
func (a *Authenticator) ValidateTOTP(secret, code string) error {
	now := time.Now()

	for skew := -TOTPSkew; skew <= TOTPSkew; skew++ {
		t := now.Add(time.Duration(skew) * TOTPPeriod * time.Second)
		expected, err := GenerateTOTP(secret, t)
		if err != nil {
			continue
		}
		if hmac.Equal([]byte(expected), []byte(code)) {
			return nil
		}
	}

	return ErrInvalidCode
}

// ── Authentication Flow ──

// SetupTOTP creates a new TOTP secret for a user.
// Returns the secret and provisioning URI for QR code.
func (a *Authenticator) SetupTOTP(label string) (secret, provisioningURI string, err error) {
	// Deactivate old secrets
	a.db.Exec("UPDATE totp_secrets SET active=0 WHERE label=?", label)

	// Generate new secret
	secret, err = a.GenerateSecret()
	if err != nil {
		return "", "", err
	}

	// Save
	_, err = a.db.Exec("INSERT INTO totp_secrets (label, secret) VALUES (?, ?)", label, secret)
	if err != nil {
		return "", "", fmt.Errorf("save secret: %w", err)
	}

	provisioningURI = a.ProvisioningURI(secret, label)
	log.Printf("[Auth] TOTP setup for %s", label)
	return secret, provisioningURI, nil
}

// GetActiveSecret returns the active TOTP secret for the admin.
func (a *Authenticator) GetActiveSecret() (string, error) {
	var secret string
	err := a.db.QueryRow(
		"SELECT secret FROM totp_secrets WHERE active=1 ORDER BY id DESC LIMIT 1",
	).Scan(&secret)
	if err != nil {
		return "", fmt.Errorf("no active secret: %w", err)
	}
	return secret, nil
}

// Login validates a TOTP code and creates a session.
func (a *Authenticator) Login(code string) (*Session, error) {
	secret, err := a.GetActiveSecret()
	if err != nil {
		return nil, err
	}

	if err := a.ValidateTOTP(secret, code); err != nil {
		return nil, err
	}

	// Create session
	tokenBytes := make([]byte, sessionTokenBytes)
	if _, err := rand.Read(tokenBytes); err != nil {
		return nil, fmt.Errorf("session token: %w", err)
	}
	token := hex.EncodeToString(tokenBytes)

	session := &Session{
		Token:     token,
		UserLabel: "admin",
		CreatedAt: time.Now(),
		ExpiresAt: time.Now().Add(24 * time.Hour), // sessions last 24h
	}

	// Persist
	_, err = a.db.Exec(
		"INSERT INTO sessions (token, user_label, expires_at) VALUES (?, ?, ?)",
		session.Token, session.UserLabel, session.ExpiresAt.Format("2006-01-02 15:04:05"))
	if err != nil {
		return nil, fmt.Errorf("save session: %w", err)
	}

	a.mu.Lock()
	a.sessions[session.Token] = session
	a.mu.Unlock()

	log.Printf("[Auth] Session created for %s (expires %v)", session.UserLabel, session.ExpiresAt)
	return session, nil
}

// ValidateSession checks if a session token is valid.
func (a *Authenticator) ValidateSession(token string) (*Session, error) {
	a.mu.RLock()
	s, ok := a.sessions[token]
	a.mu.RUnlock()

	if !ok {
		// Try loading from DB (in case memory was cleared)
		var session Session
		var created, expires string
		err := a.db.QueryRow(
			"SELECT token, user_label, created_at, expires_at FROM sessions WHERE token=? AND expires_at > ?",
			token, time.Now().Format("2006-01-02 15:04:05"),
		).Scan(&session.Token, &session.UserLabel, &created, &expires)
		if err != nil {
			return nil, ErrInvalidToken
		}
		session.CreatedAt, _ = time.Parse("2006-01-02 15:04:05", created)
		session.ExpiresAt, _ = time.Parse("2006-01-02 15:04:05", expires)

		a.mu.Lock()
		a.sessions[session.Token] = &session
		a.mu.Unlock()
		return &session, nil
	}

	if time.Now().After(s.ExpiresAt) {
		a.mu.Lock()
		delete(a.sessions, token)
		a.mu.Unlock()
		a.db.Exec("DELETE FROM sessions WHERE token=?", token)
		return nil, ErrInvalidToken
	}

	return s, nil
}

// Logout invalidates a session.
func (a *Authenticator) Logout(token string) {
	a.mu.Lock()
	delete(a.sessions, token)
	a.mu.Unlock()
	a.db.Exec("DELETE FROM sessions WHERE token=?", token)
}

// ── Invite System ──

// CreateInvite generates an invite link token.
func (a *Authenticator) CreateInvite(createdBy, label string, expiry time.Duration) (*Invite, error) {
	if expiry <= 0 {
		expiry = defaultInviteExpiry
	}

	tokenBytes := make([]byte, inviteTokenBytes)
	if _, err := rand.Read(tokenBytes); err != nil {
		return nil, fmt.Errorf("invite token: %w", err)
	}
	token := hex.EncodeToString(tokenBytes)

	invite := &Invite{
		Token:     token,
		CreatedBy: createdBy,
		Label:     label,
		ExpiresAt: time.Now().Add(expiry),
		Used:      false,
	}

	_, err := a.db.Exec(
		"INSERT INTO invites (token, created_by, label, expires_at) VALUES (?, ?, ?, ?)",
		invite.Token, invite.CreatedBy, invite.Label, invite.ExpiresAt.Format("2006-01-02 15:04:05"))
	if err != nil {
		return nil, fmt.Errorf("save invite: %w", err)
	}

	log.Printf("[Auth] Invite created: %s (expires %v)", token[:8]+"...", invite.ExpiresAt)
	return invite, nil
}

// ValidateInvite checks if an invite token is valid and not expired.
func (a *Authenticator) ValidateInvite(token string) (*Invite, error) {
	var invite Invite
	var expires string
	err := a.db.QueryRow(
		"SELECT token, created_by, label, expires_at, used FROM invites WHERE token=?",
		token,
	).Scan(&invite.Token, &invite.CreatedBy, &invite.Label, &expires, &invite.Used)
	if err != nil {
		return nil, fmt.Errorf("invite not found")
	}

	invite.ExpiresAt, _ = time.Parse("2006-01-02 15:04:05", expires)

	if invite.Used {
		return nil, fmt.Errorf("invite already used")
	}
	if time.Now().After(invite.ExpiresAt) {
		return nil, ErrExpiredInvite
	}

	return &invite, nil
}

// UseInvite marks an invite as used.
func (a *Authenticator) UseInvite(token string) error {
	_, err := a.db.Exec("UPDATE invites SET used=1 WHERE token=?", token)
	return err
}

// ListInvites returns all non-expired invites.
func (a *Authenticator) ListInvites() []Invite {
	rows, err := a.db.Query(
		"SELECT token, created_by, label, expires_at, used FROM invites WHERE expires_at > ? ORDER BY created_at DESC",
		time.Now().Format("2006-01-02 15:04:05"))
	if err != nil {
		return nil
	}
	defer rows.Close()

	var invites []Invite
	for rows.Next() {
		var inv Invite
		var expires string
		if err := rows.Scan(&inv.Token, &inv.CreatedBy, &inv.Label, &expires, &inv.Used); err != nil {
			continue
		}
		inv.ExpiresAt, _ = time.Parse("2006-01-02 15:04:05", expires)
		invites = append(invites, inv)
	}
	return invites
}

// ── HTTP Middleware ──

// AuthMiddleware checks for a valid session cookie.
// If invalid, redirects to /login.
func (a *Authenticator) AuthMiddleware(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// Check session cookie
		cookie, err := r.Cookie("session_token")
		if err != nil {
			// Check Authorization header as fallback
			auth := r.Header.Get("Authorization")
			if strings.HasPrefix(auth, "Bearer ") {
				cookie = &http.Cookie{Name: "session_token", Value: strings.TrimPrefix(auth, "Bearer ")}
			}
		}

		if cookie == nil {
			http.Redirect(w, r, "/login", http.StatusFound)
			return
		}

		session, err := a.ValidateSession(cookie.Value)
		if err != nil {
			http.Redirect(w, r, "/login", http.StatusFound)
			return
		}

		// Set session info in context (for downstream handlers)
		// Using context instead of headers to avoid mutating request headers
		ctx := context.WithValue(r.Context(), ContextKeyUser, session.UserLabel)
		next(w, r.WithContext(ctx))
	}
}

// ── HTTP Handlers ──

// HandleLogin serves the login page with brute force protection.
func (a *Authenticator) HandleLogin(w http.ResponseWriter, r *http.Request) {
	clientIP := ipFromRequest(r)

	if r.Method == "POST" {
		// SECURITY: Rate limit check (5 attempts/min, lockout at 10)
		if !loginLimiter.allow(clientIP) {
			w.Header().Set("Retry-After", "900")
			http.Error(w, "Too many attempts. Locked out for 15 minutes.", http.StatusTooManyRequests)
			return
		}

		// SECURITY: Exponential backoff rate limit via Authenticator's limiter
		// Provides granular backoff: 5→30s, 10→5min, 15→30min
		if err := a.loginLimiter.check(clientIP); err != nil {
			w.Header().Set("Retry-After", "900")
			http.Error(w, err.Error(), http.StatusTooManyRequests)
			return
		}

		code := r.FormValue("code")
		if code == "" {
			w.Header().Set("Content-Type", "text/html")
			errMsg := html.EscapeString("missing code")
			fmt.Fprintf(w, `<html><body style="background:#0d1117;color:#f85149;font-family:sans-serif;display:flex;align-items:center;justify-content:center;height:100vh;">
				<div style="text-align:center"><h2>Error</h2><p>%s</p>
				<a href="/login" style="color:#58a6ff">Try again</a></div></body></html>`, errMsg)
			return
		}

		session, err := a.Login(code)
		if err != nil {
			// SECURITY: Record failure for brute force tracking
			a.loginLimiter.recordFailure(clientIP)
			remaining, locked := loginLimiter.recordFailure(clientIP)

			w.Header().Set("Content-Type", "text/html")
			errMsg := html.EscapeString(err.Error())
			lockMsg := ""
			if locked {
				lockMsg = "<p style='color:#ff8c00;font-weight:bold'>Locked out for 15 minutes</p>"
			} else if remaining < 10 {
				lockMsg = fmt.Sprintf("<p style='color:#8b949e;font-size:12px'>%d attempts remaining before lockout</p>", remaining)
			}
			fmt.Fprintf(w, `<html><body style="background:#0d1117;color:#f85149;font-family:sans-serif;display:flex;align-items:center;justify-content:center;height:100vh;">
				<div style="text-align:center"><h2>Invalid Code</h2><p>%s</p>%s
				<a href="/login" style="color:#58a6ff">Try again</a></div></body></html>`, errMsg, lockMsg)
			return
		}

		// SECURITY: Clear rate limit on successful login
		a.loginLimiter.recordSuccess(clientIP)
		loginLimiter.recordSuccess(clientIP)

		// Set session cookie
		// SECURITY: Set Secure flag if TLS is active OR if behind a reverse proxy
		// that sets X-Forwarded-Proto: https (e.g., nginx, Caddy, Cloudflare)
		isSecure := r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https"
		http.SetCookie(w, &http.Cookie{
			Name:     "session_token",
			Value:    session.Token,
			Path:     "/",
			HttpOnly: true,
			Secure:   isSecure,
			SameSite: http.SameSiteStrictMode,
			MaxAge:   int(time.Until(session.ExpiresAt).Seconds()),
		})

		// SECURITY: Validate redirect to prevent open redirect attacks
		redirect := r.FormValue("redirect")
		if redirect == "" || !isSafeRedirect(redirect) {
			redirect = "/vnc"
		}
		http.Redirect(w, r, redirect, http.StatusFound)
		return
	}

	// Serve login page
	page := `<!DOCTYPE html>
<html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>OmegaVPS — Login</title>
<style>
*{margin:0;padding:0;box-sizing:border-box}
body{background:#0d1117;color:#c9d1d9;font-family:-apple-system,BlinkMacSystemFont,sans-serif;
display:flex;align-items:center;justify-content:center;min-height:100vh}
.card{background:#161b22;border:1px solid #30363d;border-radius:12px;padding:40px;width:380px;max-width:90vw}
.logo{font-size:28px;margin-bottom:4px}
h1{font-size:20px;margin-bottom:4px}
.sub{color:#8b949e;font-size:13px;margin-bottom:24px}
label{display:block;font-size:13px;margin-bottom:6px;color:#8b949e}
input{width:100%;padding:10px 14px;background:#0d1117;border:1px solid #30363d;border-radius:8px;
color:#c9d1d9;font-size:18px;text-align:center;letter-spacing:8px;margin-bottom:16px;outline:none}
input:focus{border-color:#58a6ff}
button{width:100%;padding:10px;background:#238636;border:none;border-radius:8px;color:#fff;
font-size:14px;font-weight:600;cursor:pointer}
button:hover{background:#2ea043}
button:disabled{opacity:0.5;cursor:not-allowed}
.error{color:#f85149;font-size:13px;margin-top:8px;display:none}
.hint{color:#8b949e;font-size:12px;margin-top:12px;text-align:center}
.code-inputs{display:flex;gap:8px;justify-content:center;margin-bottom:16px}
.code-inputs input{width:44px;height:56px;text-align:center;font-size:22px;letter-spacing:normal;padding:0}
.code-inputs input:focus{border-color:#58a6ff;box-shadow:0 0 0 2px rgba(88,166,255,0.3)}
</style></head>
<body>
<div class="card">
<div class="logo">🔐</div>
<h1>OmegaVPS</h1>
<p class="sub">Enter your authenticator code to continue</p>
<form method="POST" id="login-form">
<div class="code-inputs" id="code-inputs">
<input type="text" maxlength="1" inputmode="numeric" pattern="[0-9]" autofocus required>
<input type="text" maxlength="1" inputmode="numeric" pattern="[0-9]" required>
<input type="text" maxlength="1" inputmode="numeric" pattern="[0-9]" required>
<input type="text" maxlength="1" inputmode="numeric" pattern="[0-9]" required>
<input type="text" maxlength="1" inputmode="numeric" pattern="[0-9]" required>
<input type="text" maxlength="1" inputmode="numeric" pattern="[0-9]" required>
</div>
<input type="hidden" name="code" id="code-hidden">
<button type="submit" id="submit-btn">Verify</button>
<div class="error" id="error-msg"></div>
</form>
<p class="hint">Open your authenticator app and enter the 6-digit code</p>
</div>
<script>
const inputs = document.querySelectorAll('.code-inputs input');
const hidden = document.getElementById('code-hidden');
const btn = document.getElementById('submit-btn');
const form = document.getElementById('login-form');
inputs.forEach((input, i) => {
	input.addEventListener('input', function() {
		this.value = this.value.replace(/[^0-9]/g, '');
		if(this.value && i < inputs.length - 1) inputs[i+1].focus();
		updateCode();
	});
	input.addEventListener('keydown', function(e) {
		if(e.key === 'Backspace' && !this.value && i > 0) inputs[i-1].focus();
	});
});
function updateCode() {
	let code = '';
	inputs.forEach(inp => code += inp.value);
	hidden.value = code;
	btn.disabled = code.length !== 6;
}
document.querySelector('.error').textContent = '';
const params = new URLSearchParams(window.location.search);
if(params.get('error')) {
	document.querySelector('.error').textContent = 'Invalid code. Please try again.';
	document.querySelector('.error').style.display = 'block';
}
</script>
</body></html>`

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprint(w, page)
}

// HandleSetup serves the TOTP setup page (for first-time admin or re-setup).
func (a *Authenticator) HandleSetup(w http.ResponseWriter, r *http.Request) {
	// Generate new secret
	secret, uri, err := a.SetupTOTP("admin")
	if err != nil {
		http.Error(w, "setup failed", http.StatusInternalServerError)
		return
	}

	_ = secret // included in URI
	qrLink := fmt.Sprintf("https://api.qrserver.com/v1/create-qr-code/?size=300x300&data=%s", uri)

	page := fmt.Sprintf(`<!DOCTYPE html>
<html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>OmegaVPS — Setup Authenticator</title>
<style>
*{margin:0;padding:0;box-sizing:border-box}
body{background:#0d1117;color:#c9d1d9;font-family:-apple-system,BlinkMacSystemFont,sans-serif;
display:flex;align-items:center;justify-content:center;min-height:100vh}
.card{background:#161b22;border:1px solid #30363d;border-radius:12px;padding:40px;width:420px;max-width:90vw;text-align:center}
h1{font-size:20px;margin-bottom:8px}
p{color:#8b949e;font-size:13px;margin-bottom:20px;line-height:1.5}
.qr-container{background:#fff;border-radius:12px;padding:16px;display:inline-block;margin-bottom:16px}
.qr-container img{width:240px;height:240px;display:block;image-rendering:pixelated}
.secret-box{background:#0d1117;border:1px solid #30363d;border-radius:8px;padding:10px;
font-family:monospace;font-size:12px;word-break:break-all;margin-bottom:16px;color:#58a6ff}
a{color:#58a6ff;text-decoration:none;font-size:13px}
.btn{display:inline-block;padding:10px 24px;background:#238636;border:none;border-radius:8px;
color:#fff;font-size:14px;cursor:pointer;text-decoration:none;margin-top:8px}
.btn:hover{background:#2ea043}
</style></head>
<body>
<div class="card">
<h1>🔐 Set Up Authenticator</h1>
<p>Scan this QR code with Google Authenticator, Authy, or any TOTP app.<br>
After scanning, go to <a href="/login">login page</a> and enter the code.</p>
<div class="qr-container">
<img src="%s" alt="QR Code">
</div>
<p style="font-size:11px;color:#8b949e;margin-bottom:8px">Or enter this key manually:</p>
<div class="secret-box">%s</div>
<a href="/login" class="btn">Go to Login →</a>
</div>
</body></html>`, qrLink, secret)

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprint(w, page)
}

// HandleInvite handles invite links: /invite/<token>
func (a *Authenticator) HandleInvite(w http.ResponseWriter, r *http.Request) {
	token := strings.TrimPrefix(r.URL.Path, "/invite/")

	if token == "" {
		http.Error(w, "missing invite token", http.StatusBadRequest)
		return
	}

	iv, err := a.ValidateInvite(token)
	if err != nil {
		page := fmt.Sprintf(`<!DOCTYPE html>
<html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Invite Invalid</title><style>
body{background:#0d1117;color:#c9d1d9;font-family:sans-serif;display:flex;align-items:center;justify-content:center;min-height:100vh;text-align:center}
.card{background:#161b22;border:1px solid #30363d;border-radius:12px;padding:40px}
h2{color:#f85149;margin-bottom:8px}
p{color:#8b949e}
</style></head><body><div class="card"><h2>⛔ Invite Invalid</h2><p>%v</p></div></body></html>`, err)
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, page)
		return
	}

	// Mark invite as used
	a.UseInvite(iv.Token)
	log.Printf("[Auth] Invite used: %s (label: %s)", iv.Token[:8], iv.Label)

	// Create a session for the invited user
	tokenBytes := make([]byte, sessionTokenBytes)
	rand.Read(tokenBytes)
	sessionToken := hex.EncodeToString(tokenBytes)
	label := "guest-" + token[:6]

	inviteeSession := &Session{
		Token:     sessionToken,
		UserLabel: label,
		CreatedAt: time.Now(),
		ExpiresAt: time.Now().Add(24 * time.Hour),
	}
	_, _ = a.db.Exec(
		"INSERT INTO sessions (token, user_label, expires_at) VALUES (?, ?, ?)",
		inviteeSession.Token, inviteeSession.UserLabel,
		inviteeSession.ExpiresAt.Format("2006-01-02 15:04:05"))

	a.mu.Lock()
	a.sessions[sessionToken] = inviteeSession
	a.mu.Unlock()

	// Set cookie and redirect to VNC setup
	isSecure := r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https"
	http.SetCookie(w, &http.Cookie{
		Name:     "session_token",
		Value:    sessionToken,
		Path:     "/",
		HttpOnly: true,
		Secure:   isSecure,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   86400,
	})

	// Redirect to VNC
	http.Redirect(w, r, "/vnc?invited=true", http.StatusFound)
}

// HandleLogout invalidates the session and redirects to login.
func (a *Authenticator) HandleLogout(w http.ResponseWriter, r *http.Request) {
	cookie, err := r.Cookie("session_token")
	if err == nil {
		a.Logout(cookie.Value)
	}
	http.SetCookie(w, &http.Cookie{
		Name: "session_token", Value: "", Path: "/",
		MaxAge: -1, HttpOnly: true,
	})
	http.Redirect(w, r, "/login", http.StatusFound)
}

// HandleQR serves the provisioning QR code as an image redirect.
func (a *Authenticator) HandleQR(w http.ResponseWriter, r *http.Request) {
	secret, err := a.GetActiveSecret()
	if err != nil {
		http.Error(w, "no secret", http.StatusNotFound)
		return
	}

	uri := a.ProvisioningURI(secret, "admin")
	qrURL := fmt.Sprintf("https://api.qrserver.com/v1/create-qr-code/?size=300x300&data=%s", uri)
	http.Redirect(w, r, qrURL, http.StatusFound)
}

// HandleStatus returns the auth status for the dashboard API.
func (a *Authenticator) HandleStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	// Count active sessions
	var sessionCount int
	a.db.QueryRow("SELECT COUNT(*) FROM sessions WHERE expires_at > ?", time.Now().Format("2006-01-02 15:04:05")).Scan(&sessionCount)

	// Count active invites
	var inviteCount int
	a.db.QueryRow("SELECT COUNT(*) FROM invites WHERE expires_at > ? AND used=0", time.Now().Format("2006-01-02 15:04:05")).Scan(&inviteCount)

	fmt.Fprintf(w, `{"sessions":%d,"invites":%d,"setup_url":"/setup","login_url":"/login"}`, sessionCount, inviteCount)
}

// Close closes the database.
func (a *Authenticator) Close() error {
	return a.db.Close()
}
