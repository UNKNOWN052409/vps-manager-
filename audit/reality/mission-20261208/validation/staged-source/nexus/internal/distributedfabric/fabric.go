// Package distributedfabric extends objectfabric with a consistent hashing ring
// that distributes objects across Cells, plus cross-node replication, distributed
// GC, and locality-aware reads.
package distributedfabric

import (
	"crypto/sha256"
	"fmt"
	"hash/crc32"
	"log/slog"
	"math"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

// ── Identity ──

const (
	ComponentName     = "distributed-object-fabric"
	ReplicationFactor = 3
	VRingSize         = 4096 // virtual ring slots
)

// ── ConsistenHashRing ──

// RingNode represents a cell on the consistent hashing ring.
type RingNode struct {
	ID       string    `json:"id"`
	Address  string    `json:"address"`
	Weight   int       `json:"weight"` // 1-100, affects replica placement
	Online   bool      `json:"online"`
	LastSeen time.Time `json:"last_seen"`
	Capacity float64   `json:"capacity"` // available capacity 0.0-1.0
}

// RingSlot is a virtual slot on the consistent hashing ring.
type RingSlot struct {
	Hash  uint32
	Owner string // node ID
}

// ConsistentHashRing maps object keys to nodes using consistent hashing.
type ConsistentHashRing struct {
	mu       sync.RWMutex
	nodes    map[string]*RingNode
	slots    []RingSlot // virtual ring (sorted by hash)
	replicas int        // desired replica count

	// Statistics
	totalKeys       atomic.Int64
	totalRebalances int
	lastRebalance   time.Time
}

// NewRing creates a consistent hashing ring.
func NewRing() *ConsistentHashRing {
	return &ConsistentHashRing{
		nodes:    make(map[string]*RingNode),
		slots:    make([]RingSlot, 0, VRingSize),
		replicas: ReplicationFactor,
	}
}

// AddNode adds a node to the ring and rebalances.
func (r *ConsistentHashRing) AddNode(id, address string, weight int) {
	if weight <= 0 {
		weight = 1
	}
	if weight > 100 {
		weight = 100
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	r.nodes[id] = &RingNode{
		ID:       id,
		Address:  address,
		Weight:   weight,
		Online:   true,
		LastSeen: time.Now(),
		Capacity: 1.0,
	}

	r.rebuildRing()
	r.totalRebalances++
	r.lastRebalance = time.Now()
	slog.Info("Ring node added", "id", id, "weight", weight)
}

// RemoveNode removes a node from the ring and rebalances.
func (r *ConsistentHashRing) RemoveNode(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	delete(r.nodes, id)
	r.rebuildRing()
	r.totalRebalances++
	slog.Info("Ring node removed", "id", id)
}

// MarkOffline marks a node offline without removing it (for temporary failures).
func (r *ConsistentHashRing) MarkOffline(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if node, ok := r.nodes[id]; ok {
		node.Online = false
		node.LastSeen = time.Now()
		// Don't rebuild — offline nodes still serve existing data,
		// but new writes skip them
	}
}

// MarkOnline marks a previously offline node back online.
func (r *ConsistentHashRing) MarkOnline(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if node, ok := r.nodes[id]; ok {
		node.Online = true
		node.LastSeen = time.Now()
	}
}

// GetOwners returns the node IDs responsible for a given key.
func (r *ConsistentHashRing) GetOwners(key string) []string {
	r.mu.RLock()
	defer r.mu.RUnlock()

	if len(r.slots) == 0 {
		return nil
	}

	hash := hashKey(key)
	// Binary search for the first slot with hash >= key hash
	idx := sort.Search(len(r.slots), func(i int) bool {
		return r.slots[i].Hash >= hash
	})
	if idx >= len(r.slots) {
		idx = 0
	}

	// Visit every distinct owner before using an offline fallback.
	owners := make([]string, 0, r.replicas)
	offline := make([]string, 0, r.replicas)
	seen := make(map[string]bool)
	start := idx

	for len(owners) < r.replicas {
		owner := r.slots[idx].Owner
		if !seen[owner] && r.nodes[owner] != nil {
			seen[owner] = true
			if r.nodes[owner].Online {
				owners = append(owners, owner)
			} else {
				offline = append(offline, owner)
			}
		}
		idx = (idx + 1) % len(r.slots)
		if idx == start {
			break // wrapped around
		}
	}

	for _, owner := range offline {
		if len(owners) == r.replicas {
			break
		}
		owners = append(owners, owner)
	}
	r.totalKeys.Add(1)
	return owners
}

// NodeCount returns the number of nodes on the ring.
func (r *ConsistentHashRing) NodeCount() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.nodes)
}

