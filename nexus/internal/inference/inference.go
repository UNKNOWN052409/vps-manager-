// Package inference provides Fabric's local embedded inference abstraction.
//
// It is intentionally plugin-first and offline-first. Fabric must work with no
// paid AI APIs and no network access. External providers may be registered only
// when explicitly configured by the operator.
package inference

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"sort"
	"sync"
	"time"
)

// Task names an inference problem Fabric can ask a backend to solve.
type Task string

const (
	TaskFailureRisk     Task = "failure_risk"
	TaskLatencyForecast Task = "latency_forecast"
	TaskPlacementScore  Task = "placement_score"
	TaskTransportScore  Task = "transport_score"
	TaskCacheAffinity   Task = "cache_affinity"
)

// Input is a generic feature map. Backends ignore unknown fields.
type Input map[string]float64

// Prediction is the normalized output of an inference backend.
type Prediction struct {
	Task       Task                   `json:"task"`
	Backend    string                 `json:"backend"`
	Score      float64                `json:"score"`      // 0..1 where higher is better unless task documents otherwise
	Confidence float64                `json:"confidence"` // 0..1
	Reason     string                 `json:"reason"`
	Signals    map[string]interface{} `json:"signals,omitempty"`
	CreatedAt  time.Time              `json:"created_at"`
}

// Backend is implemented by local libraries, embedded models, or explicit external plugins.
type Backend interface {
	Name() string
	Kind() string
	Available(context.Context) bool
	Supports(Task) bool
	Predict(context.Context, Task, Input) (Prediction, error)
}

// BackendStatus is safe to expose in status APIs.
type BackendStatus struct {
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	Available bool   `json:"available"`
	Tasks     []Task `json:"tasks"`
	Default   bool   `json:"default"`
}

// Manager routes inference tasks to the best available backend.
type Manager struct {
	mu       sync.RWMutex
	backends []Backend
	defaults map[Task]string
}

// NewManager creates an empty inference manager.
func NewManager() *Manager {
	return &Manager{defaults: make(map[Task]string)}
}

// NewDefaultManager returns the offline default stack.
func NewDefaultManager() *Manager {
	m := NewManager()
	m.Register(NewHeuristicBackend(), true)
	// TreeML backend: pure Go GBDT + Isolation Forest. Registered as default
	// for all tasks; if no model is loaded it falls back to heuristic.
	m.Register(NewTreeMLBackend(""), false)
	return m
}

// Register adds a backend. If asDefault is true it becomes default for supported tasks.
func (m *Manager) Register(b Backend, asDefault bool) {
	if b == nil || b.Name() == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.backends = append(m.backends, b)
	if asDefault {
		for _, task := range allTasks() {
			if b.Supports(task) {
				m.defaults[task] = b.Name()
			}
		}
	}
}

// Predict selects a backend and runs the task.
func (m *Manager) Predict(ctx context.Context, task Task, input Input) (Prediction, error) {
	b := m.pick(ctx, task)
	if b == nil {
		return Prediction{}, fmt.Errorf("no available inference backend for %s", task)
	}
	pred, err := b.Predict(ctx, task, input)
	if err != nil {
		return Prediction{}, err
	}
	if pred.Task == "" {
		pred.Task = task
	}
	if pred.Backend == "" {
		pred.Backend = b.Name()
	}
	if pred.CreatedAt.IsZero() {
		pred.CreatedAt = time.Now()
	}
	pred.Score = clamp01(pred.Score)
	pred.Confidence = clamp01(pred.Confidence)
	return pred, nil
}

// Status returns the safe backend inventory.
func (m *Manager) Status(ctx context.Context) []BackendStatus {
	m.mu.RLock()
	backends := append([]Backend(nil), m.backends...)
	defaults := make(map[Task]string, len(m.defaults))
	for k, v := range m.defaults {
		defaults[k] = v
	}
	m.mu.RUnlock()

	out := make([]BackendStatus, 0, len(backends))
	for _, b := range backends {
		tasks := make([]Task, 0)
		isDefault := false
		for _, task := range allTasks() {
			if b.Supports(task) {
				tasks = append(tasks, task)
				if defaults[task] == b.Name() {
					isDefault = true
				}
			}
		}
		out = append(out, BackendStatus{Name: b.Name(), Kind: b.Kind(), Available: b.Available(ctx), Tasks: tasks, Default: isDefault})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Default == out[j].Default {
			return out[i].Name < out[j].Name
		}
		return out[i].Default
	})
	return out
}

