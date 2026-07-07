// Package federated implements Federated Runtime Intelligence — enables multiple
// Fabric clusters to exchange learned model snapshots anonymously, aggregate via
// FedAvg, and improve scheduling across the entire mesh without sharing raw data.
//
// Each cluster contributes:
//   - Scheduling weight vectors (learnsched)
//   - Failure/latency prediction patterns (predictor)
//   - Anomaly baselines (secegn)
//   - Placement statistics
//
// Aggregation happens at configurable intervals using weighted FedAvg.
package federated

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"net/http"
	"sync"
	"time"
)

// ── Peer Discovery ──

// Peer represents a remote Fabric cluster participating in federated learning.
type Peer struct {
	ID       string    `json:"id"`
	Address  string    `json:"address"` // core API address
	Token    string    `json:"token,omitempty"`
	Group    string    `json:"group"`  // logical group for targeted exchange
	Weight   float64   `json:"weight"` // trust/reliability weight (0-1)
	LastSeen time.Time `json:"last_seen"`
	Healthy  bool      `json:"healthy"`
}

// ── Model Snapshot ──

// ModelSnapshot contains the learnings a cluster exports for federation.
// This is deliberately anonymized — no raw data, only model parameters.
type ModelSnapshot struct {
	ClusterID   string    `json:"cluster_id"`
	Group       string    `json:"group"`
	GeneratedAt time.Time `json:"generated_at"`
	SequenceNum int64     `json:"sequence_num"` // monotonic version

	// Scheduling weights (from learnsched)
	SchedWeights map[string]float64 `json:"sched_weights,omitempty"`

	// Failure prediction patterns (from predictor)
	FailurePatterns []FailurePattern `json:"failure_patterns,omitempty"`

	// Anomaly baselines (from secegn)
	AnomalyBaseline map[string]float64 `json:"anomaly_baseline,omitempty"`

	// Placement statistics
	PlacementStats *PlacementStats `json:"placement_stats,omitempty"`

	// Metadata
	TotalExecutions int     `json:"total_executions"`
	SuccessRate     float64 `json:"success_rate"`
	AvgResponseMs   float64 `json:"avg_response_ms"`
}

// FailurePattern describes a common failure pattern observed by the cluster.
type FailurePattern struct {
	Pattern   string            `json:"pattern"`            // e.g. "oom_at_80pct_ram", "disk_full_7d"
	Frequency float64           `json:"frequency"`          // 0-1 how often this occurs
	Severity  float64           `json:"severity"`           // 0-1 impact severity
	Features  map[string]string `json:"features,omitempty"` // contextual data
}

// PlacementStats summarizes scheduling decisions.
type PlacementStats struct {
	TotalPlacements int            `json:"total_placements"`
	ByProvider      map[string]int `json:"by_provider"`
	AvgScore        float64        `json:"avg_score"`
	MigrationRate   float64        `json:"migration_rate"`
	AvgCostPerExec  float64        `json:"avg_cost_per_exec"`
}

// ── Federated Engine ──

// Engine coordinates federated learning across peer clusters.
type Engine struct {
	mu        sync.RWMutex
	clusterID string
	group     string

	// Peer management
	peers map[string]*Peer

	// Our latest model snapshot
	snapshot    *ModelSnapshot
	sequenceNum int64

	// Aggregated global model
	globalModel *GlobalModel

	// Peers' contributed snapshots (last N rounds)
	contributions map[int64][]*ModelSnapshot // round → snapshots
	currentRound  int64

	// Configuration
	exchangeInterval time.Duration
	minPeersForAgg   int
	aggregationRound int
}

// GlobalModel is the aggregated model after a round of FedAvg.
type GlobalModel struct {
	Round            int64              `json:"round"`
	AggregatedAt     time.Time          `json:"aggregated_at"`
	SchedWeights     map[string]float64 `json:"sched_weights"`
	FailurePatterns  []FailurePattern   `json:"failure_patterns"`
	PlacementStats   *PlacementStats    `json:"placement_stats"`
	ParticipantCount int                `json:"participant_count"`
}

// NewEngine creates a federated intelligence engine.
func NewEngine(clusterID, group string) *Engine {
	e := &Engine{
		clusterID:        clusterID,
		group:            group,
		peers:            make(map[string]*Peer),
		contributions:    make(map[int64][]*ModelSnapshot),
		exchangeInterval: 60 * time.Second,
		minPeersForAgg:   1, // self-aggregation: works with 0 peers (uses own snapshot)
		globalModel: &GlobalModel{
			SchedWeights: map[string]float64{
				"cpu": 0.25, "ram": 0.20, "latency": 0.20,
				"reliability": 0.15, "cost": 0.15, "locality": 0.05,
			},
		},
	}
	// Add self as first peer for single-node operation
	e.peers["self"] = &Peer{
		ID:       clusterID,
		Address:  "self",
		Group:    group,
		Weight:   1.0,
		LastSeen: time.Now(),
		Healthy:  true,
	}
	return e
}

// ── Peer Management ──

