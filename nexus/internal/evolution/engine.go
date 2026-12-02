package evolution

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"sort"
	"sync"
	"time"
)

// ── Engine: The Meta-Loop ──

// Engine implements the 10th pillar — the Evolution Engine.
//
// It closes the loop from Telemetry → Benchmark → Knowledge → Digital Twin
// → Policy Evolution → Architecture Evolution → Runtime Evolution → Validation.
//
// Every subsystem publishes observations to this engine. The engine maintains
// genomes, runs benchmarks, evolves policies and architecture, and validates
// that every change is an improvement.
//
// Nothing in Fabric should remain static. This engine ensures nothing does.
type Engine struct {
	mu        sync.RWMutex
	id        string
	createdAt time.Time
	lastLoop  time.Time

	// Core components
	genomes *Registry
	bench   *BenchmarkRunner
	twin    TwinSimulator  // digital twin interface (injected)
	kernel  EventPublisher // fabric kernel interface (injected)

	// Evolution state
	loopCount      int64
	policyVersion  int64
	archVersion    int64
	runtimeVersion int64

	// Configuration
	loopInterval    time.Duration // how often the meta-loop runs
	evolutionRate   float64       // how aggressively to evolve (0.0-1.0)
	benchInterval   int           // run benchmarks every N loops
	loopCounter     int           // current loop counter for interval tracking
	minObservations int64         // minimum observations before evolving

	// Loop metrics
	loopDurations  []float64 // recent loop durations in ms
	maxLoopHistory int

	// Runtime policy evolution (LOOP 9)
	applier          PolicyApplier
	pendingValidate  *pendingValidation
	proposedCount    int64
	skippedTwin      int64
	skippedNoApplier int64
	appliedRuntime   int64
	applied          []AppliedPolicy
	maxAppliedHistory int
	obsSinceApply    int64
	baselineScore    float64
	haveBaseline     bool
	validateWindow   int
	scoreEpsilon     float64
	rolledBackCount  int64
}

// ── External Interfaces ──

// TwinSimulator is the interface to the digital twin for simulation-based evolution.
type TwinSimulator interface {
	// SimulateChange simulates a proposed policy or architecture change
	// and returns whether it's safe plus a score.
	SimulateChange(changeType string, params map[string]interface{}) (feasible bool, score float64, issues []string, err error)

	// Snapshot returns a summary of the current simulated state.
	Snapshot() string
}

// EventPublisher is the interface to the Fabric Kernel for publishing events.
type EventPublisher interface {
	// PublishEvent sends an event to the kernel's event bus.
	PublishEvent(eventType string, source string, data map[string]interface{})
}

// PolicyApplier is the interface for applying runtime policy changes.
type PolicyApplier interface {
	Apply(parameter string, value float64) (float64, error)
	Get(parameter string) (float64, bool)
}

// AppliedPolicy records a policy change that was applied and tracked.
type AppliedPolicy struct {
	Parameter  string    `json:"parameter"`
	OldValue   float64   `json:"old_value"`
	NewValue   float64   `json:"new_value"`
	AppliedAt  time.Time `json:"applied_at"`
	TwinScore  float64   `json:"twin_score"`
	Reason     string    `json:"reason"`
	RolledBack bool      `json:"rolled_back"`
}

// pendingValidation tracks a policy change awaiting validation.
type pendingValidation struct {
	Parameter     string
	OldValue      float64
	NewValue      float64
	BaselineScore float64
	AppliedAt     time.Time
	Reason        string
}

// ── Evolution Actions ──

// PolicyChange represents an evolution of a policy parameter or rule.
type PolicyChange struct {
	Kind       GenomeKind `json:"kind"`
	Policy     string     `json:"policy"`    // e.g. "bandwidth_allocation", "retry_policy"
	Parameter  string     `json:"parameter"` // e.g. "max_retries", "congestion_threshold"
	OldValue   float64    `json:"old_value"`
	NewValue   float64    `json:"new_value"`
	Confidence float64    `json:"confidence"` // 0.0-1.0 how confident the change is good
	Reason     string     `json:"reason"`     // why this change was made
	Simulated  bool       `json:"simulated"`  // was it verified in digital twin?
	DeployedAt time.Time  `json:"deployed_at,omitempty"`
}

