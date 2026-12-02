// Package state manages agent state — persisting and restoring the agent's
// operational state across restarts. Includes workload state, session state,
// identity state, and configuration state.
package state

import (
	"context"
	"time"
)

// Entry is a single state entry.
type Entry struct {
	Key       string    `json:"key"`
	Value     []byte    `json:"value"`
	Version   int64     `json:"version"`
	UpdatedAt time.Time `json:"updated_at"`
	ExpiresAt time.Time `json:"expires_at,omitempty"`
}

// Store persists state data.
type Store interface {
	// Get retrieves a state entry.
	Get(ctx context.Context, key string) (*Entry, error)

	// Set stores a state entry.
	Set(ctx context.Context, key string, value []byte) error

	// SetWithExpiry stores with a TTL.
	SetWithExpiry(ctx context.Context, key string, value []byte, ttl time.Duration) error

	// Delete removes a state entry.
	Delete(ctx context.Context, key string) error

	// List returns all keys with the given prefix.
	List(ctx context.Context, prefix string) ([]string, error)

	// PurgeExpired removes expired entries.
	PurgeExpired(ctx context.Context) (int, error)

	// Close shuts down the state store.
	Close() error
}

// Manager controls agent state.
type Manager interface {
	// Save persists the agent state.
	Save(ctx context.Context) error

	// Load restores the agent state.
	Load(ctx context.Context) error

	// Reset clears all state.
	Reset(ctx context.Context) error

	// Snapshot returns a point-in-time state snapshot.
	Snapshot() map[string]interface{}
}

// Key prefixes for state storage.
const (
	PrefixWorkload    = "workload/"
	PrefixSession     = "session/"
	PrefixIdentity    = "identity/"
	PrefixMetrics     = "metrics/"
	PrefixConfig      = "config/"
	PrefixPlugin      = "plugin/"
	PrefixRecovery    = "recovery/"
	PrefixSecret      = "secret/"
)
