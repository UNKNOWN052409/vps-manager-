// Package secrets manages sensitive data — API keys, tokens, passwords.
// Supports multiple backends: environment variables, files, and future
// vault/HashiCorp Vault integrations. All secrets are handled in memory
// only and never logged.
package secrets

import (
	"context"
	"time"
)

// Secret is a stored secret value.
type Secret struct {
	ID        string    `json:"id"`
	Value     []byte    `json:"-"`
	Labels    map[string]string `json:"labels,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at,omitempty"`
	Version   int       `json:"version"`
}

// Backend stores and retrieves secrets.
type Backend interface {
	// Get retrieves a secret by key.
	Get(ctx context.Context, key string) (*Secret, error)

	// Set stores a secret.
	Set(ctx context.Context, key string, value []byte) error

	// Delete removes a secret.
	Delete(ctx context.Context, key string) error

	// List returns all secret keys.
	List(ctx context.Context) ([]string, error)
}

// Manager controls access to secrets.
type Manager interface {
	// Get retrieves a secret value.
	Get(ctx context.Context, key string) ([]byte, error)

	// GetString retrieves a secret as a string.
	GetString(ctx context.Context, key string) (string, error)

	// Set stores a secret.
	Set(ctx context.Context, key string, value []byte) error

	// Delete removes a secret.
	Delete(ctx context.Context, key string) error

	// RegisterBackend adds a secret backend with priority.
	RegisterBackend(priority int, backend Backend)

	// Rotate replaces a secret with a new random value.
	Rotate(ctx context.Context, key string) ([]byte, error)
}

// Known secret keys used across the system.
const (
	KeyAuthToken       = "auth_token"
	KeyLightningToken  = "lightning_token"
	KeyColabAPIKey     = "colab_api_key"
	KeyWireGuardKey    = "wireguard_private_key"
	KeyTLSCert         = "tls_cert"
	KeyTLSKey          = "tls_private_key"
	KeyIdentityKey     = "identity_private_key"
)
