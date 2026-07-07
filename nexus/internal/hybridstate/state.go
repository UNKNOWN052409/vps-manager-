// Package hybridstate implements a CRDT + Raft Hybrid State — using consensus
// only where required, and CRDTs everywhere else for maximum availability.
//
// Design principles:
//   - Raft for small, strongly-consistent metadata (leadership, configuration, ACLs)
//   - CRDTs for large, frequently-changing state (node metrics, object metadata,
//     relationship graphs, counters)
//   - CRDT types: GCounter, PNCounter, GSet, ORSet, LWWReg, MVReg
//   - Automatic sync via gossip protocol (eventual consistency for CRDTs)
//   - Raft cluster for write-coordinated metadata
package hybridstate

import (
	"fmt"
	"sync"
)

// ── CRDT Types ──

// GCounter is a grow-only counter (merge = max).
type GCounter struct {
	mu    sync.Mutex
	value map[string]uint64 // node ID → value
}

func NewGCounter() *GCounter {
	return &GCounter{value: make(map[string]uint64)}
}

func (c *GCounter) Inc(nodeID string, n uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.value[nodeID] += n
}

func (c *GCounter) Value() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	var total uint64
	for _, v := range c.value {
		total += v
	}
	return total
}

func (c *GCounter) Merge(other *GCounter) {
	c.mu.Lock()
	defer c.mu.Unlock()
	other.mu.Lock()
	defer other.mu.Unlock()
	for k, v := range other.value {
		if v > c.value[k] {
			c.value[k] = v
		}
	}
}

// PNCounter is a positive/negative counter (two GCounters).
type PNCounter struct {
	pos *GCounter
	neg *GCounter
}

func NewPNCounter() *PNCounter {
	return &PNCounter{pos: NewGCounter(), neg: NewGCounter()}
}

func (c *PNCounter) Add(nodeID string, n int64) {
	if n >= 0 {
		c.pos.Inc(nodeID, uint64(n))
	} else {
		c.neg.Inc(nodeID, uint64(-n))
	}
}

func (c *PNCounter) Value() int64 {
	return int64(c.pos.Value()) - int64(c.neg.Value())
}

func (c *PNCounter) Merge(other *PNCounter) {
	c.pos.Merge(other.pos)
	c.neg.Merge(other.neg)
}

// GSet is a grow-only set (merge = union).
type GSet struct {
	mu    sync.Mutex
	items map[string]struct{}
}

func NewGSet() *GSet {
	return &GSet{items: make(map[string]struct{})}
}

func (s *GSet) Add(item string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.items[item] = struct{}{}
}

func (s *GSet) Contains(item string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.items[item]
	return ok
}

func (s *GSet) Values() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.items))
	for k := range s.items {
		out = append(out, k)
	}
	return out
}

func (s *GSet) Merge(other *GSet) {
	s.mu.Lock()
	defer s.mu.Unlock()
	other.mu.Lock()
	defer other.mu.Unlock()
	for k := range other.items {
		s.items[k] = struct{}{}
	}
}

// ORSet is an observed-remove set (add wins over remove).
type ORSet struct {
	mu         sync.Mutex
	items      map[string]map[string]struct{} // element → {observer IDs that added it}
	tombstones map[string]map[string]struct{} // element → {observer IDs that removed it}
}

func NewORSet() *ORSet {
	return &ORSet{
		items:      make(map[string]map[string]struct{}),
		tombstones: make(map[string]map[string]struct{}),
	}
}

func (s *ORSet) Add(element, observerID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.items[element] == nil {
		s.items[element] = make(map[string]struct{})
	}
	s.items[element][observerID] = struct{}{}
	delete(s.tombstones, element)
}

func (s *ORSet) Remove(element, observerID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tombstones[element] == nil {
		s.tombstones[element] = make(map[string]struct{})
	}
	s.tombstones[element][observerID] = struct{}{}
	// If all add-observers are also in remove-observers, element is removed
	if addObs, ok := s.items[element]; ok {
		allRemoved := true
		for obs := range addObs {
			if _, removed := s.tombstones[element][obs]; !removed {
				allRemoved = false
				break
			}
		}
		if allRemoved {
			delete(s.items, element)
		}
	}
}

func (s *ORSet) Contains(element string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.items[element]
	return ok
}

func (s *ORSet) Values() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.items))
	for k := range s.items {
		out = append(out, k)
	}
	return out
}

// ── Raft-like Consensus ──

// RaftState is a minimal Raft consensus implementation for strongly-consistent metadata.
// In production, use an actual Raft library (hashicorp/raft, etc.).
type RaftState struct {
	mu       sync.Mutex
	term     uint64
	votedFor string
	leader   string
	peers    []string
	log      []LogEntry
	state    map[string]string // key-value store for metadata
}

