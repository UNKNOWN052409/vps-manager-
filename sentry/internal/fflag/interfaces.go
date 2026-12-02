// Package fflag provides the feature flag engine for Fabric Runtime.
// Feature flags allow dynamic toggling of capabilities at runtime
// without code changes or restart. Supports gradual rollouts,
// A/B testing, and emergency kill-switches.
package fflag

import (
	"context"
	"time"
)

// Flag describes a feature flag.
type Flag struct {
	// Name is the flag identifier.
	Name string

	// Description explains what this flag controls.
	Description string

	// Enabled is the current state.
	Enabled bool

	// Owner is the team or person responsible.
	Owner string

	// CreatedAt is when the flag was created.
	CreatedAt time.Time

	// UpdatedAt is when the flag was last modified.
	UpdatedAt time.Time

	// Rules for conditional evaluation.
	Rules []Rule

	// Metadata for tracking and reporting.
	Metadata map[string]string
}

// Rule defines a condition for flag evaluation.
type Rule struct {
	// Attribute is the context attribute to match (e.g., "node_id", "group", "version").
	Attribute string

	// Operator is the comparison operator.
	Operator Operator

	// Values to match against.
	Values []string

	// Result when this rule matches.
	Result bool
}

// Operator for rule matching.
type Operator string

const (
	OpIn         Operator = "in"
	OpNotIn      Operator = "not_in"
	OpContains   Operator = "contains"
	OpStartsWith Operator = "starts_with"
	OpEndsWith   Operator = "ends_with"
	OpRegex      Operator = "regex"
	OpAll        Operator = "all" // matches everything
)

// Store persists feature flag state.
type Store interface {
	// GetFlag retrieves a flag by name.
	GetFlag(name string) (*Flag, error)

	// SetFlag saves a flag.
	SetFlag(f *Flag) error

	// DeleteFlag removes a flag.
	DeleteFlag(name string) error

	// ListFlags returns all flags.
	ListFlags() ([]*Flag, error)
}

// Engine evaluates feature flags.
type Engine interface {
	// IsEnabled checks if a flag is enabled.
	IsEnabled(ctx context.Context, name string, attrs map[string]string) bool

	// GetFlag returns the flag definition.
	GetFlag(name string) (*Flag, bool)

	// SetFlag creates or updates a flag.
	SetFlag(f *Flag) error

	// DeleteFlag removes a flag.
	DeleteFlag(name string) error

	// ListFlags returns all registered flags.
	ListFlags() []*Flag

	// Watch returns a channel of flag changes.
	Watch(ctx context.Context) <-chan FlagChange
}

// FlagChange describes a flag state change.
type FlagChange struct {
	Name      string
	OldValue  bool
	NewValue  bool
	Timestamp time.Time
}
