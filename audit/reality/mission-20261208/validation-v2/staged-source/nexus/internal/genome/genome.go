// Package genome implements the Execution Genome — each application gets its own
// long-term profile that grows smarter with every execution.
//
// The Genome stores:
//   - CPU behaviour: typical CPU usage patterns, burst characteristics
//   - IO behaviour: read/write patterns, disk usage
//   - GPU affinity: whether it benefits from GPU, required VRAM
//   - Provider affinity: which providers run it best/cheapest
//   - Migration history: how many times migrated, why
//   - Startup profile: time to first byte, warm-up duration
//   - Failure signatures: common failure modes for this workload
//   - Cache profile: data locality needs, cache hit rates
//   - Scheduling history: where it ran, how it performed
//
// Every execution improves the genome.
package genome

import (
	"log/slog"
	"math"
	"sync"
	"time"
)

// ── Execution Signature ──

// ExecSignature captures the essential characteristics of a single execution.
type ExecSignature struct {
	WorkloadID    string    `json:"workload_id"`
	WorkloadType  string    `json:"workload_type"` // "train", "serve", "batch", "interactive"
	CellID        string    `json:"cell_id"`
	DurationMs    int64     `json:"duration_ms"`
	CPUAvg        float64   `json:"cpu_avg"`
	CPUPeak       float64   `json:"cpu_peak"`
	RAMAvgMB      float64   `json:"ram_avg_mb"`
	RAMPeakMB     float64   `json:"ram_peak_mb"`
	GPUUsed       bool      `json:"gpu_used"`
	VRAMUsedMB    float64   `json:"vram_used_mb"`
	DiskReadMB    float64   `json:"disk_read_mb"`
	DiskWriteMB   float64   `json:"disk_write_mb"`
	NetworkInMB   float64   `json:"network_in_mb"`
	NetworkOutMB  float64   `json:"network_out_mb"`
	CostUSD       float64   `json:"cost_usd"`
	Failed        bool      `json:"failed"`
	FailureReason string    `json:"failure_reason,omitempty"`
	StartupMs     int64     `json:"startup_ms"`     // time until first meaningful output
	CacheHitRate  float64   `json:"cache_hit_rate"` // 0.0-1.0
	Timestamp     time.Time `json:"timestamp"`
}

// ── Execution Genome ──

// Genome is the complete learned profile for a single application/workload.
type Genome struct {
	mu sync.RWMutex

	// Identity
	WorkloadID   string `json:"workload_id"`
	WorkloadType string `json:"workload_type"`
	Label        string `json:"label"`

	// ── Learned Behavioural Profile ──

	// CPU profile
	CPUAvg     float64 `json:"cpu_avg"`      // typical CPU usage
	CPUPeakAvg float64 `json:"cpu_peak_avg"` // typical peak CPU
	CPUBurst   bool    `json:"cpu_burst"`    // true if CPU usage is bursty

	// RAM profile
	RAMAvgMB  float64 `json:"ram_avg_mb"`
	RAMPeakMB float64 `json:"ram_peak_mb"`

	// GPU profile
	GPURequired    bool    `json:"gpu_required"`
	GPUPreferred   bool    `json:"gpu_preferred"` // runs better with GPU
	VRAMRequiredMB float64 `json:"vram_required_mb"`

	// IO profile
	DiskReadAvgMB  float64 `json:"disk_read_avg_mb"`
	DiskWriteAvgMB float64 `json:"disk_write_avg_mb"`
	IONetwork      bool    `json:"io_network"` // true if network IO intensive
	IODisk         bool    `json:"io_disk"`    // true if disk IO intensive

	// Startup
	AvgStartupMs     int64 `json:"avg_startup_ms"`
	WarmupDurationMs int64 `json:"warmup_duration_ms"` // time until performance stabilizes

	// Reliability
	ExecCount     int     `json:"exec_count"`
	FailCount     int     `json:"fail_count"`
	SuccessRate   float64 `json:"success_rate"`
	AvgCostUSD    float64 `json:"avg_cost_usd"`
	AvgDurationMs int64   `json:"avg_duration_ms"`

	// Provider affinity: provider name → performance ratio (1.0 = baseline)
	ProviderAffinity map[string]float64 `json:"provider_affinity"`

	// Cell affinity: cell ID → performance score
	CellAffinity map[string]float64 `json:"cell_affinity"`

	// Failure signatures: failure reason → count
	FailureSignatures map[string]int `json:"failure_signatures"`

	// Cache profile
	CacheHitRateAvg float64  `json:"cache_hit_rate_avg"`
	DataAffinity    []string `json:"data_affinity"` // data objects this workload uses

	// Scheduling history
	LastExecuted time.Time `json:"last_executed"`
	LastCellID   string    `json:"last_cell_id"`
	BestCellID   string    `json:"best_cell_id"` // cell with best performance
}

