// Package session provides a real session manager implementation.
package session

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/omega-vps/sentry/internal/audit"
)

// Default limits
const (
	DefaultMaxSessionsPerPrincipal = 100
	DefaultIdleTimeout             = 30 * time.Minute
)

// ManagerImpl implements the Manager interface.
type ManagerImpl struct {
	mu                      sync.RWMutex
	sessions                map[string]*Session
	listeners               []func(Event)
	authzCheck              func(principalID string, action, resourceType string) error
	auditLog                audit.Logger
	maxSessionsPerPrincipal int
	idleTimeout             time.Duration
	closeCh                 chan struct{}
	wg                      sync.WaitGroup
	stopOnce                sync.Once
}

// NewManager creates a session manager.
func NewManager() *ManagerImpl {
	return NewManagerWithLimits(DefaultMaxSessionsPerPrincipal, DefaultIdleTimeout)
}

// NewManagerWithLimits creates a session manager with custom limits.
func NewManagerWithLimits(maxSessions int, idleTimeout time.Duration) *ManagerImpl {
	if maxSessions <= 0 {
		maxSessions = DefaultMaxSessionsPerPrincipal
	}
	if idleTimeout <= 0 {
		idleTimeout = DefaultIdleTimeout
	}
	m := &ManagerImpl{
		sessions:                make(map[string]*Session),
		maxSessionsPerPrincipal: maxSessions,
		idleTimeout:             idleTimeout,
		closeCh:                 make(chan struct{}),
	}
	m.wg.Add(1)
	go m.idleTimeoutLoop()
	return m
}

// NewManagerWithAuthz creates a session manager with authorization integration.
func NewManagerWithAuthz(authzCheck func(principalID string, action, resourceType string) error) *ManagerImpl {
	m := NewManager()
	m.authzCheck = authzCheck
	return m
}



// SetAuthzCheck sets the authorization check function (used during bootstrap wiring).
func (m *ManagerImpl) SetAuthzCheck(check func(principalID string, action, resourceType string) error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.authzCheck = check
}

// Create starts a new session.
func (m *ManagerImpl) Create(ctx context.Context, sess *Session) error {
	if sess == nil {
		m.logAudit(ctx, "create", "", "failure", fmt.Errorf("nil session"))
		return fmt.Errorf("session: nil session")
	}
	if sess.ID == "" {
		if id, err := generateSecureID(); err == nil {
			sess.ID = "sess-" + id
		} else {
			sess.ID = fmt.Sprintf("sess-%d", time.Now().UnixNano())
		}
	}

	// Copy security context from principal if present
	if sess.SecurityCtx == nil && sess.PrincipalID != "" {
		sess.SecurityCtx = &SecurityContext{
			PrincipalID: sess.PrincipalID,
		}
	}

	// Enforce max sessions per principal
	if sess.PrincipalID != "" {
		m.mu.RLock()
		count := 0
		for _, s := range m.sessions {
			if s.PrincipalID == sess.PrincipalID {
				count++
			}
		}
		m.mu.RUnlock()
		if count >= m.maxSessionsPerPrincipal {
			return fmt.Errorf("session: principal %q has reached max sessions (%d)", sess.PrincipalID, m.maxSessionsPerPrincipal)
		}
	}

	sess.CreatedAt = time.Now()
	sess.LastActive = time.Now()
	sess.State = StateActive

	m.mu.Lock()
	m.sessions[sess.ID] = sess
	m.mu.Unlock()

	m.emitEvent(Event{
		SessionID: sess.ID,
		Type:      EventCreated,
		Timestamp: time.Now(),
	})

	m.logAudit(ctx, "create", sess.ID, "success", nil,
		"type", string(sess.Type),
		"principal", sess.PrincipalID,
	)

	return nil
}

// Get retrieves a session by ID.
func (m *ManagerImpl) Get(id string) (*Session, error) {
	m.mu.RLock()
	s, ok := m.sessions[id]
	m.mu.RUnlock()

	if !ok {
		return nil, fmt.Errorf("session: %q not found", id)
	}

	// Check expiry
	if !s.ExpiresAt.IsZero() && time.Now().After(s.ExpiresAt) {
		m.mu.Lock()
		delete(m.sessions, id)
		m.mu.Unlock()

		m.emitEvent(Event{
			SessionID: id,
			Type:      EventExpired,
			Timestamp: time.Now(),
		})

		return nil, fmt.Errorf("session: %q expired", id)
	}

	return s, nil
}

// List returns all sessions matching the filter.
func (m *ManagerImpl) List(filter Filter) ([]*Session, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var out []*Session
	for _, s := range m.sessions {
		if filter.PrincipalID != "" && s.PrincipalID != filter.PrincipalID {
			continue
		}
		if filter.Type != "" && s.Type != filter.Type {
			continue
		}
		if filter.State >= 0 && s.State != filter.State {
			continue
		}
		out = append(out, s)
	}

	// Apply limit/offset
	if filter.Offset > 0 && filter.Offset < len(out) {
		out = out[filter.Offset:]
	}
	if filter.Limit > 0 && filter.Limit < len(out) {
		out = out[:filter.Limit]
	}

	return out, nil
}

