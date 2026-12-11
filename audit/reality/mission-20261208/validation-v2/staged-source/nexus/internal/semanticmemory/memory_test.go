package semanticmemory

import (
	"testing"
	"time"
)

func TestNew(t *testing.T) {
	e := New()
	if e == nil {
		t.Fatal("expected non-nil")
	}
	stats := e.Stats()
	if stats["total_stores"].(int) != 0 {
		t.Fatalf("expected zero stores, got %d", stats["total_stores"])
	}
}

func TestStoreGet(t *testing.T) {
	e := New()
	opts := &StoreOptions{Kind: "test", Tags: []string{"demo"}}
	entry := e.Store("key-1", "test-kind", "value-1", 7, opts)
	if entry == nil {
		t.Fatal("expected non-nil entry")
	}
	if entry.ID != "key-1" {
		t.Fatalf("ID = %q", entry.ID)
	}

	got := e.Get("key-1")
	if got == nil {
		t.Fatal("expected to get entry")
	}
	if got.Data != "value-1" {
		t.Fatalf("Data = %v", got.Data)
	}
}

func TestStore_NilOptions(t *testing.T) {
	e := New()
	entry := e.Store("key-nil", "kind", "data", 5, nil)
	if entry == nil {
		t.Fatal("expected non-nil entry with nil options")
	}
	if entry.Data != "data" {
		t.Fatalf("Data = %v", entry.Data)
	}
}

func TestGet_NotFound(t *testing.T) {
	e := New()
	got := e.Get("nonexistent")
	if got != nil {
		t.Fatal("expected nil for nonexistent key")
	}
}

func TestDelete(t *testing.T) {
	e := New()
	e.Store("del-key", "kind", "data", 5, nil)
	deleted := e.Delete("del-key")
	if !deleted {
		t.Fatal("expected true for deleted key")
	}
	if e.Get("del-key") != nil {
		t.Fatal("key should be gone after delete")
	}
	// Delete nonexistent
	if e.Delete("nonexistent") {
		t.Fatal("expected false for nonexistent key")
	}
}

func TestMemoryPressure(t *testing.T) {
	e := New()
	for i := 0; i < 100; i++ {
		e.Store(string(rune('a'+i%26))+string(rune('0'+i/10)), "kind", "data", 5, nil)
	}
	pressure := e.MemoryPressure()
	if pressure <= 0 {
		t.Fatal("memory pressure must be > 0 after storing entries")
	}
	if pressure > 1.0 {
		t.Fatal("memory pressure must be <= 1.0")
	}
}

func TestStore_WithTags(t *testing.T) {
	e := New()
	opts := &StoreOptions{Kind: "tagged", Tags: []string{"tag1", "tag2", "tag3"}}
	entry := e.Store("tag-key", "kind", "data", 5, opts)
	if entry == nil {
		t.Fatal("expected non-nil")
	}
	if len(entry.Tags) != 3 {
		t.Fatalf("expected 3 tags, got %d", len(entry.Tags))
	}
}

func TestStore_EmptyKey(t *testing.T) {
	e := New()
	entry := e.Store("", "kind", "data", 5, nil)
	if entry == nil {
		t.Fatal("expected non-nil even with empty key")
	}
}

func TestStore_EmptyData(t *testing.T) {
	e := New()
	entry := e.Store("empty-data", "kind", "", 5, nil)
	if entry == nil {
		t.Fatal("expected non-nil")
	}
	if entry.Data != "" {
		t.Fatalf("Data should be empty string")
	}
}

func TestGetAll_Empty(t *testing.T) {
	e := New()
	all := e.GetAll()
	if len(all) != 0 {
		t.Fatalf("expected 0 entries, got %d", len(all))
	}
}

func TestGetAll_WithEntries(t *testing.T) {
	e := New()
	e.Store("a", "kind", "data1", 5, nil)
	e.Store("b", "kind", "data2", 5, nil)
	e.Store("c", "kind", "data3", 5, nil)
	all := e.GetAll()
	if len(all) != 3 {
		t.Fatalf("expected 3 entries, got %d", len(all))
	}
}

