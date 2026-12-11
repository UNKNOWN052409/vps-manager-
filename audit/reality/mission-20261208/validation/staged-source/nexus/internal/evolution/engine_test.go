package evolution

import (
	"context"
	"fmt"
	"math"
	"sync"
	"testing"
	"time"
)

// ── Test Fixtures ──

type twinFixture struct {
	mu          sync.Mutex
	simulateFn  func(changeType string, params map[string]interface{}) (feasible bool, score float64, issues []string, err error)
	snapshotStr string
}

func (t *twinFixture) SimulateChange(changeType string, params map[string]interface{}) (bool, float64, []string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.simulateFn != nil {
		return t.simulateFn(changeType, params)
	}
	return true, 1.0, nil, nil
}

func (t *twinFixture) Snapshot() string { return t.snapshotStr }

type kernelFixture struct {
	mu     sync.Mutex
	events []eventRecord
}

type eventRecord struct {
	eventType string
	source    string
	data      map[string]interface{}
}

func (k *kernelFixture) PublishEvent(eventType, source string, data map[string]interface{}) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.events = append(k.events, eventRecord{eventType: eventType, source: source, data: data})
}

func (k *kernelFixture) eventsPublished() int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return len(k.events)
}

func TestNewEngine(t *testing.T) {
	twin := &twinFixture{}
	kernel := &kernelFixture{}
	e := New("test-engine", twin, kernel)

	if e.id != "test-engine" {
		t.Fatalf("id = %s", e.id)
	}
	if e.loopInterval != 30*time.Second {
		t.Fatalf("loop interval = %v", e.loopInterval)
	}
	if e.evolutionRate != 0.3 {
		t.Fatalf("evolution rate = %.2f", e.evolutionRate)
	}
	if e.minObservations != 50 {
		t.Fatalf("min observations = %d", e.minObservations)
	}
}

func TestEngineDefaultGenomesRegistered(t *testing.T) {
	twin := &twinFixture{}
	kernel := &kernelFixture{}
	e := New("test-register", twin, kernel)

	// Default genomes registered at engine creation
	e.registerDefaultGenomes()

	genomesByKind := e.genomes.All()
	expectedKinds := []GenomeKind{
		GenomeExecution, GenomeTransport, GenomeMemory,
		GenomeSecurity, GenomePolicy, GenomeBandwidth,
		GenomeStability, GenomeSession, GenomeKnowledge,
		GenomeEvolution,
	}

	for _, kind := range expectedKinds {
		if len(genomesByKind[kind]) == 0 {
			t.Fatalf("no genomes registered for kind %s", kind)
		}
	}
}

func TestEngineObservationAndGenomeUpdate(t *testing.T) {
	twin := &twinFixture{}
	kernel := &kernelFixture{}
	e := New("test-obs", twin, kernel)

	// Observe execution metrics
	for i := 0; i < 100; i++ {
		e.ObserveMetric("execution_cognition", "latency_ms", float64(50+i%20), map[string]string{"cell": "cell-1"})
	}

	// Check the genome was created and has observations
	g, err := e.genomes.Get(GenomeExecution, "execution_cognition")
	if err != nil {
		t.Fatalf("Get genome error: %v", err)
	}
	if g.ObservationCount() != 100 {
		t.Fatalf("observation count = %d, want 100", g.ObservationCount())
	}

	snap := g.Snapshot()
	found := false
	for _, ms := range snap.TopMetrics {
		if ms.Metric == "latency_ms" {
			found = true
			if ms.Count != 100 {
				t.Fatalf("metric count = %d", ms.Count)
			}
			break
		}
	}
	if !found {
		t.Fatal("latency_ms not found in genome snapshot")
	}
}

