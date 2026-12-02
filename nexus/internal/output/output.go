// Package output implements the Output Collector — captures stdout, stderr,
// files, and artifacts produced by intent executions, and stores them with
// full metadata for retrieval, replay, and trace inspection.
//
// Features:
//   - Structured output capture (stdout, stderr, files)
//   - Automatic cleanup of expired outputs
//   - Streaming and paginated retrieval
//   - Metadata tagging for traceability
//   - Configurable retention policy
package output

import (
	"fmt"
	"log/slog"
	"sync"
	"time"
)

// ── Types ──

// Severity indicates the nature of an output.
type Severity string

const (
	InfoSeverity   Severity = "info"
	WarnSeverity   Severity = "warn"
	ErrorSeverity  Severity = "error"
	OutputSeverity Severity = "output"
	FileSeverity   Severity = "file"
)

// Output captures a single unit of execution output.
type Output struct {
	ID        string            `json:"id"`
	IntentID  string            `json:"intent_id"`
	StepID    string            `json:"step_id,omitempty"`
	Severity  Severity          `json:"severity"`
	Stream    string            `json:"stream"`  // "stdout", "stderr", "file", "system"
	Content   string            `json:"content"` // text content or URL/path for files
	SizeBytes int64             `json:"size_bytes"`
	MimeType  string            `json:"mime_type,omitempty"` // "text/plain", "application/json", etc.
	NodeID    string            `json:"node_id,omitempty"`
	CellID    string            `json:"cell_id,omitempty"`
	Timestamp time.Time         `json:"timestamp"`
	ExpiresAt time.Time         `json:"expires_at,omitempty"` // empty = never expires
	Tags      map[string]string `json:"tags,omitempty"`
}

// OutputSummary is a lightweight view of an output.
type OutputSummary struct {
	ID        string    `json:"id"`
	IntentID  string    `json:"intent_id"`
	Stream    string    `json:"stream"`
	Severity  Severity  `json:"severity"`
	SizeBytes int64     `json:"size_bytes"`
	MimeType  string    `json:"mime_type,omitempty"`
	NodeID    string    `json:"node_id,omitempty"`
	Timestamp time.Time `json:"timestamp"`
	Preview   string    `json:"preview"` // first 200 chars
}

// ── Retention Policy ──

// RetentionConfig controls how long outputs are kept.
type RetentionConfig struct {
	MaxAge              time.Duration `json:"max_age"`          // default 24h
	MaxOutputsPerIntent int           `json:"max_per_intent"`   // max per intent, 0=unlimited
	MaxTotalBytes       int64         `json:"max_total_bytes"`  // total storage limit
	AutoCleanup         bool          `json:"auto_cleanup"`     // periodic cleanup enabled
	CleanupInterval     time.Duration `json:"cleanup_interval"` // how often to check
}

// DefaultRetention returns sensible defaults.
func DefaultRetention() RetentionConfig {
	return RetentionConfig{
		MaxAge:              24 * time.Hour,
		MaxOutputsPerIntent: 10000,
		MaxTotalBytes:       500 * 1024 * 1024, // 500 MB
		AutoCleanup:         true,
		CleanupInterval:     10 * time.Minute,
	}
}

// ── Collector ──

// Collector stores and manages execution outputs.
type Collector struct {
	mu        sync.RWMutex
	outputs   map[string]*Output  // ID → Output
	intents   map[string][]string // IntentID → []OutputID
	retention RetentionConfig
	nextID    int
}

// NewCollector creates an output collector.
func NewCollector() *Collector {
	c := &Collector{
		outputs:   make(map[string]*Output),
		intents:   make(map[string][]string),
		retention: DefaultRetention(),
		nextID:    1,
	}

	if c.retention.AutoCleanup {
		go c.cleanupLoop()
	}

	return c
}