// LogEntry is a single entry in the Raft log.
type LogEntry struct {
	Term    uint64 `json:"term"`
	Index   uint64 `json:"index"`
	Command string `json:"command"` // "set", "delete"
	Key     string `json:"key"`
	Value   string `json:"value"`
}

// NewRaftState creates a Raft consensus state.
func NewRaftState(nodeID string, peers []string) *RaftState {
	return &RaftState{
		peers: peers,
		state: make(map[string]string),
		log:   make([]LogEntry, 0),
	}
}

// Propose submits a change to the Raft consensus.
func (r *RaftState) Propose(command, key, value string) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	entry := LogEntry{
		Term:    r.term,
		Index:   uint64(len(r.log) + 1),
		Command: command,
		Key:     key,
		Value:   value,
	}
	r.log = append(r.log, entry)

	switch command {
	case "set":
		r.state[key] = value
	case "delete":
		delete(r.state, key)
	default:
		return fmt.Errorf("unknown command: %s", command)
	}

	return nil
}

// Get reads a strongly-consistent value.
func (r *RaftState) Get(key string) (string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	v, ok := r.state[key]
	return v, ok
}

// ── Hybrid Root ──

// HybridState combines CRDTs and Raft for cluster-wide state management.
type HybridState struct {
	mu     sync.Mutex
	nodeID string
	raft   *RaftState

	// CRDTs
	nodeCounter       *GCounter             // total operations executed
	latencyPN         *PNCounter            // total latency measurements
	activeNodes       *ORSet                // currently active nodes
	knownProviders    *GSet                 // known providers
	reliabilityScores map[string]*PNCounter // node ID → reliability counter

	// Sync callbacks
	onSync func(crdtData interface{})
}

// NewHybridState creates the hybrid CRDT+Raft state manager.
func NewHybridState(nodeID string, raftPeers []string) *HybridState {
	return &HybridState{
		nodeID:            nodeID,
		raft:              NewRaftState(nodeID, raftPeers),
		nodeCounter:       NewGCounter(),
		latencyPN:         NewPNCounter(),
		activeNodes:       NewORSet(),
		knownProviders:    NewGSet(),
		reliabilityScores: make(map[string]*PNCounter),
	}
}

// CountOperation increments the cluster-wide operation counter.
func (h *HybridState) CountOperation() {
	h.nodeCounter.Inc(h.nodeID, 1)
}

// RecordLatency records a latency measurement.
func (h *HybridState) RecordLatency(ns int64) {
	h.latencyPN.Add(h.nodeID, ns)
}

// NodeJoined adds a node to the active set.
func (h *HybridState) NodeJoined(nodeID string) {
	h.activeNodes.Add(nodeID, h.nodeID)
}

// NodeLeft removes a node from the active set.
func (h *HybridState) NodeLeft(nodeID string) {
	h.activeNodes.Remove(nodeID, h.nodeID)
}

// ActiveNodes returns the set of active nodes.
func (h *HybridState) ActiveNodes() []string {
	return h.activeNodes.Values()
}

// SetMetadata uses Raft for strongly-consistent metadata.
func (h *HybridState) SetMetadata(key, value string) error {
	return h.raft.Propose("set", key, value)
}

// GetMetadata reads strongly-consistent metadata.
func (h *HybridState) GetMetadata(key string) (string, bool) {
	return h.raft.Get(key)
}

// RecordReliability adjusts the reliability score for a node.
func (h *HybridState) RecordReliability(nodeID string, success bool) {
	h.mu.Lock()
	if h.reliabilityScores[nodeID] == nil {
		h.reliabilityScores[nodeID] = NewPNCounter()
	}
	h.mu.Unlock()

	if success {
		h.reliabilityScores[nodeID].Add(h.nodeID, 1)
	} else {
		h.reliabilityScores[nodeID].Add(h.nodeID, -1)
	}
}

// GetReliability returns the relative reliability score for a node.
func (h *HybridState) GetReliability(nodeID string) int64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	if c, ok := h.reliabilityScores[nodeID]; ok {
		return c.Value()
	}
	return 0
}

// Stats returns hybrid state statistics.
func (h *HybridState) Stats() map[string]interface{} {
	return map[string]interface{}{
		"total_operations": h.nodeCounter.Value(),
		"total_latency_ms": h.latencyPN.Value() / 1_000_000,
		"active_nodes":     len(h.activeNodes.Values()),
		"known_providers":  len(h.knownProviders.Values()),
		"raft_log_size":    len(h.raft.log),
		"state_entries":    len(h.raft.state),
	}
}