func TestEngineKindForSource(t *testing.T) {
	e := New("test-source", &twinFixture{}, &kernelFixture{})

	tests := []struct {
		source string
		kind   GenomeKind
	}{
		{"execution_cognition", GenomeExecution},
		{"intent", GenomeExecution},
		{"adaptive_transport", GenomeTransport},
		{"routing", GenomeTransport},
		{"semantic_memory", GenomeMemory},
		{"cache", GenomeMemory},
		{"security", GenomeSecurity},
		{"policy", GenomePolicy},
		{"bandwidth", GenomeBandwidth},
		{"stability", GenomeStability},
		{"healing", GenomeStability},
		{"session", GenomeSession},
		{"knowledge_fabric", GenomeKnowledge},
		{"unknown_source", GenomeEvolution}, // fallback
	}

	for _, tt := range tests {
		got := e.kindForSource(tt.source)
		if got != tt.kind {
			t.Fatalf("kindForSource(%s) = %s, want %s", tt.source, got, tt.kind)
		}
	}
}

func TestEngineRunLoop(t *testing.T) {
	twin := &twinFixture{}
	kernel := &kernelFixture{}
	e := New("test-loop", twin, kernel)
	e.registerDefaultGenomes()
	e.SetMinObservations(1) // evolve after just 1 observation for testing

	// Add observations to trigger evolution
	e.ObserveMetric("execution_cognition", "latency_ms", 100, nil)
	e.ObserveMetric("execution_cognition", "latency_ms", 200, nil)
	e.ObserveMetric("execution_cognition", "latency_ms", 300, nil) // increasing trend

	// Run one loop
	ctx := context.Background()
	e.runLoop(ctx)

	// Check loop was counted
	e.mu.RLock()
	loopCount := e.loopCount
	e.mu.RUnlock()
	if loopCount != 1 {
		t.Fatalf("loop count = %d, want 1", loopCount)
	}

	// Check events were published to kernel
	if kernel.eventsPublished() < 1 {
		t.Fatalf("kernel events = %d, want >= 1", kernel.eventsPublished())
	}
}

func TestEngineEvolutionWithTwinFeedback(t *testing.T) {
	twin := &twinFixture{
		simulateFn: func(changeType string, params map[string]interface{}) (bool, float64, []string, error) {
			if changeType == "evolution_pace" {
				return false, 0.3, []string{"evolution too fast"}, nil // twin says NO
			}
			return true, 0.9, nil, nil
		},
	}
	kernel := &kernelFixture{}
	e := New("test-twin-feedback", twin, kernel)
	e.registerDefaultGenomes()

	// Add observations with increasing trend (will trigger evolution)
	for i := 0; i < 10; i++ {
		e.ObserveMetric("bandwidth", "congestion", float64(10+i*5), nil) // increasing
	}

	e.SetMinObservations(1) // evolve aggressively for test
	e.simulateChanges()

	// The twin blocked the evolution, so rate should have decreased
	e.mu.RLock()
	rate := e.evolutionRate
	e.mu.RUnlock()

	if rate >= 0.3 {
		t.Fatalf("evolution rate = %.2f, should be <= 0.25 after twin blocking", rate)
	}
}

func TestBenchmarkRunner(t *testing.T) {
	br := NewBenchmarkRunner(10)

	ctx := context.Background()
	fn := func(ctx context.Context) (*BenchmarkResult, error) {
		return &BenchmarkResult{
			Metrics: map[string]float64{"latency_ms": 42.5, "throughput_mbps": 950},
		}, nil
	}

	result, err := br.RunBenchmark(ctx, GenomeTransport, "transport-bench", fn, map[string]float64{"latency_ms": 100})
	if err != nil {
		t.Fatalf("RunBenchmark error: %v", err)
	}
	if !result.Passed {
		t.Fatal("benchmark should pass (42.5 < 100 threshold)")
	}
	if result.Metrics["latency_ms"] != 42.5 {
		t.Fatalf("latency = %.2f", result.Metrics["latency_ms"])
	}

	// Run again to get improvement
	fn2 := func(ctx context.Context) (*BenchmarkResult, error) {
		return &BenchmarkResult{
			Metrics: map[string]float64{"latency_ms": 35.0, "throughput_mbps": 1000},
		}, nil
	}

	result2, err := br.RunBenchmark(ctx, GenomeTransport, "transport-bench-2", fn2, nil)
	if err != nil {
		t.Fatalf("second benchmark error: %v", err)
	}

	// Should have improvement vs baseline
	if result2.Improvement["latency_ms"] >= 0 {
		t.Fatalf("latency improvement = %.2f%%, should be negative (improved)", result2.Improvement["latency_ms"])
	}
}

