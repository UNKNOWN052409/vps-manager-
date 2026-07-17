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
	"log/slog"
	"math"
	"sort"
	"strings"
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
	MinVRAMGB     float64 `json:"min_vram_gb"`
	MinGPUs       int     `json:"min_gpus"`
	PreferredGPU  string  `json:"preferred_gpu,omitempty"` // e.g. "A100", "H100", "RTX4090"
	CUDAVersion   string  `json:"cuda_version,omitempty"`
	MinMemoryBus  int     `json:"min_memory_bus_bits,omitempty"` // memory bus width
	RequireECC    bool    `json:"require_ecc,omitempty"`         // ECC memory required
	RequireMIG    bool    `json:"require_mig,omitempty"`         // MIG mode required
	MaxPowerW     int     `json:"max_power_w,omitempty"`         // maximum TDP
	Interconnect  string  `json:"interconnect,omitempty"`        // "nvlink", "pcie", "infiniband"
}

// GPURecommendation is a placement recommendation for a GPU workload.
type GPURecommendation struct {
	NodeID        string  `json:"node_id"`
	VRAMGB        float64 `json:"vram_gb"`
	GPUs          int     `json:"gpus"`
	GPUModel      string  `json:"gpu_model,omitempty"`
	Score         float64 `json:"score"`
	CUDAVersion   string  `json:"cuda_version,omitempty"`
	TopologyScore float64 `json:"topology_score,omitempty"` // multi-GPU topology score (0-1)
	MemoryBusBits int     `json:"memory_bus_bits,omitempty"`
	HasECC        bool    `json:"has_ecc,omitempty"`
	SupportsMIG   bool    `json:"supports_mig,omitempty"`
	TDPW          int     `json:"tdp_w,omitempty"`
}

// GPUModelSpec holds known specs for common GPU models.
type GPUModelSpec struct {
	VRAMGB        float64
	CUDAVersion   string
	MemoryBusBits int
	HasECC        bool
	SupportsMIG   bool
	TDPW          int
	ComputeCap    string // e.g. "8.0", "9.0"
}

// gpuModelDB is a local database of known GPU specs for scoring.
// Values from official NVIDIA/AMD specifications.
var (
	gpuModelMu sync.RWMutex
	gpuModelDB = map[string]GPUModelSpec{
		// NVIDIA Ada Lovelace
		"RTX4090":    {VRAMGB: 24, CUDAVersion: "8.9", MemoryBusBits: 384, HasECC: false, SupportsMIG: false, TDPW: 450, ComputeCap: "8.9"},
		"RTX4080S":   {VRAMGB: 16, CUDAVersion: "8.9", MemoryBusBits: 256, HasECC: false, SupportsMIG: false, TDPW: 320, ComputeCap: "8.9"},
		"RTX4080":    {VRAMGB: 16, CUDAVersion: "8.9", MemoryBusBits: 256, HasECC: false, SupportsMIG: false, TDPW: 320, ComputeCap: "8.9"},
		"RTX4070TiS": {VRAMGB: 16, CUDAVersion: "8.9", MemoryBusBits: 256, HasECC: false, SupportsMIG: false, TDPW: 285, ComputeCap: "8.9"},
		"RTX4070":    {VRAMGB: 12, CUDAVersion: "8.9", MemoryBusBits: 192, HasECC: false, SupportsMIG: false, TDPW: 200, ComputeCap: "8.9"},

		// NVIDIA Hopper
		"H100":    {VRAMGB: 80, CUDAVersion: "9.0", MemoryBusBits: 5120, HasECC: true, SupportsMIG: true, TDPW: 700, ComputeCap: "9.0"},
		"H100NVL": {VRAMGB: 94, CUDAVersion: "9.0", MemoryBusBits: 5120, HasECC: true, SupportsMIG: true, TDPW: 700, ComputeCap: "9.0"},

		// NVIDIA Ampere
		"A100":     {VRAMGB: 80, CUDAVersion: "8.0", MemoryBusBits: 5120, HasECC: true, SupportsMIG: true, TDPW: 400, ComputeCap: "8.0"},
		"A100_40":  {VRAMGB: 40, CUDAVersion: "8.0", MemoryBusBits: 5120, HasECC: true, SupportsMIG: true, TDPW: 400, ComputeCap: "8.0"},
		"A10G":     {VRAMGB: 24, CUDAVersion: "8.0", MemoryBusBits: 384, HasECC: false, SupportsMIG: false, TDPW: 300, ComputeCap: "8.0"},
		"A10":      {VRAMGB: 24, CUDAVersion: "8.0", MemoryBusBits: 384, HasECC: false, SupportsMIG: false, TDPW: 300, ComputeCap: "8.0"},
		"A2":       {VRAMGB: 16, CUDAVersion: "8.0", MemoryBusBits: 128, HasECC: true, SupportsMIG: true, TDPW: 60, ComputeCap: "8.0"},

		// NVIDIA Turing
		"T4":      {VRAMGB: 16, CUDAVersion: "7.5", MemoryBusBits: 256, HasECC: true, SupportsMIG: false, TDPW: 70, ComputeCap: "7.5"},
		"RTX6000": {VRAMGB: 24, CUDAVersion: "7.5", MemoryBusBits: 384, HasECC: true, SupportsMIG: false, TDPW: 260, ComputeCap: "7.5"},

		// NVIDIA Volta
		"V100":  {VRAMGB: 32, CUDAVersion: "7.0", MemoryBusBits: 4096, HasECC: true, SupportsMIG: false, TDPW: 300, ComputeCap: "7.0"},
		"V100S": {VRAMGB: 32, CUDAVersion: "7.0", MemoryBusBits: 4096, HasECC: true, SupportsMIG: false, TDPW: 300, ComputeCap: "7.0"},

		// AMD
		"MI250":  {VRAMGB: 128, CUDAVersion: "rocm5", MemoryBusBits: 8192, HasECC: true, SupportsMIG: false, TDPW: 560, ComputeCap: "rocm"},
		"MI100":  {VRAMGB: 32, CUDAVersion: "rocm5", MemoryBusBits: 4096, HasECC: true, SupportsMIG: false, TDPW: 300, ComputeCap: "rocm"},
		"RX7900": {VRAMGB: 24, CUDAVersion: "rocm5", MemoryBusBits: 384, HasECC: false, SupportsMIG: false, TDPW: 355, ComputeCap: "rocm"},
	}
)

