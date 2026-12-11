// Package semanticmemory implements the Semantic Memory Layer — a
// content- and association-addressable memory system over the DKM tiered fabric.
//
// Three memory systems:
//
//	Semantic Space — objects addressable by tags, categories, attributes
//	  ["project:fabric", "type:config", "env:prod"] → [obj1, obj3]
//
//	Associative Memory — "find things related to X" using term-frequency
//	  overlap scoring with no ML dependence (pure TF heuristic)
//
//	Episodic Memory — time-ordered memory of intents, outcomes, and events
//	  with temporal queries ("what happened in the last hour")
//
// All memory is stored in the underlying DKM fabric and benefits from
// automatic promotion/demotion across L1-L4 tiers.
package semanticmemory

import (
	"fmt"
	"log/slog"
	"math"
	"sort"
	"strings"
	"sync"
	"time"
)

// ── Identity ──

const (
	ComponentName = "semantic-memory"
	MemoryVersion = 1
)

// ── Memory Types ──

// MemoryType defines the kind of memory record.
type MemoryType string

const (
	TypeSemantic    MemoryType = "semantic"    // tag/attribute-addressable
	TypeAssociative MemoryType = "associative" // association-addressable
	TypeEpisodic    MemoryType = "episodic"    // time-ordered event
)

// ── Semantic Entry ──

// SemanticEntry is a unit of semantic memory.
type SemanticEntry struct {
	ID          string            `json:"id"`
	Kind        string            `json:"kind"`       // "intent", "config", "result", "cell_state", "knowledge"
	Tags        []string          `json:"tags"`       // hierarchical tags: ["project:fabric", "type:config"]
	Attributes  map[string]string `json:"attributes"` // key-value attributes
	Data        interface{}       `json:"-"`
	DataSize    int64             `json:"data_size"`
	CreatedAt   time.Time         `json:"created_at"`
	AccessedAt  time.Time         `json:"accessed_at"`
	AccessCount int64             `json:"access_count"`
	Source      string            `json:"source,omitempty"` // engine that created this
}

// ── Association ──

// Association links two semantic entries with a typed relationship.
type Association struct {
	FromID    string    `json:"from_id"`
	ToID      string    `json:"to_id"`
	Kind      string    `json:"kind"` // "depends_on", "produced_by", "similar_to", "triggered"
	Weight    float64   `json:"weight"`
	CreatedAt time.Time `json:"created_at"`
}

// ── Episodic Record ──

// EpisodicRecord is a time-ordered memory of an event.
type EpisodicRecord struct {
	ID        string                 `json:"id"`
	Timestamp time.Time              `json:"timestamp"`
	Type      string                 `json:"type"`  // "intent", "outcome", "crash", "heal", "decision"
	Actor     string                 `json:"actor"` // engine or cell that generated this
	Summary   string                 `json:"summary"`
	Detail    map[string]interface{} `json:"detail,omitempty"`
	Outcome   string                 `json:"outcome,omitempty"` // "success", "failure", "unknown"
}

// ── Semantic Memory Engine ──

// Engine is the main semantic memory engine. It maintains:
//   - tagInverted: tag → set of entry IDs (fast tag lookup)
//   - associations: fromID → []Association (graph of relations)
//   - episodic: sorted ring buffer of recent events
//   - termFreq: ID → term-frequency vector for similarity scoring
type Engine struct {
	mu           sync.RWMutex
	tagInverted  map[string]map[string]bool // tag → entryIDs
	entries      map[string]*SemanticEntry
	associations map[string][]*Association     // fromID → associations
	episodic     []*EpisodicRecord             // sorted by timestamp desc
	termFreq     map[string]map[string]float64 // entryID → {term → frequency}

	maxEpisodic int
	maxEntries  int

	// Callbacks
	onEntryStored func(entry *SemanticEntry)
	onAssociation func(from, to, kind string)
}

// StoreOptions for semantic entries.
type StoreOptions struct {
	Kind       string
	Tags       []string
	Attributes map[string]string
	Source     string
}

// New creates a semantic memory engine.
func New() *Engine {
	return &Engine{
		tagInverted:  make(map[string]map[string]bool),
		entries:      make(map[string]*SemanticEntry),
		associations: make(map[string][]*Association),
		episodic:     make([]*EpisodicRecord, 0, 1000),
		termFreq:     make(map[string]map[string]float64),
		maxEpisodic:  10000,
		maxEntries:   500000,
	}
}

// ── Semantic Memory (Tag/Attribute-Addressable) ──

