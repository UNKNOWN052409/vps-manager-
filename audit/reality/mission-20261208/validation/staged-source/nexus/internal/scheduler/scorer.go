// Package scheduler implements a multi-dimensional scoring engine for
// ranking nodes by capability, reliability, locality, and cost.
//
// Scoring dimensions:
//
//	CPU weight         — available CPU cores × GHz
//	RAM weight         — free RAM fraction
//	Disk weight        — free disk fraction
//	Latency weight     — RTT to client / predicted RTT
//	Network weight     — available bandwidth / egress rate
//	Reliability weight — uptime fraction, historical crash count
//	Cache locality     — whether target data already exists on this node
//	Provider trust     — internal vs external provider score
//	Power cost         — estimated $ per compute unit
//	Predicted load     — forecasted load in next window
//
// Scores are 0.0–1.0 per dimension, combined via weighted sum.
// Weights are configurable.
package scheduler

import (
	"math"
	"sort"
	"sync"
	"time"

	"github.com/omega-vps/nexus/internal/optimizer"
)

// ── Scoring Dimensions ──

// ScoreWeights define how much each dimension contributes to the final score.
type ScoreWeights struct {
	CPU         float64 `json:"cpu"`            // 0.25
	RAM         float64 `json:"ram"`            // 0.20
	Disk        float64 `json:"disk"`           // 0.10
	Latency     float64 `json:"latency"`        // 0.10
	Network     float64 `json:"network"`        // 0.10
	Reliability float64 `json:"reliability"`    // 0.10
	CacheLoc    float64 `json:"cache_locality"` // 0.05
	Provider    float64 `json:"provider"`       // 0.05
	PowerCost   float64 `json:"power_cost"`     // 0.03
	Predicted   float64 `json:"predicted"`      // 0.02
}

// DefaultWeights returns sensible default weights.
func DefaultWeights() ScoreWeights {
	return ScoreWeights{
		CPU:         0.25,
		RAM:         0.20,
		Disk:        0.10,
		Latency:     0.10,
		Network:     0.10,
		Reliability: 0.10,
		CacheLoc:    0.05,
		Provider:    0.05,
		PowerCost:   0.03,
		Predicted:   0.02,
	}
}

// ── NodeSnapshot (what the scorer needs to know about a node) ──

type NodeSnapshot struct {
	ID            string
	Group         string
	CPUAvailable  float64 // percentage free (0.0-1.0)
	RAMAvailable  float64 // fraction free
	DiskAvailable float64 // fraction free
	LatencyMs     float64 // observed RTT in ms
	BandwidthMbps float64 // estimated available bandwidth
	UptimeHours   float64
	CrashCount    int     // crashes in last 24h
	ProviderScore float64 // 0.0 (unknown) – 1.0 (first-party)
	CostPerHour   float64 // estimated $/hr
	CacheKeys     int     // number of cached data items resident on this node
	PredictedLoad float64 // predicted CPU load next 5m (0.0-1.0)
	Alive         bool
}

// Scorer holds weight configuration and optional prediction model hooks.
type Scorer struct {
	mu      sync.RWMutex
	weights ScoreWeights

	// Historical reliability tracking: nodeID → {uptimeSum, crashCount, samples}
	reliability map[string]*reliabilityRecord
}

type reliabilityRecord struct {
	firstSeen  time.Time
	lastSeen   time.Time
	uptimeSum  float64 // hours
	samples    int
	crashCount int
}

// NewScorer creates a scorer with default weights.
func NewScorer() *Scorer {
	return &Scorer{
		weights:     DefaultWeights(),
		reliability: make(map[string]*reliabilityRecord),
	}
}

// SetWeights overrides scoring weights.
func (s *Scorer) SetWeights(w ScoreWeights) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.weights = w
}

// Weights returns a copy of current weights.
func (s *Scorer) Weights() ScoreWeights {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.weights
}

// RecordObservation feeds a node observation into the reliability tracker.
func (s *Scorer) RecordObservation(nodeID string, alive bool, uptimeHours float64) {
	s.mu.Lock()
	defer s.mu.Unlock()

	rec, ok := s.reliability[nodeID]
	if !ok {
		rec = &reliabilityRecord{firstSeen: time.Now()}
		s.reliability[nodeID] = rec
	}

	rec.lastSeen = time.Now()
	rec.samples++
	rec.uptimeSum += uptimeHours

	if !alive {
		rec.crashCount++
	}
}

// ReliabilityScore returns a normalized 0.0–1.0 reliability score for a node.
func (s *Scorer) ReliabilityScore(nodeID string) float64 {
	s.mu.RLock()
	defer s.mu.RUnlock()

	rec, ok := s.reliability[nodeID]
	if !ok || rec.samples == 0 {
		return 0.5 // neutral for unknown nodes
	}

	// Higher uptime → higher score
	avgUptime := rec.uptimeSum / float64(rec.samples)
	maxExpected := 24.0 // 24h is "perfect"
	uptimeScore := math.Min(avgUptime/maxExpected, 1.0)

	// Fewer crashes → higher score
	crashRate := float64(rec.crashCount) / float64(rec.samples)
	crashScore := 1.0 - math.Min(crashRate, 1.0)

	return 0.6*uptimeScore + 0.4*crashScore
}

// ── Per-Dimension Scorers ──

func cpuScore(n NodeSnapshot) float64 {
	return math.Max(0.0, math.Min(n.CPUAvailable, 1.0))
}

func ramScore(n NodeSnapshot) float64 {
	return math.Max(0.0, math.Min(n.RAMAvailable, 1.0))
}

func diskScore(n NodeSnapshot) float64 {
	return math.Max(0.0, math.Min(n.DiskAvailable, 1.0))
}

