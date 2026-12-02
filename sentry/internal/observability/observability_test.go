package observability

import (
	"context"
	"sync"
	"testing"
	"time"
)

func TestSpan_Basic(t *testing.T) {
	s := &Span{
		SpanID:    "test-span-1",
		TraceID:   "trace-1",
		Name:      "test-operation",
		StartTime: time.Now(),
	}
	s.AddEvent("start", map[string]string{"key": "value"})
	if len(s.Events) != 1 {
		t.Errorf("expected 1 event, got %d", len(s.Events))
	}

	s.SetAttribute("env", "test")
	if s.Attributes["env"] != "test" {
		t.Errorf("expected attribute env=test, got %q", s.Attributes["env"])
	}

	s.EndTime = time.Now()
	s.Status = SpanStatusOK
}

func TestTracer_StartEnd(t *testing.T) {
	exported := make(chan *Span, 1)
	exporter := &mockExporter{
		fn: func(ctx context.Context, span *Span) error {
			select {
			case exported <- span:
			default:
			}
			return nil
		},
	}

	tr := NewTracer(exporter)
	ctx := context.Background()

	span, ctx2 := tr.StartSpan(ctx, "test-op", map[string]string{"key": "val"})
	if span == nil {
		t.Fatal("expected non-nil span")
	}
	if span.Name != "test-op" {
		t.Errorf("expected Name 'test-op', got %q", span.Name)
	}
	if span.Attributes["key"] != "val" {
		t.Errorf("expected attribute key=val")
	}

	tr.End(ctx2, span)

	select {
	case <-exported:
	case <-time.After(time.Second):
		t.Error("timeout waiting for export")
	}
}

func TestTracer_EndWithError(t *testing.T) {
	tr := NewTracer()
	ctx := context.Background()

	span, ctx2 := tr.StartSpan(ctx, "failing-op", nil)
	tr.EndWithError(ctx2, span, context.DeadlineExceeded)

	if span.Status != SpanStatusError {
		t.Errorf("expected SpanStatusError, got %v", span.Status)
	}
	if len(span.Events) == 0 {
		t.Error("expected at least one event (error)")
	}
}

func TestTracer_EndNil(t *testing.T) {
	tr := NewTracer()
	tr.End(context.Background(), nil) // should not panic
}

func TestTracer_Sampler(t *testing.T) {
	tr := NewTracer()
	tr.SetSampler(func() bool { return false })

	span, _ := tr.StartSpan(context.Background(), "sampled-out", nil)
	if span != nil {
		t.Error("expected nil span when sampler returns false")
	}
}

func TestTracer_ParentChild(t *testing.T) {
	tr := NewTracer()

	parent, ctx := tr.StartSpan(context.Background(), "parent", nil)
	child, _ := tr.StartSpan(ctx, "child", nil)

	if child.TraceID != parent.TraceID {
		t.Errorf("expected same TraceID, got %s vs %s", child.TraceID, parent.TraceID)
	}
	if child.ParentID != parent.SpanID {
		t.Errorf("expected ParentID=%s, got %s", parent.SpanID, child.ParentID)
	}
}

func TestSpanFromContext(t *testing.T) {
	tr := NewTracer()
	span, ctx := tr.StartSpan(context.Background(), "ctx-span", nil)

	extracted := SpanFromContext(ctx)
	if extracted != span {
		t.Error("expected extracted span to match original")
	}

	// From context without span
	extracted = SpanFromContext(context.Background())
	if extracted != nil {
		t.Error("expected nil from empty context")
	}
}

func TestTracer_MultipleExporters(t *testing.T) {
	var mu sync.Mutex
	count := 0
	e1 := &mockExporter{
		fn: func(ctx context.Context, span *Span) error { mu.Lock(); count++; mu.Unlock(); return nil },
	}
	e2 := &mockExporter{
		fn: func(ctx context.Context, span *Span) error { mu.Lock(); count++; mu.Unlock(); return nil },
	}

	tr := NewTracer(e1, e2)
	span, ctx := tr.StartSpan(context.Background(), "multi", nil)
	tr.End(ctx, span)

	time.Sleep(10 * time.Millisecond)
	mu.Lock()
	c := count
	mu.Unlock()
	if c != 2 {
		t.Errorf("expected 2 exports, got %d", c)
	}
}

func TestConsoleSpanExporter(t *testing.T) {
	e := NewConsoleSpanExporter()
	if e.Name() != "console" {
		t.Errorf("expected 'console', got %q", e.Name())
	}
}

func TestPerfCounter_Basic(t *testing.T) {
	pc := NewPerfCounter("requests")
	if pc.Name() != "requests" {
		t.Errorf("expected 'requests', got %q", pc.Name())
	}
	if pc.Value() != 0 {
		t.Errorf("expected 0, got %d", pc.Value())
	}

	pc.Inc()
	if pc.Value() != 1 {
		t.Errorf("expected 1, got %d", pc.Value())
	}

	pc.Add(5)
	if pc.Value() != 6 {
		t.Errorf("expected 6, got %d", pc.Value())
	}
}