// ValidateAccess checks if a session is allowed to perform an action on a resource.
func (m *ManagerImpl) ValidateAccess(sessionID string, action, resourceType string) error {
	m.mu.RLock()
	s, ok := m.sessions[sessionID]
	m.mu.RUnlock()

	if !ok {
		return fmt.Errorf("session: %q not found", sessionID)
	}

	// If session has a SecurityContext with capabilities, check them first
	if s.SecurityCtx != nil && len(s.SecurityCtx.Capabilities) > 0 {
		for _, cap := range s.SecurityCtx.Capabilities {
			if cap == "*:*" || cap == action+":*" || cap == "*:"+resourceType || cap == action+":"+resourceType {
				return nil
			}
		}
	}

	// Fall through to authz checker if available
	if m.authzCheck != nil {
		principalID := s.PrincipalID
		if s.SecurityCtx != nil {
			principalID = s.SecurityCtx.PrincipalID
		}
		return m.authzCheck(principalID, action, resourceType)
	}

	// No authz checker and no matching capability — deny by default
	return fmt.Errorf("session: access denied: %s/%s not authorized", action, resourceType)
}

// Close terminates a session.
func (m *ManagerImpl) Close(id string) error {
	m.mu.Lock()
	s, ok := m.sessions[id]
	if ok {
		s.State = StateClosed
		delete(m.sessions, id)
	}
	m.mu.Unlock()

	if !ok {
		m.logAudit(context.Background(), "close", id, "failure", fmt.Errorf("session not found"))
		return fmt.Errorf("session: %q not found", id)
	}

	m.emitEvent(Event{
		SessionID: id,
		Type:      EventClosed,
		Timestamp: time.Now(),
	})

	m.logAudit(context.Background(), "close", id, "success", nil)

	return nil
}

// Touch updates the last active timestamp.
func (m *ManagerImpl) Touch(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	s, ok := m.sessions[id]
	if !ok {
		return fmt.Errorf("session: %q not found", id)
	}

	s.LastActive = time.Now()
	return nil
}

// Pause marks a session as paused (waiting for resume).
func (m *ManagerImpl) Pause(id string) error {
	m.logAudit(context.Background(), "pause", id, "success", nil)
	m.mu.Lock()
	s, ok := m.sessions[id]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("session: %q not found", id)
	}

	s.State = StatePaused
	m.mu.Unlock()

	m.emitEvent(Event{
		SessionID: id,
		Type:      EventPaused,
		Timestamp: time.Now(),
	})

	return nil
}

// Resume reactivates a paused session.
func (m *ManagerImpl) Resume(id string) error {
	m.logAudit(context.Background(), "resume", id, "success", nil)
	m.mu.Lock()
	s, ok := m.sessions[id]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("session: %q not found", id)
	}

	s.State = StateActive
	m.mu.Unlock()

	m.emitEvent(Event{
		SessionID: id,
		Type:      EventResumed,
		Timestamp: time.Now(),
	})

	return nil
}

// PurgeExpired removes expired sessions.
func (m *ManagerImpl) PurgeExpired() (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	now := time.Now()
	count := 0
	for id, s := range m.sessions {
		if !s.ExpiresAt.IsZero() && now.After(s.ExpiresAt) {
			delete(m.sessions, id)
			count++
		}
	}

	return count, nil
}

// Count returns the number of active sessions.
func (m *ManagerImpl) Count() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.sessions)
}

// Stop shuts down the background goroutine and closes all sessions.
func (m *ManagerImpl) Stop() {
	m.stopOnce.Do(func() {
		close(m.closeCh)
	})
	m.wg.Wait()
}

// OnEvent registers a callback for session events.
func (m *ManagerImpl) OnEvent(fn func(Event)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.listeners = append(m.listeners, fn)
}

// SetAuditLogger sets the audit logger for the session manager.
func (m *ManagerImpl) SetAuditLogger(l audit.Logger) {
	m.auditLog = l
}

// idleTimeoutLoop periodically purges sessions that have exceeded idle timeout.
func (m *ManagerImpl) idleTimeoutLoop() {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("[Session] Panic in idle timeout loop", "panic", r)
		}
	}()
	ticker := time.NewTicker(m.idleTimeout / 4)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			m.purgeIdleSessions()
		case <-m.closeCh:
			return
		}
	}
}

func (m *ManagerImpl) purgeIdleSessions() {
	m.mu.Lock()
	now := time.Now()
	var expired []string
	for id, s := range m.sessions {
		if now.Sub(s.LastActive) > m.idleTimeout {
			delete(m.sessions, id)
			expired = append(expired, id)
		}
	}
	m.mu.Unlock()

	// Fire events outside the lock. The WaitGroup is Add'ed per event so
	// every Done has a matching Add — the previous unbalanced counter made
	// Stop() panic on a negative WaitGroup after any expiry.
	for _, id := range expired {
		m.wg.Add(1)
		idCopy := id
		go func() {
			defer m.wg.Done()
			m.emitEvent(Event{
				SessionID: idCopy,
				Type:      EventExpired,
				Timestamp: time.Now(),
			})
		}()
	}
}

func (m *ManagerImpl) logAudit(ctx context.Context, action, resource, result string, err error, meta ...string) {
	if m.auditLog == nil {
		return
	}
	sev := audit.SeverityInfo
	if result == "failure" || err != nil {
		sev = audit.SeverityWarning
	}
	m.auditLog.Logf(ctx, audit.CategorySession, sev, "", action, resource, result, err, meta...)
}

func (m *ManagerImpl) emitEvent(e Event) {
	m.mu.RLock()
	listeners := make([]func(Event), len(m.listeners))
	copy(listeners, m.listeners)
	m.mu.RUnlock()

	for _, fn := range listeners {
		fn(e)
	}
}

// generateSecureID generates a cryptographically random hex string (32 bytes -> 64 hex chars).
func generateSecureID() (string, error) {
	b := make([]byte, 32)
	_, err := rand.Read(b)
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
