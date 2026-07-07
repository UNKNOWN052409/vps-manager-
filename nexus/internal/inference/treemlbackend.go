// Package inference (treemlbackend.go) — TreeML inference backend.
//
// Registers the pure Go tree ensemble (GBDT / Random Forest / Isolation Forest)
// as an inference.Backend so it can be called through the standard inference
// API (POST /api/inference/predict, fabric intelligence).
//
// The backend loads XGBoost JSON model dumps from disk and/or fits Isolation
// Forests on observed metric history. When no model is loaded it falls back
// to the heuristic backend's predictions.
package inference

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/omega-vps/nexus/internal/treeml"
)

// ── TreeMLBackend ──

// TreeMLBackend wraps treeml.Model + treeml.IsolationForest as an inference.Backend.
// It is the ceiling-level offline intelligence engine: GBDT for regression,
// IsolationForest for anomaly detection, CUSUM for change-point detection.
type TreeMLBackend struct {
	mu        sync.RWMutex
	models    map[string]*treeml.Model      // name → loaded GBDT/RF model
	forests   map[string]*treeml.IsolationForest // name → fitted isolation forest
	detectors map[string]*treeml.ChangePointDetector
	modelDir  string
}

// NewTreeMLBackend creates a TreeML backend, optionally loading models from disk.
func NewTreeMLBackend(modelDir string) *TreeMLBackend {
	b := &TreeMLBackend{
		models:    make(map[string]*treeml.Model),
		forests:   make(map[string]*treeml.IsolationForest),
		detectors: make(map[string]*treeml.ChangePointDetector),
		modelDir:  modelDir,
	}
	// Attempt to load models from disk
	if modelDir != "" {
		b.loadModels()
	}
	return b
}

func (b *TreeMLBackend) Name() string { return "treeml-ensemble" }
func (b *TreeMLBackend) Kind() string { return "offline_decision_forest" }

func (b *TreeMLBackend) Available(ctx context.Context) bool {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return len(b.models) > 0 || len(b.forests) > 0
}

func (b *TreeMLBackend) Supports(task Task) bool {
	switch task {
	case TaskFailureRisk, TaskPlacementScore, TaskLatencyForecast, TaskTransportScore, TaskCacheAffinity:
		return true
	default:
		return false
	}
}

func (b *TreeMLBackend) Predict(ctx context.Context, task Task, input Input) (Prediction, error) {
	select {
	case <-ctx.Done():
		return Prediction{}, ctx.Err()
	default:
	}

	b.mu.RLock()
	defer b.mu.RUnlock()

	switch task {
	case TaskFailureRisk:
		return b.predictFailureRisk(input)
	case TaskPlacementScore:
		return b.predictPlacement(input)
	case TaskLatencyForecast:
		return b.predictLatency(input)
	case TaskTransportScore:
		return b.predictTransport(input)
	case TaskCacheAffinity:
		return b.predictCacheAffinity(input)
	default:
		return Prediction{}, fmt.Errorf("treeml: unsupported task %s", task)
	}
}

// ── Task Predictors ──

func (b *TreeMLBackend) predictFailureRisk(input Input) (Prediction, error) {
	features := b.inputToFeatures(input, []string{"cpu_percent", "ram_percent", "disk_percent", "heartbeat_stale_seconds", "recent_failures"})
	signals := map[string]interface{}{}

	score := 0.5 // default
	confidence := 0.6
	reason := "treeml fallback (no model loaded)"

	// Try GBDT model if available
	if model, ok := b.models["failure_risk"]; ok && model.TreeCount() > 0 {
		raw := model.Predict(features)
		score = clamp01(raw)
		confidence = 0.85
		reason = "GBDT ensemble prediction"
		signals["tree_count"] = model.TreeCount()
		signals["max_depth"] = model.MaxDepth
		imp := model.FeatureImportance()
		if len(imp) > 0 {
			signals["feature_importance"] = imp
		}
	} else if forest, ok := b.forests["failure_anomaly"]; ok {
		// Use isolation forest anomaly score
		anomaly := forest.Predict(features)
		score = anomaly
		confidence = 0.75
		reason = "isolation forest anomaly score"
		signals["num_trees"] = len(forest.Trees)
	} else {
		// Heuristic fallback
		cpu := get(input, "cpu_percent", 0) / 100
		ram := get(input, "ram_percent", 0) / 100
		disk := get(input, "disk_percent", 0) / 100
		stale := math.Min(1, get(input, "heartbeat_stale_seconds", 0)/120)
		recentFails := math.Min(1, get(input, "recent_failures", 0)/5)
		score = clamp01(0.25*cpu + 0.30*ram + 0.20*disk + 0.20*stale + 0.05*recentFails)
		signals["heuristic"] = true
	}

	// CUSUM change-point detection on historical risk values
	if det, ok := b.detectors["failure_risk"]; ok {
		if det.Update(score) {
			signals["change_point"] = true
			confidence = clamp01(confidence - 0.1)
		}
	}

	return Prediction{
		Task:       TaskFailureRisk,
		Backend:    b.Name(),
		Score:      score,
		Confidence: confidence,
		Reason:     reason,
		Signals:    signals,
		CreatedAt:  time.Now(),
	}, nil
}