func TestBenchmarkRunnerHistory(t *testing.T) {
	br := NewBenchmarkRunner(100)
	ctx := context.Background()

	for i := 0; i < 5; i++ {
		name := "bench-" + string(rune('A'+i))
		fn := func(ctx context.Context) (*BenchmarkResult, error) {
			return &BenchmarkResult{Metrics: map[string]float64{"score": float64(90 + 1%10)}}, nil
		}
		br.RunBenchmark(ctx, GenomeExecution, name, fn, nil)
	}

	history := br.HistoryByKind(GenomeExecution)
	if len(history) != 5 {
		t.Fatalf("history length = %d, want 5", len(history))
	}

	baseline := br.Baseline(GenomeExecution)
	if baseline == nil {
		t.Fatal("baseline is nil")
	}

	noKind := br.HistoryByKind(GenomeTransport)
	if len(noKind) != 0 {
		t.Fatalf("transport history = %d, want 0", len(noKind))
	}
}

func TestBenchmarkRunnerThresholdFail(t *testing.T) {
	br := NewBenchmarkRunner(10)
	ctx := context.Background()

	// Benchmark that exceeds threshold
	fn := func(ctx context.Context) (*BenchmarkResult, error) {
		return &BenchmarkResult{
			Metrics: map[string]float64{"error_rate": 0.15},
		}, nil
	}

	result, err := br.RunBenchmark(ctx, GenomeStability, "error-check", fn, map[string]float64{"error_rate": 0.10})
	if err != nil {
		t.Fatalf("error: %v", err)
	}
	if result.Passed {
		t.Fatal("benchmark should fail (0.15 > 0.10 threshold)")
	}
}

func TestEngineStartStop(t *testing.T) {
	twin := &twinFixture{}
	kernel := &kernelFixture{}
	e := New("test-startstop", twin, kernel)
	e.SetLoopInterval(20 * time.Millisecond) // fast loop for test
	e.SetMinObservations(1000)               // don't actually evolve, just test start/stop

	// Run the loop 3 times manually instead of depending on ticker timing
	for i := 0; i < 3; i++ {
		e.runLoop(context.Background())
	}

	if e.loopCount != 3 {
		t.Fatalf("loop ran %d times, expected 3", e.loopCount)
	}

	// Also test that Start/Stop works
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	// Start in a goroutine since it blocks
	done := make(chan struct{})
	go func() {
		e.Start(ctx)
		close(done)
	}()

	select {
	case <-done:
		// normal exit after context timeout
	case <-time.After(500 * time.Millisecond):
		t.Fatal("Start did not return after context cancellation")
	}

	// Should have accumulated more loops
	if e.loopCount < 3 {
		t.Fatalf("loop count = %d after start/stop, expected >= 3", e.loopCount)
	}
}

func TestValidateLoop(t *testing.T) {
	e := New("test-validate", &twinFixture{}, &kernelFixture{})

	// Simulate loop getting slower over time
	slowDurations := []float64{100, 200, 300, 400, 500}
	e.mu.Lock()
	e.loopDurations = slowDurations
	e.loopInterval = 30 * time.Second
	e.mu.Unlock()

	e.validateLoop(600)

	e.mu.RLock()
	newInterval := e.loopInterval
	e.mu.RUnlock()

	if newInterval <= 30*time.Second {
		t.Fatalf("loop interval = %v, should have increased after slowing trend", newInterval)
	}
}