// NewGenome creates a new execution genome for a workload.
func NewGenome(workloadID, workloadType, label string) *Genome {
	return &Genome{
		WorkloadID:        workloadID,
		WorkloadType:      workloadType,
		Label:             label,
		ProviderAffinity:  make(map[string]float64),
		CellAffinity:      make(map[string]float64),
		FailureSignatures: make(map[string]int),
		SuccessRate:       1.0,
	}
}

// ObserveExecution updates the genome with an execution signature.
// This is the "every execution improves the genome" loop.
func (g *Genome) ObserveExecution(sig ExecSignature) {
	g.mu.Lock()
	defer g.mu.Unlock()

	g.ExecCount++

	// ── CPU Profile ──
	alpha := 0.3
	if g.CPUAvg == 0 {
		g.CPUAvg = sig.CPUAvg
		g.CPUPeakAvg = sig.CPUPeak
	} else {
		g.CPUAvg = alpha*sig.CPUAvg + (1-alpha)*g.CPUAvg
		g.CPUPeakAvg = math.Max(g.CPUPeakAvg, sig.CPUPeak)
	}

	// Detect burstiness: if peak >> average, it's bursty
	if g.CPUAvg > 0 && sig.CPUPeak > g.CPUAvg*3 {
		g.CPUBurst = true
	}

	// ── RAM Profile ──
	if g.RAMAvgMB == 0 {
		g.RAMAvgMB = sig.RAMAvgMB
		g.RAMPeakMB = sig.RAMPeakMB
	} else {
		g.RAMAvgMB = alpha*sig.RAMAvgMB + (1-alpha)*g.RAMAvgMB
		g.RAMPeakMB = math.Max(g.RAMPeakMB, sig.RAMPeakMB)
	}

	// ── GPU Profile ──
	if sig.GPUUsed {
		g.GPUPreferred = true
		if g.VRAMRequiredMB == 0 {
			g.VRAMRequiredMB = sig.VRAMUsedMB
		} else {
			g.VRAMRequiredMB = math.Max(g.VRAMRequiredMB, sig.VRAMUsedMB)
		}
	}

	// ── IO Profile ──
	if g.DiskReadAvgMB == 0 {
		g.DiskReadAvgMB = sig.DiskReadMB
		g.DiskWriteAvgMB = sig.DiskWriteMB
	} else {
		g.DiskReadAvgMB = alpha*sig.DiskReadMB + (1-alpha)*g.DiskReadAvgMB
		g.DiskWriteAvgMB = alpha*sig.DiskWriteMB + (1-alpha)*g.DiskWriteAvgMB
	}
	if sig.DiskReadMB+sig.DiskWriteMB > 100 {
		g.IODisk = true
	}
	if sig.NetworkInMB+sig.NetworkOutMB > 100 {
		g.IONetwork = true
	}

	// ── Startup ──
	if g.AvgStartupMs == 0 {
		g.AvgStartupMs = sig.StartupMs
	} else {
		g.AvgStartupMs = int64(alpha*float64(sig.StartupMs) + (1-alpha)*float64(g.AvgStartupMs))
	}

	// ── Reliability ──
	if sig.Failed {
		g.FailCount++
		g.FailureSignatures[sig.FailureReason]++
	}
	g.SuccessRate = float64(g.ExecCount-g.FailCount) / float64(g.ExecCount)

	// ── Duration & Cost ──
	if g.AvgDurationMs == 0 {
		g.AvgDurationMs = sig.DurationMs
		g.AvgCostUSD = sig.CostUSD
	} else {
		g.AvgDurationMs = int64(alpha*float64(sig.DurationMs) + (1-alpha)*float64(g.AvgDurationMs))
		g.AvgCostUSD = alpha*sig.CostUSD + (1-alpha)*g.AvgCostUSD
	}

	// ── Cell Affinity ──
	perfScore := 1.0
	if sig.Failed {
		perfScore = 0.0
	} else if sig.DurationMs > 0 && g.AvgDurationMs > 0 {
		// If faster than average, good score
		perfScore = math.Min(1.5, float64(g.AvgDurationMs)/float64(sig.DurationMs))
	}
	g.CellAffinity[sig.CellID] = perfScore

	// Update best cell
	if !sig.Failed && (g.BestCellID == "" || g.CellAffinity[sig.CellID] > g.CellAffinity[g.BestCellID]) {
		g.BestCellID = sig.CellID
	}

	// ── Cache Profile ──
	if g.CacheHitRateAvg == 0 {
		g.CacheHitRateAvg = sig.CacheHitRate
	} else {
		g.CacheHitRateAvg = alpha*sig.CacheHitRate + (1-alpha)*g.CacheHitRateAvg
	}

	g.LastExecuted = sig.Timestamp
	g.LastCellID = sig.CellID

	slog.Info("Genome updated",
		"workload", g.WorkloadID[:min(8, len(g.WorkloadID))],
		"executions", g.ExecCount,
		"success_pct", g.SuccessRate*100,
		"avg_cost", g.AvgCostUSD)
}

