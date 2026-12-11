// Package livingcap implements the Living Capability Graph — each Cell
// continuously accumulates a rich, evolving profile that goes far beyond
// static CPU/RAM/GPU inventory.
//
// Each Cell accumulates:
//   - latency profile: RTT to every other Cell over time
//   - reliability score: uptime, failure frequency, MTBF
//   - failure history: what failed, when, recovery time
//   - thermal behaviour: temperature trends, throttling events
//   - execution history: workloads run, resource usage patterns
//   - cost trend: actual vs advertised cost
//   - workload compatibility: which workloads run well here
//   - migration cost: time/cost to migrate workloads to/from this Cell
//   - cache affinity: what data is cached locally
//   - network affinity: bandwidth and latency to dependent services
//
// The graph is not inventory. It is knowledge.
package livingcap

import (
	"log/slog"
	"math"
	"sync"
	"time"
)

// ── Cell Profile ──

// CellProfile is the complete living profile of a single Cell.
type CellProfile struct {
	mu sync.RWMutex

	// Identity
	ID       string `json:"id"`
	Provider string `json:"provider"`
	Region   string `json:"region"`

	// Static resources (discovered once, rarely changes)
	CPUCount    int     `json:"cpu_count"`
	RAMGB       float64 `json:"ram_gb"`
	GPUModel    string  `json:"gpu_model,omitempty"`
	VRAMGB      float64 `json:"vram_gb,omitempty"`
	Interconnect string `json:"interconnect,omitempty"` // "nvlink", "pcie", "infiniband"
	DiskGB      float64 `json:"disk_gb"`
	BandwidthGB float64 `json:"bandwidth_gb"`

	// ── Living Metrics (continuously updated) ──

	// Reliability
	UptimePercent   float64   `json:"uptime_pct"` // rolling 30d
	MTBFHours       float64   `json:"mtbf_hours"` // mean time between failures
	FailureCount    int       `json:"failure_count"`
	LastFailure     time.Time `json:"last_failure,omitempty"`
	AvgRecoverySecs float64   `json:"avg_recovery_secs"`

	// Performance
	AvgCPUPercent  float64 `json:"avg_cpu_pct"` // rolling 7d
	AvgRAMPercent  float64 `json:"avg_ram_pct"`
	PeakCPUPercent float64 `json:"peak_cpu_pct"`
	PeakRAMPercent float64 `json:"peak_ram_pct"`
	CPUScore       float64 `json:"cpu_score"` // synthetic benchmark score
	DiskIOPS       float64 `json:"disk_iops"`
	NetworkMbps    float64 `json:"network_mbps"`

	// Cost
	AdvertisedCost float64 `json:"advertised_cost_per_hour"`
	ActualCost     float64 `json:"actual_cost_per_hour"` // after spot pricing, discounts
	CostTrend      float64 `json:"cost_trend"`           // positive = getting expensive

	// Thermal
	AvgTempC       float64 `json:"avg_temp_c"`
	MaxTempC       float64 `json:"max_temp_c"`
	ThrottleEvents int     `json:"throttle_events"`

	// Compatibility scores (0.0-1.0)
	WorkloadScores   map[string]float64 `json:"workload_scores"` // workload type → score
	GPUCompatibility float64            `json:"gpu_compatibility"`
	CacheAffinity    []string           `json:"cache_affinity"`   // object IDs cached here
	NetworkAffinity  map[string]float64 `json:"network_affinity"` // peer Cell ID → affinity score

	// Migration
	AvgMigrateInSecs  float64 `json:"avg_migrate_in_secs"`
	AvgMigrateOutSecs float64 `json:"avg_migrate_out_secs"`

	// Timing
	FirstSeen   time.Time `json:"first_seen"`
	LastUpdated time.Time `json:"last_updated"`
	LastPulse   time.Time `json:"last_pulse"`
}

// NewCellProfile creates a new living profile for a Cell.
func NewCellProfile(id, provider, region string) *CellProfile {
	return &CellProfile{
		ID:              id,
		Provider:        provider,
		Region:          region,
		UptimePercent:   100.0,
		WorkloadScores:  make(map[string]float64),
		NetworkAffinity: make(map[string]float64),
		FirstSeen:       time.Now(),
		LastUpdated:     time.Now(),
		LastPulse:       time.Now(),
	}
}