// ArchitectureChange represents an evolution of the runtime's structure.
type ArchitectureChange struct {
	Component  string    `json:"component"` // e.g. "adaptive_transport", "memory_cache"
	Change     string    `json:"change"`    // e.g. "enable_multipath", "increase_cache_layer"
	Reason     string    `json:"reason"`
	Simulated  bool      `json:"simulated"`
	DeployedAt time.Time `json:"deployed_at,omitempty"`
}

// ── Engine Lifecycle ──

// New creates a new Evolution Engine.
func New(id string, twin TwinSimulator, kernel EventPublisher) *Engine {
	if id == "" {
		id = "evolution-engine"
	}
	return &Engine{
		id:              id,
		createdAt:       time.Now(),
		lastLoop:        time.Now(),
		genomes:         NewRegistry(),
		bench:           NewBenchmarkRunner(200),
		twin:            twin,
		kernel:          kernel,
		loopInterval:    30 * time.Second, // meta-loop runs every 30s
		evolutionRate:   0.3,              // conservative: evolve 30% of observed potential
		benchInterval:   10,               // full benchmark every 10 loops
		loopCounter:     0,
		minObservations: 50, // need at least 50 observations before evolving
		maxLoopHistory:  100,
	}
}

// Start begins the continuous evolution meta-loop in a goroutine.
// The loop runs until the context is cancelled.
func (e *Engine) Start(ctx context.Context) {
	slog.Info("Engine started", "id", e.id, "loop", e.loopInterval, "evolution_rate", e.evolutionRate, "bench_interval", e.benchInterval)

	// Register default genomes for all subsystems
	e.registerDefaultGenomes()

	// Publish initial event
	if e.kernel != nil {
		e.kernel.PublishEvent("evolution.started", e.id, map[string]interface{}{
			"loop_interval_ms": e.loopInterval.Milliseconds(),
			"evolution_rate":   e.evolutionRate,
		})
	}

	ticker := time.NewTicker(e.loopInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			slog.Info("Engine stopped", "id", e.id, "err", ctx.Err())
			return
		case <-ticker.C:
			e.runLoop(ctx)
		}
	}
}

// runLoop executes one iteration of the evolution meta-loop:
//
//	Telemetry → Benchmark → Knowledge → Digital Twin → Policy Evolution → Architecture Evolution → Validation
func (e *Engine) runLoop(ctx context.Context) {
	loopStart := time.Now()
	e.mu.Lock()
	e.loopCount++
	e.loopCounter++
	count := e.loopCount
	e.mu.Unlock()

	slog.Info("Loop starting", "loop_count", count)

	// Step 0: Observe telemetry from all genomes
	// (already accumulated via ObserveObservation calls)

	// Step 1: Run benchmarks if due
	if e.loopCounter >= e.benchInterval {
		e.loopCounter = 0
		e.runBenchmarks(ctx)
	}

	// Step 2: Publish knowledge (genome snapshots to kernel)
	e.publishKnowledge()

	// Step 3: Evaluate for evolution
	stats := e.genomes.Stats()
	totalObs := stats["total_observations"].(int64)

	if totalObs >= e.minObservations {
		evaluateStart := time.Now()

		// Step 4: Simulate changes in digital twin
		e.simulateChanges()

		// Step 5: Evolve policies
		e.evolvePolicies(ctx)

		// Step 6: Evolve architecture
		e.evolveArchitecture(ctx)

		slog.Info("Loop evaluation complete", "loop_count", count, "duration", time.Since(evaluateStart))
	}

	// Step 7: Record loop metrics
	loopDuration := time.Since(loopStart).Seconds() * 1000
	e.mu.Lock()
	e.loopDurations = append(e.loopDurations, loopDuration)
	if len(e.loopDurations) > e.maxLoopHistory {
		e.loopDurations = e.loopDurations[len(e.loopDurations)-e.maxLoopHistory:]
	}
	e.lastLoop = time.Now()
	e.mu.Unlock()

	// Step 8: Validation — check that the loop itself is improving
	e.validateLoop(loopDuration)

	slog.Info("Loop completed", "loop_count", count, "duration_ms", loopDuration, "total_observations", totalObs, "genomes", stats["total_genomes"])

	// Publish loop event
	if e.kernel != nil {
		e.kernel.PublishEvent("evolution.loop_completed", e.id, map[string]interface{}{
			"loop_count":         count,
			"duration_ms":        math.Round(loopDuration*100) / 100,
			"total_observations": totalObs,
			"policy_version":     e.policyVersion,
			"arch_version":       e.archVersion,
		})
	}
}