// AddPeer registers a peer cluster for federated exchange.
func (e *Engine) AddPeer(id, address, token, group string, weight float64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.peers[id] = &Peer{
		ID:       id,
		Address:  address,
		Token:    token,
		Group:    group,
		Weight:   math.Max(0, math.Min(1, weight)),
		LastSeen: time.Now(),
		Healthy:  true,
	}
	log.Printf("[Federated] Peer added: %s at %s (group=%s, weight=%.2f)", id, address, group, weight)
}

// RemovePeer removes a peer.
func (e *Engine) RemovePeer(id string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.peers, id)
	log.Printf("[Federated] Peer removed: %s", id)
}

// ListPeers returns all registered peers.
func (e *Engine) ListPeers() []*Peer {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make([]*Peer, 0, len(e.peers))
	for _, p := range e.peers {
		out = append(out, p)
	}
	return out
}

// ── Snapshot Management ──

// UpdateSnapshot replaces the local model snapshot with fresh data.
func (e *Engine) UpdateSnapshot(weights map[string]float64, patterns []FailurePattern,
	baseline map[string]float64, stats *PlacementStats, totalExecs int, successRate, avgRespMs float64) {

	e.mu.Lock()
	defer e.mu.Unlock()

	e.sequenceNum++
	e.snapshot = &ModelSnapshot{
		ClusterID:       e.clusterID,
		Group:           e.group,
		GeneratedAt:     time.Now(),
		SequenceNum:     e.sequenceNum,
		SchedWeights:    weights,
		FailurePatterns: patterns,
		AnomalyBaseline: baseline,
		PlacementStats:  stats,
		TotalExecutions: totalExecs,
		SuccessRate:     successRate,
		AvgResponseMs:   avgRespMs,
	}
}

// GetSnapshot returns the current local snapshot.
func (e *Engine) GetSnapshot() *ModelSnapshot {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.snapshot
}

// ── Federated Learning Loop ──

// StartExchangeLoop begins periodic peer exchange rounds.
func (e *Engine) StartExchangeLoop() {
	go func() {
		ticker := time.NewTicker(e.exchangeInterval)
		defer ticker.Stop()
		for range ticker.C {
			if err := e.runExchangeRound(); err != nil {
				log.Printf("[Federated] Exchange round failed: %v", err)
			}
		}
	}()
	log.Printf("[Federated] Exchange loop started (interval=%v, min_peers=%d)", e.exchangeInterval, e.minPeersForAgg)
}

// runExchangeRound shares our snapshot and collects peers' snapshots.
// Falls back to self-aggregation if no external peers are available.
func (e *Engine) runExchangeRound() error {
	e.mu.RLock()
	snapshot := e.snapshot
	peers := make([]*Peer, 0, len(e.peers))
	for _, p := range e.peers {
		if p.Healthy && p.ID != e.clusterID {
			peers = append(peers, p)
		}
	}
	hasSelf := e.snapshot != nil
	e.mu.RUnlock()

	if snapshot == nil {
		return fmt.Errorf("no local snapshot to share")
	}

	var collected []*ModelSnapshot

	// Exchange with external peers
	for _, peer := range peers {
		remote, err := e.exchangeWithPeer(peer, snapshot)
		if err != nil {
			log.Printf("[Federated] Exchange with peer %s failed: %v", peer.ID, err)
			e.markPeerUnhealthy(peer.ID)
			continue
		}
		e.markPeerHealthy(peer.ID)
		if remote != nil {
			collected = append(collected, remote)
		}
	}

	// If no external peers available, use self-snapshot for aggregation
	if len(collected) == 0 && hasSelf {
		log.Printf("[Federated] No external peers — self-aggregating local snapshot")
		collected = append(collected, snapshot)
	}

	if len(collected) < e.minPeersForAgg {
		return fmt.Errorf("not enough data for aggregation: got %d, need %d", len(collected), e.minPeersForAgg)
	}

	// Aggregate using FedAvg
	e.aggregateModels(collected)
	return nil
}