func TestGetAll_AfterDelete(t *testing.T) {
	e := New()
	e.Store("a", "kind", "data1", 5, nil)
	e.Store("b", "kind", "data2", 5, nil)
	e.Delete("a")
	all := e.GetAll()
	if len(all) != 1 {
		t.Fatalf("expected 1 entry after delete, got %d", len(all))
	}
}

func TestStats(t *testing.T) {
	e := New()
	stats := e.Stats()
	if stats == nil {
		t.Fatal("expected non-nil stats")
	}
	if stats["total_stores"].(int) != 0 {
		t.Fatalf("expected 0 stores, got %d", stats["total_stores"])
	}
	// Store something and check
	e.Store("stats-key", "kind", "data", 5, nil)
	stats = e.Stats()
	if stats["total_stores"].(int) != 1 {
		t.Fatalf("expected 1 store, got %d", stats["total_stores"])
	}
}

func TestStats_AfterDelete(t *testing.T) {
	e := New()
	e.Store("s1", "kind", "a", 5, nil)
	e.Store("s2", "kind", "b", 5, nil)
	e.Delete("s1")
	stats := e.Stats()
	if stats["total_stores"].(int) != 1 {
		t.Fatalf("expected 1 store after delete, got %d", stats["total_stores"])
	}
}

func TestGC(t *testing.T) {
	e := New()
	e.Store("gc-key", "kind", "data", 5, nil)
	pruned := e.GC()
	// GC should not prune recently accessed entries
	_ = pruned
	// Entry should still be accessible
	if e.Get("gc-key") == nil {
		t.Fatal("entry should still exist after GC")
	}
}

func TestGC_AfterExpiry(t *testing.T) {
	e := New()
	// Run GC on empty engine
	pruned := e.GC()
	if pruned != 0 {
		t.Fatalf("expected 0 pruned from empty, got %d", pruned)
	}
}

func TestAssociate(t *testing.T) {
	e := New()
	e.Store("from", "kind", "data", 5, nil)
	e.Store("to", "kind", "data2", 5, nil)
	e.Associate("from", "to", "related", 0.8)
	assocs := e.GetAssociations("from")
	if len(assocs) == 0 {
		t.Fatal("expected at least 1 association")
	}
	if assocs[0].ToID != "to" {
		t.Fatalf("ToID = %q, want to", assocs[0].ToID)
	}
}

func TestAssociate_WithCallback(t *testing.T) {
	called := false
	e := New()
	e.OnAssociate(func(from, to, kind string) {
		called = true
	})
	e.Store("a", "kind", "data", 5, nil)
	e.Store("b", "kind", "data2", 5, nil)
	e.Associate("a", "b", "link", 0.5)
	if !called {
		t.Fatal("expected association callback to fire")
	}
}

func TestGetAssociations_NotFound(t *testing.T) {
	e := New()
	assocs := e.GetAssociations("nonexistent")
	if len(assocs) != 0 {
		t.Fatal("expected 0 associations for nonexistent key")
	}
}

func TestFindRelated_NotFound(t *testing.T) {
	e := New()
	related := e.FindRelated("nonexistent", 10)
	if len(related) != 0 {
		t.Fatal("expected 0 related entries for nonexistent key")
	}
}

func TestFindRelated_ByAssociation(t *testing.T) {
	e := New()
	e.Store("main", "kind", "central", 5, nil)
	e.Store("rel1", "kind", "related1", 5, nil)
	e.Store("rel2", "kind", "related2", 5, nil)
	e.Associate("main", "rel1", "link", 0.9)
	e.Associate("main", "rel2", "link", 0.8)
	related := e.FindRelated("main", 5)
	if len(related) == 0 {
		t.Fatal("expected related entries via associations")
	}
}

func TestGC_Concurrent(t *testing.T) {
	e := New()
	done := make(chan bool, 2)
	go func() {
		for i := 0; i < 50; i++ {
			e.Store(string(rune('a'+i%26)), "kind", "data", 5, nil)
		}
		done <- true
	}()
	go func() {
		for i := 0; i < 10; i++ {
			e.GC()
		}
		done <- true
	}()
	for i := 0; i < 2; i++ {
		<-done
	}
}