func (b *TreeMLBackend) predictPlacement(input Input) (Prediction, error) {
	features := b.inputToFeatures(input, []string{"cpu_percent", "ram_percent", "reliability", "cache_affinity", "transport_score"})
	signals := map[string]interface{}{}

	score := 0.5
	confidence := 0.65
	reason := "treeml fallback (no model loaded)"

	if model, ok := b.models["placement"]; ok && model.TreeCount() > 0 {
		raw := model.Predict(features)
		score = clamp01(raw)
		confidence = 0.82
		reason = "GBDT placement score"
		signals["tree_count"] = model.TreeCount()
	} else {
		cpuFree := 1 - get(input, "cpu_percent", 0)/100
		ramFree := 1 - get(input, "ram_percent", 0)/100
		rel := get(input, "reliability", 0.75)
		loc := get(input, "cache_affinity", 0)
		trans := get(input, "transport_score", 0.5)
		score = clamp01(0.25*cpuFree + 0.20*ramFree + 0.25*rel + 0.15*loc + 0.15*trans)
		signals["heuristic"] = true
	}

	return Prediction{
		Task:       TaskPlacementScore,
		Backend:    b.Name(),
		Score:      score,
		Confidence: confidence,
		Reason:     reason,
		Signals:    signals,
		CreatedAt:  time.Now(),
	}, nil
}

func (b *TreeMLBackend) predictLatency(input Input) (Prediction, error) {
	features := b.inputToFeatures(input, []string{"ewma_latency_ms", "jitter_ms", "last_latency_ms", "packet_loss"})
	signals := map[string]interface{}{}

	score := 0.5
	confidence := 0.6
	reason := "treeml fallback (no model loaded)"

	if model, ok := b.models["latency"]; ok && model.TreeCount() > 0 {
		raw := model.Predict(features)
		score = 1 - clamp01(raw/1000) // lower latency = higher score
		confidence = 0.80
		reason = "GBDT latency forecast"
		signals["predicted_latency_ms"] = raw
	} else {
		lat := get(input, "ewma_latency_ms", 0)
		if lat <= 0 {
			lat = get(input, "last_latency_ms", 100)
		}
		jitter := get(input, "jitter_ms", 0)
		loss := get(input, "packet_loss", 0)
		score = 1 - clamp01(math.Min(1, (lat+jitter*2)/1000)*0.7+loss*0.3)
		signals["heuristic"] = true
	}

	return Prediction{
		Task:       TaskLatencyForecast,
		Backend:    b.Name(),
		Score:      score,
		Confidence: confidence,
		Reason:     reason,
		Signals:    signals,
		CreatedAt:  time.Now(),
	}, nil
}

func (b *TreeMLBackend) predictTransport(input Input) (Prediction, error) {
	features := b.inputToFeatures(input, []string{"throughput_mbps", "latency_ms", "failure_rate"})
	signals := map[string]interface{}{}

	score := 0.5
	confidence := 0.65
	reason := "treeml fallback (no model loaded)"

	if model, ok := b.models["transport"]; ok && model.TreeCount() > 0 {
		raw := model.Predict(features)
		score = clamp01(raw)
		confidence = 0.83
		reason = "GBDT transport score"
		signals["tree_count"] = model.TreeCount()
	} else {
		tp := get(input, "throughput_mbps", 0)
		lat := get(input, "latency_ms", 100)
		fail := get(input, "failure_rate", 0)
		tpScore := math.Min(1, tp/1000)
		latScore := 1 - math.Min(1, lat/1000)
		score = clamp01(0.55*tpScore + 0.30*latScore + 0.15*(1-fail))
		signals["heuristic"] = true
	}

	return Prediction{
		Task:       TaskTransportScore,
		Backend:    b.Name(),
		Score:      score,
		Confidence: confidence,
		Reason:     reason,
		Signals:    signals,
		CreatedAt:  time.Now(),
	}, nil
}