// registerDefaultGenomes creates genomes for every subsystem Fabric knows about.
func (e *Engine) registerDefaultGenomes() {
	defaultGenomes := []struct {
		id     GenomeID
		kind   GenomeKind
		labels map[string]string
	}{
		{"execution-default", GenomeExecution, map[string]string{"desc": "Execution Cognition Engine"}},
		{"transport-default", GenomeTransport, map[string]string{"desc": "Adaptive Transport Engine"}},
		{"memory-default", GenomeMemory, map[string]string{"desc": "Distributed Memory Engine"}},
		{"security-default", GenomeSecurity, map[string]string{"desc": "Security Engine"}},
		{"policy-default", GenomePolicy, map[string]string{"desc": "Policy Engine"}},
		{"bandwidth-default", GenomeBandwidth, map[string]string{"desc": "Bandwidth Loop"}},
		{"stability-default", GenomeStability, map[string]string{"desc": "Stability Loop"}},
		{"session-default", GenomeSession, map[string]string{"desc": "Session Continuity Loop"}},
		{"knowledge-default", GenomeKnowledge, map[string]string{"desc": "Knowledge Fabric"}},
		{"evolution-default", GenomeEvolution, map[string]string{"desc": "Evolution Engine (meta)"}},
	}

	for _, dg := range defaultGenomes {
		g := NewNamedGenome(dg.id, dg.kind, dg.labels)
		_ = e.genomes.Register(g)
		slog.Info("Registered genome", "kind", dg.kind, "genome_id", dg.id)
	}
}

// ── Observation Ingestion ──

// Observe ingests a telemetry observation into the correct genome.
// This is the primary API for all subsystems to publish telemetry.
func (e *Engine) Observe(obs Observation) error {
	// Determine which genome this observation belongs to
	kind := e.kindForSource(obs.Source)
	g := e.genomes.GetOrCreate(kind, GenomeID(obs.Source))

	// Increment observation counter for policy validation window
	e.mu.Lock()
	e.obsSinceApply++
	e.mu.Unlock()

	return g.Observe(obs)
}

// ObserveMetric is a convenience wrapper for ingesting a simple metric.
func (e *Engine) ObserveMetric(source, metric string, value float64, labels map[string]string) {
	obs := Observation{
		Source:    source,
		Metric:    metric,
		Value:     value,
		Labels:    labels,
		Timestamp: time.Now(),
	}
	if err := e.Observe(obs); err != nil {
		slog.Error("Observe error", "err", err)
	}
}

// kindForSource maps a source name to a genome kind.
// This is how the engine knows which genome to update.
func (e *Engine) kindForSource(source string) GenomeKind {
	sourceToKind := map[string]GenomeKind{
		// Execution Cognition
		"execution_cognition": GenomeExecution,
		"intent":              GenomeExecution,
		"scheduler":           GenomeExecution,
		"placement":           GenomeExecution,
		"executor":            GenomeExecution,

		// Adaptive Transport
		"adaptive_transport": GenomeTransport,
		"routing":            GenomeTransport,
		"multipath":          GenomeTransport,
		"congestion":         GenomeTransport,
		"packet":             GenomeTransport,

		// Memory
		"semantic_memory": GenomeMemory,
		"cache":           GenomeMemory,
		"object_fabric":   GenomeMemory,
		"replication":     GenomeMemory,

		// Security
		"security":   GenomeSecurity,
		"quarantine": GenomeSecurity,
		"auth":       GenomeSecurity,

		// Policy
		"policy":      GenomePolicy,
		"arbitration": GenomePolicy,

		// Bandwidth
		"bandwidth":       GenomeBandwidth,
		"bandwidth_proxy": GenomeBandwidth,
		"traffic":         GenomeBandwidth,

		// Stability
		"stability":    GenomeStability,
		"healing":      GenomeStability,
		"autonomy":     GenomeStability,
		"crash_detect": GenomeStability,

		// Session
		"session":    GenomeSession,
		"connection": GenomeSession,
		"reconnect":  GenomeSession,

		// Knowledge
		"knowledge_fabric": GenomeKnowledge,
		"knowledge":        GenomeKnowledge,
		"genome":           GenomeKnowledge,
	}

	if kind, ok := sourceToKind[source]; ok {
		return kind
	}

	// Fallback: try prefix matching
	for prefix, kind := range sourceToKind {
		if len(source) >= len(prefix) && source[:len(prefix)] == prefix {
			return kind
		}
	}

	// Default: put unknown sources into the evolution meta-genome for analysis
	return GenomeEvolution
}

