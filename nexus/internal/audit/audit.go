// Package audit provides structured logging and a persistent security audit trail.
// All security-relevant events (auth, node joins/leaves, commands, quarantine actions)
// are logged to both a structured logger and a SQLite audit table.
//
// No more grep -ing through log.Printf noise. Every event is JSON with timestamp,
// severity, source, and structured fields.
package audit

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

// Severity levels for audit events.
type Severity string

const (
	Debug    Severity = "debug"
	Info     Severity = "info"
	Warning  Severity = "warning"
	Error    Severity = "error"
	Critical Severity = "critical" // security breach, immediate attention
)

// Event is a structured audit event.
type Event struct {
	Timestamp time.Time              `json:"ts"`
	Severity  Severity               `json:"severity"`
	Component string                 `json:"component"`        // e.g. "auth", "ws", "fleet", "lifecycle"
	Action    string                 `json:"action"`           // e.g. "login", "node_join", "quarantine"
	Source    string                 `json:"source"`           // e.g. "192.168.1.5", "node-42"
	Target    string                 `json:"target,omitempty"` // e.g. "node-99"
	Message   string                 `json:"message"`
	Fields    map[string]interface{} `json:"fields,omitempty"`
}

// Logger provides structured logging + persistent audit trail.
type Logger struct {
	mu      sync.Mutex
	db      *sql.DB          // persistent audit trail
	jsonOut *os.File        // structured JSON output to stderr
}

// NewLogger creates an audit logger. dbPath is the SQLite file for the audit trail.
// If empty, audit trail is disabled (structured logging still works).
func NewLogger(dbPath string) (*Logger, error) {
	l := &Logger{
		jsonOut: os.Stderr,
	}

	if dbPath != "" {
		db, err := sql.Open("sqlite", dbPath)
		if err != nil {
			return nil, fmt.Errorf("audit db: %w", err)
		}
		// WAL mode for concurrent readers
		db.Exec("PRAGMA journal_mode=WAL")
		_, err = db.Exec(`
			CREATE TABLE IF NOT EXISTS audit_events (
				id        INTEGER PRIMARY KEY AUTOINCREMENT,
				ts        TEXT NOT NULL,
				severity  TEXT NOT NULL,
				component TEXT NOT NULL,
				action    TEXT NOT NULL,
				source    TEXT NOT NULL DEFAULT '',
				target    TEXT NOT NULL DEFAULT '',
				message   TEXT NOT NULL DEFAULT '',
				fields    TEXT NOT NULL DEFAULT '{}',
				created_at TEXT NOT NULL DEFAULT (datetime('now'))
			);
			CREATE INDEX IF NOT EXISTS idx_audit_ts ON audit_events(ts);
			CREATE INDEX IF NOT EXISTS idx_audit_severity ON audit_events(severity);
			CREATE INDEX IF NOT EXISTS idx_audit_component ON audit_events(component);
			CREATE INDEX IF NOT EXISTS idx_audit_action ON audit_events(action);
		`)
		if err != nil {
			db.Close()
			return nil, fmt.Errorf("audit schema: %w", err)
		}
		l.db = db
	}

	// Log startup
	l.Log(Info, "audit", "startup", "system", "", "Audit logger initialized",
		map[string]interface{}{"db_path": dbPath})

	return l, nil
}

// Log records an event to both structured JSON and the persistent audit trail.
func (l *Logger) Log(severity Severity, component, action, source, target, message string, fields map[string]interface{}) {
	evt := Event{
		Timestamp: time.Now().UTC(),
		Severity:  severity,
		Component: component,
		Action:    action,
		Source:    source,
		Target:    target,
		Message:   message,
		Fields:    fields,
	}

	// Structured JSON to stderr
	line, _ := json.Marshal(evt)
	fmt.Fprintln(l.jsonOut, string(line))

	// Persistent audit trail (async via goroutine)
	if l.db != nil {
		go l.insertEvent(evt)
	}
}

// Convenience methods
func (l *Logger) Info(component, action, source, target, message string, fields map[string]interface{}) {
	l.Log(Info, component, action, source, target, message, fields)
}

func (l *Logger) Warn(component, action, source, target, message string, fields map[string]interface{}) {
	l.Log(Warning, component, action, source, target, message, fields)
}

func (l *Logger) Error(component, action, source, target, message string, fields map[string]interface{}) {
	l.Log(Error, component, action, source, target, message, fields)
}

func (l *Logger) Critical(component, action, source, target, message string, fields map[string]interface{}) {
	l.Log(Critical, component, action, source, target, message, fields)
}

func (l *Logger) Debug(component, action, source, target, message string, fields map[string]interface{}) {
	l.Log(Debug, component, action, source, target, message, fields)
}

func (l *Logger) insertEvent(evt Event) {
	l.mu.Lock()
	defer l.mu.Unlock()

	fieldsJSON, _ := json.Marshal(evt.Fields)
	if fieldsJSON == nil {
		fieldsJSON = []byte("{}")
	}

	_, err := l.db.Exec(
		`INSERT INTO audit_events (ts, severity, component, action, source, target, message, fields) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		evt.Timestamp.Format(time.RFC3339Nano),
		string(evt.Severity),
		evt.Component,
		evt.Action,
		evt.Source,
		evt.Target,
		evt.Message,
		string(fieldsJSON),
	)
	if err != nil {
		// Can't log to audit log if audit log is broken — log to stderr directly
		slog.Warn("Audit write to DB failed", "err", err)
	}
}

// Query retrieves recent audit events.
func (l *Logger) Query(limit int, severities ...Severity) ([]Event, error) {
	if l.db == nil {
		return nil, fmt.Errorf("audit db not initialized")
	}

	query := `SELECT ts, severity, component, action, source, target, message, fields FROM audit_events`
	args := []interface{}{}

	if len(severities) > 0 {
		binds := make([]string, len(severities))
		for i, s := range severities {
			binds[i] = "?"
			args = append(args, string(s))
		}
		query += " WHERE severity IN (" + strings.Join(binds, ",") + ")"
	}

	query += " ORDER BY id DESC LIMIT ?"
	args = append(args, limit)

	rows, err := l.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var events []Event
	for rows.Next() {
		var e Event
		var ts, sev, comp, act, src, tgt, msg, flds string
		if err := rows.Scan(&ts, &sev, &comp, &act, &src, &tgt, &msg, &flds); err != nil {
			continue
		}
		e.Timestamp, _ = time.Parse(time.RFC3339Nano, ts)
		e.Severity = Severity(sev)
		e.Component = comp
		e.Action = act
		e.Source = src
		e.Target = tgt
		e.Message = msg
		json.Unmarshal([]byte(flds), &e.Fields)
		events = append(events, e)
	}

	// Reverse to chronological order
	for i, j := 0, len(events)-1; i < j; i, j = i+1, j-1 {
		events[i], events[j] = events[j], events[i]
	}

	return events, nil
}

// Close flushes and closes the audit database.
func (l *Logger) Close() error {
	if l.db != nil {
		return l.db.Close()
	}
	return nil
}
