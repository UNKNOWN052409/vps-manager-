// Package auth provides authentication — verifying that a peer or request
// is who it claims to be.
package auth

import (
	"context"
	"time"
)

// TokenKind categorizes authentication tokens.
type TokenKind string

const (
	TokenSession   TokenKind = "session"   // JWT session token
	TokenAPISecret TokenKind = "api_secret" // long-lived API secret
	TokenInvite    TokenKind = "invite"     // one-time invite code
	TokenHeartbeat TokenKind = "heartbeat"  // heartbeat HMAC
)

// Principal represents an authenticated identity.
type Principal struct {
	ID        string    `json:"id"`
	Kind      TokenKind `json:"kind"`
	Roles     []string  `json:"roles"`
	IssuedAt  time.Time `json:"issued_at"`
	ExpiresAt time.Time `json:"expires_at,omitempty"`
	Metadata  map[string]string `json:"metadata,omitempty"`
}

// Authenticator verifies credentials and returns a principal.
type Authenticator interface {
	// Authenticate validates raw credentials and returns a principal.
	Authenticate(ctx context.Context, credentials []byte) (*Principal, error)

	// AuthenticateToken validates a pre-parsed token string.
	AuthenticateToken(ctx context.Context, token string) (*Principal, error)
}

// TokenIssuer creates signed tokens.
type TokenIssuer interface {
	// IssueToken creates a signed token for a principal.
	IssueToken(principal *Principal) (string, error)

	// RevokeToken invalidates a token before expiry.
	RevokeToken(tokenID string) error

	// ValidateToken checks a token's signature and expiry.
	ValidateToken(token string) (*Principal, error)
}

// CredentialStore manages credential material (secrets, keys, hashes).
type CredentialStore interface {
	// StoreSecret saves a secret for a principal.
	StoreSecret(principalID string, kind TokenKind, secret []byte) error

	// VerifySecret checks a secret against the stored value.
	VerifySecret(principalID string, kind TokenKind, secret []byte) bool

	// RotateSecret replaces a secret (returns new value).
	RotateSecret(principalID string, kind TokenKind) ([]byte, error)
}

// Session represents an active authenticated session.
type Session struct {
	ID           string
	Principal    *Principal
	CreatedAt    time.Time
	LastActivity time.Time
	RemoteAddr   string
	UserAgent    string
}

// SessionStore persists active sessions.
type SessionStore interface {
	// CreateSession records a new session.
	CreateSession(s *Session) error

	// GetSession retrieves a session by ID.
	GetSession(id string) (*Session, error)

	// DeleteSession removes a session.
	DeleteSession(id string) error

	// TouchActivity updates the last activity time.
	TouchActivity(id string) error

	// PurgeExpired removes expired sessions.
	PurgeExpired() (int, error)
}
