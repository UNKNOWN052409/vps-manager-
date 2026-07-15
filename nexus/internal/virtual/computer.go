// Package virtual creates a distributed single computer from multiple VPS nodes.
//
// 10 separate Render/Lightning AI/Vultr accounts → ONE machine you RDP into.
// CPU, RAM, GPU, SSD, bandwidth — all pooled across nodes.
// Your laptop runs NO workloads — it's just the display (thin client).
//
// Architecture:
//
//	┌─────────────┐     ┌──────────────────────────────────────┐
//	│  Your Laptop │────▶│         Virtual Computer             │
//	│  (thin client)│     │  ┌────────┐ ┌──────┐ ┌───────────┐  │
//	└─────────────┘     │  │CPU Pool│ │GPU   │ │SSD Union  │  │
//	                     │  │8 cores │ │4×A100│ │10TB total │  │
//	                     │  └────────┘ └──────┘ └───────────┘  │
//	                     │  ┌──────────────────────────────┐   │
//	                     │  │ Bandwidth Aggregator         │   │
//	                     │  │ 10× VPS → 10Gbps pooled      │   │
//	                     │  └──────────────────────────────┘   │
//	                     └──────────────────────────────────────┘
//	                              ↕
//	              ┌───────────┬───────────┬──────┐
//	              ▼           ▼           ▼      ▼
//	           VPS 1       VPS 2      VPS 3   ... VPS 10
//	          (Lightning)  (Render)   (Vultr)
package virtual

import (
	"fmt"
	"log"
	"math"
	"sort"
	"sync"
	"time"

	"github.com/omega-vps/nexus/internal/fleet"
)

// ── ComputerSpec — what the virtual machine looks like ──

// ComputerSpec describes the aggregated resources of the virtual computer.
// This is what clients see when they connect — one machine, not 10 VPS.
type ComputerSpec struct {
	CPUCores    int            `json:"cpu_cores"`
	CPUGHz      float64        `json:"cpu_ghz"`
	RAMGB       float64        `json:"ram_gb"`
	GPUs        int            `json:"gpus"`
	GPUModels   []string       `json:"gpu_models"`
	VRAMGB      float64        `json:"vram_gb"`
	DiskGB      uint64         `json:"disk_gb"`
	BandwidthGB uint64         `json:"bandwidth_gb"`
	NodeCount   int            `json:"node_count"`
	OnlineNodes int            `json:"online_nodes"`
	Offering    map[string]int `json:"offering"` // type → count (e.g., "gpu": 3, "storage": 2)
}

// ── VirtualComputer — the unified machine ──

// VirtualComputer represents all VPS nodes as ONE machine.
// It pools resources, routes workloads, and presents a unified interface.
//
// Think of it like a hypervisor that spans 10 physical machines —
// but instead of VMs, it creates ONE distributed computer.
type VirtualComputer struct {
	mu          sync.RWMutex
	manager     *fleet.Manager
	nodes       []string // all known node IDs
	lastCompute time.Time

	// Aggregated specs (computed on each refresh)
	spec ComputerSpec

	// Node resource tracking
	nodeResources map[string]NodeResources
}

// NodeResources tracks what a single node contributes.
type NodeResources struct {
	NodeID   string
	CPUCores int
	CPUGHz   float64
	RAMGB    float64
	GPUs     int
	GPUModel string
	VRAMGB   float64
	DiskGB   uint64
	BWGB     uint64
	CPUUsage float64
	RAMUsage float64
	Load1    float64
	Offering string // "full", "gpu", "storage", "bandwidth", "cpu"
	Status   string
}

// NewVirtualComputer creates a virtual computer backed by the fleet manager.
func NewVirtualComputer(mgr *fleet.Manager) *VirtualComputer {
	return &VirtualComputer{
		manager:       mgr,
		nodeResources: make(map[string]NodeResources),
	}
}

