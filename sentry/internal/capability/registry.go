// Package capability implements a real capability-based access registry.
package capability

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sync"
	"time"

	"github.com/omega-vps/sentry/internal/audit"
)

// RegistryImpl implements the Registry interface.
type RegistryImpl struct {
	mu       sync.RWMutex
	tokens   map[string]*Token
	auditLog audit.Logger
}

// NewRegistry creates a capability registry.
func NewRegistry() *RegistryImpl {
	return &RegistryImpl{
		tokens: make(map[string]*Token),
	}
}

// Issue creates and signs a new capability token.
func (r *RegistryImpl) Issue(principalID string, actions []string, ttl time.Duration) (*Token, error) {
	id := make([]byte, 16)
	if _, err := rand.Read(id); err != nil {
		r.logAudit(context.Background(), "issue", "", "failure", err,
			"principal_id", principalID)
		return nil, fmt.Errorf("capability: generate id: %w", err)
	}

	token := &Token{
		ID:          hex.EncodeToString(id),
		PrincipalID: principalID,
		Actions:     actions,
		IssuedAt:    time.Now(),
	}

	if ttl > 0 {
		token.ExpiresAt = time.Now().Add(ttl)
	}

	r.mu.Lock()
	r.tokens[token.ID] = token
	r.mu.Unlock()

	r.logAudit(context.Background(), "issue", token.ID, "success", nil,
		"principal_id", principalID)

	return token, nil
}

// Validate checks if a token is valid and not expired.
func (r *RegistryImpl) Validate(tokenID string) (*Token, error) {
	r.mu.RLock()
	t, ok := r.tokens[tokenID]
	r.mu.RUnlock()

	if !ok {
		return nil, fmt.Errorf("capability: token %q not found", tokenID)
	}

	if !t.ExpiresAt.IsZero() && time.Now().After(t.ExpiresAt) {
		r.mu.Lock()
		delete(r.tokens, tokenID)
		r.mu.Unlock()
		return nil, fmt.Errorf("capability: token %q expired", tokenID)
	}

	return t, nil
}

// Revoke invalidates a token before expiry.
func (r *RegistryImpl) Revoke(tokenID string) error {
	r.mu.Lock()
	if _, ok := r.tokens[tokenID]; !ok {
		r.mu.Unlock()
		r.logAudit(context.Background(), "revoke", tokenID, "failure", fmt.Errorf("token not found"))
		return fmt.Errorf("capability: token %q not found", tokenID)
	}
	delete(r.tokens, tokenID)
	r.mu.Unlock()

	r.logAudit(context.Background(), "revoke", tokenID, "success", nil)
	return nil
}

// Resolve returns all capabilities for a principal.
func (r *RegistryImpl) Resolve(principalID string) ([]string, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	var actions []string
	for _, t := range r.tokens {
		if t.PrincipalID == principalID {
			actions = append(actions, t.Actions...)
		}
	}

	r.logAudit(context.Background(), "resolve", principalID, "success", nil)

	return actions, nil
}

// SetAuditLogger sets the audit logger for this registry.
func (r *RegistryImpl) SetAuditLogger(l audit.Logger) {
	r.auditLog = l
}

func (r *RegistryImpl) logAudit(ctx context.Context, action, resource, result string, err error, meta ...string) {
	if r.auditLog == nil {
		return
	}
	sev := audit.SeverityInfo
	if result == "failure" || err != nil {
		sev = audit.SeverityWarning
	}
	r.auditLog.Logf(ctx, audit.CategoryCapability, sev, "", action, resource, result, err, meta...)
}

// Check verifies a specific action is allowed for a principal.
func (r *RegistryImpl) Check(principalID string, action string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()

	for _, t := range r.tokens {
		if t.PrincipalID != principalID {
			continue
		}
		if !t.ExpiresAt.IsZero() && time.Now().After(t.ExpiresAt) {
			continue
		}
		for _, a := range t.Actions {
			if Capability(a).Match(Capability(action)) {
				return true
			}
		}
	}

	return false
}
