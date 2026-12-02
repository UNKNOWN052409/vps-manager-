// Package audit implements the audit logging system.
package audit

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"time"
)

// LoggerImpl implements Logger with multi-sink support.
type LoggerImpl struct {
	mu     sync.RWMutex
	sinks  []Sink
	buffer *ringBuffer
	wg     sync.WaitGroup
	workers  int
	sinkCh chan sinkTask
}

type sinkTask struct {
	entry *Entry
	sink  Sink
}

// RingBuffer holds the N most recent entries for live queries.
type ringBuffer struct {
	mu    sync.Mutex
	entries []*Entry
	next  int
	size  int
	full  bool
}

func newRingBuffer(size int) *ringBuffer {
	if size < 1 {
		size = 1000
	}
	return &ringBuffer{
		entries: make([]*Entry, size),
		size:    size,
	}
}

func (r *ringBuffer) add(e *Entry) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.entries[r.next] = e
	r.next = (r.next + 1) % r.size
	if r.next == 0 {
		r.full = true
	}
}

func (r *ringBuffer) recent(n int) []*Entry {
	r.mu.Lock()
	defer r.mu.Unlock()
	if n <= 0 || n > r.size {
		n = r.size
	}
	var result []*Entry
	if r.full {
		// Start from oldest in ring
		for i := 0; i < n && i < r.size; i++ {
			idx := (r.next + i) % r.size
			if r.entries[idx] != nil {
				result = append(result, r.entries[idx])
			}
		}
	} else {
		// Start from index 0 up to next-1
		for i := 0; i < r.next && i < n; i++ {
			result = append(result, r.entries[i])
		}
	}
	return result
}

// NewLogger creates an audit logger with the given ring buffer size.
func NewLogger(ringSize int) *LoggerImpl {
	if ringSize < 1 {
		ringSize = 1000
	}
	l := &LoggerImpl{
		buffer:  newRingBuffer(ringSize),
		workers: 4,
		sinkCh:  make(chan sinkTask, 128),
	}
	// Start fixed-size worker pool
	for i := 0; i < l.workers; i++ {
		l.wg.Add(1)
		go l.sinkWorker()
	}
	return l
}

// NewDefaultLogger creates an audit logger with default console sink and ring buffer.
func NewDefaultLogger() *LoggerImpl {
	l := NewLogger(1000)
	l.RegisterSink(&ConsoleSink{Writer: io.Discard}) // Default: discard (overridable)
	return l
}

// Log records an audit event asynchronously.
func (l *LoggerImpl) Log(ctx context.Context, entry *Entry) {
	if entry == nil {
		return
	}
	if entry.Timestamp.IsZero() {
		entry.Timestamp = time.Now()
	}
	if entry.Result == "" {
		entry.Result = "success"
	}

	// Add to ring buffer (synchronous, fast)
	l.buffer.add(entry)

	// Write to sinks asynchronously via worker pool
	l.mu.RLock()
	sinks := make([]Sink, len(l.sinks))
	copy(sinks, l.sinks)
	l.mu.RUnlock()

	for _, sink := range sinks {
		select {
		case l.sinkCh <- sinkTask{entry: entry, sink: sink}:
		default:
			slog.Warn("audit: sink channel full, dropping entry")
		}
	}
}

// Logf records a structured audit event with key=value metadata pairs.
func (l *LoggerImpl) Logf(ctx context.Context, category EventCategory, severity EventSeverity,
	principalID, action, resource, result string, err error, meta ...string) {

	errStr := ""
	if err != nil {
		errStr = err.Error()
	}

	entry := &Entry{
		Timestamp:   time.Now(),
		Category:    category,
		Severity:    severity,
		PrincipalID: principalID,
		Action:      action,
		Resource:    resource,
		Result:      result,
		Error:       errStr,
	}

	// Parse metadata from varargs key=value pairs
	if len(meta) > 0 {
		entry.Metadata = make(map[string]string, len(meta)/2)
		for i := 0; i+1 < len(meta); i += 2 {
			entry.Metadata[meta[i]] = meta[i+1]
		}
	}

	l.Log(ctx, entry)
}

// RegisterSink adds a sink for persistent storage.
func (l *LoggerImpl) RegisterSink(sink Sink) {
	if sink == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.sinks = append(l.sinks, sink)
}

// Recent returns the N most recent audit entries.
func (l *LoggerImpl) Recent(n int) []*Entry {
	return l.buffer.recent(n)
}

// Close flushes all sinks and releases resources.
func (l *LoggerImpl) Close() error {
	close(l.sinkCh)
	l.wg.Wait()

	l.mu.Lock()
	defer l.mu.Unlock()

	var lastErr error
	for _, sink := range l.sinks {
		if err := sink.Close(); err != nil {
			lastErr = err
			slog.Warn("audit: sink close failed", "error", err)
		}
	}
	return lastErr
}

func (l *LoggerImpl) sinkWorker() {
	defer l.wg.Done()
	for task := range l.sinkCh {
		if err := task.sink.Write(context.Background(), task.entry); err != nil {
			slog.Warn("audit: sink write failed", "error", err)
		}
	}
}

// ── Console Sink ──

// ConsoleSink writes audit entries to an io.Writer as JSON lines.
type ConsoleSink struct {
	Writer io.Writer
}

// Write writes a single audit entry as JSON.
func (s *ConsoleSink) Write(ctx context.Context, entry *Entry) error {
	if s.Writer == nil {
		return nil
	}
	line := fmt.Sprintf("[AUDIT] %s | %s | %s | principal=%s | action=%s | resource=%s | result=%s",
		entry.Timestamp.Format(time.RFC3339),
		entry.Category,
		entry.Severity,
		entry.PrincipalID,
		entry.Action,
		entry.Resource,
		entry.Result,
	)
	if entry.Error != "" {
		line += " | error=" + entry.Error
	}
	if _, err := fmt.Fprintln(s.Writer, line); err != nil {
		return err
	}
	return nil
}

// Close is a no-op for console sink.
func (s *ConsoleSink) Close() error { return nil }

// ── MultiSink ──

// MultiSink fans out writes to multiple sinks.
type MultiSink struct {
	sinks []Sink
}

// NewMultiSink creates a sink that writes to all provided sinks.
func NewMultiSink(sinks ...Sink) *MultiSink {
	return &MultiSink{sinks: sinks}
}

// Write fans out to all inner sinks.
func (m *MultiSink) Write(ctx context.Context, entry *Entry) error {
	var lastErr error
	for _, sink := range m.sinks {
		if err := sink.Write(ctx, entry); err != nil {
			lastErr = err
		}
	}
	return lastErr
}

// Close closes all inner sinks.
func (m *MultiSink) Close() error {
	var lastErr error
	for _, sink := range m.sinks {
		if err := sink.Close(); err != nil {
			lastErr = err
		}
	}
	return lastErr
}

// ── Helpers ──

// SeverityFromString parses a severity string.
func SeverityFromString(s string) EventSeverity {
	switch strings.ToLower(s) {
	case "info":
		return SeverityInfo
	case "warning", "warn":
		return SeverityWarning
	case "error":
		return SeverityError
	case "critical":
		return SeverityCritical
	default:
		return SeverityInfo
	}
}
