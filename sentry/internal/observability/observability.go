// Package observability provides tracing hooks, performance counters,
// profiling, audit event integration, and structured logging extensions
// (Phase 2, Module 11).
package observability

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"runtime"
	"runtime/pprof"
	"sync"
	"sync/atomic"
	"time"
)

// ─────────────────────────────────────────────────────────────────────
// Span — tracing hook (OpenTelemetry-compatible interface)
// ─────────────────────────────────────────────────────────────────────

// Span represents a unit of work in a trace.
type Span struct {
	TraceID    string            `json:"trace_id"`
	SpanID     string            `json:"span_id"`
	ParentID   string            `json:"parent_id,omitempty"`
	Name       string            `json:"name"`
	StartTime  time.Time         `json:"start_time"`
	EndTime    time.Time         `json:"end_time,omitempty"`
	Attributes map[string]string `json:"attributes,omitempty"`
	Events     []SpanEvent       `json:"events,omitempty"`
	Status     SpanStatus        `json:"status"`
	mu         sync.Mutex
	ended      atomic.Bool
}

// SpanStatus describes the outcome of a span.
type SpanStatus int

const (
	SpanStatusUnset SpanStatus = iota
	SpanStatusOK
	SpanStatusError
)

// SpanEvent is a timestamped event within a span.
type SpanEvent struct {
	Timestamp time.Time     `json:"timestamp"`
	Name      string        `json:"name"`
	Attrs     map[string]string `json:"attrs,omitempty"`
}

// SpanExporter exports completed spans (e.g., to OTLP, console, or file).
type SpanExporter interface {
	// ExportSpan writes a completed span.
	ExportSpan(ctx context.Context, span *Span) error

	// Name returns the exporter name for logging.
	Name() string
}

// ─────────────────────────────────────────────────────────────────────
// Tracer — creates and manages spans
// ─────────────────────────────────────────────────────────────────────

// Tracer is the central tracing hub.
type Tracer struct {
	mu        sync.RWMutex
	exporters []SpanExporter
	sampler   func() bool // returns true if span should be sampled
	enc       int64       // monotonic span ID counter
}

// NewTracer creates a tracer with the given exporters.
func NewTracer(exporters ...SpanExporter) *Tracer {
	return &Tracer{
		exporters: exporters,
		sampler:   func() bool { return true }, // sample all by default
	}
}

// SetSampler configures a sampling function.
func (t *Tracer) SetSampler(fn func() bool) {
	t.mu.Lock()
	t.sampler = fn
	t.mu.Unlock()
}

// StartSpan begins a new span. If parent is provided, it becomes the child.
// Returns nil if sampling decides not to trace.
func (t *Tracer) StartSpan(ctx context.Context, name string, attrs map[string]string) (*Span, context.Context) {
	if !t.sampler() {
		return nil, ctx
	}

	spanID := atomic.AddInt64(&t.enc, 1)

	span := &Span{
		SpanID:     fmt.Sprintf("%016x", spanID),
		Name:       name,
		StartTime:  time.Now(),
		Attributes: attrs,
		Status:     SpanStatusUnset,
	}

	// Extract trace ID from context if available
	if parentSpan, ok := ctx.Value(spanKey{}).(*Span); ok {
		span.TraceID = parentSpan.TraceID
		span.ParentID = parentSpan.SpanID
	} else {
		span.TraceID = fmt.Sprintf("%016x", spanID)
	}

	ctx = context.WithValue(ctx, spanKey{}, span)
	return span, ctx
}

// End completes a span and exports it.
func (t *Tracer) End(ctx context.Context, span *Span) {
	if span == nil || span.ended.Load() {
		return
	}
	span.ended.Store(true)
	span.EndTime = time.Now()

	for _, exp := range t.exporters {
		if err := exp.ExportSpan(ctx, span); err != nil {
			slog.Warn("tracer export failed", "exporter", exp.Name(), "span", span.Name, "error", err)
		}
	}
}

// EndWithError completes a span with an error status.
func (t *Tracer) EndWithError(ctx context.Context, span *Span, err error) {
	if span == nil {
		return
	}
	span.Status = SpanStatusError
	span.AddEvent("error", map[string]string{"error": err.Error()})
	t.End(ctx, span)
}

type spanKey struct{}

// SpanFromContext extracts a span from context, if one exists.
func SpanFromContext(ctx context.Context) *Span {
	if s, ok := ctx.Value(spanKey{}).(*Span); ok {
		return s
	}
	return nil
}

