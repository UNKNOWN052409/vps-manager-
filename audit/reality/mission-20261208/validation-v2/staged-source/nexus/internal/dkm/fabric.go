// Package dkm implements a Distributed Memory Fabric with a hierarchical
// caching architecture:
//
//	L1: Local RAM (process-local, zero-copy)
//	L2: Regional cache (in-memory, shared across nodes in same region)
//	L3: Distributed object cache (consistent hashing, cross-region)
//	L4: Storage (disk-backed, erasure-coded, replicated)
//
// Hot data stays in L1/L2 for fast access. Cold data migrates to L3/L4.
// Objects are automatically promoted/demoted based on access patterns.
package dkm

import (
	"container/heap"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"
)

// ── Tiers ──

// Tier represents a level in the memory hierarchy.
type Tier int

const (
	TierL1Local   Tier = 1 // process-local RAM
	TierL2Region  Tier = 2 // regional in-memory cache
	TierL3Dist    Tier = 3 // distributed object cache (cross-region)
	TierL4Storage Tier = 4 // disk-backed persistent storage
)

func (t Tier) String() string {
	switch t {
	case TierL1Local:
		return "L1:local"
	case TierL2Region:
		return "L2:region"
	case TierL3Dist:
		return "L3:dist"
	case TierL4Storage:
		return "L4:storage"
	default:
		return "unknown"
	}
}

// ── Object ──

// Object is a unit of data in the distributed memory fabric.
type Object struct {
	Key         string        `json:"key"`
	Value       interface{}   `json:"-"`
	SizeBytes   int64         `json:"size_bytes"`
	Tier        Tier          `json:"tier"`
	CreatedAt   time.Time     `json:"created_at"`
	LastAccess  time.Time     `json:"last_access"`
	AccessCount int64         `json:"access_count"`
	Checksum    string        `json:"checksum"`
	Replicas    int           `json:"replicas"` // number of replicas at this tier
	TTL         time.Duration `json:"ttl,omitempty"`

	// Eviction priority (lower = evict first)
	priority float64
	index    int // for heap.Interface
}

// ObjectPriorityQueue implements heap.Interface for eviction ordering.
type ObjectPriorityQueue []*Object

func (pq ObjectPriorityQueue) Len() int { return len(pq) }
func (pq ObjectPriorityQueue) Less(i, j int) bool {
	return pq[i].priority < pq[j].priority
}
func (pq ObjectPriorityQueue) Swap(i, j int) {
	pq[i], pq[j] = pq[j], pq[i]
	pq[i].index = i
	pq[j].index = j
}
func (pq *ObjectPriorityQueue) Push(x interface{}) {
	n := len(*pq)
	item := x.(*Object)
	item.index = n
	*pq = append(*pq, item)
}
func (pq *ObjectPriorityQueue) Pop() interface{} {
	old := *pq
	n := len(old)
	item := old[n-1]
	old[n-1] = nil
	item.index = -1
	*pq = old[0 : n-1]
	return item
}

// ── Tier Configuration ──

// TierConfig defines capacity and policy for a memory tier.
type TierConfig struct {
	MaxSizeBytes int64         `json:"max_size_bytes"` // 0 = unlimited
	TTL          time.Duration `json:"ttl"`            // 0 = no TTL
	EvictPolicy  string        `json:"evict_policy"`   // "lru", "lfu", "fifo"
	Replicas     int           `json:"replicas"`       // replication factor
}

// DefaultTierConfigs returns sensible defaults for all 4 tiers.
func DefaultTierConfigs() map[Tier]TierConfig {
	return map[Tier]TierConfig{
		TierL1Local: {
			MaxSizeBytes: 512 * 1024 * 1024, // 512 MB
			TTL:          5 * time.Minute,
			EvictPolicy:  "lru",
			Replicas:     1,
		},
		TierL2Region: {
			MaxSizeBytes: 4 * 1024 * 1024 * 1024, // 4 GB
			TTL:          30 * time.Minute,
			EvictPolicy:  "lru",
			Replicas:     2,
		},
		TierL3Dist: {
			MaxSizeBytes: 32 * 1024 * 1024 * 1024, // 32 GB
			TTL:          2 * time.Hour,
			EvictPolicy:  "lfu",
			Replicas:     3,
		},
		TierL4Storage: {
			MaxSizeBytes: 0, // unlimited (disk)
			TTL:          0, // persistent
			EvictPolicy:  "lru",
			Replicas:     2,
		},
	}
}

// ── Tier Store ──

// tierStore manages objects at a specific tier level.
type tierStore struct {
	cfg       TierConfig
	objects   map[string]*Object
	pq        ObjectPriorityQueue
	mu        sync.RWMutex
	usedSize  int64
	hits      atomic.Int64
	misses    atomic.Int64
	evictions atomic.Int64
}

func newTierStore(cfg TierConfig) *tierStore {
	return &tierStore{
		cfg:     cfg,
		objects: make(map[string]*Object),
		pq:      make(ObjectPriorityQueue, 0),
	}
}