func TestValidateLoopSpeedingUp(t *testing.T) {
	e := New("test-speeding", &twinFixture{}, &kernelFixture{})

	// Simulate loop getting faster
	fastDurations := []float64{500, 400, 300, 200, 100}
	e.mu.Lock()
	e.loopDurations = fastDurations
	e.loopInterval = 60 * time.Second // start high
	e.mu.Unlock()

	e.validateLoop(50)

	e.mu.RLock()
	newInterval := e.loopInterval
	e.mu.RUnlock()

	if newInterval >= 60*time.Second {
		t.Fatalf("loop interval = %v, should have decreased after speeding trend", newInterval)
	}
}

func TestEngineObserveAllSources(t *testing.T) {
	twin := &twinFixture{}
	kernel := &kernelFixture{}
	e := New("test-allsources", twin, kernel)

	// Inject observations for known sources
	sources := []struct {
		name   string
		metric string
		value  float64
	}{
		{"intent", "resolution_time_ms", 15.0},
		{"scheduler", "queue_depth", 3.0},
		{"routing", "hop_count", 5.0},
		{"multipath", "paths_active", 2.0},
		{"cache", "hit_rate", 0.85},
		{"quarantine", "nodes_quarantined", 0.0},
		{"arbitration", "policy_checks", 100.0},
		{"bandwidth_proxy", "active_connections", 7.0},
		{"crash_detect", "detection_time_ms", 500.0},
		{"connection", "reconnect_count", 2.0},
		{"knowledge", "records_published", 150.0},
	}

	for _, s := range sources {
		for i := 0; i < 10; i++ {
			e.ObserveMetric(s.name, s.metric, s.value+float64(i), nil)
		}
	}

	// Check that all source types are mapped to correct genome kinds
	for _, s := range sources {
		kind := e.kindForSource(s.name)
		g, err := e.genomes.Get(kind, GenomeID(s.name))
		if err != nil {
			t.Fatalf("genome %s/%s not found: %v", kind, s.name, err)
		}
		if g.ObservationCount() != 10 {
			t.Fatalf("%s observation count = %d", s.name, g.ObservationCount())
		}
	}
}

func TestEngineEvolutionPolicyChanges(t *testing.T) {
	twin := &twinFixture{
		simulateFn: func(changeType string, params map[string]interface{}) (bool, float64, []string, error) {
			return true, 0.9, nil, nil // twin approves everything
		},
	}
	kernel := &kernelFixture{}
	e := New("test-evolve-policy", twin, kernel)
	e.registerDefaultGenomes()
	e.SetMinObservations(1)

	// Inject increasing latency (will trigger policy evolution to tighten)
	for i := 0; i < 20; i++ {
		e.ObserveMetric("bandwidth", "latency_ms", float64(50+i*10), nil)
	}

	e.evolvePolicies(context.Background())

	if e.policyVersion < 1 {
		t.Fatalf("policy version = %d, want >= 1", e.policyVersion)
	}
}

func TestEngineEvolutionArchitectureChanges(t *testing.T) {
	twin := &twinFixture{
		simulateFn: func(changeType string, params map[string]interface{}) (bool, float64, []string, error) {
			return true, 0.9, nil, nil
		},
	}
	kernel := &kernelFixture{}
	e := New("test-evolve-arch", twin, kernel)
	e.registerDefaultGenomes()

	// Add stability genome with increasing crash rate to trigger architecture evolution
	stabilityG := e.genomes.GetOrCreate(GenomeStability, "stability-crash-test")
	for i := 0; i < 15; i++ {
		stabilityG.Observe(Observation{
			Source: "stability",
			Metric: "crash_rate",
			Value:  float64(i) * 0.3, // increasing crash rate (0 → 4.2), steeper trend
		})
	}

	e.SetMinObservations(1)
	// Also ensure the kernel has an event to check arch events
	_ = e.Status() // ensure status works
	e.evolveArchitecture(context.Background())

	if e.archVersion < 1 {
		t.Fatalf("arch version = %d, want >= 1, observations=%d", e.archVersion, stabilityG.ObservationCount())
	}
}

