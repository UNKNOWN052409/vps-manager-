// Package capability implements capability-based access tokens.
// Each capability grants a specific action on a specific resource.
// Capabilities are hierarchical: a "file:read:/data/*" capability
// implies access to all files under /data/.
package capability

import (
	"time"
)

// Token represents a capability token — a typed, signed permission grant.
type Token struct {
	ID          string    `json:"id"`
	PrincipalID string    `json:"principal_id"`
	Actions     []string  `json:"actions"`     // "exec:uptime", "file:read:/var/log/*"
	IssuedAt    time.Time `json:"issued_at"`
	ExpiresAt   time.Time `json:"expires_at,omitempty"`
	ParentID    string    `json:"parent_id,omitempty"` // for delegated tokens
	Signature   []byte    `json:"signature,omitempty"`
}

// Registry manages capability tokens.
type Registry interface {
	// Issue creates and signs a new capability token.
	Issue(principalID string, actions []string, ttl time.Duration) (*Token, error)

	// Validate checks if a token is valid and not expired.
	Validate(tokenID string) (*Token, error)

	// Revoke invalidates a token before expiry.
	Revoke(tokenID string) error

	// Resolve returns all capabilities for a principal
	// (aggregates all tokens issued to them).
	Resolve(principalID string) ([]string, error)

	// Check verifies a specific action is allowed for a principal.
	Check(principalID string, action string) bool
}

// Store persists capability tokens.
type Store interface {
	// Save persists a token.
	Save(t *Token) error

	// Load retrieves a token by ID.
	Load(id string) (*Token, error)

	// ListByPrincipal returns all tokens for a principal.
	ListByPrincipal(principalID string) ([]*Token, error)

	// Delete removes a token.
	Delete(id string) error

	// PurgeExpired removes expired tokens.
	PurgeExpired() (int, error)
}

// Capability describes a single capability string.
// Format: "<domain>:<action>:<resource>"
// Examples:
//   - "exec:cmd:uptime"
//   - "file:read:/var/log/*"
//   - "system:action:shutdown"
type Capability string

// Match checks if this capability matches a required capability.
// Supports wildcard: "file:*" matches any file action.
func (c Capability) Match(required Capability) bool {
	// Simple glob: * matches anything in that segment
	return matchGlob(string(c), string(required))
}

func matchGlob(pattern, target string) bool {
	// Fast path: exact match or full wildcard
	if pattern == target || pattern == "*" {
		return true
	}

	pp := []rune(pattern)
	tt := []rune(target)
	i, j := 0, 0
	for i < len(pp) && j < len(tt) {
		if pp[i] == '*' {
			i++
			// '*' at end of pattern matches everything remaining
			if i >= len(pp) {
				return true
			}
			// Match until we find the next pattern segment
			// This handles both segment wildcards (match to ':') and prefix wildcards
			nextSep := false
			skip := i
			for skip < len(pp) && pp[skip] == ':' {
				skip++
				nextSep = true
			}
			for j < len(tt) {
				if nextSep && tt[j] == ':' {
					// Advance past ':' in target to match pattern position
					j++
					for skip > i {
						i++
						skip--
					}
					// Back to i pointing at char after wildcard's segment separator(s)
					break
				}
				if !nextSep && tt[j] == pp[i] {
					break
				}
				j++
			}
		} else if pp[i] == tt[j] {
			i++
			j++
		} else {
			return false
		}
	}
	// If pattern has trailing ':' or '*' sequences, skip over them
	for i < len(pp) && (pp[i] == '*' || pp[i] == ':') {
		i++
	}
	return i >= len(pp) && j >= len(tt)
}