// RecordPulse updates the profile from a Cell pulse.
func (cp *CellProfile) RecordPulse(cpuPct, ramPct float64) {
	cp.mu.Lock()
	defer cp.mu.Unlock()

	// EWMA smooth CPU and RAM
	alpha := 0.3
	cp.AvgCPUPercent = alpha*cpuPct + (1-alpha)*cp.AvgCPUPercent
	cp.AvgRAMPercent = alpha*ramPct + (1-alpha)*cp.AvgRAMPercent

	if cpuPct > cp.PeakCPUPercent {
		cp.PeakCPUPercent = cpuPct
	}
	if ramPct > cp.PeakRAMPercent {
		cp.PeakRAMPercent = ramPct
	}

	cp.LastPulse = time.Now()
	cp.LastUpdated = time.Now()
}

// RecordFailure updates reliability metrics after a failure.
func (cp *CellProfile) RecordFailure(downtimeSecs float64) {
	cp.mu.Lock()
	defer cp.mu.Unlock()

	cp.FailureCount++
	lastFailure := cp.LastFailure // save before overwriting
	cp.LastFailure = time.Now()

	// Update MTBF using the previous failure time
	if cp.FailureCount > 1 {
		uptimeHours := time.Since(lastFailure).Hours()
		cp.MTBFHours = (cp.MTBFHours*float64(cp.FailureCount-1) + uptimeHours) / float64(cp.FailureCount)
	}

	// Update recovery time
	cp.AvgRecoverySecs = (cp.AvgRecoverySecs*float64(cp.FailureCount-1) + downtimeSecs) / float64(cp.FailureCount)

	// Update uptime percent
	cp.UptimePercent = math.Max(0, cp.UptimePercent-downtimeSecs/86400)
}

// RecordMigration updates migration cost metrics.
func (cp *CellProfile) RecordMigration(direction string, durationSecs float64) {
	cp.mu.Lock()
	defer cp.mu.Unlock()

	switch direction {
	case "in":
		cp.AvgMigrateInSecs = 0.7*cp.AvgMigrateInSecs + 0.3*durationSecs
	case "out":
		cp.AvgMigrateOutSecs = 0.7*cp.AvgMigrateOutSecs + 0.3*durationSecs
	}

	// Migration is expensive, slightly reduce uptime
	cp.UptimePercent = math.Max(90, cp.UptimePercent-durationSecs/864000)
}

// SetWorkloadScore records how well this Cell runs a specific workload type.
func (cp *CellProfile) SetWorkloadScore(workloadType string, score float64) {
	cp.mu.Lock()
	defer cp.mu.Unlock()
	cp.WorkloadScores[workloadType] = math.Max(0, math.Min(1, score))
}

// GetWorkloadScore returns the compatibility score for a workload type.
func (cp *CellProfile) GetWorkloadScore(workloadType string) float64 {
	cp.mu.RLock()
	defer cp.mu.RUnlock()
	return cp.WorkloadScores[workloadType]
}

// RecordCost updates the cost tracking.
func (cp *CellProfile) RecordCost(actualCost float64) {
	cp.mu.Lock()
	defer cp.mu.Unlock()

	if cp.ActualCost == 0 {
		cp.ActualCost = actualCost
		return
	}

	// Track cost trend
	prevCost := cp.ActualCost
	cp.ActualCost = 0.7*cp.ActualCost + 0.3*actualCost
	cp.CostTrend = cp.ActualCost - prevCost
}

