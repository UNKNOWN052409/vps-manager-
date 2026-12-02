// Package audit provides security audit logging — recording security-relevant
// events for compliance, forensics, and zero-trust accountability.
//
// Architecture: Multi-sink audit logger with structured event schema.
// Separate from the logging framework (logs = debug/operational messages,
// audit = security events with specific retention/immutability requirements).
package audit

import (
	"context"
	"time"
)

// EventSeverity indicates how serious an audit event is.
type EventSeverity int

const (
	SeverityInfo     EventSeverity = 0
	SeverityWarning  EventSeverity = 1
	SeverityError    EventSeverity = 2
	SeverityCritical EventSeverity = 3
)

func (s EventSeverity) String() string {
	switch s {
	case SeverityInfo:
		return "info"
	case SeverityWarning:
		return "warning"
	case SeverityError:
		return "error"
	case SeverityCritical:
		return "critical"
	default:
		return "unknown"
	}
}

// EventCategory classifies the type of security event.
type EventCategory string

const (
	CategoryAuth        EventCategory = "auth"         // login, logout, token operations
	CategoryAuthz       EventCategory = "authz"        // access granted/denied
	CategoryCapability  EventCategory = "capability"   // token issue/revoke/resolve
	CategorySession     EventCategory = "session"      // session create/close/pause/resume
	CategoryExecutor    EventCategory = "executor"     // command execution, process lifecycle
	CategoryCertificate EventCategory = "certificate"  // TLS cert generation/rotation
	CategoryConfig      EventCategory = "config"       // sensitive config changes
	CategorySystem      EventCategory = "system"       // startup, shutdown, errors
)

// Entry is a single audit log entry.
type Entry struct {
	Timestamp   time.Time      `json:"timestamp"`
	Category    EventCategory  `json:"category"`
	Severity    EventSeverity  `json:"severity"`
	PrincipalID string         `json:"principal_id,omitempty"`
	Action      string         `json:"action"`
	Resource    string         `json:"resource,omitempty"`
	Result      string         `json:"result"`       // "success" or "failure"
	Error       string         `json:"error,omitempty"`
	SessionID   string         `json:"session_id,omitempty"`
	RemoteAddr  string         `json:"remote_addr,omitempty"`
	Metadata    map[string]string `json:"metadata,omitempty"`
}

// Sink receives audit entries for persistent storage.
type Sink interface {
	// Write persists an audit entry.
	Write(ctx context.Context, entry *Entry) error
	// Close flushes and closes the sink.
	Close() error
}

// Logger is the central audit logging interface.
type Logger interface {
	// Log records an audit event.
	Log(ctx context.Context, entry *Entry)

	// Logf records a structured audit event with optional key=value metadata.
	Logf(ctx context.Context, category EventCategory, severity EventSeverity,
		principalID, action, resource, result string, err error, meta ...string)

	// RegisterSink adds a sink for persistent storage.
	RegisterSink(sink Sink)

	// Close flushes all sinks and releases resources.
	Close() error
}

// SinkOption describes a sink factory option.
type SinkOption struct {
	Type string // "console", "file", "ring"
	Path string // file path (for file sink)
	Size int    // ring buffer size (for ring sink)
}