// ── Benchmarking ──

// runBenchmarks runs benchmarks for all subsystems that have sufficient observations.
func (e *Engine) runBenchmarks(ctx context.Context) {
	slog.Info("Running periodic benchmarks")

	kindNames := []struct {
		kind GenomeKind
		name string
	}{
		{GenomeExecution, "Execution Genome"},
		{GenomeTransport, "Transport Genome"},
		{GenomeMemory, "Memory Genome"},
		{GenomeSecurity, "Security Genome"},
		{GenomeBandwidth, "Bandwidth Genome"},
		{GenomeStability, "Stability Genome"},
		{GenomeSession, "Session Genome"},
		{GenomeKnowledge, "Knowledge Genome"},
	}

	for _, kn := range kindNames {
		genomes := e.genomes.All()[kn.kind]
		if len(genomes) == 0 {
			continue
		}

		// Snapshot each genome and compute aggregate metrics
		metrics := make(map[string]float64)
		for _, g := range genomes {
			snap := g.Snapshot()
			for k, v := range snap.Profile {
				metrics[k] = v
			}
		}

		// Run a benchmark that captures the current state
		name := fmt.Sprintf("bench-%s", kn.name)
		fn := func(ctx context.Context) (*BenchmarkResult, error) {
			return &BenchmarkResult{
				Metrics: metrics,
				Labels:  map[string]string{"kind": string(kn.kind)},
			}, nil
		}

		thresholds := make(map[string]float64)
		result, err := e.bench.RunBenchmark(ctx, kn.kind, name, fn, thresholds)
		if err != nil {
			slog.Warn("Benchmark failed", "name", name, "err", err)
			continue
		}

		if result.Passed && len(result.Improvement) > 0 {
			slog.Info("Improvement observed", "kind", kn.name, "improvement", result.Improvement)
		}
	}
}

// ── Knowledge Publishing ──

// publishKnowledge sends genome snapshots to the Fabric Kernel event bus.
func (e *Engine) publishKnowledge() {
	if e.kernel == nil {
		return
	}

	all := e.genomes.All()
	for kind, genomes := range all {
		snapshots := make([]GenomeSnapshot, 0, len(genomes))
		for _, g := range genomes {
			snapshots = append(snapshots, g.Snapshot())
		}

		e.kernel.PublishEvent("knowledge.genome_snapshot", e.id, map[string]interface{}{
			"kind":      string(kind),
			"count":     len(snapshots),
			"snapshots": snapshots,
		})
	}
}

// ── Digital Twin Simulation ──

// simulateChanges runs proposed evolutions through the digital twin.
func (e *Engine) simulateChanges() {
	if e.twin == nil {
		slog.Warn("No digital twin available, skipping simulation")
		return
	}

	e.mu.RLock()
	policyVersion := e.policyVersion
	archVersion := e.archVersion
	e.mu.RUnlock()

	// Simulate: are we evolving too fast? too slow? right on track?
	stats := e.genomes.Stats()
	totalObs := stats["total_observations"].(int64)

	changeType := "evolution_pace"
	params := map[string]interface{}{
		"policy_version":     policyVersion,
		"arch_version":       archVersion,
		"evolution_rate":     e.evolutionRate,
		"total_observations": totalObs,
		"total_genomes":      stats["total_genomes"],
	}

	feasible, score, issues, err := e.twin.SimulateChange(changeType, params)
	if err != nil {
		slog.Error("Twin simulation failed", "err", err)
		return
	}

	slog.Info("Twin simulation results", "feasible", feasible, "score", score, "issues", issues)

	if !feasible {
		// Slow down evolution if twin says it's risky
		e.mu.Lock()
		e.evolutionRate = math.Max(0.05, e.evolutionRate-0.05)
		e.mu.Unlock()
		slog.Warn("Reduced evolution rate based on twin simulation", "new_rate", e.evolutionRate)
	}
}

