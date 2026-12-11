// Package passive provides deterministic intelligence for Fabric.
//
// It does not call AI models, external APIs, or hidden services. It learns from
// local observations with EWMA scoring, failure counters, and bounded memory.
// Hermes or other LLM layers may consume these signals only when the user
// explicitly supplies an API key and grants permission.
package passive

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

const alpha = 0.25

// NodeStats is the passive learned profile for one Cell.
type NodeStats struct {
	NodeID           string    `json:"node_id"`
	Samples          int       `json:"samples"`
	Successes        int       `json:"successes"`
	Failures         int       `json:"failures"`
	EWMAThroughputMB float64   `json:"ewma_throughput_mb_s"`
	EWMALatencyMS    float64   `json:"ewma_latency_ms"`
	LastThroughputMB float64   `json:"last_throughput_mb_s"`
	LastError        string    `json:"last_error,omitempty"`
	LastSeen         time.Time `json:"last_seen"`
}

// Snapshot is a sorted view of all passive state.
type Snapshot struct {
	Nodes []NodeStats `json:"nodes"`
}

// Engine stores passive observations and produces scores.
type Engine struct {
	mu    sync.RWMutex
	nodes map[string]*NodeStats
}

func NewEngine() *Engine {
	return &Engine{nodes: make(map[string]*NodeStats)}
}

// Load restores a previously saved passive state snapshot from disk.
// Missing files are treated as empty state so first boot is frictionless.
func (e *Engine) Load(path string) error {
	if path == "" {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var snap Snapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return fmt.Errorf("decode passive state: %w", err)
	}
	nodes := make(map[string]*NodeStats, len(snap.Nodes))
	for i := range snap.Nodes {
		st := snap.Nodes[i]
		if st.NodeID == "" {
			continue
		}
		copy := st
		nodes[st.NodeID] = &copy
	}
	e.mu.Lock()
	e.nodes = nodes
	e.mu.Unlock()
	return nil
}

// Save writes the current passive state snapshot atomically.
func (e *Engine) Save(path string) error {
	if path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(e.Snapshot(), "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// ObserveBandwidth records a completed proxy transfer.
func (e *Engine) ObserveBandwidth(nodeID string, bytes int64, dur time.Duration, success bool, errText string) {
	if nodeID == "" {
		return
	}
	if dur <= 0 {
		dur = time.Millisecond
	}
	mbps := (float64(bytes) / (1024 * 1024)) / dur.Seconds()
	if mbps < 0 || math.IsNaN(mbps) || math.IsInf(mbps, 0) {
		mbps = 0
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	st := e.nodes[nodeID]
	if st == nil {
		st = &NodeStats{NodeID: nodeID}
		e.nodes[nodeID] = st
	}
	st.Samples++
	st.LastSeen = time.Now()
	st.LastThroughputMB = mbps
	if st.EWMAThroughputMB == 0 {
		st.EWMAThroughputMB = mbps
	} else {
		st.EWMAThroughputMB = alpha*mbps + (1-alpha)*st.EWMAThroughputMB
	}
	if success {
		st.Successes++
		st.LastError = ""
	} else {
		st.Failures++
		st.LastError = errText
	}
}

// ObserveLatency records path latency measurements.
func (e *Engine) ObserveLatency(nodeID string, latency time.Duration) {
	if nodeID == "" || latency <= 0 {
		return
	}
	ms := float64(latency.Milliseconds())
	e.mu.Lock()
	defer e.mu.Unlock()
	st := e.nodes[nodeID]
	if st == nil {
		st = &NodeStats{NodeID: nodeID}
		e.nodes[nodeID] = st
	}
	if st.EWMALatencyMS == 0 {
		st.EWMALatencyMS = ms
	} else {
		st.EWMALatencyMS = alpha*ms + (1-alpha)*st.EWMALatencyMS
	}
	st.LastSeen = time.Now()
}

// ScoreBandwidth returns a deterministic score where higher is better.
// fallbackMbps comes from advertised/static bandwidth when no history exists.
func (e *Engine) ScoreBandwidth(nodeID string, fallbackMbps float64) (float64, []string) {
	e.mu.RLock()
	st := e.nodes[nodeID]
	e.mu.RUnlock()

	base := math.Max(1, fallbackMbps)
	reasons := []string{"static bandwidth fallback"}
	if st == nil || st.Samples == 0 {
		return base, reasons
	}

	throughput := st.EWMAThroughputMB * 8 // MB/s to Mbps-ish
	if throughput <= 0 {
		throughput = base
	}
	successRate := 1.0
	if st.Successes+st.Failures > 0 {
		successRate = float64(st.Successes) / float64(st.Successes+st.Failures)
	}
	latencyPenalty := 0.0
	if st.EWMALatencyMS > 0 {
		latencyPenalty = math.Min(0.5, st.EWMALatencyMS/1000.0)
	}
	freshness := 1.0
	if !st.LastSeen.IsZero() {
		age := time.Since(st.LastSeen)
		if age > 10*time.Minute {
			freshness = 0.75
		}
		if age > time.Hour {
			freshness = 0.5
		}
	}

	score := throughput * successRate * (1 - latencyPenalty) * freshness
	if score < 0 {
		score = 0
	}
	reasons = []string{
		"passive throughput history",
		"passive success rate",
		"passive latency penalty",
	}
	return score, reasons
}

func (e *Engine) Snapshot() Snapshot {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make([]NodeStats, 0, len(e.nodes))
	for _, st := range e.nodes {
		out = append(out, *st)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].EWMAThroughputMB > out[j].EWMAThroughputMB
	})
	return Snapshot{Nodes: out}
}