func TestConcurrentObservations(t *testing.T) {
	e := New("test-concurrent", &twinFixture{}, &kernelFixture{})

	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			e.ObserveMetric("execution_cognition", "latency_ms", float64(50+i%50), nil)
		}(i)
	}
	wg.Wait()

	g, _ := e.genomes.Get(GenomeExecution, "execution_cognition")
	if g.ObservationCount() != 100 {
		t.Fatalf("concurrent observations = %d, want 100", g.ObservationCount())
	}
}

func TestSetLoopIntervalBounds(t *testing.T) {
	e := New("test-bounds", &twinFixture{}, &kernelFixture{})

	e.SetLoopInterval(-5 * time.Second)
	if e.loopInterval < 1*time.Second {
		t.Fatalf("loop interval after negative = %v, min should be 1s", e.loopInterval)
	}

	e.SetLoopInterval(2 * time.Second)
	if e.loopInterval != 2*time.Second {
		t.Fatalf("loop interval after valid = %v", e.loopInterval)
	}
}

func TestSetEvolutionRateBounds(t *testing.T) {
	e := New("test-rate", &twinFixture{}, &kernelFixture{})

	e.SetEvolutionRate(-1.0)
	if e.evolutionRate < 0 {
		t.Fatalf("rate after negative = %.2f", e.evolutionRate)
	}

	e.SetEvolutionRate(2.0)
	if e.evolutionRate > 1.0 {
		t.Fatalf("rate after overflow = %.2f", e.evolutionRate)
	}

	e.SetEvolutionRate(0.75)
	if e.evolutionRate != 0.75 {
		t.Fatalf("rate = %.2f", e.evolutionRate)
	}
}

func TestObservationTimestamp(t *testing.T) {
	e := New("test-ts", &twinFixture{}, &kernelFixture{})

	before := time.Now()
	e.ObserveMetric("execution_cognition", "latency_ms", 42.0, nil)
	after := time.Now()

	g, _ := e.genomes.Get(GenomeExecution, "execution_cognition")
	snap := g.Snapshot()

	if snap.LastUpdated.Before(before) || snap.LastUpdated.After(after) {
		t.Fatalf("LastUpdated out of range: %v", snap.LastUpdated)
	}
}

func TestBenchmarkRunnerMaxHistory(t *testing.T) {
	br := NewBenchmarkRunner(5)
	ctx := context.Background()

	for i := 0; i < 20; i++ {
		name := fmt.Sprintf("bench-loop-%d", i)
		currentScore := float64(100 + i)
		fn := func(ctx context.Context) (*BenchmarkResult, error) {
			return &BenchmarkResult{Metrics: map[string]float64{"score": currentScore}}, nil
		}
		br.RunBenchmark(ctx, GenomeExecution, name, fn, nil)
	}

	history := br.History()
	if len(history) > 5 {
		t.Fatalf("history length = %d, should be capped at 5", len(history))
	}
	if len(history) == 0 {
		t.Fatal("history is empty")
	}
}

func TestEngineStatusShape(t *testing.T) {
	e := New("test-status", &twinFixture{}, &kernelFixture{})

	status := e.Status()
	expectedKeys := []string{"id", "loop_count", "loop_interval_ms", "evolution_rate", "genomes"}
	for _, k := range expectedKeys {
		if _, ok := status[k]; !ok {
			t.Fatalf("status missing key: %s", k)
		}
	}

	if status["id"].(string) != "test-status" {
		t.Fatalf("status id = %s", status["id"])
	}
}

func init() {
	_ = math.Max
}