// OnlineCount returns the number of online nodes.
func (r *ConsistentHashRing) OnlineCount() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	count := 0
	for _, n := range r.nodes {
		if n.Online {
			count++
		}
	}
	return count
}

// Stats returns ring statistics.
func (r *ConsistentHashRing) Stats() map[string]interface{} {
	r.mu.RLock()
	defer r.mu.RUnlock()
	online := 0
	for _, node := range r.nodes {
		if node.Online {
			online++
		}
	}

	return map[string]interface{}{
		"nodes":             len(r.nodes),
		"online":            online,
		"virtual_slots":     len(r.slots),
		"replication":       r.replicas,
		"total_keys_placed": r.totalKeys.Load(),
		"total_rebalances":  r.totalRebalances,
		"last_rebalance":    r.lastRebalance.Format(time.RFC3339),
	}
}

// rebuildRing rebuilds the virtual ring from the current node set.
func (r *ConsistentHashRing) rebuildRing() {
	totalWeight := 0
	for _, node := range r.nodes {
		totalWeight += node.Weight
	}
	if totalWeight == 0 {
		r.slots = nil
		return
	}

	// Allocate slots proportionally to weight
	var newSlots []RingSlot
	for id, node := range r.nodes {
		slotCount := int(math.Ceil(float64(VRingSize) * float64(node.Weight) / float64(totalWeight)))
		for i := 0; i < slotCount; i++ {
			slotKey := fmt.Sprintf("%s:%d", id, i)
			hash := hashKey(slotKey)
			newSlots = append(newSlots, RingSlot{Hash: hash, Owner: id})
		}
	}

	sort.Slice(newSlots, func(i, j int) bool {
		if newSlots[i].Hash == newSlots[j].Hash {
			return newSlots[i].Owner < newSlots[j].Owner
		}
		return newSlots[i].Hash < newSlots[j].Hash
	})

	r.slots = newSlots
}

// ── Distributed Fabric ──

// ReplicaManager handles replication of objects across the ring.
type ReplicaManager struct {
	ring *ConsistentHashRing
	mu   sync.Mutex

	pendingReplications int
	totalSyncs          int
	failedSyncs         int
}

// NewReplicaManager creates a replica manager.
func NewReplicaManager(ring *ConsistentHashRing) *ReplicaManager {
	return &ReplicaManager{ring: ring}
}

// ExpectedOwners returns the nodes that should hold replicas of a key.
func (rm *ReplicaManager) ExpectedOwners(key string) []string {
	return rm.ring.GetOwners(key)
}

// RecordSync records a sync event.
func (rm *ReplicaManager) RecordSync(success bool) {
	rm.mu.Lock()
	defer rm.mu.Unlock()
	rm.totalSyncs++
	if success {
		rm.pendingReplications++
	} else {
		rm.failedSyncs++
	}
	// Exponential decay of pending count
	if rm.pendingReplications > 0 && rm.totalSyncs%10 == 0 {
		rm.pendingReplications /= 2
	}
}

// Stats returns replication stats.
func (rm *ReplicaManager) Stats() map[string]interface{} {
	rm.mu.Lock()
	defer rm.mu.Unlock()
	return map[string]interface{}{
		"total_syncs":   rm.totalSyncs,
		"failed_syncs":  rm.failedSyncs,
		"pending_repls": rm.pendingReplications,
		"replication":   rm.ring.replicas,
	}
}