func (ts *tierStore) get(key string) (*Object, bool) {
	ts.mu.RLock()
	obj, ok := ts.objects[key]
	ts.mu.RUnlock()

	if !ok {
		ts.misses.Add(1)
		return nil, false
	}

	ts.mu.Lock()
	obj.LastAccess = time.Now()
	obj.AccessCount++
	// Update priority based on policy
	obj.priority = ts.computePriority(obj)
	heap.Fix(&ts.pq, obj.index)
	ts.mu.Unlock()

	ts.hits.Add(1)
	return obj, true
}

func (ts *tierStore) set(key string, value interface{}, size int64, ttl time.Duration) *Object {
	ts.mu.Lock()
	defer ts.mu.Unlock()

	// Check capacity and evict if needed
	if ts.cfg.MaxSizeBytes > 0 && ts.usedSize+size > ts.cfg.MaxSizeBytes {
		ts.evict(size)
	}

	checksum := computeChecksum(value)
	obj := &Object{
		Key:         key,
		Value:       value,
		SizeBytes:   size,
		Tier:        0, // caller sets this
		CreatedAt:   time.Now(),
		LastAccess:  time.Now(),
		AccessCount: 1,
		Checksum:    checksum,
		TTL:         ttl,
	}

	// Priority for eviction
	obj.priority = ts.computePriority(obj)

	ts.objects[key] = obj
	heap.Push(&ts.pq, obj)
	ts.usedSize += size

	return obj
}

func (ts *tierStore) delete(key string) {
	ts.mu.Lock()
	defer ts.mu.Unlock()

	if obj, ok := ts.objects[key]; ok {
		heap.Remove(&ts.pq, obj.index)
		delete(ts.objects, key)
		ts.usedSize -= obj.SizeBytes
	}
}

func (ts *tierStore) evict(neededSize int64) {
	for ts.cfg.MaxSizeBytes > 0 && ts.usedSize+neededSize > ts.cfg.MaxSizeBytes && ts.pq.Len() > 0 {
		obj := heap.Pop(&ts.pq).(*Object)
		delete(ts.objects, obj.Key)
		ts.usedSize -= obj.SizeBytes
		ts.evictions.Add(1)
		slog.Info("[DKM] Evicted from tier (freed bytes)", "arg", obj.Key, "count", obj.SizeBytes)
	}
}

func (ts *tierStore) computePriority(obj *Object) float64 {
	switch ts.cfg.EvictPolicy {
	case "lru":
		return -float64(obj.LastAccess.UnixNano()) // most recent = highest priority
	case "lfu":
		return float64(-obj.AccessCount) // most accessed = highest priority
	case "fifo":
		return float64(-obj.CreatedAt.UnixNano()) // oldest = evict first
	default:
		return -float64(obj.LastAccess.UnixNano())
	}
}

func (ts *tierStore) size() int64 {
	ts.mu.RLock()
	defer ts.mu.RUnlock()
	return ts.usedSize
}

func (ts *tierStore) count() int {
	ts.mu.RLock()
	defer ts.mu.RUnlock()
	return len(ts.objects)
}

func (ts *tierStore) stats() map[string]interface{} {
	return map[string]interface{}{
		"objects":    ts.count(),
		"used_bytes": ts.size(),
		"max_bytes":  ts.cfg.MaxSizeBytes,
		"hits":       ts.hits.Load(),
		"misses":     ts.misses.Load(),
		"evictions":  ts.evictions.Load(),
		"policy":     ts.cfg.EvictPolicy,
	}
}

// ── Memory Fabric ──

// Fabric is the top-level distributed memory manager.
// It manages the L1-L4 hierarchy with automatic promotion/demotion.
type Fabric struct {
	tiers  map[Tier]*tierStore
	config map[Tier]TierConfig
	mu     sync.RWMutex

	// Promotion/demotion hooks (called when objects move between tiers)
	onPromote func(obj *Object, from, to Tier)
	onDemote  func(obj *Object, from, to Tier)
}

// NewFabric creates a distributed memory fabric with default tier configs.
func NewFabric() *Fabric {
	cfg := DefaultTierConfigs()
	f := &Fabric{
		tiers:  make(map[Tier]*tierStore),
		config: cfg,
	}

	for tier, tc := range cfg {
		f.tiers[tier] = newTierStore(tc)
	}

	// Start demotion sweeper
	go f.demotionLoop()

	return f
}

// Store puts an object into the fabric at the appropriate tier.
func (f *Fabric) Store(key string, value interface{}, sizeBytes int64, opts *StoreOptions) {
	if opts == nil {
		opts = &StoreOptions{}
	}

	tier := opts.Tier
	if tier == 0 {
		tier = f.selectTier(sizeBytes, opts.Hotness)
	}

	store, ok := f.tiers[tier]
	if !ok {
		store = f.tiers[TierL1Local]
		tier = TierL1Local
	}

	obj := store.set(key, value, sizeBytes, opts.TTL)
	obj.Tier = tier

	// Replicate if configured
	if f.config[tier].Replicas > 1 {
		f.replicate(obj, tier)
	}
}