// Store stores a semantic entry with tags and attributes.
func (e *Engine) Store(id, kind string, data interface{}, dataSize int64, opts *StoreOptions) *SemanticEntry {
	if opts == nil {
		opts = &StoreOptions{}
	}

	entry := &SemanticEntry{
		ID:          id,
		Kind:        kind,
		Tags:        opts.Tags,
		Attributes:  opts.Attributes,
		Data:        data,
		DataSize:    dataSize,
		CreatedAt:   time.Now(),
		AccessedAt:  time.Now(),
		AccessCount: 1,
		Source:      opts.Source,
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	// Index tags
	for _, tag := range opts.Tags {
		norm := normalizeTag(tag)
		if e.tagInverted[norm] == nil {
			e.tagInverted[norm] = make(map[string]bool)
		}
		e.tagInverted[norm][id] = true
	}

	// Build term-frequency vector from tags + attributes
	e.buildTermVector(entry)

	// Prune if needed
	if len(e.entries) >= e.maxEntries {
		e.pruneEntries()
	}

	e.entries[id] = entry

	// Fire callback
	if e.onEntryStored != nil {
		go e.onEntryStored(entry)
	}

	slog.Info("Stored semantic memory", "id", id, "kind", kind, "tags", len(opts.Tags))
	return entry
}

// GetByTag returns all entries matching ALL specified tags.
func (e *Engine) GetByTag(tags ...string) []*SemanticEntry {
	e.mu.RLock()
	defer e.mu.RUnlock()

	if len(tags) == 0 {
		return nil
	}

	// Start with the smallest tag set
	var resultSet map[string]bool
	smallestSize := math.MaxInt32

	for _, tag := range tags {
		norm := normalizeTag(tag)
		set, ok := e.tagInverted[norm]
		if !ok {
			return nil // tag not found → no results
		}
		if len(set) < smallestSize {
			resultSet = set
			smallestSize = len(set)
		}
	}

	// Intersect all tag sets
	if resultSet == nil {
		return nil
	}

	// For each other tag, intersect
	for _, tag := range tags {
		norm := normalizeTag(tag)
		set := e.tagInverted[norm]
		for id := range resultSet {
			if !set[id] {
				delete(resultSet, id)
			}
		}
	}

	var result []*SemanticEntry
	for id := range resultSet {
		if entry, ok := e.entries[id]; ok {
			result = append(result, entry)
		}
	}
	return result
}

// GetByAttribute returns entries matching an attribute key=value.
func (e *Engine) GetByAttribute(key, value string) []*SemanticEntry {
	e.mu.RLock()
	defer e.mu.RUnlock()

	var result []*SemanticEntry
	for _, entry := range e.entries {
		if v, ok := entry.Attributes[key]; ok && v == value {
			result = append(result, entry)
		}
	}
	return result
}

// GetByKind returns all entries of a given kind.
func (e *Engine) GetByKind(kind string) []*SemanticEntry {
	e.mu.RLock()
	defer e.mu.RUnlock()

	var result []*SemanticEntry
	for _, entry := range e.entries {
		if entry.Kind == kind {
			result = append(result, entry)
		}
	}
	return result
}

// Get retrieves a single entry by ID.
func (e *Engine) Get(id string) *SemanticEntry {
	e.mu.RLock()
	defer e.mu.RUnlock()
	entry, ok := e.entries[id]
	if !ok {
		return nil
	}
	entry.AccessedAt = time.Now()
	entry.AccessCount++
	return entry
}

// ── Associative Memory ──

// Associate creates a typed association between two entries.
func (e *Engine) Associate(fromID, toID, kind string, weight float64) {
	a := &Association{
		FromID:    fromID,
		ToID:      toID,
		Kind:      kind,
		Weight:    weight,
		CreatedAt: time.Now(),
	}

	e.mu.Lock()
	e.associations[fromID] = append(e.associations[fromID], a)
	e.mu.Unlock()

	if e.onAssociation != nil {
		e.onAssociation(fromID, toID, kind)
	}
}

// GetAssociations returns all associations from an entry.
func (e *Engine) GetAssociations(fromID string) []*Association {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.associations[fromID]
}

// FindRelated returns entries related to the given entry ID using
// associative links + semantic similarity scoring.
func (e *Engine) FindRelated(id string, maxResults int) []*SemanticEntry {
	e.mu.RLock()
	_, ok := e.entries[id]
	if !ok {
		e.mu.RUnlock()
		return nil
	}
	entryVec := e.termFreq[id]
	e.mu.RUnlock()

	if len(entryVec) == 0 {
		// Fall back to direct associations
		assocs := e.GetAssociations(id)
		var related []*SemanticEntry
		for _, a := range assocs {
			if r := e.Get(a.ToID); r != nil {
				related = append(related, r)
			}
		}
		return related
	}

	// Score all entries by cosine similarity of their term-frequency vectors
	type scored struct {
		entry *SemanticEntry
		score float64
	}

	e.mu.RLock()
	var candidates []scored
	for tid, tvec := range e.termFreq {
		if tid == id {
			continue
		}
		sim := cosineSimilarity(entryVec, tvec)
		if sim > 0.05 { // similarity threshold
			if entry, ok := e.entries[tid]; ok {
				candidates = append(candidates, scored{entry, sim})
			}
		}
	}
	e.mu.RUnlock()

	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].score > candidates[j].score
	})

	if maxResults <= 0 || maxResults > len(candidates) {
		maxResults = len(candidates)
	}

	result := make([]*SemanticEntry, 0, maxResults)
	for i := 0; i < maxResults; i++ {
		result = append(result, candidates[i].entry)
	}
	return result
}

