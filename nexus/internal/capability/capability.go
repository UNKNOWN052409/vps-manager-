// Package capability implements a semantic resource model where nodes and workloads
// are described by capabilities instead of hardware names. This enables the runtime
// to match workloads to any compute surface — CPU, GPU, TPU, NPU, FPGA, browser,
// or VPS — without caring about the underlying provider.
//
// Capability Graph concepts:
//   - Capability: an abstract compute property (e.g. "float32_ops", "vram_gb", "has_tpm")
//   - NodeCapabilities: what a compute node provides
//   - WorkloadRequirements: what a workload needs
//   - Match score: how well a node satisfies a workload
//
// This replaces hardware-name-based matching (e.g. "I need an A100") with
// semantic matching (e.g. "I need 40GB VRAM, FP16 support, and 80GB/s interconnect").
package capability

import (
	"fmt"
	"math"
	"sort"
	"sync"
	"time"
)

// ── Capability Types ──

// Type groups capabilities into semantic categories.
type Type string

const (
	TypeCompute  Type = "compute"
	TypeMemory   Type = "memory"
	TypeStorage  Type = "storage"
	TypeNetwork  Type = "network"
	TypeSecurity Type = "security"
	TypeArch     Type = "architecture"
	TypeProvider Type = "provider"
	TypeLocation Type = "location"
	TypeSoftware Type = "software"
	TypeHardware Type = "hardware"
)

// Capability represents a single measurable property.
type Capability struct {
	Type    Type      `json:"type"`
	Name    string    `json:"name"`   // e.g. "vram_gb", "float32_tflops", "pcie_bandwidth"
	Value   float64   `json:"value"`  // measured value
	Unit    string    `json:"unit"`   // "GB", "TFLOPS", "GB/s", "ms", "score"
	Source  string    `json:"source"` // "detected", "benchmarked", "declared", "inferred"
	Updated time.Time `json:"updated"`
}

// CapabilitySet is a collection of capabilities for a node.
type CapabilitySet struct {
	NodeID   string                `json:"node_id"`
	Caps     map[string]Capability `json:"capabilities"` // keyed by name
	LastScan time.Time             `json:"last_scan"`
	mu       sync.RWMutex
}

// NewCapabilitySet creates an empty capability set.
func NewCapabilitySet(nodeID string) *CapabilitySet {
	return &CapabilitySet{
		NodeID: nodeID,
		Caps:   make(map[string]Capability),
	}
}

// Set adds or updates a capability.
func (cs *CapabilitySet) Set(name string, typ Type, value float64, unit, source string) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	cs.Caps[name] = Capability{
		Type:    typ,
		Name:    name,
		Value:   value,
		Unit:    unit,
		Source:  source,
		Updated: time.Now(),
	}
	cs.LastScan = time.Now()
}

// Get returns a capability by name.
func (cs *CapabilitySet) Get(name string) (Capability, bool) {
	cs.mu.RLock()
	defer cs.mu.RUnlock()
	c, ok := cs.Caps[name]
	return c, ok
}

// Remove deletes a capability.
func (cs *CapabilitySet) Remove(name string) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	delete(cs.Caps, name)
}

// All returns all capabilities as a map.
func (cs *CapabilitySet) All() map[string]Capability {
	cs.mu.RLock()
	defer cs.mu.RUnlock()
	out := make(map[string]Capability, len(cs.Caps))
	for k, v := range cs.Caps {
		out[k] = v
	}
	return out
}

// ── WorkloadRequirements ──

// Requirement expresses a minimum/ideal capability needed by a workload.
type Requirement struct {
	Capability string  `json:"capability"`            // e.g. "vram_gb"
	MinValue   float64 `json:"min_value,omitempty"`   // minimum acceptable
	IdealValue float64 `json:"ideal_value,omitempty"` // optimal value
	Weight     float64 `json:"weight"`                // importance relative to other requirements
}

