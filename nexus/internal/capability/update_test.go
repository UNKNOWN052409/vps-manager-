package capability

import (
	"sync"
	"testing"
)

func TestGraph_UpdateNode_ReplacesOldCaps(t *testing.T) {
	g := NewGraph()

	cs1 := NewCapabilitySet("node-1")
	cs1.Set(CapCPUCores, TypeCompute, 4, "cores", "declared")
	cs1.Set(CapRAMGB, TypeMemory, 8, "GB", "declared")
	g.RegisterNode(cs1)

	// Update with new values
	cs2 := NewCapabilitySet("node-1")
	cs2.Set(CapCPUCores, TypeCompute, 16, "cores", "declared")
	cs2.Set(CapRAMGB, TypeMemory, 64, "GB", "declared")
	cs2.Set(CapGPUCount, TypeCompute, 2, "count", "declared")
	ver := g.UpdateNode(cs2)

	if ver < 2 {
		t.Fatalf("expected version >= 2, got %d", ver)
	}

	// GetNode should return only the new caps, not the old ones
	got := g.GetNode("node-1")
	if got == nil {
		t.Fatal("GetNode returned nil")
	}

	c, ok := got.Get(CapCPUCores)
	if !ok {
		t.Fatalf("missing %s after update", CapCPUCores)
	}
	if c.Value != 16 {
		t.Fatalf("%s = %v, want 16", CapCPUCores, c.Value)
	}

	// GPU count should now exist (wasn't in first registration)
	if _, ok := got.Get(CapGPUCount); !ok {
		t.Fatalf("missing %s after update", CapGPUCount)
	}
}

func TestGraph_UpdateNode_Upsert(t *testing.T) {
	g := NewGraph()

	// Update before Register should still work (upsert)
	cs := NewCapabilitySet("node-new")
	cs.Set(CapDiskGB, TypeStorage, 500, "GB", "declared")
	ver := g.UpdateNode(cs)

	if ver != 1 {
		t.Fatalf("expected version 1 for new node, got %d", ver)
	}

	got := g.GetNode("node-new")
	if got == nil {
		t.Fatal("GetNode returned nil for upserted node")
	}
}

func TestGraph_UpdateNode_VersionBumps(t *testing.T) {
	g := NewGraph()
	cs := NewCapabilitySet("node-v")
	cs.Set(CapCPUGHz, TypeCompute, 2.5, "GHz", "declared")

	g.RegisterNode(cs)
	v2 := g.UpdateNode(cs)
	v3 := g.UpdateNode(cs)

	if v2 >= v3 {
		t.Fatalf("expected versions to increase: v2=%d, v3=%d", v2, v3)
	}
}

func TestGraph_UpdateNode_Concurrent(t *testing.T) {
	g := NewGraph()

	cs := NewCapabilitySet("node-concurrent")
	cs.Set(CapRAMGB, TypeMemory, 8, "GB", "declared")
	g.RegisterNode(cs)

	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			cs := NewCapabilitySet("node-concurrent")
			cs.Set(CapRAMGB, TypeMemory, float64(8+idx), "GB", "declared")
			g.UpdateNode(cs)
		}(i)
	}
	wg.Wait()

	// Should not panic, final state should be consistent
	got := g.GetNode("node-concurrent")
	if got == nil {
		t.Fatal("GetNode returned nil after concurrent updates")
	}
	c, ok := got.Get(CapRAMGB)
	if !ok {
		t.Fatal("missing RAMGB after concurrent updates")
	}
	// Any value from 8-17 is valid
	if c.Value < 8 || c.Value > 17 {
		t.Fatalf("RAMGB = %v, expected in range [8, 17]", c.Value)
	}
}
