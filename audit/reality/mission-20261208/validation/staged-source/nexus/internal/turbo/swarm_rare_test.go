package turbo

import (
	"container/heap"
	"testing"
)

// ── BuildNodeChunkMap tests ──

func TestBuildNodeChunkMap_Empty(t *testing.T) {
	ncm := BuildNodeChunkMap(nil, nil)
	if len(ncm) != 0 {
		t.Fatalf("expected empty map, got %d entries", len(ncm))
	}
}

func TestBuildNodeChunkMap_SingleChunk(t *testing.T) {
	chunks := []SwarmChunk{
		{Index: 0, NodeIDs: []string{"n1", "n2"}},
	}
	cands := []candidate{
		swarmNode("n1", 100),
		swarmNode("n2", 100),
	}
	ncm := BuildNodeChunkMap(chunks, cands)
	if len(ncm) != 2 {
		t.Fatalf("expected 2 nodes, got %d", len(ncm))
	}
	if !ncm["n1"][0] {
		t.Fatal("expected n1 to have chunk 0")
	}
	if !ncm["n2"][0] {
		t.Fatal("expected n2 to have chunk 0")
	}
}

func TestBuildNodeChunkMap_CandidatesAddAllChunks(t *testing.T) {
	chunks := []SwarmChunk{
		{Index: 0, NodeIDs: []string{"n1"}},
		{Index: 1, NodeIDs: []string{"n1"}},
	}
	cands := []candidate{
		swarmNode("n2", 200),
	}
	ncm := BuildNodeChunkMap(chunks, cands)
	if !ncm["n2"][0] || !ncm["n2"][1] {
		t.Fatal("expected n2 to have all chunks via candidate addition")
	}
}

// ── RarestFirstOrder tests ──

func TestRarestFirstOrder_EmptyChunks(t *testing.T) {
	order := RarestFirstOrder(nil, nil)
	if order != nil {
		t.Fatal("expected nil for empty chunks")
	}
}

func TestRarestFirstOrder_NoNodes(t *testing.T) {
	chunks := []SwarmChunk{
		{Index: 0, NodeIDs: []string{}},
		{Index: 1, NodeIDs: []string{}},
	}
	order := RarestFirstOrder(chunks, nil)
	if len(order) != 2 {
		t.Fatalf("expected 2 chunks, got %d", len(order))
	}
	if order[0] != 0 || order[1] != 1 {
		t.Fatalf("expected sequential order [0,1], got %v", order)
	}
}

func TestRarestFirstOrder_RarestFirst(t *testing.T) {
	ncm := nodeChunkMap{
		"n1": {0: true, 1: true, 2: true}, // n1 has all 3 chunks
		"n2": {0: true, 1: true},           // n2 has chunks 0+1
		"n3": {0: true},                    // n3 has only chunk 0
	}
	// chunk0: 3 nodes -> rarity=3
	// chunk1: 2 nodes -> rarity=2
	// chunk2: 1 node  -> rarity=1
	chunks := []SwarmChunk{
		{Index: 0, NodeIDs: []string{"n1", "n2", "n3"}},
		{Index: 1, NodeIDs: []string{"n1", "n2"}},
		{Index: 2, NodeIDs: []string{"n1"}},
	}
	order := RarestFirstOrder(chunks, ncm)
	if len(order) != 3 {
		t.Fatalf("expected 3 chunks, got %d", len(order))
	}
	// Rarest first: chunk2 (rarity=1) -> chunk1 (rarity=2) -> chunk0 (rarity=3)
	if order[0] != 2 {
		t.Fatalf("expected chunk 2 (rarest) first, got chunk %d", order[0])
	}
	if order[1] != 1 {
		t.Fatalf("expected chunk 1 second, got chunk %d", order[1])
	}
	if order[2] != 0 {
		t.Fatalf("expected chunk 0 (most common) last, got chunk %d", order[2])
	}
}