// WorkloadRequirements describes what a workload needs to run optimally.
type WorkloadRequirements struct {
	ID             string            `json:"id"`
	Label          string            `json:"label"`
	Requirements   []Requirement     `json:"requirements"`
	PreferredTypes []Type            `json:"preferred_types,omitempty"`
	ExcludedNodes  []string          `json:"excluded_nodes,omitempty"`
	AffinityTags   map[string]string `json:"affinity_tags,omitempty"` // node must match these tags
}

// ── Capability Graph ──

// Graph maintains the global capability index across all nodes.
type Graph struct {
	mu       sync.RWMutex
	nodes    map[string]*CapabilitySet
	versions map[string]uint64 // nodeID → version (bumped on each update)
}

// NewGraph creates a capability graph.
func NewGraph() *Graph {
	return &Graph{
		nodes:    make(map[string]*CapabilitySet),
		versions: make(map[string]uint64),
	}
}

// RegisterNode adds a node's capabilities to the graph.
func (g *Graph) RegisterNode(cs *CapabilitySet) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.nodes[cs.NodeID] = cs
	g.versions[cs.NodeID]++
}

// UpdateNode replaces an existing node's capabilities (upsert).
// If the node is not yet registered, it is added. Returns the new version.
func (g *Graph) UpdateNode(cs *CapabilitySet) uint64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.nodes[cs.NodeID] = cs
	g.versions[cs.NodeID]++
	return g.versions[cs.NodeID]
}

// UnregisterNode removes a node from the graph.
func (g *Graph) UnregisterNode(nodeID string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.nodes, nodeID)
	delete(g.versions, nodeID)
}

// GetNode returns a node's capability set.
func (g *Graph) GetNode(nodeID string) *CapabilitySet {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.nodes[nodeID]
}

// NodeCount returns the number of registered nodes.
func (g *Graph) NodeCount() int {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return len(g.nodes)
}

// AllNodes returns all registered capability sets.
func (g *Graph) AllNodes() []*CapabilitySet {
	g.mu.RLock()
	defer g.mu.RUnlock()
	out := make([]*CapabilitySet, 0, len(g.nodes))
	for _, cs := range g.nodes {
		out = append(out, cs)
	}
	return out
}

// FindCandidates finds all nodes that satisfy the given workload requirements,
// scored by how well they match. Returns sorted by score descending.
func (g *Graph) FindCandidates(req WorkloadRequirements) []ScoredNode {
	g.mu.RLock()
	defer g.mu.RUnlock()

	var results []ScoredNode

	for nodeID, cs := range g.nodes {
		// Check exclusions
		excluded := false
		for _, ex := range req.ExcludedNodes {
			if nodeID == ex {
				excluded = true
				break
			}
		}
		if excluded {
			continue
		}

		// Check affinities
		if len(req.AffinityTags) > 0 {
			for k, v := range req.AffinityTags {
				if cap, ok := cs.Get(k); !ok || cap.Value != parseFloat(v) {
					excluded = true
					break
				}
			}
			if excluded {
				continue
			}
		}

		// Score this node against requirements
		score := g.matchScore(cs, req)
		if score > 0 {
			results = append(results, ScoredNode{
				NodeID: nodeID,
				Score:  score,
				Match:  g.matchBreakdown(cs, req),
			})
		}
	}

	sort.Slice(results, func(i, j int) bool {
		return results[i].Score > results[j].Score
	})

	return results
}