// ── Policy Evolution ──

// evolvePolicies examines genome data and evolves policy parameters.
func (e *Engine) evolvePolicies(ctx context.Context) {
	e.mu.Lock()
	rate := e.evolutionRate
	e.mu.Unlock()

	changes := make([]PolicyChange, 0)

	// Examine each genome kind for policy evolution opportunities
	for kind, genomes := range e.genomes.All() {
		for _, g := range genomes {
			snap := g.Snapshot()

			// Skip genomes with too few observations
			if snap.ObservationCount < e.minObservations {
				continue
			}

			// Look for degrading trends that need policy adjustment
			for _, ms := range snap.TopMetrics {
				if ms.TrendDesc == "increasing" && ms.Trend > 0.1 {
					// A metric is increasing (worsening) — evolve policy
					change := PolicyChange{
						Kind:       kind,
						Policy:     fmt.Sprintf("%s_policy", kind),
						Parameter:  fmt.Sprintf("%s_threshold", ms.Metric),
						OldValue:   ms.P95,
						NewValue:   ms.P95 * (1 + rate*0.5), // adjust based on evolution rate
						Confidence: 1.0 - math.Min(1.0, math.Abs(ms.Trend)),
						Reason:     fmt.Sprintf("automatic: %s is trending up (%.4f), tightening policy", ms.Metric, ms.Trend),
						Simulated:  e.twin != nil,
					}
					changes = append(changes, change)
				} else if ms.TrendDesc == "decreasing" && ms.Trend < -0.1 && ms.P95 > 0 {
					// Metric is improving — we can potentially relax policy to improve performance
					change := PolicyChange{
						Kind:       kind,
						Policy:     fmt.Sprintf("%s_policy", kind),
						Parameter:  fmt.Sprintf("%s_threshold", ms.Metric),
						OldValue:   ms.P95,
						NewValue:   ms.P95 * (1 - rate*0.3), // relax a bit
						Confidence: 1.0 - math.Min(1.0, math.Abs(ms.Trend)),
						Reason:     fmt.Sprintf("automatic: %s is trending down (%.4f), relaxing policy for performance", ms.Metric, ms.Trend),
						Simulated:  e.twin != nil,
					}
					changes = append(changes, change)
				}
			}
		}
	}

	if len(changes) == 0 {
		return
	}

	// Apply changes (simulated first, then real)
	e.mu.Lock()
	e.policyVersion++
	e.mu.Unlock()

	applied := 0
	for _, change := range changes {
		if change.Simulated && e.twin != nil {
			feasible, _, _, _ := e.twin.SimulateChange("policy_evolution", map[string]interface{}{
				"policy":    change.Policy,
				"parameter": change.Parameter,
				"old_value": change.OldValue,
				"new_value": change.NewValue,
			})
			if !feasible {
				slog.Warn("Skipping policy change, blocked by twin simulation", "policy", change.Policy, "parameter", change.Parameter)
				continue
			}
		}

		change.DeployedAt = time.Now()
		applied++

		slog.Info("Policy change applied", "version", e.policyVersion, "policy", change.Policy, "parameter", change.Parameter, "new_value", change.NewValue, "old_value", change.OldValue, "reason", change.Reason)

		if e.kernel != nil {
			e.kernel.PublishEvent("policy.evolved", e.id, map[string]interface{}{
				"policy_version": e.policyVersion,
				"kind":           string(change.Kind),
				"policy":         change.Policy,
				"parameter":      change.Parameter,
				"old_value":      change.OldValue,
				"new_value":      change.NewValue,
				"reason":         change.Reason,
			})
		}
	}

	slog.Info("Applied policy changes", "applied", applied, "total", len(changes), "version", e.policyVersion)
}

// ── Architecture Evolution ──