// ── Distributed Garbage Collection ──

// GC manages cross-node garbage collection with reference counting.
type GC struct {
	mu         sync.Mutex
	refCounts  map[string]int64 // object key → reference count
	marked     map[string]bool  // objects marked for GC
	collectors []func()         // collector callbacks

	totalCollected int64
	bytesCollected int64
	lastCollect    time.Time
}

// NewGC creates a distributed GC manager.
func NewGC() *GC {
	return &GC{
		refCounts: make(map[string]int64),
		marked:    make(map[string]bool),
	}
}

// Retain increments the reference count for an object.
func (g *GC) Retain(key string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.refCounts[key]++
	delete(g.marked, key) // unmark if was marked
}

// Release decrements the reference count for an object.
// Returns true if the count reached zero (ready for collection).
func (g *GC) Release(key string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()

	count := g.refCounts[key]
	if count <= 0 {
		return false
	}
	if count == 1 {
		g.marked[key] = true
		delete(g.refCounts, key)
		return true
	}
	g.refCounts[key] = count - 1
	return false
}

// MarkForCollection marks an object for potential collection.
func (g *GC) MarkForCollection(key string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.refCounts[key] <= 0 {
		g.marked[key] = true
	}
}

// Collect runs a GC cycle, collecting all marked objects.
func (g *GC) Collect() int {
	g.mu.Lock()
	var keys []string
	for key := range g.marked {
		keys = append(keys, key)
	}
	g.marked = make(map[string]bool)
	collectors := append([]func(){}, g.collectors...)
	g.mu.Unlock()

	// Actually collect (call registered collectors)
	for range keys {
		for _, collector := range collectors {
			collector()
		}
	}

	g.mu.Lock()
	g.totalCollected += int64(len(keys))
	g.lastCollect = time.Now()
	g.mu.Unlock()

	if len(keys) > 0 {
		slog.Info("GC collected objects", "count", len(keys))
	}

	return len(keys)
}

// RegisterCollector adds a collector function called for each collected object.
func (g *GC) RegisterCollector(fn func()) {
	if fn == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.collectors = append(g.collectors, fn)
}

// Stats returns GC statistics.
func (g *GC) Stats() map[string]interface{} {
	g.mu.Lock()
	defer g.mu.Unlock()
	return map[string]interface{}{
		"ref_counts":      len(g.refCounts),
		"marked_for_gc":   len(g.marked),
		"total_collected": g.totalCollected,
		"bytes_collected": g.bytesCollected,
		"last_collect":    g.lastCollect.Format(time.RFC3339),
	}
}

// ── Distribution Manager (combines ring + replication + GC) ──

// DistributionManager is the top-level coordinator for the distributed fabric.
type DistributionManager struct {
	Ring    *ConsistentHashRing
	Replica *ReplicaManager
	GC      *GC
}

// NewDistributionManager creates a full distribution manager.
func NewDistributionManager() *DistributionManager {
	ring := NewRing()
	return &DistributionManager{
		Ring:    ring,
		Replica: NewReplicaManager(ring),
		GC:      NewGC(),
	}
}

// Locate returns the cell IDs that should host an object with the given key.
func (dm *DistributionManager) Locate(key string) []string {
	return dm.Ring.GetOwners(key)
}

// Stats returns comprehensive distribution stats.
func (dm *DistributionManager) Stats() map[string]interface{} {
	return map[string]interface{}{
		"ring":        dm.Ring.Stats(),
		"replication": dm.Replica.Stats(),
		"gc":          dm.GC.Stats(),
	}
}

// ── Helpers ──

func hashKey(key string) uint32 {
	h := sha256.Sum256([]byte(key))
	return crc32.ChecksumIEEE(h[:4])
}

// ValidateReplication ensures that an object has the expected number of replicas.
func ValidateReplication(owners []string, expected int) string {
	if len(owners) >= expected {
		return "healthy"
	}
	if len(owners) >= 1 {
		return "degraded"
	}
	return "lost"
}
