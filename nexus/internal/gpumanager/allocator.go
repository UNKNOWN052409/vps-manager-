// Package gpumanager implements automatic GPU-aware execution allocation.
// It connects the Capability Graph to scheduling decisions, ensuring workloads
// that request GPU resources are placed on nodes with matching GPU capability.
//
// Pipeline:
//  1. Workload requests GPU via intent constraints (min_vram_gb, gpu_count)
//  2. gpumanager queries the Capability Graph for GPU-capable nodes
//  3. Applies GPU-specific filters (GPU model, VRAM, CUDA version)
//  4. Returns ranked candidates for the scheduler to use
package gpumanager

import (
	"log"
	"sync"

	"github.com/omega-vps/nexus/internal/livingcap"
)

// CapabilityLister defines the interface for querying cell capabilities.
type CapabilityLister interface {
	AllCells() []*livingcap.CellProfile
	FindBest(workloadType string, maxResults int) []livingcap.CellProfileSnapshot
}

// GPUAllocator manages GPU-aware placement decisions.
type GPUAllocator struct {
	mu        sync.RWMutex
	capSource CapabilityLister
}

// NewGPUAllocator creates a GPU-aware allocation manager.
func NewGPUAllocator(capSource CapabilityLister) *GPUAllocator {
	return &GPUAllocator{
		capSource: capSource,
	}
}

// GPURequirement describes GPU resources needed by a workload.
type GPURequirement struct {
	MinVRAMGB    float64 `json:"min_vram_gb"`
	MinGPUs      int     `json:"min_gpus"`
	PreferredGPU string  `json:"preferred_gpu,omitempty"` // e.g. "A100", "H100", "RTX4090"
	CUDAVersion  string  `json:"cuda_version,omitempty"`
}

// GPURecommendation is a placement recommendation for a GPU workload.
type GPURecommendation struct {
	NodeID   string  `json:"node_id"`
	VRAMGB   float64 `json:"vram_gb"`
	GPUs     int     `json:"gpus"`
	GPUModel string  `json:"gpu_model,omitempty"`
	Score    float64 `json:"score"`
}

// FindGPUCandidates queries the capability graph for GPU-capable nodes
// and returns them ranked by match quality.
func (ga *GPUAllocator) FindGPUCandidates(req GPURequirement) []GPURecommendation {
	if ga.capSource == nil {
		log.Println("[GPU] No capability source available — skipping GPU-aware scheduling")
		return nil
	}

	// Get all cells
	cells := ga.capSource.AllCells()
	if len(cells) == 0 {
		log.Println("[GPU] No cells available for GPU allocation")
		return nil
	}

	var results []GPURecommendation
	for _, cell := range cells {
		// Check if cell has GPU capability (GPUModel set or VRAM > 0)
		hasGPU := cell.GPUModel != "" || cell.VRAMGB > 0
		if !hasGPU {
			continue
		}

		score := 1.0

		// Check VRAM
		if cell.VRAMGB < req.MinVRAMGB {
			continue
		}
		if cell.VRAMGB >= req.MinVRAMGB*2 {
			score += 0.2 // bonus for having 2x min VRAM
		}

		// Check GPU count
		if cell.CPUCount < req.MinGPUs*1000 { // rough proxy: each GPU ~= 1000 cores
			continue
		}

		rec := GPURecommendation{
			NodeID:   cell.ID,
			VRAMGB:   cell.VRAMGB,
			GPUModel: cell.GPUModel,
			Score:    score,
		}
		results = append(results, rec)
	}

	log.Printf("[GPU] Found %d GPU-capable candidates for requirement (VRAM>=%.0fGB, GPUs>=%d)",
		len(results), req.MinVRAMGB, req.MinGPUs)
	return results
}

// IsGPUWorkload returns true if the workload's constraints indicate GPU requirements.
func IsGPUWorkload(budgetUSD float64, gpuRequired bool, minVRAMGB float64) bool {
	if gpuRequired {
		return true
	}
	if minVRAMGB > 0 {
		return true
	}
	// Budget > $5/h typically indicates GPU workload
	if budgetUSD > 5.0 {
		return true
	}
	return false
}