// GetSpec returns the spec for a known GPU model.
func GetSpec(model string) (GPUModelSpec, bool) {
	gpuModelMu.RLock()
	defer gpuModelMu.RUnlock()
	s, ok := gpuModelDB[model]
	return s, ok
}

// RegisterModel adds a custom GPU model to the database (for user-defined specs).
func RegisterModel(name string, spec GPUModelSpec) {
	gpuModelMu.Lock()
	defer gpuModelMu.Unlock()
	gpuModelDB[name] = spec
}

// FindGPUCandidates queries the capability graph for GPU-capable nodes
// and returns them ranked by match quality.
func (ga *GPUAllocator) FindGPUCandidates(req GPURequirement) []GPURecommendation {
	if ga.capSource == nil {
		slog.Info("[GPU] No capability source available — skipping GPU-aware scheduling")
		return nil
	}

	cells := ga.capSource.AllCells()
	if len(cells) == 0 {
		slog.Info("[GPU] No cells available for GPU allocation")
		return nil
	}

	var results []GPURecommendation
	for _, cell := range cells {
		hasGPU := cell.GPUModel != "" || cell.VRAMGB > 0
		if !hasGPU {
			continue
		}

		rec := ga.scoreCell(cell, req)
		if rec == nil {
			continue // didn't meet requirements
		}
		results = append(results, *rec)
	}

	// Sort by score descending
	sort.Slice(results, func(i, j int) bool {
		return results[i].Score > results[j].Score
	})

	slog.Info("[GPU] Found GPU-capable candidates for requirement (VRAM>=%.0fGB, GPUs>=)", "count", len(results), "arg", req.MinVRAMGB, "arg", req.MinGPUs)
	return results
}