func TestStore_Concurrency(t *testing.T) {
	e := New()
	done := make(chan bool, 3)
	for i := 0; i < 3; i++ {
		go func(id int) {
			for j := 0; j < 20; j++ {
				key := string(rune('a'+id)) + string(rune('0'+j))
				e.Store(key, "kind", "data", 5, nil)
				e.Get(key)
			}
			done <- true
		}(i)
	}
	for i := 0; i < 3; i++ {
		<-done
	}
	stats := e.Stats()
	if stats["total_stores"].(int) < 10 {
		t.Fatalf("expected >=10 stores under concurrency, got %d", stats["total_stores"])
	}
}

func TestStore_Priority(t *testing.T) {
	e := New()
	high := e.Store("high", "test-kind", "important", 9, nil)
	low := e.Store("low", "test-kind", "trivial", 1, nil)
	if high == nil || low == nil {
		t.Fatal("entries should be stored regardless of size/priority")
	}
}

func TestMemoryAfterDeletes(t *testing.T) {
	e := New()
	for i := 0; i < 50; i++ {
		e.Store(string(rune('x'+i%26))+string(rune('0'+i/26)), "kind", "data", 5, nil)
	}
	for i := 0; i < 25; i++ {
		e.Delete(string(rune('x'+i%26)) + string(rune('0'+i/26)))
	}
	_ = e.MemoryPressure()
}

func TestNoPanicEmptyStore(t *testing.T) {
	e := New()
	e.GC()
	e.Delete("nothing")
	_ = e.FindRelated("nothing", 10)
	_ = e.MemoryPressure()
	_ = e.Stats()
	_ = e.GetAll()
}

func TestDuplicateStore(t *testing.T) {
	e := New()
	e.Store("dup", "kind", "original", 5, nil)
	e.Store("dup", "kind", "overwritten", 5, nil)
	got := e.Get("dup")
	if got == nil {
		t.Fatal("expected non-nil after overwrite")
	}
	_ = got
}

func TestTimeSinceCreation(t *testing.T) {
	e := New()
	e.Store("time-key", "kind", "data", 5, nil)
	time.Sleep(time.Millisecond)
	got := e.Get("time-key")
	if got == nil {
		t.Fatal("expected to find entry")
	}
	if got.CreatedAt.IsZero() {
		t.Fatal("CreatedAt should not be zero")
	}
}

func TestStore_WithAttributes(t *testing.T) {
	e := New()
	opts := &StoreOptions{
		Kind: "config",
		Attributes: map[string]string{
			"region": "us-east",
			"env":    "prod",
		},
	}
	entry := e.Store("attr-key", "config", "value", 5, opts)
	if entry == nil {
		t.Fatal("expected non-nil entry with attributes")
	}
}

func TestGetByTag_Intersection(t *testing.T) {
	e := New()
	e.Store("a", "kind", "d1", 5, &StoreOptions{Tags: []string{"color:red", "size:large"}})
	e.Store("b", "kind", "d2", 5, &StoreOptions{Tags: []string{"color:red", "size:small"}})
	e.Store("c", "kind", "d3", 5, &StoreOptions{Tags: []string{"color:blue", "size:large"}})
	// Match both tags
	result := e.GetByTag("color:red", "size:large")
	if len(result) != 1 {
		t.Fatalf("expected 1 entry matching both tags, got %d", len(result))
	}
}

func TestGetByTag_NotFound(t *testing.T) {
	e := New()
	result := e.GetByTag("nonexistent")
	if len(result) != 0 {
		t.Fatal("expected 0 results for nonexistent tag")
	}
}

func TestGetByAttribute(t *testing.T) {
	e := New()
	e.Store("a1", "kind", "v", 5, &StoreOptions{Attributes: map[string]string{"region": "us"}})
	e.Store("a2", "kind", "v", 5, &StoreOptions{Attributes: map[string]string{"region": "eu"}})
	result := e.GetByAttribute("region", "us")
	if len(result) != 1 {
		t.Fatalf("expected 1, got %d", len(result))
	}
}

