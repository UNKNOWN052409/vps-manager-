// Package identity manages node identity — the persistent unique identifier
// for this agent across restarts, reconnections, and network changes.
package identity

import (
	"crypto"
	"time"
)

// Identity holds the persistent node identity.
type Identity struct {
	// NodeID is the globally unique identifier for this node.
	NodeID string `json:"node_id"`

	// MachineID is a hardware-bound identifier (stable across reinstalls).
	MachineID string `json:"machine_id,omitempty"`

	// PublicKey is the node's public key for cryptographic operations.
	PublicKey crypto.PublicKey `json:"-"`

	// CreatedAt is when this identity was first created.
	CreatedAt time.Time `json:"created_at"`

	// LastSeen is the last time this identity was used.
	LastSeen time.Time `json:"last_seen,omitempty"`

	// Labels are user-defined tags for this node.
	Labels map[string]string `json:"labels,omitempty"`
}

// Manager controls the node identity lifecycle.
type Manager interface {
	// Identity returns the current identity.
	Identity() *Identity

	// NodeID returns the node ID (shortcut).
	NodeID() string

	// Generate creates a new identity (first run).
	Generate() (*Identity, error)

	// Load reads the persisted identity.
	Load() (*Identity, error)

	// Save persists the identity to storage.
	Save(id *Identity) error

	// Sign signs data with the node's private key.
	Sign(data []byte) ([]byte, error)

	// Verify verifies a signature against the node's public key.
	Verify(data, sig []byte) bool

	// Rotate generates a new key pair (certificate rotation).
	Rotate() error
}

// Store persists identity data.
type Store interface {
	// ReadIdentity loads the stored identity.
	ReadIdentity() (*Identity, error)

	// WriteIdentity saves the identity.
	WriteIdentity(id *Identity) error

	// ReadKey reads the private key.
	ReadKey() ([]byte, error)

	// WriteKey saves the private key.
	WriteKey(data []byte) error
}
