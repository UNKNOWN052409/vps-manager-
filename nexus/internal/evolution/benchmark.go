package evolution

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"sync"
	"time"
)

// ── Benchmark Framework ──

// BenchmarkID uniquely identifies a benchmark run.
type BenchmarkID string

// BenchmarkResult captures the outcome of a single benchmark.
type BenchmarkResult struct {
	ID          BenchmarkID        `json:"id"`
	Name        string             `json:"name"`
	Kind        GenomeKind         `json:"kind"` // which subsystem was benchmarked
	StartedAt   time.Time          `json:"started_at"`
	CompletedAt time.Time          `json:"completed_at"`
	DurationMs  int64              `json:"duration_ms"`
	Metrics     map[string]float64 `json:"metrics"` // key metric name → value
	Labels      map[string]string  `json:"labels,omitempty"`
	Improvement map[string]float64 `json:"improvement,omitempty"` // metric → % change vs baseline
	ComparedTo  BenchmarkID        `json:"compared_to,omitempty"` // baseline benchmark ID
	Passed      bool               `json:"passed"`                // did it meet the threshold?
	Thresholds  map[string]float64 `json:"thresholds,omitempty"`  // metric → pass threshold
	Errors      []string           `json:"errors,omitempty"`
	SubResults  []*BenchmarkResult `json:"sub_results,omitempty"`
}

// BenchmarkFunc is a function that runs a benchmark and returns results.
type BenchmarkFunc func(ctx context.Context) (*BenchmarkResult, error)

// BenchmarkRunner manages benchmark execution, baselines, and comparison.
type BenchmarkRunner struct {
	mu         sync.RWMutex
	baselines  map[GenomeKind]*BenchmarkResult // most recent "before" per kind
	history    []*BenchmarkResult              // all benchmark results
	maxHistory int
}

// NewBenchmarkRunner creates a benchmark runner with bounded history.
func NewBenchmarkRunner(maxHistory int) *BenchmarkRunner {
	if maxHistory <= 0 {
		maxHistory = 100
	}
	return &BenchmarkRunner{
		baselines:  make(map[GenomeKind]*BenchmarkResult),
		history:    make([]*BenchmarkResult, 0, maxHistory),
		maxHistory: maxHistory,
	}
}

// RunBenchmark executes a benchmark function, computes improvement vs baseline,
// updates the baseline for the subsystem, and appends to history.
func (br *BenchmarkRunner) RunBenchmark(ctx context.Context, kind GenomeKind, name string, fn BenchmarkFunc, thresholds map[string]float64) (*BenchmarkResult, error) {
	start := time.Now()
	slog.Info("Running benchmark", "kind", kind, "name", name)

	result, err := fn(ctx)
	if err != nil {
		return nil, fmt.Errorf("evolution: benchmark %s failed: %w", name, err)
	}

	result.ID = BenchmarkID(fmt.Sprintf("bm-%s-%d", kind, start.UnixNano()))
	result.Name = name
	result.Kind = kind
	result.StartedAt = start
	result.CompletedAt = time.Now()
	result.DurationMs = time.Since(start).Milliseconds()
	result.Thresholds = thresholds

	// Compute improvement vs baseline
	br.mu.RLock()
	baseline := br.baselines[kind]
	br.mu.RUnlock()

	if baseline != nil {
		improvement := make(map[string]float64)
		for metric, current := range result.Metrics {
			if prev, ok := baseline.Metrics[metric]; ok && prev != 0 {
				change := ((current - prev) / math.Abs(prev)) * 100
				improvement[metric] = math.Round(change*100) / 100
			}
		}
		result.Improvement = improvement
		result.ComparedTo = baseline.ID
	}

	// Check thresholds
	result.Passed = true
	for metric, threshold := range thresholds {
		if val, ok := result.Metrics[metric]; ok {
			if val > threshold {
				result.Passed = false
				result.Errors = append(result.Errors, fmt.Sprintf("%s=%.2f exceeds threshold %.2f", metric, val, threshold))
			}
		}
	}

	// Update baseline and history
	br.mu.Lock()
	br.baselines[kind] = result
	br.history = append(br.history, result)
	if len(br.history) > br.maxHistory {
		br.history = br.history[len(br.history)-br.maxHistory:]
	}
	br.mu.Unlock()

	slog.Info("Benchmark completed", "name", name, "passed", result.Passed, "metrics", result.Metrics, "improvement", result.Improvement)

	return result, nil
}

// Baseline returns the current baseline for a subsystem kind.
func (br *BenchmarkRunner) Baseline(kind GenomeKind) *BenchmarkResult {
	br.mu.RLock()
	defer br.mu.RUnlock()
	return br.baselines[kind]
}

// History returns all benchmark results in chronological order.
func (br *BenchmarkRunner) History() []*BenchmarkResult {
	br.mu.RLock()
	defer br.mu.RUnlock()
	out := make([]*BenchmarkResult, len(br.history))
	copy(out, br.history)
	return out
}

// HistoryByKind returns benchmark results for a specific subsystem.
func (br *BenchmarkRunner) HistoryByKind(kind GenomeKind) []*BenchmarkResult {
	br.mu.RLock()
	defer br.mu.RUnlock()
	var out []*BenchmarkResult
	for _, r := range br.history {
		if r.Kind == kind {
			out = append(out, r)
		}
	}
	return out
}

// ── Convenience ──
var _ = fmt.Sprintf