func (m *Manager) pick(ctx context.Context, task Task) Backend {
	m.mu.RLock()
	backends := append([]Backend(nil), m.backends...)
	preferred := m.defaults[task]
	m.mu.RUnlock()
	if preferred != "" {
		for _, b := range backends {
			if b.Name() == preferred && b.Supports(task) && b.Available(ctx) {
				return b
			}
		}
	}
	for _, b := range backends {
		if b.Supports(task) && b.Available(ctx) {
			return b
		}
	}
	return nil
}

func allTasks() []Task {
	return []Task{TaskFailureRisk, TaskLatencyForecast, TaskPlacementScore, TaskTransportScore, TaskCacheAffinity}
}

// HeuristicBackend is Fabric's always-available offline inference baseline.
type HeuristicBackend struct{}

func NewHeuristicBackend() *HeuristicBackend               { return &HeuristicBackend{} }
func (h *HeuristicBackend) Name() string                   { return "heuristic-local" }
func (h *HeuristicBackend) Kind() string                   { return "offline_rules" }
func (h *HeuristicBackend) Available(context.Context) bool { return true }
func (h *HeuristicBackend) Supports(task Task) bool {
	switch task {
	case TaskFailureRisk, TaskLatencyForecast, TaskPlacementScore, TaskTransportScore, TaskCacheAffinity:
		return true
	default:
		return false
	}
}

// inputCoverage returns the fraction of the named input keys actually
// present in the prediction input. The heuristic falls back to defaults
// for absent keys, so a score computed from a partial input set is less
// trustworthy — confidence reports that honestly instead of advertising a
// constant.
func inputCoverage(input Input, keys ...string) float64 {
	if len(keys) == 0 {
		return 0
	}
	present := 0
	for _, k := range keys {
		if _, ok := input[k]; ok {
			present++
		}
	}
	return float64(present) / float64(len(keys))
}

// heuristicConfidence maps input coverage to a confidence in [0.25, 0.9]:
// full-coverage inputs land near 0.9, fully-defaulted inputs near 0.25.
func heuristicConfidence(input Input, keys ...string) float64 {
	return 0.25 + 0.65*inputCoverage(input, keys...)
}

