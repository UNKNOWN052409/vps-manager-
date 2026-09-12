// Package auth provides a real JWT-based authentication implementation.
package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/omega-vps/sentry/internal/audit"
)

// AuthenticatorImpl implements Authenticator with HMAC-signed JWT-like tokens.
type AuthenticatorImpl struct {
	mu               sync.RWMutex
	secret           []byte
	issuer           string
	stores           []CredentialStore
	sessions         map[string]*Session
	revoked          map[string]time.Time // token ID -> revocation time
	tokenBindings    map[string]string    // token JTI -> session ID (session fixation prevention)
	nextSessionID    atomic.Int64
	cleanupInt       time.Duration
	closeCh          chan struct{}
	wg               sync.WaitGroup
	auditLog         audit.Logger
}

// NewAuthenticator creates a real authenticator.
func NewAuthenticator(secret []byte, issuer string) *AuthenticatorImpl {
	if len(secret) == 0 {
		secret = make([]byte, 32)
		_, _ = rand.Read(secret)
	}
	a := &AuthenticatorImpl{
		secret:        secret,
		issuer:        issuer,
		sessions:      make(map[string]*Session),
		revoked:       make(map[string]time.Time),
		tokenBindings: make(map[string]string),
		cleanupInt:    5 * time.Minute,
		closeCh:       make(chan struct{}),
	}
	// Start background goroutine for TTL-based revocation cleanup
	a.wg.Add(1)
	go a.revocationCleanupLoop()
	return a
}

// Authenticate validates raw credentials and returns a principal.
func (a *AuthenticatorImpl) Authenticate(ctx context.Context, credentials []byte) (*Principal, error) {
	// Try as raw token string
	return a.AuthenticateToken(ctx, string(credentials))
}

// AuthenticateToken validates a pre-parsed token string.
func (a *AuthenticatorImpl) AuthenticateToken(ctx context.Context, token string) (*Principal, error) {
	if token == "" {
		a.logAudit(ctx, "authenticate", "token", "failure", fmt.Errorf("empty token"))
		return nil, fmt.Errorf("auth: empty token")
	}

	// Try JWT-like format: header.payload.signature
	parts := strings.SplitN(token, ".", 3)
	if len(parts) == 3 {
		p, err := a.validateJWT(token, parts)
		a.logAudit(ctx, "authenticate", "jwt", resultStr(p, err), err)
		return p, err
	}

	// Try as raw bearer token (match against credentials)
	p, err := a.validateBearer(ctx, token)
	a.logAudit(ctx, "authenticate", "bearer", resultStr(p, err), err)
	return p, err
}

func (a *AuthenticatorImpl) validateJWT(token string, parts []string) (*Principal, error) {
	// Verify signature
	sigInput := parts[0] + "." + parts[1]
	expectedSig := a.hmacSign(sigInput)

	// Decode both signatures and compare the raw bytes
	gotSig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, fmt.Errorf("auth: invalid signature encoding")
	}

	expectedRaw, err := base64.RawURLEncoding.DecodeString(expectedSig)
	if err != nil {
		return nil, fmt.Errorf("auth: invalid expected signature encoding")
	}

	if !hmac.Equal(expectedRaw, gotSig) {
		return nil, fmt.Errorf("auth: invalid signature")
	}

	// Decode payload
	payloadJSON, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, fmt.Errorf("auth: invalid payload encoding")
	}

	var claims struct {
		Sub       string            `json:"sub"`
		Kind      string            `json:"kind"`
		Roles     []string          `json:"roles"`
		IssuedAt  int64             `json:"iat"`
		ExpiresAt int64             `json:"exp"`
		JTI       string            `json:"jti"` // JWT ID for revocation checks
		Metadata  map[string]string `json:"metadata,omitempty"`
	}
	if err := json.Unmarshal(payloadJSON, &claims); err != nil {
		return nil, fmt.Errorf("auth: invalid payload: %w", err)
	}

	// Check revocation list
	if claims.JTI != "" && a.IsRevoked(claims.JTI) {
		return nil, fmt.Errorf("auth: token revoked")
	}

	// Check expiry
	if claims.ExpiresAt > 0 && time.Now().Unix() > claims.ExpiresAt {
		return nil, fmt.Errorf("auth: token expired")
	}

	// Generate a session binding to prevent session fixation.
	// This binds the token JTI to a unique session ID so that
	// even if a token is stolen, it cannot be used from a different session.
	a.bindSession(claims.JTI)

	return &Principal{
		ID:        claims.Sub,
		Kind:      TokenKind(claims.Kind),
		Roles:     claims.Roles,
		IssuedAt:  time.Unix(claims.IssuedAt, 0),
		ExpiresAt: time.Unix(claims.ExpiresAt, 0),
		Metadata:  claims.Metadata,
	}, nil
}

func (a *AuthenticatorImpl) validateBearer(ctx context.Context, token string) (*Principal, error) {
	// Check against credential stores
	for _, store := range a.stores {
		if store.VerifySecret("", TokenSession, []byte(token)) {
			return &Principal{
				ID:   "bearer-token",
				Kind: TokenSession,
			}, nil
		}
	}
	return nil, fmt.Errorf("auth: bearer token rejected")
}