func latencyScore(n NodeSnapshot) float64 {
	if n.LatencyMs <= 0 {
		return 0.5 // unknown
	}
	// 0ms → 1.0, 500ms → 0.0
	return math.Max(0.0, 1.0-n.LatencyMs/500.0)
}

func networkScore(n NodeSnapshot) float64 {
	if n.BandwidthMbps <= 0 {
		return 0.3 // conservative default
	}
	// 1000 Mbps → 1.0, 0 Mbps → 0.0
	return math.Min(n.BandwidthMbps/1000.0, 1.0)
}

func providerScore(n NodeSnapshot) float64 {
	return math.Max(0.0, math.Min(n.ProviderScore, 1.0))
}

func costScore(n NodeSnapshot) float64 {
	if n.CostPerHour <= 0 {
		return 0.8 // free/pro-bono gets high score
	}
	// $0 → 1.0, $10/hr → 0.0
	return math.Max(0.0, 1.0-n.CostPerHour/10.0)
}

func cacheScore(n NodeSnapshot) float64 {
	if n.CacheKeys <= 0 {
		return 0.0
	}
	// 100+ cache keys → 1.0
	return math.Min(float64(n.CacheKeys)/100.0, 1.0)
}

func predictedLoadScore(n NodeSnapshot) float64 {
	// Lower predicted load is better
	return 1.0 - math.Max(0.0, math.Min(n.PredictedLoad, 1.0))
}

// ScoreTrace explains one dimension's contribution to a composite score.
type ScoreTrace struct {
	Dimension string  `json:"dimension"`
	Score     float64 `json:"score"`
	Weight    float64 `json:"weight"`
	Reason    string  `json:"reason"`
}

// ScoreWithTrace returns (score, traces) where traces explain each dimension.
func (s *Scorer) ScoreWithTrace(n NodeSnapshot) (float64, []ScoreTrace) {
	if !n.Alive {
		return 0.0, []ScoreTrace{{Dimension: "alive", Score: 0, Weight: 1, Reason: "node is not alive"}}
	}

	w := s.weights
	relW := w.Reliability
	if optRel := optimizer.Get("reliability_weight"); optRel > 0 {
		relW = optRel
	}

	traces := []ScoreTrace{
		traceDim("cpu", cpuScore(n), w.CPU),
		traceDim("ram", ramScore(n), w.RAM),
		traceDim("disk", diskScore(n), w.Disk),
		traceDim("latency", latencyScore(n), w.Latency),
		traceDim("network", networkScore(n), w.Network),
		traceDim("reliability", s.ReliabilityScore(n.ID), relW),
		traceDim("cache", cacheScore(n), w.CacheLoc),
		traceDim("provider", providerScore(n), w.Provider),
		traceDim("cost", costScore(n), w.PowerCost),
		traceDim("predicted", predictedLoadScore(n), w.Predicted),
	}

	var total float64
	for _, t := range traces {
		total += t.Score * t.Weight
	}
	return total, traces
}

// traceDim builds a single trace entry with a human-readable reason.
func traceDim(name string, score, weight float64) ScoreTrace {
	return ScoreTrace{Dimension: name, Score: score, Weight: weight, Reason: reasonFor(name, score)}
}

func reasonFor(dim string, score float64) string {
	switch {
	case score >= 0.9:
		return "excellent"
	case score >= 0.7:
		return "good"
	case score >= 0.4:
		return "fair"
	case score > 0:
		return "poor"
	default:
		return "unavailable"
	}
}

// Score computes a 0.0–1.0 composite score for a node.
// Returns 0.0 for non-alive nodes.
// Reliability weight is dynamically tuned by the online optimizer.
func (s *Scorer) Score(n NodeSnapshot) float64 {
	score, _ := s.ScoreWithTrace(n)
	return score
}

// Rank returns nodes sorted by score descending. Non-alive nodes have score 0.
func (s *Scorer) Rank(nodes []NodeSnapshot) []ScoredNode {
	result := make([]ScoredNode, 0, len(nodes))
	for _, n := range nodes {
		score, traces := s.ScoreWithTrace(n)
		result = append(result, ScoredNode{
			NodeID: n.ID,
			Score:  score,
			Traces: traces,
		})
	}
	sort.Slice(result, func(i, j int) bool {
		return result[i].Score > result[j].Score
	})
	return result
}

// Best returns the single highest-scoring node.
func (s *Scorer) Best(nodes []NodeSnapshot) *ScoredNode {
	ranked := s.Rank(nodes)
	if len(ranked) == 0 {
		return nil
	}
	return &ranked[0]
}

// TopN returns the top-k highest-scoring nodes.
func (s *Scorer) TopN(nodes []NodeSnapshot, n int) []ScoredNode {
	ranked := s.Rank(nodes)
	if n > len(ranked) {
		n = len(ranked)
	}
	return ranked[:n]
}

// ScoredNode pairs a node ID with its computed score and decision traces.
type ScoredNode struct {
	NodeID string       `json:"node_id"`
	Score  float64      `json:"score"`
	Traces []ScoreTrace `json:"traces,omitempty"`
}

// ── Dimension Breakdown (for debugging / observability) ──

// Breakdown returns per-dimension scores with trace reasons.
func (s *Scorer) Breakdown(n NodeSnapshot) map[string]interface{} {
	if !n.Alive {
		return map[string]interface{}{"alive": 0.0, "reason": "node is not alive"}
	}

	_, traces := s.ScoreWithTrace(n)
	out := map[string]interface{}{}
	for _, t := range traces {
		out[t.Dimension] = t.Score
		out[t.Dimension+"_reason"] = t.Reason
	}
	out["composite"] = s.Score(n)
	return out
}
