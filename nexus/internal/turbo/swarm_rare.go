package turbo

import (
	"container/heap"

	"github.com/omega-vps/nexus/internal/fleet"
)

// ── BitTorrent-Style Rarest-First Piece Selection ──
//
// Rarest-first piece selection (BitTorrent-style, Cohen 2003).
// Prefer chunks that fewest peers can serve to improve swarm resilience.

// chunkRarity tracks how many nodes can serve a given chunk.
type chunkRarity struct {
	Index  int // chunk index
	Rarity int // number of nodes that have this chunk
}

// rarityHeap implements heap.Interface for rarest-first ordering.
type rarityHeap []chunkRarity

func (h rarityHeap) Len() int            { return len(h) }
func (h rarityHeap) Less(i, j int) bool  { return h[i].Rarity < h[j].Rarity }
func (h rarityHeap) Swap(i, j int)       { h[i], h[j] = h[j], h[i] }
func (h *rarityHeap) Push(x interface{}) { *h = append(*h, x.(chunkRarity)) }
func (h *rarityHeap) Pop() interface{} {
	old := *h
	n := len(old)
	x := old[n-1]
	*h = old[:n-1]
	return x
}

// nodeChunkMap associates each node ID with the set of chunk indices it can serve.
type nodeChunkMap map[string]map[int]bool

// BuildNodeChunkMap creates a map of which nodes have which chunks.
// In a real BitTorrent system, this comes from peer bitfields exchanged
// during handshake. Here we estimate from NodeIDs assigned by planSwarm.
func BuildNodeChunkMap(chunks []SwarmChunk, candidates []candidate) nodeChunkMap {
	ncm := make(nodeChunkMap)
	for _, c := range chunks {
		for _, nodeID := range c.NodeIDs {
			if ncm[nodeID] == nil {
				ncm[nodeID] = make(map[int]bool)
			}
			ncm[nodeID][c.Index] = true
		}
	}
	// Also add any candidate with positive score as having all chunks
	for _, cand := range candidates {
		if cand.Score > 0 {
			if ncm[cand.Node.ID] == nil {
				ncm[cand.Node.ID] = make(map[int]bool)
			}
			for _, c := range chunks {
				ncm[cand.Node.ID][c.Index] = true
			}
		}
	}
	return ncm
}

// RarestFirstOrder returns chunk indices sorted by rarest-first (BitTorrent algorithm).
// Chunks available on the fewest nodes come first.
// Within equal rarity, lower indices come first (chronological/end-game bias).
func RarestFirstOrder(chunks []SwarmChunk, ncm nodeChunkMap) []int {
	if len(chunks) == 0 {
		return nil
	}
	totalNodes := len(ncm)
	if totalNodes == 0 {
		// Fallback: sequential order
		out := make([]int, len(chunks))
		for i := range out {
			out[i] = i
		}
		return out
	}
	h := &rarityHeap{}
	heap.Init(h)
	for i, c := range chunks {
		count := 0
		for _, nodeID := range c.NodeIDs {
			if ncm[nodeID] != nil && ncm[nodeID][c.Index] {
				count++
			}
		}
		if count == 0 {
			for _, nodeMap := range ncm {
				if nodeMap[c.Index] {
					count++
				}
			}
		}
		heap.Push(h, chunkRarity{Index: i, Rarity: count})
	}
	out := make([]int, 0, len(chunks))
	for h.Len() > 0 {
		cr := heap.Pop(h).(chunkRarity)
		out = append(out, cr.Index)
	}
	return out
}

// ReorderWorkQueue applies rarest-first piece selection to planSwarm output.
// Call this before executeSwarm to use BitTorrent-style scheduling.
func (sd *SwarmingDownloader) ReorderWorkQueue(plan SwarmPlan, candidates []candidate) []int {
	if len(plan.Chunks) <= 1 {
		out := make([]int, len(plan.Chunks))
		for i := range out {
			out[i] = i
		}
		return out
	}
	ncm := BuildNodeChunkMap(plan.Chunks, candidates)
	return RarestFirstOrder(plan.Chunks, ncm)
}

// swarmNode creates a candidate from a node for test helpers.
func swarmNode(id string, score float64) candidate {
	return candidate{
		Node: &fleet.Node{ID: id, Status: fleet.StatusAlive, Offering: fleet.Offering{Type: fleet.OfferingBandwidth, BWGB: 1000}},
		Score: score,
	}
}