// ── Episodic Memory ──

// RecordEpisodic records a time-ordered event in episodic memory.
func (e *Engine) RecordEpisodic(typ, actor, summary string, detail map[string]interface{}, outcome string) *EpisodicRecord {
	id := fmt.Sprintf("ep-%x", time.Now().UnixNano())
	rec := &EpisodicRecord{
		ID:        id,
		Timestamp: time.Now(),
		Type:      typ,
		Actor:     actor,
		Summary:   summary,
		Detail:    detail,
		Outcome:   outcome,
	}

	e.mu.Lock()
	e.episodic = append(e.episodic, rec)
	if len(e.episodic) > e.maxEpisodic {
		// Remove oldest
		e.episodic = e.episodic[len(e.episodic)-e.maxEpisodic:]
	}
	e.mu.Unlock()

	return rec
}

// RecentEpisodic returns recent episodic records, newest first.
func (e *Engine) RecentEpisodic(limit int, filterType string) []*EpisodicRecord {
	e.mu.RLock()
	defer e.mu.RUnlock()

	var result []*EpisodicRecord
	for i := len(e.episodic) - 1; i >= 0 && len(result) < limit; i-- {
		rec := e.episodic[i]
		if filterType == "" || rec.Type == filterType {
			result = append(result, rec)
		}
	}
	return result
}

// QueryEpisodic queries episodic memory within a time range.
func (e *Engine) QueryEpisodic(from, to time.Time, filterType string) []*EpisodicRecord {
	e.mu.RLock()
	defer e.mu.RUnlock()

	var result []*EpisodicRecord
	for _, rec := range e.episodic {
		if (rec.Timestamp.Equal(from) || rec.Timestamp.After(from)) &&
			(rec.Timestamp.Equal(to) || rec.Timestamp.Before(to)) {
			if filterType == "" || rec.Type == filterType {
				result = append(result, rec)
			}
		}
	}

	// Sort by timestamp descending
	sort.Slice(result, func(i, j int) bool {
		return result[i].Timestamp.After(result[j].Timestamp)
	})
	return result
}

// ── Callbacks ──

// OnStore registers a callback for new semantic entries.
func (e *Engine) OnStore(fn func(entry *SemanticEntry)) {
	e.onEntryStored = fn
}

// OnAssociate registers a callback for new associations.
func (e *Engine) OnAssociate(fn func(from, to, kind string)) {
	e.onAssociation = fn
}

// ── Memory Pressure / Pruning ──

// Prune removes the least-accessed entries to free capacity.
func (e *Engine) Prune(keepRatio float64) int {
	e.mu.Lock()
	defer e.mu.Unlock()

	target := int(float64(e.maxEntries) * keepRatio)
	if len(e.entries) <= target {
		return 0
	}

	// Collect entries sorted by access count + recency
	type scored struct {
		id    string
		score float64
	}
	scoredEntries := make([]scored, 0, len(e.entries))
	now := time.Now()

	for id, entry := range e.entries {
		ageHours := now.Sub(entry.CreatedAt).Hours()
		recencyBoost := 1.0
		if ageHours < 1 {
			recencyBoost = 2.0
		} else if ageHours < 24 {
			recencyBoost = 1.5
		}
		score := float64(entry.AccessCount+1) * recencyBoost
		scoredEntries = append(scoredEntries, scored{id, score})
	}

	sort.Slice(scoredEntries, func(i, j int) bool {
		return scoredEntries[i].score < scoredEntries[j].score
	})

	pruneCount := len(e.entries) - target
	for i := 0; i < pruneCount && i < len(scoredEntries); i++ {
		id := scoredEntries[i].id
		delete(e.entries, id)
		delete(e.termFreq, id)
		// Remove from tag inverted index
		for _, tagSet := range e.tagInverted {
			delete(tagSet, id)
		}
		// Remove associations
		delete(e.associations, id)
		// Also clean reverse associations
		for fromID, assocs := range e.associations {
			var kept []*Association
			for _, a := range assocs {
				if a.ToID != id {
					kept = append(kept, a)
				}
			}
			e.associations[fromID] = kept
		}
	}

	slog.Info("Pruned semantic memory", "pruned", pruneCount, "remaining", len(e.entries))
	return pruneCount
}