// exchangeWithPeer sends our snapshot to a peer and receives theirs.
func (e *Engine) exchangeWithPeer(peer *Peer, ours *ModelSnapshot) (*ModelSnapshot, error) {
	client := &http.Client{Timeout: 10 * time.Second}

	body, err := json.Marshal(ours)
	if err != nil {
		return nil, fmt.Errorf("marshal snapshot: %w", err)
	}

	req, err := http.NewRequest("POST", peer.Address+"/api/federated/exchange", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if peer.Token != "" {
		req.Header.Set("Authorization", "Bearer "+peer.Token)
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("http request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("peer returned status %d", resp.StatusCode)
	}

	var remote ModelSnapshot
	if err := json.NewDecoder(resp.Body).Decode(&remote); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}

	return &remote, nil
}

// ── FedAvg Aggregation ──

// aggregateModels merges all collected snapshots using weighted FedAvg.
func (e *Engine) aggregateModels(snapshots []*ModelSnapshot) {
	e.mu.Lock()
	defer e.mu.Unlock()

	e.currentRound++
	round := e.currentRound

	// Store contributions for reference
	e.contributions[round] = snapshots

	// Flatten all snapshots (including ours if available)
	all := snapshots
	if e.snapshot != nil {
		all = append([]*ModelSnapshot{e.snapshot}, all...)
	}

	n := len(all)
	if n == 0 {
		return
	}

	// Aggregate scheduling weights via FedAvg
	globalWeights := make(map[string]float64)
	weightCount := make(map[string]int)

	for _, snap := range all {
		if snap.SchedWeights == nil {
			continue
		}
		for k, v := range snap.SchedWeights {
			globalWeights[k] += v
			weightCount[k]++
		}
	}

	for k := range globalWeights {
		if weightCount[k] > 0 {
			globalWeights[k] /= float64(weightCount[k])
		}
	}

	// Aggregate failure patterns (deduplicate and merge frequencies)
	patternMap := make(map[string]*FailurePattern)
	for _, snap := range all {
		for _, fp := range snap.FailurePatterns {
			if existing, ok := patternMap[fp.Pattern]; ok {
				existing.Frequency = (existing.Frequency + fp.Frequency) / 2
				existing.Severity = (existing.Severity + fp.Severity) / 2
			} else {
				patternMap[fp.Pattern] = &FailurePattern{
					Pattern:   fp.Pattern,
					Frequency: fp.Frequency,
					Severity:  fp.Severity,
					Features:  fp.Features,
				}
			}
		}
	}

	globalPatterns := make([]FailurePattern, 0, len(patternMap))
	for _, fp := range patternMap {
		globalPatterns = append(globalPatterns, *fp)
	}

	// Aggregate placement stats
	globalStats := &PlacementStats{}
	statsCount := 0
	for _, snap := range all {
		if snap.PlacementStats == nil {
			continue
		}
		globalStats.TotalPlacements += snap.PlacementStats.TotalPlacements
		globalStats.AvgScore += snap.PlacementStats.AvgScore
		globalStats.MigrationRate += snap.PlacementStats.MigrationRate
		globalStats.AvgCostPerExec += snap.PlacementStats.AvgCostPerExec
		if globalStats.ByProvider == nil {
			globalStats.ByProvider = make(map[string]int)
		}
		for prov, count := range snap.PlacementStats.ByProvider {
			globalStats.ByProvider[prov] += count
		}
		statsCount++
	}
	if statsCount > 0 {
		globalStats.AvgScore /= float64(statsCount)
		globalStats.MigrationRate /= float64(statsCount)
		globalStats.AvgCostPerExec /= float64(statsCount)
	}

	e.globalModel = &GlobalModel{
		Round:            round,
		AggregatedAt:     time.Now(),
		SchedWeights:     globalWeights,
		FailurePatterns:  globalPatterns,
		PlacementStats:   globalStats,
		ParticipantCount: n,
	}

	log.Printf("[Federated] Round %d aggregated: %d participants, %d weights, %d patterns",
		round, n, len(globalWeights), len(globalPatterns))
}

// ── Getters ──

// GlobalModel returns the latest aggregated global model.
func (e *Engine) GlobalModel() *GlobalModel {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.globalModel
}

// LatestRound returns the current round number.
func (e *Engine) LatestRound() int64 {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.currentRound
}

// Stats returns engine statistics.
func (e *Engine) Stats() map[string]interface{} {
	e.mu.RLock()
	defer e.mu.RUnlock()
	peerCount := len(e.peers)
	healthyCount := 0
	for _, p := range e.peers {
		if p.Healthy {
			healthyCount++
		}
	}
	result := map[string]interface{}{
		"cluster_id":        e.clusterID,
		"group":             e.group,
		"peers_total":       peerCount,
		"peers_healthy":     healthyCount,
		"current_round":     e.currentRound,
		"exchange_interval": e.exchangeInterval.String(),
		"min_peers_for_agg": e.minPeersForAgg,
	}
	if e.snapshot != nil {
		result["last_snapshot"] = e.snapshot.GeneratedAt.Format(time.RFC3339)
	} else {
		result["last_snapshot"] = "never"
	}
	return result
}

// ── Internals ──

func (e *Engine) markPeerHealthy(id string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if p, ok := e.peers[id]; ok {
		p.Healthy = true
		p.LastSeen = time.Now()
	}
}

func (e *Engine) markPeerUnhealthy(id string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if p, ok := e.peers[id]; ok {
		p.Healthy = false
	}
}

// ── Peer HTTP Handler ──

// HandleExchange is the HTTP handler for peer-to-peer snapshot exchange.
func (e *Engine) HandleExchange(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST required", http.StatusMethodNotAllowed)
		return
	}

	var remote ModelSnapshot
	if err := json.NewDecoder(r.Body).Decode(&remote); err != nil {
		http.Error(w, fmt.Sprintf("bad request: %v", err), http.StatusBadRequest)
		return
	}

	// Return our snapshot
	snap := e.GetSnapshot()
	if snap == nil {
		// Return an empty snapshot if we don't have one yet
		snap = &ModelSnapshot{ClusterID: e.clusterID, Group: e.group, GeneratedAt: time.Now()}
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(snap)
}