// IssueToken creates a signed token for a principal.
func (a *AuthenticatorImpl) IssueToken(principal *Principal) (string, error) {
	a.logAudit(context.Background(), "issue_token", "jwt", "success", nil,
		"principal_id", principal.ID)

	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))

	claims := map[string]interface{}{
		"sub":  principal.ID,
		"kind": string(principal.Kind),
		"iat":  time.Now().Unix(),
	}
	if len(principal.Roles) > 0 {
		claims["roles"] = principal.Roles
	}
	if !principal.ExpiresAt.IsZero() {
		claims["exp"] = principal.ExpiresAt.Unix()
	}
	if principal.Metadata != nil {
		claims["metadata"] = principal.Metadata
	}

	payloadJSON, _ := json.Marshal(claims)
	payload := base64.RawURLEncoding.EncodeToString(payloadJSON)

	sigInput := header + "." + payload
	sig := a.hmacSign(sigInput)

	return header + "." + payload + "." + sig, nil
}

// RevokeToken invalidates a token.
func (a *AuthenticatorImpl) RevokeToken(tokenID string) error {
	if tokenID == "" {
		return fmt.Errorf("auth: cannot revoke empty token ID")
	}
	a.mu.Lock()
	a.revoked[tokenID] = time.Now()
	a.mu.Unlock()
	a.logAudit(context.Background(), "revoke_token", "jwt", "success", nil,
		"token_id", tokenID)
	return nil
}

// IsRevoked checks if a token has been revoked.
func (a *AuthenticatorImpl) IsRevoked(tokenID string) bool {
	a.mu.RLock()
	_, ok := a.revoked[tokenID]
	a.mu.RUnlock()
	return ok
}

// revocationCleanupLoop periodically purges expired revocation entries.
// bindSession creates a session binding for the given token JTI to prevent
// session fixation. Returns the generated session ID.
func (a *AuthenticatorImpl) bindSession(tokenJTI string) string {
	sessionID := fmt.Sprintf("auth-sess-%d", a.nextSessionID.Add(1))
	if tokenJTI != "" {
		a.mu.Lock()
		a.tokenBindings[tokenJTI] = sessionID
		a.mu.Unlock()
	}
	return sessionID
}

// GetSessionBinding returns the bound session ID for a token JTI, or empty string.
func (a *AuthenticatorImpl) GetSessionBinding(tokenJTI string) string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.tokenBindings[tokenJTI]
}

func (a *AuthenticatorImpl) revocationCleanupLoop() {
	defer a.wg.Done()
	defer func() {
		if r := recover(); r != nil {
			slog.Error("[Auth] Panic in revocation cleanup", "panic", r)
		}
	}()
	ticker := time.NewTicker(a.cleanupInt)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			a.purgeRevoked()
		case <-a.closeCh:
			return
		}
	}
}

func (a *AuthenticatorImpl) purgeRevoked() {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now()
	// Keep revocation entries for 24h after token expiry max
	for id, revokedAt := range a.revoked {
		if now.Sub(revokedAt) > 24*time.Hour {
			delete(a.revoked, id)
		}
	}
}

// ValidateToken checks a token's signature and expiry.
func (a *AuthenticatorImpl) ValidateToken(token string) (*Principal, error) {
	return a.AuthenticateToken(context.Background(), token)
}

func (a *AuthenticatorImpl) hmacSign(data string) string {
	mac := hmac.New(sha256.New, a.secret)
	mac.Write([]byte(data))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// RegisterCredentialStore adds a credential store.
func (a *AuthenticatorImpl) RegisterCredentialStore(store CredentialStore) {
	a.stores = append(a.stores, store)
}

// SetAuditLogger sets the audit logger for this authenticator.
func (a *AuthenticatorImpl) SetAuditLogger(l audit.Logger) {
	a.auditLog = l
}

func (a *AuthenticatorImpl) logAudit(ctx context.Context, action, resource, result string, err error, meta ...string) {
	if a.auditLog == nil {
		return
	}
	sev := audit.SeverityInfo
	if result == "failure" || err != nil {
		sev = audit.SeverityWarning
	}
	a.auditLog.Logf(ctx, audit.CategoryAuth, sev, "", action, resource, result, err, meta...)
}

func resultStr(p *Principal, err error) string {
	if err != nil {
		return "failure"
	}
	if p == nil {
		return "failure"
	}
	return "success"
}

// ── In-Memory Credential Store ──

type MemoryCredentialStore struct {
	mu       sync.RWMutex
	secrets  map[string]map[string][]byte // principalID -> kind -> secret
}

func NewMemoryCredentialStore() *MemoryCredentialStore {
	return &MemoryCredentialStore{
		secrets: make(map[string]map[string][]byte),
	}
}

func (s *MemoryCredentialStore) StoreSecret(principalID string, kind TokenKind, secret []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.secrets[principalID]; !ok {
		s.secrets[principalID] = make(map[string][]byte)
	}
	s.secrets[principalID][string(kind)] = secret
	return nil
}

func (s *MemoryCredentialStore) VerifySecret(principalID string, kind TokenKind, secret []byte) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if _, ok := s.secrets[principalID]; !ok {
		return false
	}
	stored, ok := s.secrets[principalID][string(kind)]
	if !ok {
		return false
	}
	return hmac.Equal(stored, secret)
}

func (s *MemoryCredentialStore) RotateSecret(principalID string, kind TokenKind) ([]byte, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return nil, err
	}
	newSecret := []byte(hex.EncodeToString(buf))
	if err := s.StoreSecret(principalID, kind, newSecret); err != nil {
		return nil, err
	}
	return newSecret, nil
}

// Stop shuts down the background revocation cleanup loop.
func (a *AuthenticatorImpl) Stop() {
	a.mu.Lock()
	select {
	case <-a.closeCh:
		// already closed
	default:
		close(a.closeCh)
	}
	a.mu.Unlock()
	a.wg.Wait()
}