// CellProfileSnapshot is a thread-safe copy of CellProfile without the mutex.
type CellProfileSnapshot struct {
	ID       string `json:"id"`
	Provider string `json:"provider"`
	Region   string `json:"region"`

	CPUCount    int     `json:"cpu_count"`
	RAMGB       float64 `json:"ram_gb"`
	GPUModel     string  `json:"gpu_model,omitempty"`
	VRAMGB       float64 `json:"vram_gb,omitempty"`
	Interconnect string  `json:"interconnect,omitempty"`
	DiskGB       float64 `json:"disk_gb"`
	BandwidthGB  float64 `json:"bandwidth_gb"`

	UptimePercent     float64            `json:"uptime_pct"`
	MTBFHours         float64            `json:"mtbf_hours"`
	FailureCount      int                `json:"failure_count"`
	LastFailure       time.Time          `json:"last_failure,omitempty"`
	AvgRecoverySecs   float64            `json:"avg_recovery_secs"`
	AvgCPUPercent     float64            `json:"avg_cpu_pct"`
	AvgRAMPercent     float64            `json:"avg_ram_pct"`
	PeakCPUPercent    float64            `json:"peak_cpu_pct"`
	PeakRAMPercent    float64            `json:"peak_ram_pct"`
	AdvertisedCost    float64            `json:"advertised_cost_per_hour"`
	ActualCost        float64            `json:"actual_cost_per_hour"`
	CostTrend         float64            `json:"cost_trend"`
	AvgTempC          float64            `json:"avg_temp_c"`
	MaxTempC          float64            `json:"max_temp_c"`
	ThrottleEvents    int                `json:"throttle_events"`
	WorkloadScores    map[string]float64 `json:"workload_scores"`
	GPUCompatibility  float64            `json:"gpu_compatibility"`
	AvgMigrateInSecs  float64            `json:"avg_migrate_in_secs"`
	AvgMigrateOutSecs float64            `json:"avg_migrate_out_secs"`
	FirstSeen         time.Time          `json:"first_seen"`
	LastUpdated       time.Time          `json:"last_updated"`
	LastPulse         time.Time          `json:"last_pulse"`
}

// GetWorkloadScore returns the score for a workload type from the snapshot.
func (s *CellProfileSnapshot) GetWorkloadScore(workloadType string) float64 {
	if s.WorkloadScores != nil {
		if score, ok := s.WorkloadScores[workloadType]; ok {
			return score
		}
	}
	return 0.5
}

// Snapshot returns a thread-safe copy of the profile data without the mutex.
func (cp *CellProfile) Snapshot() CellProfileSnapshot {
	cp.mu.RLock()
	defer cp.mu.RUnlock()
	return CellProfileSnapshot{
		ID:                cp.ID,
		Provider:          cp.Provider,
		Region:            cp.Region,
		CPUCount:          cp.CPUCount,
		RAMGB:             cp.RAMGB,
		GPUModel:          cp.GPUModel,
		VRAMGB:            cp.VRAMGB,
		Interconnect:      cp.Interconnect,
		DiskGB:            cp.DiskGB,
		BandwidthGB:       cp.BandwidthGB,
		UptimePercent:     cp.UptimePercent,
		MTBFHours:         cp.MTBFHours,
		FailureCount:      cp.FailureCount,
		LastFailure:       cp.LastFailure,
		AvgRecoverySecs:   cp.AvgRecoverySecs,
		AvgCPUPercent:     cp.AvgCPUPercent,
		AvgRAMPercent:     cp.AvgRAMPercent,
		PeakCPUPercent:    cp.PeakCPUPercent,
		PeakRAMPercent:    cp.PeakRAMPercent,
		AdvertisedCost:    cp.AdvertisedCost,
		ActualCost:        cp.ActualCost,
		CostTrend:         cp.CostTrend,
		AvgTempC:          cp.AvgTempC,
		MaxTempC:          cp.MaxTempC,
		ThrottleEvents:    cp.ThrottleEvents,
		WorkloadScores:    cp.WorkloadScores,
		GPUCompatibility:  cp.GPUCompatibility,
		AvgMigrateInSecs:  cp.AvgMigrateInSecs,
		AvgMigrateOutSecs: cp.AvgMigrateOutSecs,
		FirstSeen:         cp.FirstSeen,
		LastUpdated:       cp.LastUpdated,
		LastPulse:         cp.LastPulse,
	}
}

// ── Living Capability Graph ──

// Graph is the complete living capability graph across all Cells.
type Graph struct {
	mu            sync.RWMutex
	cells         map[string]*CellProfile
	workloadIndex map[string][]string // workload type → list of capable Cell IDs
	onUpdate      func(cellID string)
}