func TestGetByKind(t *testing.T) {
	e := New()
	e.Store("k1", "intent", "i1", 5, nil)
	e.Store("k2", "config", "c1", 5, nil)
	e.Store("k3", "intent", "i2", 5, nil)
	intents := e.GetByKind("intent")
	if len(intents) != 2 {
		t.Fatalf("expected 2 intents, got %d", len(intents))
	}
}

func TestRecordEpisodic(t *testing.T) {
	e := New()
	rec := e.RecordEpisodic("intent", "executor", "Completed training", nil, "success")
	if rec == nil {
		t.Fatal("expected non-nil episodic record")
	}
	if rec.Outcome != "success" {
		t.Fatalf("expected success, got %s", rec.Outcome)
	}
}

func TestRecentEpisodic(t *testing.T) {
	e := New()
	e.RecordEpisodic("test", "actor", "first", nil, "success")
	e.RecordEpisodic("test", "actor", "second", nil, "failure")
	recent := e.RecentEpisodic(1, "")
	if len(recent) != 1 {
		t.Fatalf("expected 1 recent, got %d", len(recent))
	}
	if recent[0].Summary != "second" {
		t.Fatalf("expected most recent = 'second', got %s", recent[0].Summary)
	}
}

func TestQueryEpisodic(t *testing.T) {
	e := New()
	e.RecordEpisodic("event", "cell-1", "happened", nil, "")
	from := time.Now().Add(-time.Hour)
	to := time.Now().Add(time.Hour)
	results := e.QueryEpisodic(from, to, "")
	if len(results) == 0 {
		t.Fatal("expected at least 1 event in time range")
	}
}

func TestWalkAssociations(t *testing.T) {
	e := New()
	e.Store("root", "kind", "root", 5, nil)
	e.Store("child1", "kind", "c1", 5, nil)
	e.Store("child2", "kind", "c2", 5, nil)
	e.Associate("root", "child1", "depends_on", 1.0)
	e.Associate("root", "child2", "depends_on", 0.5)
	results := e.WalkAssociations("root", "depends_on", 2)
	if len(results) < 2 {
		t.Fatalf("expected >=2 related, got %d", len(results))
	}
}

func TestOnStoreCallback(t *testing.T) {
	e := New()
	called := make(chan struct{}, 1)
	e.OnStore(func(entry *SemanticEntry) {
		called <- struct{}{}
	})
	e.Store("cb", "kind", "data", 5, nil)
	select {
	case <-called:
		// ok
	case <-time.After(time.Second):
		t.Fatal("expected OnStore callback to fire within 1s")
	}
}

func TestPrune(t *testing.T) {
	e := New()
	// Fill to trigger pruning
	for i := 0; i < 100; i++ {
		e.Store(string(rune('z'+i%26))+string(rune('0'+i/26)), "kind", "data", 5, nil)
	}
	pruned := e.Prune(0.5)
	if pruned < 0 {
		t.Fatal("prune count should be >= 0")
	}
	_ = pruned
}

func TestCosineSimilarity(t *testing.T) {
	a := map[string]float64{"term1": 0.6, "term2": 0.8}
	b := map[string]float64{"term1": 0.6, "term2": 0.8}
	sim := cosineSimilarity(a, b)
	if sim < 0.99 {
		t.Fatalf("expected ~1.0 similarity for identical vectors, got %f", sim)
	}
}

func TestCosineSimilarity_Orthogonal(t *testing.T) {
	a := map[string]float64{"term1": 1.0}
	b := map[string]float64{"term2": 1.0}
	sim := cosineSimilarity(a, b)
	if sim != 0 {
		t.Fatalf("expected 0 for orthogonal vectors, got %f", sim)
	}
}

func TestCosineSimilarity_Empty(t *testing.T) {
	sim := cosineSimilarity(nil, nil)
	if sim != 0 {
		t.Fatalf("expected 0 for nil vectors, got %f", sim)
	}
}

func TestNormalizeTag(t *testing.T) {
	got := normalizeTag("  Project:Fabric  ")
	if got != "project:fabric" {
		t.Fatalf("expected 'project:fabric', got %q", got)
	}
}
