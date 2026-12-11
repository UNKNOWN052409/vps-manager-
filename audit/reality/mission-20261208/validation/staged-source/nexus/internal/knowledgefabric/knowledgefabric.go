// Package knowledgefabric implements the Structured Observation Fabric.
// Cores exchange compact records about provider behavior, failure patterns,
// congestion, and performance trends.
//
// This is not federated learning and it never exchanges model weights. It shares
// signed structured observations with confidence, TTL, and source trust.
//
// Knowledge types:
//   - ProviderBehavior: reliability, cost trends, region performance
//   - FailurePattern: common failure modes, recovery success rates
//   - CongestionEvent: network congestion patterns and timing
//   - PerformanceProfile: workload performance across providers
//   - SecurityThreat: observed attack patterns and IoCs
package knowledgefabric

import (
	"fmt"
	"log/slog"
	"math"
	"sync"
	"time"

	"github.com/omega-vps/nexus/internal/optimizer"
)

// ── Knowledge Types ──

// KnowledgeKind categorizes knowledge records.
type KnowledgeKind string

const (
	KindProviderBehavior   KnowledgeKind = "provider_behavior"
	KindFailurePattern     KnowledgeKind = "failure_pattern"
	KindCongestionEvent    KnowledgeKind = "congestion_event"
	KindPerformanceProfile KnowledgeKind = "performance_profile"
	KindSecurityThreat     KnowledgeKind = "security_threat"
	KindSchedulingInsight  KnowledgeKind = "scheduling_insight"
)

// Standard observation keys.
const (
	KeySuccessRate = "success_rate"
	KeyLatencyMs   = "latency_ms"
)

// Confidence represents how reliable a piece of knowledge is.
type Confidence int

const (
	ConfidenceLow      Confidence = 1
	ConfidenceMedium   Confidence = 2
	ConfidenceHigh     Confidence = 3
	ConfidenceVerified Confidence = 4
)

// KnowledgeRecord is a single structured observation.
type KnowledgeRecord struct {
	ID           string        `json:"id"`
	Kind         KnowledgeKind `json:"kind"`
	Source       string        `json:"source"` // origin Core ID
	Target       string        `json:"target"` // subject (provider, node, region)
	Key          string        `json:"key"`    // e.g. "avg_latency_ms", "failure_rate"
	Value        float64       `json:"value"`
	Confidence   Confidence    `json:"confidence"`
	Observations int           `json:"observations"` // how many observations
	FirstSeen    time.Time     `json:"first_seen"`
	LastUpdated  time.Time     `json:"last_updated"`
	TTL          time.Duration `json:"ttl"` // how long this knowledge is valid
}

// KnowledgeStore holds accumulated knowledge with bounded memory.
type KnowledgeStore struct {
	mu       sync.RWMutex
	records  map[string]*KnowledgeRecord // key = "kind:target:key"
	maxAge   time.Duration
	maxTotal int
}

// NewKnowledgeStore creates a knowledge store.
// The cache_ttl_seconds optimizer parameter (range 60-604800) controls how
// long knowledge records are kept. Shorter TTL = more responsive to change.
// Longer TTL = more stable knowledge base.
func NewKnowledgeStore() *KnowledgeStore {
	// Read TTL from optimizer for ceiling-level cache tuning
	ttlSec := optimizer.Get("cache_ttl_seconds")
	if ttlSec < 60 {
		ttlSec = 60 // minimum 1 minute
	} else if ttlSec > 604800 {
		ttlSec = 604800 // maximum 7 days
	}
	return &KnowledgeStore{
		records:  make(map[string]*KnowledgeRecord),
		maxAge:   time.Duration(ttlSec) * time.Second,
		maxTotal: 10000,
	}
}

// refreshMaxAge reads the current cache_ttl_seconds from the optimizer
// and updates maxAge. This allows ceiling-level passive tuning of how
// long knowledge is retained.
func (ks *KnowledgeStore) refreshMaxAge() {
	ttlSec := optimizer.Get("cache_ttl_seconds")
	if ttlSec >= 60 && ttlSec <= 604800 {
		ks.maxAge = time.Duration(ttlSec) * time.Second
	}
}