// pruneEntries removes oldest/lowest-value entries when at capacity.
func (e *Engine) pruneEntries() {
	e.Prune(0.8)
}

// MemoryPressure returns a pressure score 0.0-1.0 based on current usage.
func (e *Engine) MemoryPressure() float64 {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return float64(len(e.entries)) / float64(e.maxEntries)
}

// ─── Association Graph Queries ──

// WalkAssociations traverses the association graph from a starting entry,
// following edges of a given kind up to depth steps.
func (e *Engine) WalkAssociations(fromID, edgeKind string, depth int) []*SemanticEntry {
	visited := make(map[string]bool)
	var result []*SemanticEntry
	e.walkAssoc(fromID, edgeKind, depth, visited, &result)
	return result
}

func (e *Engine) walkAssoc(currentID, edgeKind string, depth int, visited map[string]bool, result *[]*SemanticEntry) {
	if depth <= 0 || visited[currentID] {
		return
	}
	visited[currentID] = true

	if entry := e.Get(currentID); entry != nil {
		*result = append(*result, entry)
	}

	for _, a := range e.GetAssociations(currentID) {
		if edgeKind == "" || a.Kind == edgeKind {
			e.walkAssoc(a.ToID, edgeKind, depth-1, visited, result)
		}
	}
}

// ── Internal ──

// buildTermVector creates a term-frequency vector from tags and attributes.
func (e *Engine) buildTermVector(entry *SemanticEntry) {
	vec := make(map[string]float64)

	// Tag terms (each tag is a term)
	for _, tag := range entry.Tags {
		parts := strings.Split(tag, ":")
		for _, p := range parts {
			vec[strings.ToLower(p)]++
		}
	}

	// Attribute values as terms
	for k, v := range entry.Attributes {
		vec[strings.ToLower(k)]++
		vec[strings.ToLower(v)]++
	}

	// Normalize to unit vector
	magnitude := 0.0
	for _, freq := range vec {
		magnitude += freq * freq
	}
	magnitude = math.Sqrt(magnitude)
	if magnitude > 0 {
		for term := range vec {
			vec[term] /= magnitude
		}
	}

	e.termFreq[entry.ID] = vec
}

// cosineSimilarity computes cosine similarity between two term-frequency vectors.
func cosineSimilarity(a, b map[string]float64) float64 {
	dot := 0.0
	magA := 0.0
	magB := 0.0

	for term, freqA := range a {
		magA += freqA * freqA
		if freqB, ok := b[term]; ok {
			dot += freqA * freqB
		}
	}
	for _, freqB := range b {
		magB += freqB * freqB
	}

	if magA == 0 || magB == 0 {
		return 0
	}
	return dot / (math.Sqrt(magA) * math.Sqrt(magB))
}

// GetAll returns all stored entries. Use sparingly — O(n).
func (e *Engine) GetAll() []*SemanticEntry {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make([]*SemanticEntry, 0, len(e.entries))
	for _, entry := range e.entries {
		out = append(out, entry)
	}
	return out
}

// Delete removes a single entry by ID, including its tag indices, associations,
// and term-frequency vector. Returns false if not found.
func (e *Engine) Delete(id string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()

	entry, ok := e.entries[id]
	if !ok {
		return false
	}

	// Remove from tag inverted index
	for _, tag := range entry.Tags {
		norm := normalizeTag(tag)
		if set, ok := e.tagInverted[norm]; ok {
			delete(set, id)
			if len(set) == 0 {
				delete(e.tagInverted, norm)
			}
		}
	}

	// Remove term-frequency vector
	delete(e.termFreq, id)

	// Remove entry
	delete(e.entries, id)

	// Remove outgoing associations
	delete(e.associations, id)

	// Remove incoming associations from other entries
	for fromID, assocs := range e.associations {
		var kept []*Association
		for _, a := range assocs {
			if a.ToID != id {
				kept = append(kept, a)
			}
		}
		e.associations[fromID] = kept
	}

	return true
}

// Stats returns summary statistics about the memory engine.
func (e *Engine) Stats() map[string]interface{} {
	e.mu.RLock()
	defer e.mu.RUnlock()

	entryCount := len(e.entries)
	assocCount := 0
	for _, assocs := range e.associations {
		assocCount += len(assocs)
	}

	return map[string]interface{}{
		"total_stores":       entryCount,
		"total_associations": assocCount,
		"total_episodic":     len(e.episodic),
		"memory_pressure":    float64(entryCount) / float64(e.maxEntries),
		"max_entries":        e.maxEntries,
	}
}

// GC is a convenience wrapper for Prune(0.8). It removes ~20%% of least-accessed
// entries when memory pressure is above 80%%.
func (e *Engine) GC() int {
	return e.Prune(0.8)
}

func normalizeTag(tag string) string {
	return strings.ToLower(strings.TrimSpace(tag))
}

// ── Helpers ──