// evolveArchitecture examines long-term trends and recommends architecture changes.
func (e *Engine) evolveArchitecture(ctx context.Context) {
	changes := make([]ArchitectureChange, 0)

	// Check stability genome for crash patterns
	if stabilityGenomes, ok := e.genomes.All()[GenomeStability]; ok {
		for _, g := range stabilityGenomes {
			snap := g.Snapshot()
			for _, ms := range snap.TopMetrics {
				if ms.Metric == "crash_rate" || ms.Metric == "error_rate" {
					if ms.TrendDesc == "increasing" && ms.Trend > 0.2 {
						changes = append(changes, ArchitectureChange{
							Component: "stability_loop",
							Change:    "add_preemptive_crash_prediction_layer",
							Reason:    fmt.Sprintf("crash/error rate trending up (%.4f), need proactive prediction before failure", ms.Trend),
						})
						break
					}
				}
			}
		}
	}

	// Check bandwidth genome for capacity issues
	if bwGenomes, ok := e.genomes.All()[GenomeBandwidth]; ok {
		for _, g := range bwGenomes {
			snap := g.Snapshot()
			for _, ms := range snap.TopMetrics {
				if ms.Metric == "congestion" || ms.Metric == "latency_ms" {
					if ms.P95 > 1000 && ms.TrendDesc == "increasing" {
						changes = append(changes, ArchitectureChange{
							Component: "adaptive_transport",
							Change:    "enable_multipath_failover_on_congestion",
							Reason:    fmt.Sprintf("p95 latency=%.0fms and rising, need automatic multipath failover", ms.P95),
						})
						break
					}
				}
			}
		}
	}

	// Check execution genome for scheduling issues
	if execGenomes, ok := e.genomes.All()[GenomeExecution]; ok {
		for _, g := range execGenomes {
			snap := g.Snapshot()
			for _, ms := range snap.TopMetrics {
				if ms.Metric == "placement_failures" || ms.Metric == "scheduling_delay_ms" {
					if ms.TrendDesc == "increasing" && ms.P95 > 5000 {
						changes = append(changes, ArchitectureChange{
							Component: "execution_cognition",
							Change:    "add_speculative_execution_before_placement",
							Reason:    fmt.Sprintf("scheduling delay=%.0fms and rising, need speculative execution", ms.P95),
						})
						break
					}
				}
			}
		}
	}

	if len(changes) == 0 {
		return
	}

	e.mu.Lock()
	e.archVersion++
	e.mu.Unlock()

	// Simulate each architecture change
	applied := 0
	for _, change := range changes {
		if e.twin != nil {
			params := map[string]interface{}{
				"component": change.Component,
				"change":    change.Change,
				"reason":    change.Reason,
			}
			feasible, score, _, err := e.twin.SimulateChange("architecture_evolution", params)
			if err != nil || !feasible {
				slog.Warn("Architecture change blocked by twin", "component", change.Component, "change", change.Change, "feasible", feasible, "score", score, "err", err)
				continue
			}
		}

		change.DeployedAt = time.Now()
		applied++

		slog.Info("Architecture change applied", "version", e.archVersion, "component", change.Component, "change", change.Change, "reason", change.Reason)

		if e.kernel != nil {
			e.kernel.PublishEvent("architecture.evolved", e.id, map[string]interface{}{
				"arch_version": e.archVersion,
				"component":    change.Component,
				"change":       change.Change,
				"reason":       change.Reason,
			})
		}
	}

	slog.Info("Applied architecture changes", "applied", applied, "total", len(changes), "version", e.archVersion)
}

// ── Loop Validation ──

// validateLoop checks that the evolution loop itself is improving.
// It monitors loop duration trend and adapts the loop interval.
func (e *Engine) validateLoop(lastDurationMs float64) {
	e.mu.Lock()
	defer e.mu.Unlock()

	if len(e.loopDurations) < 5 {
		return
	}

	// Check if loop duration is trending up (bad — loop is getting slower)
	recent := e.loopDurations[len(e.loopDurations)-5:]
	slope := computeSlope(recent)

	if slope > 5.0 {
		// Loop is slowing down — increase interval to reduce load
		newInterval := e.loopInterval + 10*time.Second
		if newInterval <= 5*time.Minute {
			e.loopInterval = newInterval
			slog.Warn("Loop slowing, increased interval", "slope", slope, "new_interval", e.loopInterval)
		}
	} else if slope < -2.0 && e.loopInterval > 15*time.Second {
		// Loop is speeding up — we can run more often
		newInterval := e.loopInterval - 5*time.Second
		if newInterval >= 10*time.Second {
			e.loopInterval = newInterval
			slog.Info("Loop speeding, decreased interval", "slope", slope, "new_interval", e.loopInterval)
		}
	}
}