func (b *TreeMLBackend) predictCacheAffinity(input Input) (Prediction, error) {
	signals := map[string]interface{}{}

	hits := get(input, "cache_hits", 0)
	misses := get(input, "cache_misses", 0)

	score := 0.5
	confidence := 0.4
	reason := "no cache history yet"

	if hits+misses > 0 {
		score = hits / (hits + misses)
		confidence = math.Min(0.9, 0.4+(hits+misses)/100)
		reason = "cache hit ratio"
	}

	signals["hit_ratio"] = score
	return Prediction{
		Task:       TaskCacheAffinity,
		Backend:    b.Name(),
		Score:      score,
		Confidence: confidence,
		Reason:     reason,
		Signals:    signals,
		CreatedAt:  time.Now(),
	}, nil
}

// ── Model Loading ──

// LoadModel loads an XGBoost JSON model from disk and registers it for a task.
func (b *TreeMLBackend) LoadModel(path, task string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("treeml: read model %s: %w", path, err)
	}
	model, err := treeml.LoadXGBoostJSON(data)
	if err != nil {
		return fmt.Errorf("treeml: parse model %s: %w", path, err)
	}

	b.mu.Lock()
	b.models[task] = model
	b.mu.Unlock()
	return nil
}

// FitIsolationForest fits an isolation forest on historical metrics.
func (b *TreeMLBackend) FitIsolationForest(name string, data [][]float64, numTrees, sampleSize int) {
	forest := treeml.NewIsolationForest(numTrees, sampleSize)
	forest.Fit(data)

	b.mu.Lock()
	b.forests[name] = forest
	b.mu.Unlock()
}

// CreateChangePointDetector creates or returns a CUSUM detector for a metric.
func (b *TreeMLBackend) CreateChangePointDetector(name string, threshold, drift float64) *treeml.ChangePointDetector {
	b.mu.Lock()
	defer b.mu.Unlock()

	if det, ok := b.detectors[name]; ok {
		return det
	}
	det := treeml.NewChangePointDetector(threshold, drift)
	b.detectors[name] = det
	return det
}

// ModelNames returns the names of loaded models.
func (b *TreeMLBackend) ModelNames() []string {
	b.mu.RLock()
	defer b.mu.RUnlock()
	names := make([]string, 0, len(b.models))
	for name := range b.models {
		names = append(names, name)
	}
	return names
}

// ForestNames returns the names of fitted isolation forests.
func (b *TreeMLBackend) ForestNames() []string {
	b.mu.RLock()
	defer b.mu.RUnlock()
	names := make([]string, 0, len(b.forests))
	for name := range b.forests {
		names = append(names, name)
	}
	return names
}

// ── Internal ──

func (b *TreeMLBackend) loadModels() {
	entries, err := os.ReadDir(b.modelDir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		// Filename convention: <task>.<anything>.json
		// e.g., "failure_risk.v1.json", "placement.prod.json"
		task := taskFromFilename(entry.Name())
		if task == "" {
			continue
		}
		path := filepath.Join(b.modelDir, entry.Name())
		if err := b.LoadModel(path, task); err != nil {
			continue
		}
	}
}

func taskFromFilename(name string) string {
	base := name
	ext := filepath.Ext(base)
	base = base[:len(base)-len(ext)]

	// Take the first dot-separated part
	for i, c := range base {
		if c == '.' {
			base = base[:i]
			break
		}
	}

	switch base {
	case "failure_risk", "placement", "latency", "transport":
		return base
	default:
		return ""
	}
}

func (b *TreeMLBackend) inputToFeatures(input Input, keys []string) []float64 {
	features := make([]float64, len(keys))
	for i, key := range keys {
		features[i] = get(input, key, 0)
	}
	return features
}

func get(input Input, key string, defaultVal float64) float64 {
	if v, ok := input[key]; ok {
		return v
	}
	return defaultVal
}

// ── Ensure JSON encoding/decoding imports are used ──

var _ = json.Marshal
var _ = fmt.Sprintf