// NewGraph creates a living capability graph.
func NewGraph() *Graph {
	return &Graph{
		cells:         make(map[string]*CellProfile),
		workloadIndex: make(map[string][]string),
	}
}

// RegisterCell adds a new Cell to the graph.
func (g *Graph) RegisterCell(id, provider, region string) *CellProfile {
	g.mu.Lock()
	defer g.mu.Unlock()

	profile := NewCellProfile(id, provider, region)
	g.cells[id] = profile

	slog.Info("Cell registered", "id", id, "provider", provider, "region", region)
	return profile
}

// GetCell returns the profile for a Cell.
func (g *Graph) GetCell(id string) *CellProfile {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.cells[id]
}

// AllCells returns all Cell profiles.
func (g *Graph) AllCells() []*CellProfile {
	g.mu.RLock()
	defer g.mu.RUnlock()
	out := make([]*CellProfile, 0, len(g.cells))
	for _, cp := range g.cells {
		out = append(out, cp)
	}
	return out
}

// RemoveCell removes a Cell from the graph.
func (g *Graph) RemoveCell(id string) {
	g.mu.Lock()
	defer g.mu.Unlock()

	delete(g.cells, id)
	// Clean up workload index
	for wt, cells := range g.workloadIndex {
		filtered := make([]string, 0, len(cells))
		for _, cid := range cells {
			if cid != id {
				filtered = append(filtered, cid)
			}
		}
		g.workloadIndex[wt] = filtered
	}
	slog.Info("Cell removed", "id", id)
}

// OnUpdate registers a callback when any Cell profile is updated.
func (g *Graph) OnUpdate(fn func(cellID string)) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.onUpdate = fn
}

// FindBest returns the best Cells for a workload type, sorted by score.
func (g *Graph) FindBest(workloadType string, maxResults int) []CellProfileSnapshot {
	g.mu.RLock()
	cells := make([]*CellProfile, 0, len(g.cells))
	for _, cp := range g.cells {
		cells = append(cells, cp)
	}
	g.mu.RUnlock()

	// Score and sort
	type scored struct {
		profile CellProfileSnapshot
		score   float64
	}
	var scoredCells []scored

	for _, cp := range cells {
		s := cp.GetWorkloadScore(workloadType)
		// Boost by uptime and capability
		s *= cp.Snapshot().UptimePercent / 100.0
		scoredCells = append(scoredCells, scored{profile: cp.Snapshot(), score: s})
	}

	// Sort by score descending (simple bubble sort for small N)
	for i := 0; i < len(scoredCells); i++ {
		for j := i + 1; j < len(scoredCells); j++ {
			if scoredCells[j].score > scoredCells[i].score {
				scoredCells[i], scoredCells[j] = scoredCells[j], scoredCells[i]
			}
		}
	}

	if maxResults > len(scoredCells) {
		maxResults = len(scoredCells)
	}

	out := make([]CellProfileSnapshot, 0, maxResults)
	for i := 0; i < maxResults; i++ {
		out = append(out, scoredCells[i].profile)
	}
	return out
}

// Stats returns graph statistics.
func (g *Graph) Stats() map[string]interface{} {
	g.mu.RLock()
	defer g.mu.RUnlock()

	totalCPU := 0
	totalRAM := 0.0
	totalGPU := 0
	avgUptime := 0.0

	for _, cp := range g.cells {
		s := cp.Snapshot()
		totalCPU += s.CPUCount
		totalRAM += s.RAMGB
		if s.GPUModel != "" {
			totalGPU++
		}
		avgUptime += s.UptimePercent
	}

	if len(g.cells) > 0 {
		avgUptime /= float64(len(g.cells))
	}

	return map[string]interface{}{
		"total_cells":    len(g.cells),
		"total_cpu":      totalCPU,
		"total_ram_gb":   totalRAM,
		"total_gpu":      totalGPU,
		"avg_uptime_pct": math.Round(avgUptime*10) / 10,
		"workload_types": len(g.workloadIndex),
	}
}