// Recommend returns a recommendation for where to run this workload next.
// Uses the genome to suggest the best Cell and any constraints.
func (g *Genome) Recommend() (bestCellID string, requiresGPU bool, minVRAMMB float64) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.BestCellID, g.GPURequired || g.GPUPreferred, g.VRAMRequiredMB
}

// Profile returns a summary of the genome for API responses.
func (g *Genome) Profile() map[string]interface{} {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return map[string]interface{}{
		"workload_id":        g.WorkloadID,
		"workload_type":      g.WorkloadType,
		"label":              g.Label,
		"exec_count":         g.ExecCount,
		"success_rate":       math.Round(g.SuccessRate*1000) / 10,
		"avg_cost_usd":       math.Round(g.AvgCostUSD*10000) / 10000,
		"avg_duration_ms":    g.AvgDurationMs,
		"avg_startup_ms":     g.AvgStartupMs,
		"cpu_avg":            math.Round(g.CPUAvg*10) / 10,
		"cpu_bursty":         g.CPUBurst,
		"ram_avg_mb":         math.Round(g.RAMAvgMB),
		"gpu_preferred":      g.GPUPreferred,
		"gpu_required":       g.GPURequired,
		"vram_mb":            math.Round(g.VRAMRequiredMB),
		"io_disk":            g.IODisk,
		"io_network":         g.IONetwork,
		"best_cell":          g.BestCellID,
		"failure_signatures": g.FailureSignatures,
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// ── Genome Registry ──

// Registry manages all execution genomes.
type Registry struct {
	mu      sync.RWMutex
	genomes map[string]*Genome // workload ID → genome
}

// NewRegistry creates a genome registry.
func NewRegistry() *Registry {
	return &Registry{
		genomes: make(map[string]*Genome),
	}
}

// GetOrCreate retrieves or creates a genome for a workload.
func (r *Registry) GetOrCreate(workloadID, workloadType, label string) *Genome {
	r.mu.Lock()
	defer r.mu.Unlock()
	if g, ok := r.genomes[workloadID]; ok {
		return g
	}
	g := NewGenome(workloadID, workloadType, label)
	r.genomes[workloadID] = g
	return g
}

// Get retrieves an existing genome.
func (r *Registry) Get(workloadID string) *Genome {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.genomes[workloadID]
}

// All returns all genomes.
func (r *Registry) All() []*Genome {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]*Genome, 0, len(r.genomes))
	for _, g := range r.genomes {
		out = append(out, g)
	}
	return out
}

// Stats returns registry statistics.
func (r *Registry) Stats() map[string]interface{} {
	r.mu.RLock()
	defer r.mu.RUnlock()

	totalExeс := 0
	totalFail := 0
	for _, g := range r.genomes {
		totalExeс += g.ExecCount
		totalFail += g.FailCount
	}

	return map[string]interface{}{
		"total_genomes":    len(r.genomes),
		"total_executions": totalExeс,
		"total_failures":   totalFail,
	}
}