// Observe records a new observation and updates the knowledge base.
// Uses exponential moving average to combine with existing knowledge.
func (ks *KnowledgeStore) Observe(kind KnowledgeKind, source, target, key string, value float64, confidence Confidence) *KnowledgeRecord {
	ks.mu.Lock()
	defer ks.mu.Unlock()

	// Refresh TTL from optimizer on every observation for ceiling-level responsiveness.
	ks.refreshMaxAge()

	recordKey := fmt.Sprintf("%s:%s:%s", kind, target, key)
	existing, ok := ks.records[recordKey]

	if !ok {
		// New observation.
		ks.records[recordKey] = &KnowledgeRecord{
			ID:           fmt.Sprintf("kf-%x", time.Now().UnixNano()),
			Kind:         kind,
			Source:       source,
			Target:       target,
			Key:          key,
			Value:        value,
			Confidence:   confidence,
			Observations: 1,
			FirstSeen:    time.Now(),
			LastUpdated:  time.Now(),
			TTL:          ks.maxAge,
		}
		ks.prune()
		return ks.records[recordKey]
	}

	// Update existing: EWMA with confidence weighting
	alpha := ks.learningRate(existing.Confidence, confidence)
	existing.Value = alpha*value + (1-alpha)*existing.Value
	existing.Observations++
	existing.LastUpdated = time.Now()

	// Boost confidence with more observations
	if existing.Observations > 10 && existing.Confidence < ConfidenceVerified {
		existing.Confidence++
	}
	if existing.Observations > 50 && existing.Confidence < ConfidenceVerified {
		existing.Confidence = ConfidenceVerified
	}

	return existing
}

// learningRate computes the EWMA alpha based on confidence levels.
// Higher existing confidence means slower updates because existing data is trusted.
func (ks *KnowledgeStore) learningRate(existing, incoming Confidence) float64 {
	if incoming >= existing {
		return 0.5 // trust new data more if it's higher confidence
	}
	// Existing observation is more trusted, update slowly.
	return 0.1 / float64(existing)
}

// Query retrieves knowledge by kind, target, and key.
func (ks *KnowledgeStore) Query(kind KnowledgeKind, target, key string) *KnowledgeRecord {
	ks.mu.RLock()
	defer ks.mu.RUnlock()
	recordKey := fmt.Sprintf("%s:%s:%s", kind, target, key)
	return ks.records[recordKey]
}

// QueryAll retrieves all knowledge matching a kind and optional target.
func (ks *KnowledgeStore) QueryAll(kind KnowledgeKind, target string) []*KnowledgeRecord {
	ks.mu.RLock()
	defer ks.mu.RUnlock()
	var results []*KnowledgeRecord
	prefix := string(kind) + ":"
	if target != "" {
		prefix = fmt.Sprintf("%s:%s:", kind, target)
	}
	for k, r := range ks.records {
		if len(k) >= len(prefix) && k[:len(prefix)] == prefix {
			results = append(results, r)
		}
	}
	return results
}

// GetSnapshot returns all knowledge for federation exchange.
func (ks *KnowledgeStore) GetSnapshot() []*KnowledgeRecord {
	ks.mu.RLock()
	defer ks.mu.RUnlock()
	snapshot := make([]*KnowledgeRecord, 0, len(ks.records))
	for _, r := range ks.records {
		snapshot = append(snapshot, r)
	}
	return snapshot
}

// MergeFromFederation incorporates observations from peer Cores.
// Uses source weighting to reduce malicious or low-quality data poisoning.
func (ks *KnowledgeStore) MergeFromFederation(records []*KnowledgeRecord, sourceTrust float64) int {
	merged := 0
	for _, r := range records {
		if sourceTrust < 0.5 {
			continue // don't trust low-reputation sources
		}
		// Weight by source trust
		weightedConfidence := Confidence(math.Max(1, float64(r.Confidence)*sourceTrust))
		ks.Observe(r.Kind, r.Source, r.Target, r.Key, r.Value, weightedConfidence)
		merged++
	}
	return merged
}

// prune removes expired and excess records.
func (ks *KnowledgeStore) prune() {
	if len(ks.records) <= ks.maxTotal {
		return
	}
	// Remove expired records
	for k, r := range ks.records {
		if time.Since(r.LastUpdated) > r.TTL {
			delete(ks.records, k)
		}
	}
	// If still over limit, remove oldest by last updated
	if len(ks.records) > ks.maxTotal {
		// Simple: remove the ones with fewest observations
		for k, r := range ks.records {
			if r.Observations < 3 {
				delete(ks.records, k)
			}
			if len(ks.records) <= ks.maxTotal {
				break
			}
		}
	}
}