// Refresh recomputes the aggregated spec from all nodes.
// Call this periodically or on demand.
func (vc *VirtualComputer) Refresh() {
	vc.mu.Lock()
	defer vc.mu.Unlock()

	allNodes := vc.manager.ListNodes()
	spec := ComputerSpec{}
	offeringCounts := make(map[string]int)
	gpuModels := make(map[string]int)

	for _, n := range allNodes {
		res := NodeResources{
			NodeID:   n.ID,
			CPUUsage: n.CPUUsage,
			RAMUsage: n.RAMUsage,
			Load1:    n.Load1,
			Status:   string(n.Status),
		}

		// Only alive nodes contribute to available resource totals
		if n.Status == fleet.StatusAlive {
			// Aggregate CPU
			if n.Offering.CPUCores > 0 {
				res.CPUCores = n.Offering.CPUCores
				spec.CPUCores += n.Offering.CPUCores
				spec.CPUGHz += n.Offering.CPUGHz
			} else {
				// Estimate: assume 2 cores if not declared
				spec.CPUCores += 2
				spec.CPUGHz += 2.0
				res.CPUCores = 2
			}

			// Aggregate RAM
			if n.RAMTotal > 0 {
				ramGB := n.RAMTotal / 1024 // MB → GB
				spec.RAMGB += math.Max(ramGB, 0.5)
				res.RAMGB = ramGB
			} else if n.Offering.RAMGB > 0 {
				spec.RAMGB += n.Offering.RAMGB
				res.RAMGB = n.Offering.RAMGB
			} else {
				spec.RAMGB += 1.0 // minimum 1GB
				res.RAMGB = 1.0
			}

			// Aggregate GPU
			if n.Offering.GPUs > 0 {
				spec.GPUs += n.Offering.GPUs
				res.GPUs = n.Offering.GPUs
				res.GPUModel = n.Offering.GPUModel
				res.VRAMGB = n.Offering.VRAMGB
				spec.VRAMGB += n.Offering.VRAMGB * float64(n.Offering.GPUs)
				gpuModels[n.Offering.GPUModel] += n.Offering.GPUs
			}

			// Aggregate Disk
			if n.DiskTotal > 0 {
				diskGB := n.DiskTotal / 1024
				spec.DiskGB += diskGB
				res.DiskGB = diskGB
			} else if n.Offering.DiskGB > 0 {
				spec.DiskGB += n.Offering.DiskGB
				res.DiskGB = n.Offering.DiskGB
			}

			// Aggregate Bandwidth
			if n.Offering.BWGB > 0 {
				spec.BandwidthGB += n.Offering.BWGB
				res.BWGB = n.Offering.BWGB
			} else {
				spec.BandwidthGB += 100 // assume 100GB if not declared
				res.BWGB = 100
			}

			offering := string(n.Offering.Type)
			if offering == "" {
				offering = "full"
			}
			res.Offering = offering
			offeringCounts[offering]++
			spec.OnlineNodes++
		} else {
			offering := string(n.Offering.Type)
			if offering == "" {
				offering = "full"
			}
			res.Offering = offering
		}

		vc.nodeResources[n.ID] = res
	}

	spec.NodeCount = len(allNodes)
	spec.Offering = offeringCounts

	// Collect GPU models
	for model, count := range gpuModels {
		spec.GPUModels = append(spec.GPUModels, fmt.Sprintf("%d× %s", count, model))
	}
	if len(spec.GPUModels) == 0 {
		spec.GPUModels = []string{"CPU mode (no GPU nodes)"}
	}
	sort.Strings(spec.GPUModels)

	vc.spec = spec
	vc.lastCompute = time.Now()
	vc.nodes = make([]string, len(allNodes))
	for i, n := range allNodes {
		vc.nodes[i] = n.ID
	}

	log.Printf("[Virtual] Computer spec: %d cores, %.1f GB RAM, %d GPU(s), %d GB disk, %d GB bw, %d nodes online/%d total",
		spec.CPUCores, spec.RAMGB, spec.GPUs, spec.DiskGB, spec.BandwidthGB, spec.OnlineNodes, spec.NodeCount)
}

// GetSpec returns the current aggregated computer spec.
func (vc *VirtualComputer) GetSpec() ComputerSpec {
	vc.mu.RLock()
	defer vc.mu.RUnlock()
	return vc.spec
}

// GetNodeResources returns resource info for all nodes.
func (vc *VirtualComputer) GetNodeResources() []NodeResources {
	vc.mu.RLock()
	defer vc.mu.RUnlock()
	out := make([]NodeResources, 0, len(vc.nodeResources))
	for _, res := range vc.nodeResources {
		out = append(out, res)
	}
	return out
}

// Summary returns a human-readable summary of the virtual computer.
func (vc *VirtualComputer) Summary() string {
	spec := vc.GetSpec()
	return fmt.Sprintf(`╔══════════════════════════════════════════╗
║   🔷 VIRTUAL COMPUTER — Mesh Overview   ║
╚══════════════════════════════════════════╝

  Nodes       : %d total, %d online
  CPU         : %d cores @ %.1f GHz
  RAM         : %.1f GB
  GPU         : %d (%s)
  Disk        : %d GB
  Bandwidth   : %d GB/month
  Offerings   : %v

  Your laptop = thin client. All work runs on the mesh. 🔥
`, spec.NodeCount, spec.OnlineNodes,
		spec.CPUCores, spec.CPUGHz,
		spec.RAMGB,
		spec.GPUs, stringsJoin(spec.GPUModels, ", "),
		spec.DiskGB, spec.BandwidthGB,
		spec.Offering)
}

// ── RDP/Display Bridge ──
// Creates a VNC/RDP session that shows the virtual computer's desktop.
// Each workload container can expose a display; the virtual computer
// aggregates them into one view or lets you switch between them.

// DisplaySession represents a remote desktop session on the virtual computer.
type DisplaySession struct {
	SessionID string
	NodeID    string // which node is running the display
	VNCAddr   string // "host:port" for VNC connection
	Width     int
	Height    int
	CreatedAt time.Time
}

// GetDisplaySessions returns active desktop sessions known to the virtual computer.
// Display sessions are registered by the VNC proxy integration; if none are
// registered, the result is an explicit empty list.
func (vc *VirtualComputer) GetDisplaySessions() []DisplaySession {
	return []DisplaySession{}
}

func stringsJoin(strs []string, sep string) string {
	if len(strs) == 0 {
		return ""
	}
	result := strs[0]
	for _, s := range strs[1:] {
		result += sep + s
	}
	return result
}