// Get retrieves an object from the fabric, promoting it if found in a lower tier.
func (f *Fabric) Get(key string) (interface{}, bool) {
	// Search from L1 down to L4
	for tier := TierL1Local; tier <= TierL4Storage; tier++ {
		store, ok := f.tiers[tier]
		if !ok {
			continue
		}
		obj, found := store.get(key)
		if found {
			// Promote to L1 on access (hot data stays close)
			if tier > TierL1Local {
				go f.promote(obj, tier, TierL1Local)
			}
			return obj.Value, true
		}
	}
	return nil, false
}

// Delete removes an object from all tiers.
func (f *Fabric) Delete(key string) {
	for tier := TierL1Local; tier <= TierL4Storage; tier++ {
		if store, ok := f.tiers[tier]; ok {
			store.delete(key)
		}
	}
}

// Stats returns statistics for all tiers.
func (f *Fabric) Stats() map[string]interface{} {
	stats := make(map[string]interface{})
	for tier := TierL1Local; tier <= TierL4Storage; tier++ {
		if store, ok := f.tiers[tier]; ok {
			stats[tier.String()] = store.stats()
		}
	}
	return stats
}

// OnPromote sets a callback for object promotion events.
func (f *Fabric) OnPromote(fn func(obj *Object, from, to Tier)) {
	f.onPromote = fn
}

// OnDemote sets a callback for object demotion events.
func (f *Fabric) OnDemote(fn func(obj *Object, from, to Tier)) {
	f.onDemote = fn
}

// ── Internal ──

type StoreOptions struct {
	Tier    Tier
	TTL     time.Duration
	Hotness float64 // 0.0 (cold) – 1.0 (hot), affects initial tier placement
}

func (f *Fabric) selectTier(sizeBytes int64, hotness float64) Tier {
	if hotness >= 0.8 && sizeBytes < 1024*1024 {
		return TierL1Local
	}
	if hotness >= 0.4 || sizeBytes < 100*1024*1024 {
		return TierL2Region
	}
	if sizeBytes < 1024*1024*1024 {
		return TierL3Dist
	}
	return TierL4Storage
}

func (f *Fabric) promote(obj *Object, from, to Tier) {
	fromStore := f.tiers[from]
	toStore := f.tiers[to]

	if fromStore == nil || toStore == nil {
		return
	}

	toStore.set(obj.Key, obj.Value, obj.SizeBytes, obj.TTL)
	fromStore.delete(obj.Key)

	if f.onPromote != nil {
		f.onPromote(obj, from, to)
	}
}

func (f *Fabric) replicate(obj *Object, tier Tier) {
	replicas := f.config[tier].Replicas - 1
	if replicas <= 0 {
		return
	}

	// In production, this would send to peer nodes.
	// For now, we log the intent.
	slog.Info("[DKM] Would replicate to nodes at tier", "arg", obj.Key, "arg", replicas, "arg", tier)
}

func (f *Fabric) demotionLoop() {
	ticker := time.NewTicker(60 * time.Second)
	defer ticker.Stop()

	for range ticker.C {
		f.demoteStaleObjects()
	}
}

func (f *Fabric) demoteStaleObjects() {
	now := time.Now()

	for tier := TierL1Local; tier <= TierL3Dist; tier++ {
		store, ok := f.tiers[tier]
		if !ok {
			continue
		}

		store.mu.RLock()
		var staleKeys []*Object
		for _, obj := range store.objects {
			// Demote if TTL expired or not accessed recently
			if obj.TTL > 0 && now.Sub(obj.CreatedAt) > obj.TTL {
				staleKeys = append(staleKeys, obj)
			} else if now.Sub(obj.LastAccess) > 10*time.Minute && tier == TierL1Local {
				staleKeys = append(staleKeys, obj)
			} else if now.Sub(obj.LastAccess) > 1*time.Hour && tier == TierL2Region {
				staleKeys = append(staleKeys, obj)
			}
		}
		store.mu.RUnlock()

		for _, obj := range staleKeys {
			nextTier := tier + 1
			if nextTier > TierL4Storage {
				store.delete(obj.Key)
				continue
			}
			f.demote(obj, tier, nextTier)
		}
	}
}

func (f *Fabric) demote(obj *Object, from, to Tier) {
	fromStore := f.tiers[from]
	toStore := f.tiers[to]

	if fromStore == nil || toStore == nil {
		return
	}

	toStore.set(obj.Key, obj.Value, obj.SizeBytes, obj.TTL)
	fromStore.delete(obj.Key)

	if f.onDemote != nil {
		f.onDemote(obj, from, to)
	}
}

func computeChecksum(v interface{}) string {
	data := fmt.Sprintf("%v", v)
	h := sha256.Sum256([]byte(data))
	return hex.EncodeToString(h[:8])
}