// NewCollectorWithRetention creates a collector with custom retention policy.
func NewCollectorWithRetention(retention RetentionConfig) *Collector {
	c := &Collector{
		outputs:   make(map[string]*Output),
		intents:   make(map[string][]string),
		retention: retention,
		nextID:    1,
	}

	if retention.AutoCleanup {
		go c.cleanupLoop()
	}

	return c
}

// ── Recording ──

// Record stores a single output entry.
func (c *Collector) Record(intentID, stepID, stream, content, nodeID, cellID string, severity Severity) *Output {
	now := time.Now()
	expires := now.Add(c.retention.MaxAge)

	c.mu.Lock()
	defer c.mu.Unlock()

	id := fmt.Sprintf("out-%d-%d", now.UnixNano(), c.nextID)
	c.nextID++

	out := &Output{
		ID:        id,
		IntentID:  intentID,
		StepID:    stepID,
		Severity:  severity,
		Stream:    stream,
		Content:   content,
		SizeBytes: int64(len(content)),
		MimeType:  "text/plain",
		NodeID:    nodeID,
		CellID:    cellID,
		Timestamp: now,
		ExpiresAt: expires,
		Tags:      make(map[string]string),
	}

	c.outputs[id] = out
	c.intents[intentID] = append(c.intents[intentID], id)

	return out
}

// RecordStdout records stdout output.
func (c *Collector) RecordStdout(intentID, stepID, content, nodeID, cellID string) *Output {
	return c.Record(intentID, stepID, "stdout", content, nodeID, cellID, OutputSeverity)
}

// RecordStderr records stderr output.
func (c *Collector) RecordStderr(intentID, stepID, content, nodeID, cellID string) *Output {
	return c.Record(intentID, stepID, "stderr", content, nodeID, cellID, ErrorSeverity)
}

// RecordFile records a file output.
func (c *Collector) RecordFile(intentID, stepID, filePath, nodeID, cellID string, sizeBytes int64) *Output {
	now := time.Now()
	expires := now.Add(c.retention.MaxAge)

	c.mu.Lock()
	defer c.mu.Unlock()

	id := fmt.Sprintf("out-%d-%d", now.UnixNano(), c.nextID)
	c.nextID++

	out := &Output{
		ID:        id,
		IntentID:  intentID,
		StepID:    stepID,
		Severity:  FileSeverity,
		Stream:    "file",
		Content:   filePath,
		SizeBytes: sizeBytes,
		MimeType:  "application/octet-stream",
		NodeID:    nodeID,
		CellID:    cellID,
		Timestamp: now,
		ExpiresAt: expires,
	}

	c.outputs[id] = out
	c.intents[intentID] = append(c.intents[intentID], id)
	return out
}

// RecordSystem records a system-level message (e.g., "Compiling", "Deploying", "Failed").
func (c *Collector) RecordSystem(intentID, stepID, message string) *Output {
	return c.Record(intentID, stepID, "system", message, "", "", InfoSeverity)
}

// RecordError records an error output.
func (c *Collector) RecordError(intentID, stepID, errMsg, nodeID string) *Output {
	return c.Record(intentID, stepID, "stderr", errMsg, nodeID, "", ErrorSeverity)
}

// ── Retrieval ──

// Get returns a single output by ID.
func (c *Collector) Get(id string) *Output {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.outputs[id]
}

// ListByIntent returns all outputs for a given intent.
func (c *Collector) ListByIntent(intentID string) []*Output {
	c.mu.RLock()
	defer c.mu.RUnlock()
	ids := c.intents[intentID]
	out := make([]*Output, 0, len(ids))
	for _, id := range ids {
		if o, ok := c.outputs[id]; ok {
			out = append(out, o)
		}
	}
	return out
}