// AddEvent adds a timestamped event to a span.
func (s *Span) AddEvent(name string, attrs map[string]string) {
	s.mu.Lock()
	s.Events = append(s.Events, SpanEvent{
		Timestamp: time.Now(),
		Name:      name,
		Attrs:     attrs,
	})
	s.mu.Unlock()
}

// SetAttribute sets a key-value attribute on the span.
func (s *Span) SetAttribute(key, value string) {
	s.mu.Lock()
	if s.Attributes == nil {
		s.Attributes = make(map[string]string)
	}
	s.Attributes[key] = value
	s.mu.Unlock()
}

// ─────────────────────────────────────────────────────────────────────
// ConsoleSpanExporter — prints spans to stdout
// ─────────────────────────────────────────────────────────────────────

// ConsoleSpanExporter prints spans to the console in a human-readable format.
type ConsoleSpanExporter struct {
	Writer *os.File
}

// NewConsoleSpanExporter creates a console exporter writing to stderr.
func NewConsoleSpanExporter() *ConsoleSpanExporter {
	return &ConsoleSpanExporter{Writer: os.Stderr}
}

// ExportSpan writes a span to the console.
func (e *ConsoleSpanExporter) ExportSpan(ctx context.Context, span *Span) error {
	duration := span.EndTime.Sub(span.StartTime)
	statusStr := "ok"
	if span.Status == SpanStatusError {
		statusStr = "error"
	}
	fmt.Fprintf(e.Writer, "[trace] %s %s %s %s\n",
		span.TraceID[:8], span.Name, duration.Round(time.Microsecond), statusStr)
	return nil
}

// Name returns "console".
func (e *ConsoleSpanExporter) Name() string { return "console" }

// ─────────────────────────────────────────────────────────────────────
// Performance counters
// ─────────────────────────────────────────────────────────────────────

// PerfCounter is a high-performance named counter.
type PerfCounter struct {
	name  string
	value atomic.Int64
}

// NewPerfCounter creates a performance counter.
func NewPerfCounter(name string) *PerfCounter {
	return &PerfCounter{name: name}
}

// Inc increments by 1.
func (pc *PerfCounter) Inc() { pc.value.Add(1) }

// Add adds a delta.
func (pc *PerfCounter) Add(delta int64) { pc.value.Add(delta) }

// Value returns the current count.
func (pc *PerfCounter) Value() int64 { return pc.value.Load() }

// Name returns the counter name.
func (pc *PerfCounter) Name() string { return pc.name }

// PerfCounterSet is a collection of named performance counters.
type PerfCounterSet struct {
	mu      sync.Mutex
	counters map[string]*PerfCounter
}

// NewPerfCounterSet creates a performance counter set.
func NewPerfCounterSet() *PerfCounterSet {
	return &PerfCounterSet{
		counters: make(map[string]*PerfCounter),
	}
}

// Get returns a counter by name, creating it if needed.
func (ps *PerfCounterSet) Get(name string) *PerfCounter {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	if c, ok := ps.counters[name]; ok {
		return c
	}
	c := NewPerfCounter(name)
	ps.counters[name] = c
	return c
}

// Snapshot returns all counters in a snapshot.
func (ps *PerfCounterSet) Snapshot() map[string]int64 {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	snap := make(map[string]int64, len(ps.counters))
	for name, c := range ps.counters {
		snap[name] = c.Value()
	}
	return snap
}

// Reset clears all counters.
func (ps *PerfCounterSet) Reset() {
	ps.mu.Lock()
	ps.counters = make(map[string]*PerfCounter)
	ps.mu.Unlock()
}

// ─────────────────────────────────────────────────────────────────────
// Profiling hooks
// ─────────────────────────────────────────────────────────────────────

// Profiler provides access to pprof for on-demand CPU/memory profiling.
type Profiler struct {
	cpuFile    string
	memFile    string
	cpuRunning atomic.Bool
	stopCPU    chan struct{}
	wg         sync.WaitGroup
}

// NewProfiler creates a profiler.
func NewProfiler() *Profiler {
	return &Profiler{
		cpuFile: "cpu.pprof",
		memFile: "mem.pprof",
		stopCPU: make(chan struct{}),
	}
}