func TestPerfCounterSet_Basic(t *testing.T) {
	ps := NewPerfCounterSet()
	c1 := ps.Get("ops")
	c2 := ps.Get("ops") // same counter
	if c1 != c2 {
		t.Error("expected same counter instance")
	}

	c1.Inc()
	c1.Inc()

	snap := ps.Snapshot()
	if snap["ops"] != 2 {
		t.Errorf("expected 2, got %d", snap["ops"])
	}
}

func TestPerfCounterSet_Reset(t *testing.T) {
	ps := NewPerfCounterSet()
	ps.Get("temp").Inc()
	ps.Reset()

	snap := ps.Snapshot()
	if len(snap) != 0 {
		t.Errorf("expected empty after reset, got %d entries", len(snap))
	}
}

func TestPerfCounterSet_Concurrent(t *testing.T) {
	ps := NewPerfCounterSet()
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c := ps.Get("shared")
			c.Inc()
			ps.Snapshot()
		}()
	}
	wg.Wait()
}

func TestProfiler_StartStopCPU(t *testing.T) {
	p := NewProfiler()
	if err := p.StartCPULogging(); err != nil {
		t.Logf("StartCPULogging: %v (may not be supported in all environments)", err)
		return
	}
	_ = p.StopCPULogging()
}

func TestProfiler_DoubleStart(t *testing.T) {
	p := NewProfiler()
	p.StartCPULogging()
	err := p.StartCPULogging()
	if err == nil {
		t.Error("expected error on double CPU start")
	}
	p.StopCPULogging()
}

func TestProfiler_WriteHeapProfile(t *testing.T) {
	p := NewProfiler()
	err := p.WriteHeapProfile()
	if err != nil {
		t.Logf("WriteHeapProfile: %v (may not be supported)", err)
	}
}

func TestProfiler_WriteBlockProfile(t *testing.T) {
	p := NewProfiler()
	err := p.WriteBlockProfile()
	if err != nil {
		t.Logf("WriteBlockProfile: %v", err)
	}
}

func TestProfiler_WriteGoroutineProfile(t *testing.T) {
	p := NewProfiler()
	err := p.WriteGoroutineProfile()
	if err != nil {
		t.Logf("WriteGoroutineProfile: %v", err)
	}
}

func TestLogAuditSink_Basic(t *testing.T) {
	sink := NewLogAuditSink()
	err := sink.WriteAudit(context.Background(), AuditEvent{
		Action:   "test_action",
		Resource: "test_system",
		Result:   "success",
		Detail:   "testing audit logging",
	})
	if err != nil {
		t.Fatalf("WriteAudit: %v", err)
	}
}

func TestLogAuditSink_Failure(t *testing.T) {
	sink := NewLogAuditSink()
	err := sink.WriteAudit(context.Background(), AuditEvent{
		Action:   "login",
		Resource: "auth",
		Result:   "failure",
		Subject:  "user1",
	})
	if err != nil {
		t.Fatalf("WriteAudit failure: %v", err)
	}
}

func TestLogAuditSink_Denied(t *testing.T) {
	sink := NewLogAuditSink()
	err := sink.WriteAudit(context.Background(), AuditEvent{
		Action:   "access",
		Resource: "admin",
		Result:   "denied",
		Attrs:    map[string]string{"ip": "10.0.0.1"},
	})
	if err != nil {
		t.Fatalf("WriteAudit denied: %v", err)
	}
}

func TestComposite_Basic(t *testing.T) {
	c := NewComposite()
	if c.Tracer == nil {
		t.Error("expected non-nil Tracer")
	}
	if c.Profiler == nil {
		t.Error("expected non-nil Profiler")
	}
	if c.Counters == nil {
		t.Error("expected non-nil Counters")
	}
	if c.AuditLog == nil {
		t.Error("expected non-nil AuditLog")
	}
	if c.Logger == nil {
		t.Error("expected non-nil Logger")
	}
}

func TestComposite_TraceCount(t *testing.T) {
	c := NewComposite()
	c.Counters.Get("trace.count").Inc()
	c.Counters.Get("error.count").Add(3)

	snap := c.Counters.Snapshot()
	if snap["trace.count"] != 1 {
		t.Errorf("expected 1, got %d", snap["trace.count"])
	}
	if snap["error.count"] != 3 {
		t.Errorf("expected 3, got %d", snap["error.count"])
	}
}

type mockExporter struct {
	fn func(ctx context.Context, span *Span) error
}

func (m *mockExporter) ExportSpan(ctx context.Context, span *Span) error {
	return m.fn(ctx, span)
}
func (m *mockExporter) Name() string { return "mock" }

func BenchmarkPerfCounter(b *testing.B) {
	pc := NewPerfCounter("bench")
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		pc.Inc()
	}
}

func BenchmarkPerfCounterSet(b *testing.B) {
	ps := NewPerfCounterSet()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		c := ps.Get("bench")
		c.Inc()
	}
}

func BenchmarkTracerStartEnd(b *testing.B) {
	tr := NewTracer()
	ctx := context.Background()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		span, ctx2 := tr.StartSpan(ctx, "bench", nil)
		tr.End(ctx2, span)
	}
}