func TestRarestFirstOrder_AllSameRarity(t *testing.T) {
	ncm := nodeChunkMap{
		"n1": {0: true, 1: true},
	}
	chunks := []SwarmChunk{
		{Index: 0, NodeIDs: []string{"n1"}},
		{Index: 1, NodeIDs: []string{"n1"}},
	}
	order := RarestFirstOrder(chunks, ncm)
	if len(order) != 2 {
		t.Fatalf("expected 2 chunks, got %d", len(order))
	}
	// Same rarity (1 each), so lower index first
	if order[0] != 0 || order[1] != 1 {
		t.Fatalf("expected [0,1], got %v", order)
	}
}

func TestRarestFirstOrder_CountFromAllNodesWhenNodeIDsEmpty(t *testing.T) {
	ncm := nodeChunkMap{
		"n1": {0: true, 1: false},
		"n2": {0: true, 1: true},
	}
	chunks := []SwarmChunk{
		{Index: 0, NodeIDs: []string{"n1"}}, // n1 has it -> count=1
		{Index: 1, NodeIDs: []string{}},     // no NodeIDs -> search all: n1 doesn't have it, n2 has it -> count=1
	}
	order := RarestFirstOrder(chunks, ncm)
	if len(order) != 2 {
		t.Fatalf("expected 2 chunks, got %d", len(order))
	}
}

// ── ReorderWorkQueue tests ──

func TestReorderWorkQueue_EmptyPlan(t *testing.T) {
	sd := &SwarmingDownloader{}
	order := sd.ReorderWorkQueue(SwarmPlan{}, nil)
	if len(order) != 0 {
		t.Fatal("expected empty for empty plan")
	}
}

func TestReorderWorkQueue_SingleChunk(t *testing.T) {
	sd := &SwarmingDownloader{}
	plan := SwarmPlan{
		Chunks: []SwarmChunk{
			{Index: 0, NodeIDs: []string{"n1"}},
		},
	}
	order := sd.ReorderWorkQueue(plan, []candidate{swarmNode("n1", 100)})
	if len(order) != 1 || order[0] != 0 {
		t.Fatalf("expected [0], got %v", order)
	}
}

func TestReorderWorkQueue_DelegatesToRarestFirst(t *testing.T) {
	sd := &SwarmingDownloader{}
	chunks := []SwarmChunk{
		{Index: 0, NodeIDs: []string{"n1", "n2", "n3"}},
		{Index: 1, NodeIDs: []string{"n1", "n2"}},
		{Index: 2, NodeIDs: []string{"n1"}},
	}
	cands := []candidate{
		swarmNode("n1", 300),
		swarmNode("n2", 200),
		swarmNode("n3", 100),
	}
	plan := SwarmPlan{Chunks: chunks}
	order := sd.ReorderWorkQueue(plan, cands)
	if len(order) != 3 {
		t.Fatalf("expected 3 chunks, got %d", len(order))
	}
	// rarest-first: chunk2 (only n1) -> chunk1 (n1,n2) -> chunk0 (n1,n2,n3)
	if order[0] != 2 {
		t.Fatalf("expected chunk 2 first, got %d", order[0])
	}
}

// ── rarityHeap tests ──

func TestRarityHeap_Basic(t *testing.T) {
	h := &rarityHeap{}
	heap.Init(h)
	heap.Push(h, chunkRarity{Index: 0, Rarity: 5})
	heap.Push(h, chunkRarity{Index: 1, Rarity: 1})
	heap.Push(h, chunkRarity{Index: 2, Rarity: 3})

	popped := heap.Pop(h).(chunkRarity)
	if popped.Index != 1 || popped.Rarity != 1 {
		t.Fatalf("expected chunk 1 (rarity=1) first, got index=%d rarity=%d", popped.Index, popped.Rarity)
	}
	popped = heap.Pop(h).(chunkRarity)
	if popped.Index != 2 || popped.Rarity != 3 {
		t.Fatalf("expected chunk 2 (rarity=3) second, got index=%d rarity=%d", popped.Index, popped.Rarity)
	}
	popped = heap.Pop(h).(chunkRarity)
	if popped.Index != 0 || popped.Rarity != 5 {
		t.Fatalf("expected chunk 0 (rarity=5) last, got index=%d rarity=%d", popped.Index, popped.Rarity)
	}
}

func TestRarityHeap_Empty(t *testing.T) {
	h := &rarityHeap{}
	if h.Len() != 0 {
		t.Fatal("expected empty heap")
	}
}