// matchScore computes how well a capability set satisfies requirements.
// Returns 0.0-1.0 where 1.0 = perfect match.
func (g *Graph) matchScore(cs *CapabilitySet, req WorkloadRequirements) float64 {
	if len(req.Requirements) == 0 {
		return 1.0 // no requirements = any node works
	}

	totalWeight := 0.0
	weightedScore := 0.0

	for _, r := range req.Requirements {
		cap, ok := cs.Get(r.Capability)
		if !ok {
			continue // missing capability → 0 contribution
		}

		// Score: how well does this node's capability meet the requirement?
		dimScore := 0.0
		if r.IdealValue > 0 && cap.Value >= r.IdealValue {
			dimScore = 1.0
		} else if cap.Value >= r.MinValue && r.IdealValue > 0 {
			dimScore = (cap.Value - r.MinValue) / (r.IdealValue - r.MinValue)
		} else if cap.Value >= r.MinValue {
			dimScore = 1.0
		} else if r.MinValue > 0 {
			dimScore = cap.Value / r.MinValue // partial if below min but available
		}

		dimScore = math.Max(0, math.Min(1, dimScore))
		weightedScore += dimScore * r.Weight
		totalWeight += r.Weight
	}

	if totalWeight == 0 {
		return 0
	}
	return weightedScore / totalWeight
}

// matchBreakdown returns per-requirement match scores for debugging.
func (g *Graph) matchBreakdown(cs *CapabilitySet, req WorkloadRequirements) map[string]float64 {
	breakdown := make(map[string]float64)
	for _, r := range req.Requirements {
		cap, ok := cs.Get(r.Capability)
		if !ok {
			breakdown[r.Capability] = 0
			continue
		}
		score := 0.0
		if r.IdealValue > 0 && cap.Value >= r.IdealValue {
			score = 1.0
		} else if cap.Value >= r.MinValue && r.IdealValue > 0 {
			score = (cap.Value - r.MinValue) / (r.IdealValue - r.MinValue)
		} else if cap.Value >= r.MinValue {
			score = 1.0
		} else if r.MinValue > 0 {
			score = cap.Value / r.MinValue
		}
		breakdown[r.Capability] = math.Max(0, math.Min(1, score))
	}
	return breakdown
}

// parseFloat converts a string to float64 for affinity matching.
func parseFloat(s string) float64 {
	var f float64
	_, _ = fmt.Sscanf(s, "%f", &f)
	return f
}

// ScoredNode pairs a node with its capability match score.
type ScoredNode struct {
	NodeID string             `json:"node_id"`
	Score  float64            `json:"score"`
	Match  map[string]float64 `json:"match,omitempty"`
}

// ── Well-Known Capabilities ──

// Standard capability names for cross-referencing.
const (
	// Compute
	CapCPUCores   = "cpu_cores"
	CapCPUThreads = "cpu_threads"
	CapCPUGHz     = "cpu_ghz"
	CapFP32TFLOPS = "fp32_tflops"
	CapFP16TFLOPS = "fp16_tflops"
	CapINT8TOPS   = "int8_tops"
	CapGPUCount   = "gpu_count"
	CapGPUModel   = "gpu_model"
	CapVRAMGB     = "vram_gb"
	CapTPUCount   = "tpu_count"
	CapNPUCount   = "npu_count"
	CapFPGACount  = "fpga_count"

	// Memory
	CapRAMGB        = "ram_gb"
	CapRAMBandwidth = "ram_bandwidth_gbps"
	CapHBMGB        = "hbm_gb"
	CapCacheL2KB    = "cache_l2_kb"
	CapCacheL3MB    = "cache_l3_mb"

	// Storage
	CapDiskGB        = "disk_gb"
	CapDiskIOPS      = "disk_iops"
	CapDiskBandwidth = "disk_bandwidth_mbps"
	CapNVMeCount     = "nvme_count"

	// Network
	CapNetBandwidth  = "net_bandwidth_gbps"
	CapNetLatencyMs  = "net_latency_ms"
	CapNetJitterMs   = "net_jitter_ms"
	CapNetPacketLoss = "net_packet_loss_pct"

	// Security
	CapTPM          = "has_tpm"
	CapSEV          = "has_amd_sev"
	CapTEE          = "has_tee"
	CapSGX          = "has_intel_sgx"
	CapConfidential = "confidential_compute"

	// Provider
	CapProvider     = "provider"
	CapRegion       = "region"
	CapCostPerHour  = "cost_per_hour"
	CapReliability  = "reliability_score"
	CapProviderTier = "provider_tier"
)