// scoreCell evaluates a single cell against the requirement and returns a recommendation or nil.
func (ga *GPUAllocator) scoreCell(cell *livingcap.CellProfile, req GPURequirement) *GPURecommendation {
	score := 1.0
	var spec GPUModelSpec
	known := false

	if cell.GPUModel != "" {
		var ok bool
		gpuModelMu.RLock()
		spec, ok = gpuModelDB[cell.GPUModel]
		gpuModelMu.RUnlock()
		if ok {
			known = true
		}
	}

	effectiveVRAM := cell.VRAMGB
	if known && spec.VRAMGB > effectiveVRAM {
		effectiveVRAM = spec.VRAMGB
	}

	// ── Hard Requirements (filter out) ──

	if effectiveVRAM < req.MinVRAMGB {
		return nil
	}

	// GPU count: cell.CPUCount is misused as proxy; check actual GPU count
	// For known GPUs, we can infer count from VRAM vs spec VRAM
	gpuCount := 1
	if known && spec.VRAMGB > 0 && cell.VRAMGB > spec.VRAMGB {
		estimated := int(math.Round(cell.VRAMGB / spec.VRAMGB))
		if estimated > gpuCount {
			gpuCount = estimated
		}
	}
	if req.MinGPUs > 0 && gpuCount < req.MinGPUs {
		return nil
	}

	// CUDA version check
	if req.CUDAVersion != "" && known {
		if !cudaVersionCompatible(spec.CUDAVersion, req.CUDAVersion) {
			return nil
		}
	}

	// ECC requirement
	if req.RequireECC && known && !spec.HasECC {
		return nil
	}

	// MIG requirement
	if req.RequireMIG && known && !spec.SupportsMIG {
		return nil
	}

	// Power limit
	if req.MaxPowerW > 0 && known && spec.TDPW > req.MaxPowerW {
		return nil
	}

	// Memory bus width
	if req.MinMemoryBus > 0 && known && spec.MemoryBusBits < req.MinMemoryBus {
		return nil
	}

	// ── Soft Scoring ──

	// VRAM adequacy score (0-0.3 bonus for excess VRAM)
	if req.MinVRAMGB > 0 {
		vramRatio := effectiveVRAM / req.MinVRAMGB
		if vramRatio >= 2.0 {
			score += 0.3
		} else if vramRatio >= 1.5 {
			score += 0.2
		} else if vramRatio >= 1.25 {
			score += 0.1
		}
	}

	// Preferred GPU bonus
	if req.PreferredGPU != "" && cell.GPUModel == req.PreferredGPU {
		score += 0.25
	}

	// Known GPU bonus (we can optimize for it)
	if known {
		score += 0.1
	}

	// Multi-GPU topology score (dense packing is better for distributed training)
	topoScore := 0.0
	if gpuCount > 1 {
		topoScore = math.Min(1.0, float64(gpuCount)/8.0) // 8 GPUs = ideal topology
		score += topoScore * 0.15
	}
	if gpuCount >= 4 && gpuCount <= 8 {
		score += 0.05 // sweet spot for most workloads
	}

	// ECC bonus for workloads that don't explicitly require it
	if !req.RequireECC && known && spec.HasECC {
		score += 0.05
	}

	// Cap score
	if score > 2.0 {
		score = 2.0
	}

	return &GPURecommendation{
		NodeID:        cell.ID,
		VRAMGB:        effectiveVRAM,
		GPUs:          gpuCount,
		GPUModel:      cell.GPUModel,
		Score:         score,
		CUDAVersion:   spec.CUDAVersion,
		TopologyScore: topoScore,
		MemoryBusBits: spec.MemoryBusBits,
		HasECC:        spec.HasECC,
		SupportsMIG:   spec.SupportsMIG,
		TDPW:          spec.TDPW,
	}
}

// cudaVersionCompatible checks if the available CUDA version satisfies the required version.
// E.g., available "8.9" satisfies required "8.0".
func cudaVersionCompatible(available, required string) bool {
	// Handle ROCm vs CUDA
	if strings.HasPrefix(available, "rocm") || strings.HasPrefix(required, "rocm") {
		return available == required
	}
	return available >= required
}



// FindBestByScore returns the top N GPU recommendations sorted by score.
func (ga *GPUAllocator) FindBestByScore(req GPURequirement, n int) []GPURecommendation {
	all := ga.FindGPUCandidates(req)
	if len(all) <= n {
		return all
	}
	return all[:n]
}

// CountGPUResources returns summary statistics about GPU resources across the cluster.
func (ga *GPUAllocator) CountGPUResources() map[string]int {
	if ga.capSource == nil {
		return nil
	}
	cells := ga.capSource.AllCells()
	result := make(map[string]int)
	for _, cell := range cells {
		if cell.GPUModel != "" {
			result["total_cells_with_gpu"]++
			result["gpu_"+cell.GPUModel]++
		}
		if cell.VRAMGB > 0 {
			result["total_vram_gb"] += int(cell.VRAMGB)
		}
	}
	return result
}

// BestFit returns the single best GPU recommendation or nil if none match.
func (ga *GPUAllocator) BestFit(req GPURequirement) *GPURecommendation {
	all := ga.FindGPUCandidates(req)
	if len(all) == 0 {
		return nil
	}
	return &all[0]
}

// IsGPUWorkload returns true if the workload's constraints indicate GPU requirements.
func IsGPUWorkload(budgetUSD float64, gpuRequired bool, minVRAMGB float64) bool {
	if gpuRequired {
		return true
	}
	if minVRAMGB > 0 {
		return true
	}
	if budgetUSD > 5.0 {
		return true
	}
	return false
}