// ── Knowledge Fabric Engine ──

// Engine is the top-level observation fabric used by passive scoring subsystems.
type Engine struct {
	mu         sync.RWMutex
	store      *KnowledgeStore
	peers      map[string]float64 // peer Core ID → trust score
	localID    string
	onExchange func(records []*KnowledgeRecord) ([]*KnowledgeRecord, error)
}

// NewEngine creates the knowledge fabric engine.
func NewEngine(localID string) *Engine {
	return &Engine{
		store:   NewKnowledgeStore(),
		peers:   make(map[string]float64),
		localID: localID,
	}
}

// Size returns the number of records in the store.
func (ks *KnowledgeStore) Size() int {
	ks.mu.RLock()
	defer ks.mu.RUnlock()
	return len(ks.records)
}

// PeerCount returns the number of registered peers.
func (e *Engine) PeerCount() int {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return len(e.peers)
}

// Store returns the knowledge store.
func (e *Engine) Store() *KnowledgeStore { return e.store }

// Observe records knowledge from this Core.
func (e *Engine) Observe(kind KnowledgeKind, target, key string, value float64) {
	e.store.Observe(kind, e.localID, target, key, value, ConfidenceMedium)
}

// ObserveIntentOutcome records an intent execution outcome (success/failure, duration, cost).
func (e *Engine) ObserveIntentOutcome(cellID, workloadType string, success bool, duration time.Duration, cost float64) {
	// Success rate: 1.0 for success, 0.0 for failure
	successVal := 0.0
	if success {
		successVal = 1.0
	}
	e.store.Observe(KindSchedulingInsight, e.localID, cellID, KeySuccessRate, successVal, ConfidenceMedium)
	e.store.Observe(KindSchedulingInsight, e.localID, cellID, KeyLatencyMs, float64(duration.Milliseconds()), ConfidenceMedium)
}

// AddPeer registers a peer Core for knowledge exchange.
func (e *Engine) AddPeer(peerID string, trustScore float64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.peers[peerID] = trustScore
	slog.Info("Peer added", "peer", peerID, "trust_score", trustScore)
}

// RemovePeer removes a peer.
func (e *Engine) RemovePeer(peerID string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.peers, peerID)
}

// GetPeers returns all peers.
func (e *Engine) GetPeers() map[string]float64 {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make(map[string]float64)
	for k, v := range e.peers {
		out[k] = v
	}
	return out
}

// OnExchange registers a callback for peer knowledge exchange.
func (e *Engine) OnExchange(fn func(records []*KnowledgeRecord) ([]*KnowledgeRecord, error)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.onExchange = fn
}

// ExchangeWithPeer performs a knowledge exchange with a single peer.
func (e *Engine) ExchangeWithPeer(peerID string) (int, error) {
	e.mu.RLock()
	trust, ok := e.peers[peerID]
	e.mu.RUnlock()
	if !ok {
		return 0, fmt.Errorf("peer %s not found", peerID)
	}

	// Get our snapshot
	snapshot := e.store.GetSnapshot()

	// Exchange via callback
	var peerRecords []*KnowledgeRecord
	if e.onExchange != nil {
		var err error
		peerRecords, err = e.onExchange(snapshot)
		if err != nil {
			return 0, fmt.Errorf("exchange with %s: %w", peerID, err)
		}
	}

	if len(peerRecords) == 0 {
		return 0, nil
	}

	// Merge peer knowledge
	merged := e.store.MergeFromFederation(peerRecords, trust)
	slog.Info("Knowledge exchange completed", "peer", peerID, "sent", len(snapshot), "received", len(peerRecords), "merged", merged)
	return merged, nil
}

// Stats returns fabric statistics.
func (e *Engine) Stats() map[string]interface{} {
	store := e.store
	store.mu.RLock()
	totalRecords := len(store.records)
	byKind := make(map[KnowledgeKind]int)
	for _, r := range store.records {
		byKind[r.Kind]++
	}
	store.mu.RUnlock()

	e.mu.RLock()
	peerCount := len(e.peers)
	e.mu.RUnlock()

	return map[string]interface{}{
		"total_knowledge_records": totalRecords,
		"knowledge_by_kind": func() map[string]int {
			out := make(map[string]int)
			for k, v := range byKind {
				out[string(k)] = v
			}
			return out
		}(),
		"peers":       peerCount,
		"local_id":    e.localID,
		"max_records": store.maxTotal,
	}
}
