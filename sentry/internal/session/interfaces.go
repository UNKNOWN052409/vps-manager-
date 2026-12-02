// Package session manages active sessions — authenticated, stateful connections
// between a principal and the agent. Sessions persist across reconnects
// and support future roaming (migrate session to another agent).
package session

import (
	"context"
	"time"
)

// Type describes what kind of session this is.
type Type string

const (
	TypeCLI    Type = "cli"     // command-line session
	TypeStream Type = "stream"  // streaming session (terminal, file transfer)
	TypeAPI    Type = "api"     // REST/WebSocket API session
	TypeIPC    Type = "ipc"     // inter-process communication
)

// SecurityContext binds identity and authorization to a session.
type SecurityContext struct {
	PrincipalID  string   `json:"principal_id"`
	Roles        []string `json:"roles,omitempty"`
	Capabilities []string `json:"capabilities,omitempty"`
	RemoteAddr   string   `json:"remote_addr,omitempty"`
	TokenKind    string   `json:"token_kind,omitempty"`
}

// Session represents an active session.
type Session struct {
	ID             string            `json:"id"`
	Type           Type              `json:"type"`
	PrincipalID    string            `json:"principal_id"`
	CreatedAt      time.Time         `json:"created_at"`
	ExpiresAt      time.Time         `json:"expires_at,omitempty"`
	LastActive     time.Time         `json:"last_active"`
	State          State             `json:"state"`
	RemoteAddr     string            `json:"remote_addr,omitempty"`
	SecurityCtx    *SecurityContext  `json:"security_ctx,omitempty"`
	Metadata       map[string]string `json:"metadata,omitempty"`
	Token          string            `json:"-"` // associated auth token
}

// State tracks session lifecycle.
type State int

const (
	StateActive State = iota
	StatePaused  // disconnected, waiting for resume
	StateClosed
	StateExpired
)

func (s State) String() string {
	switch s {
	case StateActive:
		return "active"
	case StatePaused:
		return "paused"
	case StateClosed:
		return "closed"
	case StateExpired:
		return "expired"
	default:
		return "unknown"
	}
}

// Manager controls the session lifecycle.
type Manager interface {
	// Create starts a new session.
	Create(ctx context.Context, sess *Session) error

	// Get retrieves a session by ID.
	Get(id string) (*Session, error)

	// List returns all sessions matching the filter.
	List(filter Filter) ([]*Session, error)

	// ValidateAccess checks if this session is allowed to perform the given
	// action on the given resource type. Returns nil if allowed.
	ValidateAccess(sessionID string, action, resourceType string) error

	// Close terminates a session.
	Close(id string) error

	// Touch updates the last active timestamp.
	Touch(id string) error

	// Pause marks a session as paused (waiting for resume).
	Pause(id string) error

	// Resume reactivates a paused session.
	Resume(id string) error

	// PurgeExpired removes expired sessions.
	PurgeExpired() (int, error)

	// Count returns the number of active sessions.
	Count() int

	// OnEvent registers a callback for session events.
	OnEvent(fn func(Event))
}

// Event describes a session lifecycle event.
type Event struct {
	SessionID string    `json:"session_id"`
	Type      EventType `json:"type"`
	Timestamp time.Time `json:"timestamp"`
}

// EventType categorizes session events.
type EventType string

const (
	EventCreated EventType = "created"
	EventClosed  EventType = "closed"
	EventPaused  EventType = "paused"
	EventResumed EventType = "resumed"
	EventExpired EventType = "expired"
)

// Filter filters session lists.
type Filter struct {
	PrincipalID string
	Type        Type
	State       State
	Limit       int
	Offset     int
}

// Store persists session data.
type Store interface {
	Save(s *Session) error
	Load(id string) (*Session, error)
	Delete(id string) error
	List(f Filter) ([]*Session, error)
	PurgeExpired() (int, error)
}