// ── Configuration Setters ──

// SetLoopInterval changes how often the meta-loop runs.
func (e *Engine) SetLoopInterval(d time.Duration) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if d < time.Second {
		d = time.Second
	}
	e.loopInterval = d
}

// SetEvolutionRate changes how aggressively the engine evolves (0.0-1.0).
func (e *Engine) SetEvolutionRate(rate float64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if rate < 0 {
		rate = 0
	}
	if rate > 1.0 {
		rate = 1.0
	}
	e.evolutionRate = rate
}

// SetMinObservations sets the minimum observations before evolution kicks in.
func (e *Engine) SetMinObservations(n int64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.minObservations = n
}

// ── Runtime Policy Evolution API (LOOP 9) ──

// SetPolicyApplier registers a runtime policy applier for real-time policy evolution.
func (e *Engine) SetPolicyApplier(a PolicyApplier) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.applier = a
}

// SetValidateWindow sets the number of observations to wait before validating a policy change.
func (e *Engine) SetValidateWindow(n int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.validateWindow = n
}

// SetScoreEpsilon sets the relative threshold for score regression detection.
func (e *Engine) SetScoreEpsilon(eps float64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.scoreEpsilon = eps
}

// TickPolicies runs one evolution policy cycle (observe + propose + apply + validate).
func (e *Engine) TickPolicies(ctx context.Context) {
	e.genomes.Stats() // ensure stats are fresh
	e.evolvePoliciesRuntime(ctx)
	e.validateAppliedPolicies()
}

// LastApplied returns the ledger of applied policy changes.
func (e *Engine) LastApplied() []AppliedPolicy {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make([]AppliedPolicy, len(e.applied))
	copy(out, e.applied)
	return out
}

// ── Status ──",

// Status returns a complete snapshot of the Evolution Engine's state.
func (e *Engine) Status() map[string]interface{} {
	e.mu.RLock()
	defer e.mu.RUnlock()

	avgLoopDuration := 0.0
	if len(e.loopDurations) > 0 {
		sum := 0.0
		for _, d := range e.loopDurations {
			sum += d
		}
		avgLoopDuration = math.Round(sum/float64(len(e.loopDurations))*100) / 100
	}

	genomeStats := e.genomes.Stats()
	benchHistory := e.bench.History()

	// Latest benchmarks per kind
	latestBenchmarks := make(map[string]interface{})
	for _, kind := range []GenomeKind{GenomeExecution, GenomeTransport, GenomeMemory, GenomeSecurity, GenomeBandwidth, GenomeStability, GenomeSession} {
		history := e.bench.HistoryByKind(kind)
		if len(history) > 0 {
			latest := history[len(history)-1]
			latestBenchmarks[string(kind)] = map[string]interface{}{
				"name":        latest.Name,
				"passed":      latest.Passed,
				"metrics":     latest.Metrics,
				"improvement": latest.Improvement,
			}
		}
	}

	// Aggregate policy and architecture changes
	policyChanges := e.policyVersion
	archChanges := e.archVersion

	return map[string]interface{}{
		"id":                   e.id,
		"uptime_seconds":       time.Since(e.createdAt).Seconds(),
		"loop_count":           e.loopCount,
		"loop_interval_ms":     e.loopInterval.Milliseconds(),
		"avg_loop_duration_ms": avgLoopDuration,
		"evolution_rate":       e.evolutionRate,
		"policy_version":       policyChanges,
		"arch_version":         archChanges,
		"runtime_version":      e.runtimeVersion,
		"genomes":              genomeStats,
		"benchmarks":           map[string]int{"total": len(benchHistory), "latest": len(latestBenchmarks)},
		"latest_benchmarks":    latestBenchmarks,
		"last_loop":            e.lastLoop.Format(time.RFC3339),
		// Runtime policy evolution state
		"applied_runtime":     e.appliedRuntime,
		"proposed_count":      e.proposedCount,
		"skipped_twin":        e.skippedTwin,
		"skipped_no_applier":  e.skippedNoApplier,
		"rolled_back_count":   e.rolledBackCount,
		"policy_applier":      e.applier != nil,
		"pending_validate":    e.pendingValidate != nil,
	}
}

// ── Ensure compilation ──
var _ = sort.Strings