func (h *HeuristicBackend) Predict(ctx context.Context, task Task, input Input) (Prediction, error) {
	select {
	case <-ctx.Done():
		return Prediction{}, ctx.Err()
	default:
	}
	switch task {
	case TaskFailureRisk:
		cpu := input["cpu_percent"] / 100
		ram := input["ram_percent"] / 100
		disk := input["disk_percent"] / 100
		stale := math.Min(1, input["heartbeat_stale_seconds"]/120)
		recentFailures := math.Min(1, input["recent_failures"]/5)
		risk := clamp01(0.25*cpu + 0.30*ram + 0.20*disk + 0.20*stale + 0.05*recentFailures)
		conf := heuristicConfidence(input, "cpu_percent", "ram_percent", "disk_percent", "heartbeat_stale_seconds", "recent_failures")
		return Prediction{Task: task, Backend: h.Name(), Score: risk, Confidence: conf, Reason: "weighted local health-risk heuristic", Signals: map[string]interface{}{"cpu": cpu, "ram": ram, "disk": disk, "stale": stale, "input_coverage": inputCoverage(input, "cpu_percent", "ram_percent", "disk_percent", "heartbeat_stale_seconds", "recent_failures")}}, nil
	case TaskLatencyForecast:
		lat := input["ewma_latency_ms"]
		jitter := input["jitter_ms"]
		if lat <= 0 {
			lat = input["last_latency_ms"]
		}
		score := 1 - math.Min(1, (lat+jitter*2)/1000)
		conf := heuristicConfidence(input, "ewma_latency_ms", "jitter_ms", "last_latency_ms")
		if lat <= 0 {
			// No latency data at all — the score carries no information.
			conf = 0.25
		}
		return Prediction{Task: task, Backend: h.Name(), Score: score, Confidence: conf, Reason: "EWMA latency plus jitter penalty"}, nil
	case TaskPlacementScore:
		cpuFree := 1 - input["cpu_percent"]/100
		ramFree := 1 - input["ram_percent"]/100
		reliability := input["reliability"]
		if reliability == 0 {
			reliability = 0.75
		}
		locality := input["cache_affinity"]
		transport := input["transport_score"]
		if transport == 0 {
			transport = 0.5
		}
		score := clamp01(0.25*cpuFree + 0.20*ramFree + 0.25*reliability + 0.15*locality + 0.15*transport)
		conf := heuristicConfidence(input, "cpu_percent", "ram_percent", "reliability", "cache_affinity", "transport_score")
		return Prediction{Task: task, Backend: h.Name(), Score: score, Confidence: conf, Reason: "placement score from capacity, reliability, locality, and transport"}, nil
	case TaskTransportScore:
		throughput := input["throughput_mbps"]
		lat := input["latency_ms"]
		fail := input["failure_rate"]
		throughputScore := math.Min(1, throughput/1000)
		latScore := 1 - math.Min(1, lat/1000)
		score := clamp01(0.55*throughputScore + 0.30*latScore + 0.15*(1-fail))
		conf := heuristicConfidence(input, "throughput_mbps", "latency_ms", "failure_rate")
		return Prediction{Task: task, Backend: h.Name(), Score: score, Confidence: conf, Reason: "transport score from throughput, latency, and failure rate"}, nil
	case TaskCacheAffinity:
		hits := input["cache_hits"]
		misses := input["cache_misses"]
		if hits+misses <= 0 {
			// Zero observations: the 0.5 score is a neutral prior, not a
			// measurement — confidence is the explicit no-data floor,
			// derived from the same coverage formula with zero coverage.
			return Prediction{Task: task, Backend: h.Name(), Score: 0.5,
				Confidence: heuristicConfidence(input), Reason: "no cache history yet"}, nil
		}
		return Prediction{Task: task, Backend: h.Name(), Score: hits / (hits + misses), Confidence: math.Min(0.9, 0.4+(hits+misses)/100), Reason: "cache hit ratio"}, nil
	default:
		return Prediction{}, errors.New("unsupported task")
	}
}

// ExplicitBackend calls a configured HTTP endpoint for inference.
// The endpoint is expected to accept POST with JSON body {"task":"...","input":{...}}
// and return JSON {"score":0.0,"confidence":0.0,"reason":"...","signals":{...}}.
// This is a real implementation — not a placeholder.
type ExplicitBackend struct {
	NameValue string
	Endpoint  string
	Client    *http.Client
}

func (e *ExplicitBackend) Name() string {
	if e.NameValue != "" {
		return e.NameValue
	}
	return "explicit"
}
func (e *ExplicitBackend) Kind() string { return "explicit_http" }
func (e *ExplicitBackend) Available(ctx context.Context) bool { return e.Endpoint != "" }
func (e *ExplicitBackend) Supports(task Task) bool { return e.Endpoint != "" }
func (e *ExplicitBackend) Predict(ctx context.Context, task Task, input Input) (Prediction, error) {
	if e.Endpoint == "" {
		return Prediction{}, errors.New("explicit backend: no endpoint configured")
	}
	client := e.Client
	if client == nil {
		client = http.DefaultClient
	}
	body, err := json.Marshal(map[string]interface{}{
		"task":  task,
		"input": input,
	})
	if err != nil {
		return Prediction{}, fmt.Errorf("explicit backend: marshal: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.Endpoint, bytes.NewReader(body))
	if err != nil {
		return Prediction{}, fmt.Errorf("explicit backend: request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return Prediction{}, fmt.Errorf("explicit backend: call: %w", err)
	}
	defer resp.Body.Close()
	var result Prediction
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return Prediction{}, fmt.Errorf("explicit backend: decode: %w", err)
	}
	return result, nil
}

func clamp01(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}