// ListByIntentSummary returns summaries for an intent (lightweight).
func (c *Collector) ListByIntentSummary(intentID string) []OutputSummary {
	c.mu.RLock()
	defer c.mu.RUnlock()
	ids := c.intents[intentID]
	out := make([]OutputSummary, 0, len(ids))
	for _, id := range ids {
		if o, ok := c.outputs[id]; ok {
			preview := o.Content
			if len(preview) > 200 {
				preview = preview[:200] + "..."
			}
			out = append(out, OutputSummary{
				ID:        o.ID,
				IntentID:  o.IntentID,
				Stream:    o.Stream,
				Severity:  o.Severity,
				SizeBytes: o.SizeBytes,
				MimeType:  o.MimeType,
				NodeID:    o.NodeID,
				Timestamp: o.Timestamp,
				Preview:   preview,
			})
		}
	}
	return out
}

// ListAll returns all outputs (paginated).
func (c *Collector) ListAll(offset, limit int) []*Output {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]*Output, 0, len(c.outputs))
	for _, o := range c.outputs {
		out = append(out, o)
	}
	// Sort by timestamp descending (newest first)
	for i := 0; i < len(out); i++ {
		for j := i + 1; j < len(out); j++ {
			if out[j].Timestamp.After(out[i].Timestamp) {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	if offset > len(out) {
		return nil
	}
	end := offset + limit
	if limit <= 0 || end > len(out) {
		end = len(out)
	}
	return out[offset:end]
}

// ── Cleanup ──

// cleanupLoop periodically removes expired outputs.
func (c *Collector) cleanupLoop() {
	ticker := time.NewTicker(c.retention.CleanupInterval)
	defer ticker.Stop()
	for range ticker.C {
		c.cleanup()
	}
}

// cleanup removes expired outputs and enforces retention limits.
func (c *Collector) cleanup() {
	c.mu.Lock()
	defer c.mu.Unlock()

	now := time.Now()
	removed := 0

	// Remove expired outputs
	for id, out := range c.outputs {
		if !out.ExpiresAt.IsZero() && now.After(out.ExpiresAt) {
			c.removeOutputLocked(id)
			removed++
		}
	}

	// Enforce max per intent
	for intentID, ids := range c.intents {
		if c.retention.MaxOutputsPerIntent > 0 && len(ids) > c.retention.MaxOutputsPerIntent {
			extra := len(ids) - c.retention.MaxOutputsPerIntent
			for i := 0; i < extra; i++ {
				c.removeOutputLocked(ids[i])
			}
			c.intents[intentID] = ids[extra:]
		}
	}

	// Enforce total byte limit
	if c.retention.MaxTotalBytes > 0 {
		totalBytes := int64(0)
		for _, out := range c.outputs {
			totalBytes += out.SizeBytes
		}
		if totalBytes > c.retention.MaxTotalBytes {
			// Remove oldest outputs until under limit
			for id, out := range c.outputs {
				if totalBytes <= c.retention.MaxTotalBytes {
					break
				}
				totalBytes -= out.SizeBytes
				c.removeOutputLocked(id)
				removed++
			}
		}
	}

	if removed > 0 {
		slog.Info("Cleaned up expired/over-limit outputs", "removed", removed)
	}
}

// removeOutputLocked removes an output (caller must hold write lock).
func (c *Collector) removeOutputLocked(id string) {
	if out, ok := c.outputs[id]; ok {
		// Remove from intents index
		ids := c.intents[out.IntentID]
		for i, oid := range ids {
			if oid == id {
				c.intents[out.IntentID] = append(ids[:i], ids[i+1:]...)
				break
			}
		}
		delete(c.outputs, id)
	}
}

// ── Stats ──

// Stats returns collector statistics.
func (c *Collector) Stats() map[string]interface{} {
	c.mu.RLock()
	defer c.mu.RUnlock()
	totalBytes := int64(0)
	for _, o := range c.outputs {
		totalBytes += o.SizeBytes
	}
	return map[string]interface{}{
		"total_outputs":     len(c.outputs),
		"total_intents":     len(c.intents),
		"total_bytes":       totalBytes,
		"total_bytes_human": fmt.Sprintf("%.1f MB", float64(totalBytes)/(1024*1024)),
		"retention_max_age": c.retention.MaxAge.String(),
		"auto_cleanup":      c.retention.AutoCleanup,
	}
}
