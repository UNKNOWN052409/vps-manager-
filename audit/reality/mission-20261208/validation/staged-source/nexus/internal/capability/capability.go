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

	"github.com/omega-vps/protocol"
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
	capacity *protocol.CapacityEnvelope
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
	cs.SetObserved(name, typ, value, unit, source, time.Now())
}

// SetObserved retains the producer observation time; it must not be receipt time.
func (cs *CapabilitySet) SetObserved(name string, typ Type, value float64, unit, source string, observedAt time.Time) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	// Typed evidence is authoritative, including an invalid or zero bound.
	if cs.capacity != nil && (name == CapCPUCores || name == CapRAMGB) {
		return
	}
	if cs.Caps == nil {
		cs.Caps = make(map[string]Capability)
	}
	cs.Caps[name] = Capability{
		Type:    typ,
		Name:    name,
		Value:   value,
		Unit:    unit,
		Source:  source,
		Updated: observedAt,
	}
	cs.LastScan = observedAt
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
	isLive   func(string) bool // optional authoritative fleet liveness check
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
	cs = cs.Clone()
	if cs == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.nodes[cs.NodeID] = cs
	g.versions[cs.NodeID]++
}

// UpdateNode replaces an existing node's capabilities (upsert).
// If the node is not yet registered, it is added. Returns the new version.
func (g *Graph) UpdateNode(cs *CapabilitySet) uint64 {
	cs = cs.Clone()
	if cs == nil {
		return 0
	}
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
	return g.nodes[nodeID].Clone()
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
		out = append(out, cs.Clone())
	}
	return out
}

// FindCandidates finds all nodes that satisfy the given workload requirements,
// scored by how well they match. Returns sorted by score descending.
func (g *Graph) FindCandidates(req WorkloadRequirements) []ScoredNode {
	return g.FindCandidatesAt(req, time.Now())
}

// SetNodeLiveness installs an authoritative use-time check. The callback runs
// outside graph locks and must not substitute heartbeat receipt for sample time.
func (g *Graph) SetNodeLiveness(isLive func(string) bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.isLive = isLive
}

// FindCandidatesAt separates hard minima/freshness from weighted preference.
func (g *Graph) FindCandidatesAt(req WorkloadRequirements, now time.Time) []ScoredNode {
	g.mu.RLock()
	isLive := g.isLive
	g.mu.RUnlock()
	nodes := g.AllNodes()
	var results []ScoredNode
	for _, cs := range nodes {
		if !ObservationFresh(cs.LastScan, now) || (isLive != nil && !isLive(cs.NodeID)) {
			continue
		}
		excluded := false
		for _, ex := range req.ExcludedNodes {
			if cs.NodeID == ex {
				excluded = true
				break
			}
		}
		if excluded {
			continue
		}
		for name, value := range req.AffinityTags {
			cap, ok := cs.Get(name)
			var desired float64
			_, err := fmt.Sscanf(value, "%f", &desired)
			if err != nil || !finiteNonnegative(desired) || !ok || !ObservationFresh(cap.Updated, now) || cap.Value != desired {
				excluded = true
				break
			}
		}
		if excluded {
			continue
		}
		score := g.matchScoreAt(cs, req, now)
		if score > 0 {
			results = append(results, ScoredNode{NodeID: cs.NodeID, Score: score, Match: g.matchBreakdownAt(cs, req, now)})
		}
	}
	sort.Slice(results, func(i, j int) bool {
		if results[i].Score == results[j].Score {
			return results[i].NodeID < results[j].NodeID
		}
		return results[i].Score > results[j].Score
	})
	return results
}

func (g *Graph) matchScore(cs *CapabilitySet, req WorkloadRequirements) float64 {
	return g.matchScoreAt(cs, req, time.Now())
}

func (g *Graph) matchScoreAt(cs *CapabilitySet, req WorkloadRequirements, now time.Time) float64 {
	if !ObservationFresh(cs.LastScan, now) {
		return 0
	}
	totalWeight, weightedScore := 0.0, 0.0
	for _, r := range req.Requirements {
		if !validRequirement(r) {
			return 0
		}
		cap, present := cs.Get(r.Capability)
		usable := present && finiteNonnegative(cap.Value) && ObservationFresh(cap.Updated, now)
		if r.MinValue > 0 {
			if !usable || cap.Value < r.MinValue {
				return 0
			}
			var cpu, ram float64
			if r.Capability == CapCPUCores {
				cpu = r.MinValue
			}
			if r.Capability == CapRAMGB {
				ram = r.MinValue
			}
			if err := CheckResourceRequirements(cs.CapacityEnvelope(), cpu, ram, now); err != nil {
				return 0
			}
		}
		// Missing optional evidence contributes zero, but keeps its denominator.
		dimScore := 0.0
		if usable {
			dimScore = dimensionScore(cap.Value, r)
		}
		weightedScore += dimScore * r.Weight
		totalWeight += r.Weight
	}
	if !finiteNonnegative(weightedScore) || !finiteNonnegative(totalWeight) {
		return 0
	}
	if totalWeight == 0 {
		return 1
	} // all hard minima were checked, independent of weights
	return weightedScore / totalWeight
}

func validRequirement(r Requirement) bool {
	return r.Capability != "" && finiteNonnegative(r.MinValue) && finiteNonnegative(r.IdealValue) &&
		finiteNonnegative(r.Weight) && (r.IdealValue == 0 || r.IdealValue >= r.MinValue)
}

func dimensionScore(value float64, r Requirement) float64 {
	if r.IdealValue > 0 {
		return math.Min(1, value/r.IdealValue)
	}
	return 1
}

func (g *Graph) matchBreakdown(cs *CapabilitySet, req WorkloadRequirements) map[string]float64 {
	return g.matchBreakdownAt(cs, req, time.Now())
}

func (g *Graph) matchBreakdownAt(cs *CapabilitySet, req WorkloadRequirements, now time.Time) map[string]float64 {
	out := make(map[string]float64)
	for _, r := range req.Requirements {
		out[r.Capability] = 0
		if cap, ok := cs.Get(r.Capability); ok && validRequirement(r) && finiteNonnegative(cap.Value) && ObservationFresh(cap.Updated, now) && cap.Value >= r.MinValue {
			out[r.Capability] = dimensionScore(cap.Value, r)
		}
	}
	return out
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
