// Package turbo implements Fabric's multi-Cell ranged download scheduler.
//
// The ChunkScheduler plans and assigns byte-range chunks across available Cells,
// optimizing for throughput via ranked candidate selection and round-robin
// assignment. It is the high-throughput bandwidth path for distributed downloads.
package turbo

import (
	"sort"
	"time"

	"github.com/omega-vps/nexus/internal/fleet"
)

// ChunkScheduler plans and assigns byte-range chunks across available Cells.
// Scorer interface is defined in downloader.go (same package).
type ChunkScheduler struct {
	Scorer   Scorer
	Manager  *fleet.Manager
	Registry *fleet.ConnRegistry
}

// Schedule plans the chunk distribution for a file of the given size.
// Returns a ChunkPlan with the optimal assignment of chunks to Cells.
func (cs *ChunkScheduler) Schedule(fileSize int64, parallel int, chunks int) *ChunkPlan {
	if fileSize <= 0 {
		return &ChunkPlan{FileSize: fileSize, Chunks: nil}
	}
	if parallel < 1 {
		parallel = 4
	}

	candidates := cs.rankCandidates()
	if len(candidates) == 0 {
		return &ChunkPlan{FileSize: fileSize, Chunks: nil, Error: "no available Cells"}
	}

	ranges := planChunks(fileSize, chunks, parallel, len(candidates))
	if len(ranges) == 0 {
		return &ChunkPlan{FileSize: fileSize, Chunks: nil, Error: "no chunks planned"}
	}

	chunksList := make([]Chunk, len(ranges))
	for i, r := range ranges {
		cell := candidateForChunk(i, candidates)
		var reasons []string
		if cell != nil {
			reasons = cell.Reasons
		}
		chunksList[i] = Chunk{
			Index:      i,
			Start:      r.Start,
			End:        r.End,
			AssignedTo: cellID(cell),
			Reasons:    reasons,
			Attempts:   0,
		}
	}

	return &ChunkPlan{
		FileSize:   fileSize,
		Chunks:     chunksList,
		TotalCells: len(candidates),
		Parallel:   minInt(parallel, len(chunksList)),
		CreatedAt:  time.Now(),
	}
}

// ChunkPlan describes the full schedule for downloading a file.
type ChunkPlan struct {
	FileSize   int64     `json:"file_size"`
	Chunks     []Chunk   `json:"chunks"`
	TotalCells int       `json:"total_cells"`
	Parallel   int       `json:"parallel"`
	Error      string    `json:"error,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
}

// Chunk describes one byte-range chunk assigned to a Cell.
type Chunk struct {
	Index      int      `json:"index"`
	Start      int64    `json:"start"`
	End        int64    `json:"end"`
	AssignedTo string   `json:"assigned_to,omitempty"`
	Reasons    []string `json:"reasons,omitempty"`
	Attempts   int      `json:"attempts"`
	Error      string   `json:"error,omitempty"`
}

// IsComplete reports whether all chunks have been assigned at least once.
func (cp *ChunkPlan) IsComplete() bool {
	if cp == nil || len(cp.Chunks) == 0 {
		return false
	}
	for _, c := range cp.Chunks {
		if c.AssignedTo == "" {
			return false
		}
	}
	return true
}

// Bandwidth returns the estimated total bandwidth in Mbps for this plan.
func (cp *ChunkPlan) Bandwidth() float64 {
	if cp == nil || len(cp.Chunks) == 0 {
		return 0
	}
	// Total bytes per second assuming parallel execution
	totalBytes := float64(cp.FileSize)
	return totalBytes / 1024 / 1024 * 8 // bytes → Mbps
}

// ── Internal scheduling helpers ──

func (cs *ChunkScheduler) rankCandidates() []candidate {
	if cs.Manager == nil {
		return nil
	}
	out := []candidate{}
	for _, n := range cs.Manager.ListNodes() {
		if n.Status != fleet.StatusAlive && n.Status != fleet.StatusOverloaded {
			continue
		}
		if n.Offering.Type != "" && n.Offering.Type != fleet.OfferingBandwidth && n.Offering.Type != fleet.OfferingFull && n.Offering.Type != fleet.OfferingCPU {
			continue
		}
		fallback := fallbackMbps(n)
		score := fallback
		reasons := []string{"static fallback bandwidth"}
		if cs.Scorer != nil {
			score, reasons = cs.Scorer.ScoreBandwidth(n.ID, fallback)
		}
		if n.Status == fleet.StatusOverloaded {
			score *= 0.55
			reasons = append(reasons, "overloaded penalty applied")
		}
		if n.RAMUsage > 90 || n.CPUUsage > 90 {
			score *= 0.70
			reasons = append(reasons, "resource pressure penalty applied")
		}
		out = append(out, candidate{Node: n, Score: score, Reasons: reasons})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Score > out[j].Score })
	return out
}

func candidateForChunk(chunkIndex int, candidates []candidate) *candidate {
	if len(candidates) == 0 {
		return nil
	}
	idx := chunkIndex % len(candidates)
	return &candidates[idx]
}

func cellID(c *candidate) string {
	if c == nil || c.Node == nil {
		return ""
	}
	return c.Node.ID
}



// ── Test helpers ──
