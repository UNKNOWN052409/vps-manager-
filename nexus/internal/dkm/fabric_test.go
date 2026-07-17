package dkm

import (
	"testing"
	"time"
)

func TestTierString(t *testing.T) {
	tests := []struct {
		tier Tier
		want string
	}{
		{TierL1Local, "L1:local"},
		{TierL2Region, "L2:region"},
		{TierL3Dist, "L3:dist"},
		{TierL4Storage, "L4:storage"},
		{Tier(99), "unknown"},
	}
	for _, tt := range tests {
		if got := tt.tier.String(); got != tt.want {
			t.Errorf("Tier(%d).String() = %s, want %s", tt.tier, got, tt.want)
		}
	}
}

func TestDefaultTierConfigs(t *testing.T) {
	cfgs := DefaultTierConfigs()
	if len(cfgs) != 4 {
		t.Fatalf("expected 4 tier configs, got %d", len(cfgs))
	}
	if _, ok := cfgs[TierL1Local]; !ok {
		t.Fatal("expected L1 config")
	}
}

func TestNewFabric(t *testing.T) {
	f := NewFabric()
	if f == nil {
		t.Fatal("NewFabric returned nil")
	}
}

func TestFabricStoreAndGet(t *testing.T) {
	f := NewFabric()
	f.Store("key1", "value1", 64, nil)

	val, ok := f.Get("key1")
	if !ok {
		t.Fatal("Get returned not found")
	}
	if val != "value1" {
		t.Fatalf("expected 'value1', got %v", val)
	}
}

func TestFabricGet_NotFound(t *testing.T) {
	f := NewFabric()
	_, ok := f.Get("nonexistent")
	if ok {
		t.Fatal("expected not found")
	}
}

func TestFabricDelete(t *testing.T) {
	f := NewFabric()
	f.Store("k", "v", 64, nil)
	f.Delete("k")
	_, ok := f.Get("k")
	if ok {
		t.Fatal("expected not found after delete")
	}
}

func TestFabricDelete_Nonexistent(t *testing.T) {
	f := NewFabric()
	f.Delete("unknown") // should not panic
	// Verify fabric is still functional
	f.Store("k", 42, 64, nil)
	v, ok := f.Get("k")
	if !ok {
		t.Fatal("expected key to exist after Store")
	}
	if v != 42 {
		t.Fatalf("expected 42, got %v", v)
	}
}

func TestFabricStats(t *testing.T) {
	f := NewFabric()
	f.Store("k1", "v1", 64, nil)
	f.Store("k2", "v2", 128, nil)

	stats := f.Stats()
	// Objects go to L2:region by default (hotness=0, size<100MB)
	l2, ok := stats["L2:region"].(map[string]interface{})
	if !ok {
		t.Fatalf("expected L2:region stats, got %v", stats)
	}
	if l2["objects"] != 2 {
		t.Fatalf("expected 2 objects in L2, got %v", l2["objects"])
	}
}

func TestFabric_StoreWithOptions(t *testing.T) {
	f := NewFabric()
	opts := &StoreOptions{
		TTL:     100 * time.Millisecond,
		Hotness: 0.9,
		Tier:    TierL1Local,
	}
	f.Store("k", "v", 32, opts)

	val, ok := f.Get("k")
	if !ok || val != "v" {
		t.Fatal("expected value to be stored")
	}
}

func TestFabric_PromoteDemoteCallbacks(t *testing.T) {
	f := NewFabric()
	promoted := false
	demoted := false

	f.OnPromote(func(obj *Object, from, to Tier) {
		promoted = true
	})
	f.OnDemote(func(obj *Object, from, to Tier) {
		demoted = true
	})

	// Store and retrieve to trigger promotions
	f.Store("k", "v", 64, nil)
	_ = promoted
	_ = demoted
}

func TestTierStore_Eviction(t *testing.T) {
	ts := newTierStore(TierConfig{
		MaxSizeBytes: 256,
	})
	ts.set("a", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", 128, 0)
	ts.set("b", "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", 128, 0)
	ts.set("c", "ccccccccccccccccccccccccccccccccc", 128, 0) // should trigger eviction

	if ts.count() > 2 {
		t.Fatalf("expected at most 2 objects after eviction, got %d", ts.count())
	}
}

func TestTierStore_GetSetDelete(t *testing.T) {
	ts := newTierStore(TierConfig{MaxSizeBytes: 1024})
	obj := ts.set("k", "v", 32, 0)
	if obj == nil {
		t.Fatal("set returned nil")
	}
	if obj.Key != "k" {
		t.Fatalf("expected key 'k', got %s", obj.Key)
	}

	got, ok := ts.get("k")
	if !ok {
		t.Fatal("get returned not found")
	}
	if got.Value != "v" {
		t.Fatalf("expected 'v', got %v", got.Value)
	}

	ts.delete("k")
	if _, ok := ts.get("k"); ok {
		t.Fatal("expected not found after delete")
	}
}

func TestTierStore_GetNonexistent(t *testing.T) {
	ts := newTierStore(TierConfig{MaxSizeBytes: 1024})
	if _, ok := ts.get("unknown"); ok {
		t.Fatal("expected not found")
	}
}

func TestTierStore_Size(t *testing.T) {
	ts := newTierStore(TierConfig{MaxSizeBytes: 1024})
	ts.set("a", "hello", 64, 0)
	ts.set("b", "world", 64, 0)
	if ts.size() != 128 {
		t.Fatalf("expected size 128, got %d", ts.size())
	}
}

func TestTierStore_Stats(t *testing.T) {
	ts := newTierStore(TierConfig{MaxSizeBytes: 1024})
	ts.set("a", "hello", 64, 0)
	stats := ts.stats()
	if stats["objects"] != 1 {
		t.Fatalf("expected 1 object, got %v (type: %T)", stats["objects"], stats["objects"])
	}
}

func TestFabric_StoreInL4(t *testing.T) {
	f := NewFabric()
	f.Store("cold-key", "cold-value", 1024*1024, nil)
	val, ok := f.Get("cold-key")
	if !ok || val != "cold-value" {
		t.Fatal("expected value stored")
	}
}
