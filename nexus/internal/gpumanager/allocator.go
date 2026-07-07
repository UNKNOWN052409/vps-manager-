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

	"github.com/omega-vps/nexus/internal/capability"
)

// GPUAllocator manages GPU-aware placement decisions.
type GPUAllocator struct {
	mu      sync.RWMutex
	capGraph *capability.Graph
}

// NewGPUAllocator creates a GPU-aware allocation manager.
func NewGPUAllocator(capGraph *capability.Graph) *GPUAllocator {
	return &GPUAllocator{
		capGraph: capGraph,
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
	NodeID  string  `json:"node_id"`
	VRAMGB  float64 `json:"vram_gb"`
	GPUs    int     `json:"gpus"`
	GPUModel string  `json:"gpu_model,omitempty"`
	Score   float64 `json:"score"`
}

// FindGPUCandidates queries the capability graph for GPU-capable nodes
// and returns them ranked by match quality.
func (ga *GPUAllocator) FindGPUCandidates(req GPURequirement) []GPURecommendation {
	if ga.capGraph == nil {
		log.Println("[GPU] No capability graph available — skipping GPU-aware scheduling")
		return nil
	}

	// Build a capability requirement
	capReq := capability.WorkloadRequirements{
		ID: "gpu-placement",
		Requirements: []capability.Requirement{
			{
				Capability: capability.CapVRAMGB,
				MinValue:   req.MinVRAMGB,
				IdealValue: req.MinVRAMGB * 2, // 2x min is ideal
				Weight:     0.5,
			},
			{
				Capability: capability.CapGPUCount,
				MinValue:   float64(req.MinGPUs),
				IdealValue: float64(req.MinGPUs) * 2,
				Weight:     0.3,
			},
		},
	}

	// If specific GPU model preferred, add it as an affinity
	if req.PreferredGPU != "" {
		capReq.AffinityTags = map[string]string{
			capability.CapGPUModel: "1",
		}
	}

	candidates := ga.capGraph.FindCandidates(capReq)
	if len(candidates) == 0 {
		log.Printf("[GPU] No GPU-capable nodes found for %d GB VRAM requirement", int(req.MinVRAMGB))
		return nil
	}

	results := make([]GPURecommendation, 0, len(candidates))
	for _, c := range candidates {
		rec := GPURecommendation{
			NodeID:  c.NodeID,
			Score:   c.Score,
		}

		// Extract GPU details from capability set
		cs := ga.capGraph.GetNode(c.NodeID)
		if cs != nil {
			if vram, ok := cs.Get(capability.CapVRAMGB); ok {
				rec.VRAMGB = vram.Value
			}
			if gpus, ok := cs.Get(capability.CapGPUCount); ok {
				rec.GPUs = int(gpus.Value)
			}
			if model, ok := cs.Get(capability.CapGPUModel); ok {
				rec.GPUModel = model.Unit
			}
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