// StartCPULogging begins CPU profiling to a file.
func (p *Profiler) StartCPULogging() error {
	if p.cpuRunning.Load() {
		return fmt.Errorf("observability: CPU profiling already running")
	}

	f, err := os.Create(p.cpuFile)
	if err != nil {
		return fmt.Errorf("observability: create CPU profile: %w", err)
	}

	if err := pprof.StartCPUProfile(f); err != nil {
		f.Close()
		return fmt.Errorf("observability: start CPU profile: %w", err)
	}

	p.cpuRunning.Store(true)
	slog.Info("CPU profiling started", "file", p.cpuFile)
	return nil
}

// StopCPULogging stops CPU profiling.
func (p *Profiler) StopCPULogging() error {
	if !p.cpuRunning.Load() {
		return nil
	}
	pprof.StopCPUProfile()
	p.cpuRunning.Store(false)
	slog.Info("CPU profiling stopped", "file", p.cpuFile)
	return nil
}

// WriteHeapProfile writes a heap profile to the default memory profile file.
func (p *Profiler) WriteHeapProfile() error {
	f, err := os.Create(p.memFile)
	if err != nil {
		return fmt.Errorf("observability: create mem profile: %w", err)
	}
	defer f.Close()

	if err := pprof.WriteHeapProfile(f); err != nil {
		return fmt.Errorf("observability: write heap profile: %w", err)
	}
	slog.Info("heap profile written", "file", p.memFile)
	return nil
}

// WriteBlockProfile writes a goroutine blocking profile.
func (p *Profiler) WriteBlockProfile() error {
	f, err := os.Create("block.pprof")
	if err != nil {
		return err
	}
	defer f.Close()
	return pprof.Lookup("block").WriteTo(f, 0)
}

// WriteGoroutineProfile writes a goroutine debug dump.
func (p *Profiler) WriteGoroutineProfile() error {
	f, err := os.Create("goroutine.pprof")
	if err != nil {
		return err
	}
	defer f.Close()
	return pprof.Lookup("goroutine").WriteTo(f, 0)
}

// ─────────────────────────────────────────────────────────────────────
// Audit event integration
// ─────────────────────────────────────────────────────────────────────

// AuditEvent represents a structured audit event.
type AuditEvent struct {
	Timestamp time.Time         `json:"timestamp"`
	Action    string            `json:"action"`
	Resource  string            `json:"resource"`
	Result    string            `json:"result"` // "success", "failure", "denied"
	Subject   string            `json:"subject,omitempty"`
	Detail    string            `json:"detail,omitempty"`
	Attrs     map[string]string `json:"attrs,omitempty"`
}

// AuditSink receives audit events.
type AuditSink interface {
	// WriteAudit records an audit event.
	WriteAudit(ctx context.Context, event AuditEvent) error
}

// LogAuditSink writes audit events to the logger.
type LogAuditSink struct {
	logger *slog.Logger
}

// NewLogAuditSink creates a log-based audit sink.
func NewLogAuditSink() *LogAuditSink {
	return &LogAuditSink{logger: slog.Default()}
}

// WriteAudit logs an audit event as a structured log entry.
func (s *LogAuditSink) WriteAudit(ctx context.Context, event AuditEvent) error {
	attrs := make([]any, 0, len(event.Attrs)*2+8)
	attrs = append(attrs, "action", event.Action, "resource", event.Resource,
		"result", event.Result)
	if event.Subject != "" {
		attrs = append(attrs, "subject", event.Subject)
	}
	if event.Detail != "" {
		attrs = append(attrs, "detail", event.Detail)
	}
	for k, v := range event.Attrs {
		attrs = append(attrs, k, v)
	}

	if event.Result == "failure" || event.Result == "denied" {
		s.logger.Warn("audit", attrs...)
	} else {
		s.logger.Info("audit", attrs...)
	}
	return nil
}

// ─────────────────────────────────────────────────────────────────────
// Composite — combines all observability in one
// ─────────────────────────────────────────────────────────────────────

// Composite combines tracer, profiler, counters, and audit sinks.
type Composite struct {
	Tracer    *Tracer
	Profiler  *Profiler
	Counters  *PerfCounterSet
	AuditLog  AuditSink
	Logger    *slog.Logger
}

// NewComposite creates a composite observability layer.
func NewComposite() *Composite {
	return &Composite{
		Tracer:   NewTracer(NewConsoleSpanExporter()),
		Profiler: NewProfiler(),
		Counters: NewPerfCounterSet(),
		AuditLog: NewLogAuditSink(),
		Logger:   slog.Default(),
	}
}

// Phase2Check ensures unused imports compile.
var _ = runtime.GOOS
