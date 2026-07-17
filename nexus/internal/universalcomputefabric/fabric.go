// Package universalcomputefabric implements the Universal Compute Fabric —
// the top-level orchestration layer that makes every compute resource (VPS,
// bare metal, edge, container, notebook) act as a single, unified execution
// platform.
//
// This is NOT a hypervisor. A hypervisor manages VMs. The UCF manages
// capability-aware cell pools, autonomous lifecycle, multi-cell workloads,
// adaptive placement, and execution contracts across all providers.
//
// Architecture:
//
//	┌──────────────────────────────────────────┐
//	│           Universal Compute Fabric        │
//	│  ┌──────────┐ ┌──────────┐ ┌──────────┐  │
//	│  │ Cell Pool │ │ Placement│ │Lifecycle │  │
//	│  │ Manager   │ │ Planner  │ │ Manager  │  │
//	│  └────┬─────┘ └────┬─────┘ └────┬─────┘  │
//	│       │             │            │         │
//	│  ┌────┴─────────────┴────────────┴─────┐  │
//	│  │          Execution Router           │  │
//	│  └────────────────┬────────────────────┘  │
//	└───────────────────┼───────────────────────┘
//	                    │
//	       ┌────────────┼────────────┐
//	    VPS Cells   Edge Cells   Container Cells
package universalcomputefabric

import (
	"context"
	"log"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/omega-vps/nexus/internal/fleet"
	"github.com/omega-vps/nexus/internal/hypervisor"
	"github.com/omega-vps/nexus/internal/optimizer"
)

// ── Identity ──

const (
	PillarName    = "universal_compute_fabric"
	ComponentName = "universal-compute-fabric"
)

// ── Cell Pool ──

// CellPool manages a pool of compute Cells from various providers.
type CellPool struct {
	mu         sync.RWMutex
	cells      map[string]*PooledCell
	byProvider map[string]map[string]bool // provider → set of cell IDs
	byRegion   map[string]map[string]bool // region → set of cell IDs
	byOffering map[string]map[string]bool // offering type → set of cell IDs

	maxPoolSize int
}

// PooledCell is a cell in the compute pool.
type PooledCell struct {
	ID          string             `json:"id"`
	Provider    string             `json:"provider"` // "vps", "edge", "container", "local"
	Region      string             `json:"region"`
	Offering    fleet.OfferingType `json:"offering"`
	Status      fleet.NodeStatus   `json:"status"`
	CPUCores    int                `json:"cpu_cores"`
	RAMGB       float64            `json:"ram_gb"`
	DiskGB      uint64             `json:"disk_gb"`
	Bandwidth   float64            `json:"bandwidth_mbps"`
	CostPerHour float64            `json:"cost_per_hour"`
	Score       float64            `json:"score"` // composite score from optimizer
	LastSeen    time.Time          `json:"last_seen"`
	JoinedAt    time.Time          `json:"joined_at"`

	// Measured metrics
	CPUUsage    float64 `json:"cpu_usage"`
	RAMUsage    float64 `json:"ram_usage"`
	LoadAvg1    float64 `json:"load_avg_1"`
	UptimeHours float64 `json:"uptime_hours"`
}

// NewCellPool creates a compute cell pool.
func NewCellPool() *CellPool {
	return &CellPool{
		cells:       make(map[string]*PooledCell),
		byProvider:  make(map[string]map[string]bool),
		byRegion:    make(map[string]map[string]bool),
		byOffering:  make(map[string]map[string]bool),
		maxPoolSize: 10000,
	}
}

// AddOrUpdate adds or updates a cell in the pool.
func (cp *CellPool) AddOrUpdate(cellID, provider, region string, offering fleet.OfferingType, cpuCores int, ramGB float64, diskGB uint64, bw float64, cost float64) {
	cp.mu.Lock()
	defer cp.mu.Unlock()

	existing, ok := cp.cells[cellID]
	if ok {
		existing.Provider = provider
		existing.Region = region
		existing.CPUCores = cpuCores
		existing.RAMGB = ramGB
		existing.DiskGB = diskGB
		existing.Bandwidth = bw
		existing.CostPerHour = cost
		existing.LastSeen = time.Now()
		existing.Status = fleet.StatusAlive
		return
	}

	cp.cells[cellID] = &PooledCell{
		ID:          cellID,
		Provider:    provider,
		Region:      region,
		Offering:    offering,
		Status:      fleet.StatusAlive,
		CPUCores:    cpuCores,
		RAMGB:       ramGB,
		DiskGB:      diskGB,
		Bandwidth:   bw,
		CostPerHour: cost,
		Score:       1.0,
		LastSeen:    time.Now(),
		JoinedAt:    time.Now(),
	}

	// Indexes
	if cp.byProvider[provider] == nil {
		cp.byProvider[provider] = make(map[string]bool)
	}
	cp.byProvider[provider][cellID] = true

	if cp.byRegion[region] == nil {
		cp.byRegion[region] = make(map[string]bool)
	}
	cp.byRegion[region][cellID] = true

	offKey := string(offering)
	if cp.byOffering[offKey] == nil {
		cp.byOffering[offKey] = make(map[string]bool)
	}
	cp.byOffering[offKey][cellID] = true

	// Prune if over limit
	if len(cp.cells) > cp.maxPoolSize {
		cp.pruneOldest()
	}
}

// Remove removes a cell from the pool.
func (cp *CellPool) Remove(cellID string) {
	cp.mu.Lock()
	defer cp.mu.Unlock()

	if cell, ok := cp.cells[cellID]; ok {
		delete(cp.byProvider[cell.Provider], cellID)
		delete(cp.byRegion[cell.Region], cellID)
		delete(cp.byOffering[string(cell.Offering)], cellID)
		delete(cp.cells, cellID)
	}
}

// Get returns a cell by ID.
func (cp *CellPool) Get(cellID string) *PooledCell {
	cp.mu.RLock()
	defer cp.mu.RUnlock()
	return cp.cells[cellID]
}

// List returns all cells matching optional filters.
func (cp *CellPool) List(provider, region, offering string, aliveOnly bool) []*PooledCell {
	cp.mu.RLock()
	defer cp.mu.RUnlock()

	var result []*PooledCell
	for _, cell := range cp.cells {
		if aliveOnly && cell.Status != fleet.StatusAlive {
			continue
		}
		if provider != "" && cell.Provider != provider {
			continue
		}
		if region != "" && cell.Region != region {
			continue
		}
		if offering != "" && string(cell.Offering) != offering {
			continue
		}
		result = append(result, cell)
	}

	// Sort by score descending
	sort.Slice(result, func(i, j int) bool {
		return result[i].Score > result[j].Score
	})
	return result
}

// AggregateResources returns total resources across all alive cells.
func (cp *CellPool) AggregateResources() (cores int, ramGB float64, diskGB uint64, cells int) {
	cp.mu.RLock()
	defer cp.mu.RUnlock()

	for _, cell := range cp.cells {
		if cell.Status == fleet.StatusAlive {
			cores += cell.CPUCores
			ramGB += cell.RAMGB
			diskGB += cell.DiskGB
			cells++
		}
	}
	return
}

// UpdateMetrics updates measured metrics for a cell.
func (cp *CellPool) UpdateMetrics(cellID string, cpuUsage, ramUsage, loadAvg1 float64) {
	cp.mu.Lock()
	defer cp.mu.Unlock()

	if cell, ok := cp.cells[cellID]; ok {
		cell.CPUUsage = cpuUsage
		cell.RAMUsage = ramUsage
		cell.LoadAvg1 = loadAvg1
		cell.LastSeen = time.Now()
	}
}

// RecomputeScores recalculates composite scores for all cells using
// optimizer-tuned weights.
func (cp *CellPool) RecomputeScores() {
	cp.mu.Lock()
	defer cp.mu.Unlock()

	relWeight := optimizer.Get("reliability_weight")
	if relWeight <= 0 {
		relWeight = 0.2
	}

	for _, cell := range cp.cells {
		// Score components (0-1 each)
		reliability := 1.0 - math.Min(cell.CPUUsage, 1.0)*0.5
		capability := math.Min(float64(cell.CPUCores)/16.0+cell.RAMGB/32.0, 1.0)
		freshness := 1.0
		if time.Since(cell.LastSeen) > 5*time.Minute {
			freshness = 0.5
		}
		if time.Since(cell.LastSeen) > 15*time.Minute {
			freshness = 0.2
		}

		cost := 1.0 - math.Min(cell.CostPerHour/5.0, 1.0)

		cell.Score = reliability*relWeight +
			capability*0.25 +
			freshness*0.25 +
			cost*(1-relWeight-0.25-0.25)
	}
}

// pruneOldest removes the least-recently-seen cell.
func (cp *CellPool) pruneOldest() {
	var oldestID string
	var oldestTime time.Time
	first := true
	for id, cell := range cp.cells {
		if first || cell.LastSeen.Before(oldestTime) {
			oldestTime = cell.LastSeen
			oldestID = id
			first = false
		}
	}
	if oldestID != "" {
		// Direct deletion — lock is already held by AddOrUpdate.
		if cell, ok := cp.cells[oldestID]; ok {
			delete(cp.byProvider[cell.Provider], oldestID)
			delete(cp.byRegion[cell.Region], oldestID)
			delete(cp.byOffering[string(cell.Offering)], oldestID)
		}
		delete(cp.cells, oldestID)
	}
}

// Stats returns cell pool statistics.
func (cp *CellPool) Stats() map[string]interface{} {
	cp.mu.RLock()
	defer cp.mu.RUnlock()

	providerBreakdown := make(map[string]int)
	aliveCount := 0
	totalCores := 0
	totalRAM := 0.0

	for _, cell := range cp.cells {
		providerBreakdown[cell.Provider]++
		if cell.Status == fleet.StatusAlive {
			aliveCount++
			totalCores += cell.CPUCores
			totalRAM += cell.RAMGB
		}
	}

	return map[string]interface{}{
		"total_cells":  len(cp.cells),
		"alive_cells":  aliveCount,
		"total_cores":  totalCores,
		"total_ram_gb": totalRAM,
		"by_provider":  providerBreakdown,
	}
}

// ── Placement Planner ──

// PlacementPlan describes how to schedule a workload on the fabric.
type PlacementPlan struct {
	WorkloadID   string            `json:"workload_id"`
	WorkloadType string            `json:"workload_type"`
	TargetCells  []string          `json:"target_cells"` // cell IDs in priority order
	Strategy     string            `json:"strategy"`     // "single", "spread", "pack", "any"
	Replicas     int               `json:"replicas"`
	Constraints  map[string]string `json:"constraints,omitempty"`
}

// PlacementPlanner devises optimal placement strategies for workloads.
type PlacementPlanner struct {
	pool *CellPool
	mu   sync.Mutex

	totalPlans    int
	totalRejected int
}

// NewPlacementPlanner creates a placement planner.
func NewPlacementPlanner(pool *CellPool) *PlacementPlanner {
	return &PlacementPlanner{pool: pool}
}

// Plan creates a placement plan for a workload.
func (pp *PlacementPlanner) Plan(workloadID, workloadType string, requirements *WorkloadRequirements) *PlacementPlan {
	pp.mu.Lock()
	defer pp.mu.Unlock()

	plan := &PlacementPlan{
		WorkloadID:   workloadID,
		WorkloadType: workloadType,
		Strategy:     requirements.Strategy,
		Replicas:     requirements.Replicas,
		Constraints:  requirements.Constraints,
	}

	candidates := pp.pool.List("", "", "", true)

	// Filter by constraints
	if len(requirements.Constraints) > 0 {
		var filtered []*PooledCell
		for _, cell := range candidates {
			if matchesConstraints(cell, requirements.Constraints) {
				filtered = append(filtered, cell)
			}
		}
		candidates = filtered
	}

	// Filter by resource requirements
	if requirements.MinCPUCores > 0 || requirements.MinRAMGB > 0 {
		var filtered []*PooledCell
		for _, cell := range candidates {
			if cell.CPUCores >= requirements.MinCPUCores &&
				cell.RAMGB >= requirements.MinRAMGB &&
				cell.CPUUsage < requirements.MaxCPUUsage {
				filtered = append(filtered, cell)
			}
		}
		candidates = filtered
	}

	if len(candidates) == 0 {
		pp.totalRejected++
		return plan
	}

	// Sort by score descending
	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].Score > candidates[j].Score
	})

	switch requirements.Strategy {
	case "single":
		plan.TargetCells = []string{candidates[0].ID}
	case "spread":
		for i := 0; i < requirements.Replicas && i < len(candidates); i++ {
			plan.TargetCells = append(plan.TargetCells, candidates[i].ID)
		}
	case "pack":
		// Pack onto most capable cells
		sort.Slice(candidates, func(i, j int) bool {
			return candidates[i].CPUCores > candidates[j].CPUCores
		})
		for i := 0; i < requirements.Replicas && i < len(candidates); i++ {
			plan.TargetCells = append(plan.TargetCells, candidates[i].ID)
		}
	default: // "any"
		plan.TargetCells = []string{candidates[0].ID}
	}

	pp.totalPlans++
	log.Printf("[UCF/Placement] Planned %s on %d cells (strategy=%s, requirements=%+v)",
		workloadID, len(plan.TargetCells), plan.Strategy, requirements)

	return plan
}

// Stats returns planner statistics.
func (pp *PlacementPlanner) Stats() map[string]interface{} {
	pp.mu.Lock()
	defer pp.mu.Unlock()
	return map[string]interface{}{
		"total_plans":    pp.totalPlans,
		"total_rejected": pp.totalRejected,
	}
}

// WorkloadRequirements describes what a workload needs.
type WorkloadRequirements struct {
	MinCPUCores int               `json:"min_cpu_cores"`
	MinRAMGB    float64           `json:"min_ram_gb"`
	MaxCPUUsage float64           `json:"max_cpu_usage"`
	Replicas    int               `json:"replicas"`
	Strategy    string            `json:"strategy"` // "single", "spread", "pack", "any"
	Constraints map[string]string `json:"constraints,omitempty"`
}

func matchesConstraints(cell *PooledCell, constraints map[string]string) bool {
	for k, v := range constraints {
		switch k {
		case "provider":
			if cell.Provider != v {
				return false
			}
		case "region":
			if cell.Region != v {
				return false
			}
		case "offering":
			if string(cell.Offering) != v {
				return false
			}
		case "min_cores":
			cores := parseInt(v, 0)
			if cell.CPUCores < cores {
				return false
			}
		default:
			if strings.HasPrefix(k, "tag:") {
				tag := strings.TrimPrefix(k, "tag:")
				if cell.ID != tag && !strings.Contains(cell.ID, tag) {
					// Tag matching by cell ID prefix match; in production use metadata
					return false
				}
			}
		}
	}
	return true
}

func parseInt(s string, defaultVal int) int {
	if len(s) == 0 {
		return defaultVal
	}
	neg := false
	start := 0
	if s[0] == '-' {
		neg = true
		start = 1
	} else if s[0] == '+' {
		start = 1
	}
	n := 0
	for _, c := range s[start:] {
		if c >= '0' && c <= '9' {
			n = n*10 + int(c-'0')
		} else {
			return defaultVal
		}
	}
	if neg {
		n = -n
	}
	return n
}

// ── Lifecycle Manager ──

// LifecycleManager manages autonomous cell lifecycle (register, health check, retire).
type LifecycleManager struct {
	pool              *CellPool
	hv                *hypervisor.Hypervisor
	mu                sync.Mutex
	checkInterval     time.Duration
	retireAfter       time.Duration // retire cells unseen for this long
	autoProvision     bool
	rebalanceInterval time.Duration
	lastRebalance     time.Time
}

// NewLifecycleManager creates a lifecycle manager.
func NewLifecycleManager(pool *CellPool, hv *hypervisor.Hypervisor) *LifecycleManager {
	return &LifecycleManager{
		pool:              pool,
		hv:                hv,
		checkInterval:     30 * time.Second,
		retireAfter:       10 * time.Minute,
		autoProvision:     false, // off by default; set to true for autonomous mode
		rebalanceInterval: 5 * time.Minute,
	}
}

// SetAutoProvision enables/disables automatic provisioning.
func (lm *LifecycleManager) SetAutoProvision(enabled bool) {
	lm.autoProvision = enabled
	if enabled {
		log.Printf("[UCF/Lifecycle] Auto-provision enabled")
	}
}

// HealthCheck runs a health check cycle on all cells.
func (lm *LifecycleManager) HealthCheck(ctx context.Context) (healthy, unhealthy, retired int) {
	cells := lm.pool.List("", "", "", true)

	for _, cell := range cells {
		if time.Since(cell.LastSeen) > lm.retireAfter {
			lm.pool.Remove(cell.ID)
			retired++
			log.Printf("[UCF/Lifecycle] Retired cell %s (unseen for %.0fs)", cell.ID, time.Since(cell.LastSeen).Seconds())
			continue
		}
		if cell.CPUUsage > 0.95 {
			unhealthy++
			lm.pool.UpdateMetrics(cell.ID, cell.CPUUsage, cell.RAMUsage, cell.LoadAvg1)
		} else {
			healthy++
		}
	}

	return
}

// Rebalance triggers a score-based rebalance of cells.
func (lm *LifecycleManager) Rebalance() {
	lm.pool.RecomputeScores()
	lm.lastRebalance = time.Now()
	log.Printf("[UCF/Lifecycle] Rebalance complete: %d cells scored", len(lm.pool.List("", "", "", true)))
}

// Stats returns lifecycle manager statistics.
func (lm *LifecycleManager) Stats() map[string]interface{} {
	poolStats := lm.pool.Stats()
	return map[string]interface{}{
		"pool":                 poolStats,
		"auto_provision":       lm.autoProvision,
		"check_interval_s":     lm.checkInterval.Seconds(),
		"retire_after_s":       lm.retireAfter.Seconds(),
		"rebalance_interval_s": lm.rebalanceInterval.Seconds(),
		"last_rebalance":       lm.lastRebalance.Format(time.RFC3339),
	}
}

// ── Execution Router ──

// ExecutionRoute describes how to route an execution request.
type ExecutionRoute struct {
	WorkloadID string   `json:"workload_id"`
	CellIDs    []string `json:"cell_ids"`
	Provider   string   `json:"provider,omitempty"`
	Parallel   bool     `json:"parallel"`
}

// ExecutionRouter routes execution requests to the best cells.
type ExecutionRouter struct {
	pool    *CellPool
	planner *PlacementPlanner
	mu      sync.Mutex

	totalRouted   int
	totalFailures int
}

// NewExecutionRouter creates an execution router.
func NewExecutionRouter(pool *CellPool, planner *PlacementPlanner) *ExecutionRouter {
	return &ExecutionRouter{
		pool:    pool,
		planner: planner,
	}
}

// Route finds the best cells for an execution.
func (er *ExecutionRouter) Route(workloadID string, reqs *WorkloadRequirements) *ExecutionRoute {
	plan := er.planner.Plan(workloadID, "generic", reqs)

	route := &ExecutionRoute{
		WorkloadID: workloadID,
		CellIDs:    plan.TargetCells,
		Parallel:   reqs.Replicas > 1,
	}

	if len(route.CellIDs) > 0 {
		cell := er.pool.Get(route.CellIDs[0])
		if cell != nil {
			route.Provider = cell.Provider
		}
	}

	er.mu.Lock()
	er.totalRouted++
	if len(route.CellIDs) == 0 {
		er.totalFailures++
	}
	er.mu.Unlock()

	return route
}

// RecordFailure records a routing failure.
func (er *ExecutionRouter) RecordFailure() {
	er.mu.Lock()
	er.totalFailures++
	er.mu.Unlock()
}

// Stats returns router statistics.
func (er *ExecutionRouter) Stats() map[string]interface{} {
	er.mu.Lock()
	defer er.mu.Unlock()
	return map[string]interface{}{
		"total_routed":   er.totalRouted,
		"total_failures": er.totalFailures,
	}
}

// ── Universal Compute Fabric ──

// Fabric is the top-level Universal Compute Fabric.
type Fabric struct {
	Pool       *CellPool
	Planner    *PlacementPlanner
	Lifecycle  *LifecycleManager
	Router     *ExecutionRouter
	Hypervisor *hypervisor.Hypervisor
	mu         sync.Mutex

	startedAt time.Time
}

// NewFabric creates the Universal Compute Fabric.
func NewFabric(hv *hypervisor.Hypervisor) *Fabric {
	pool := NewCellPool()
	planner := NewPlacementPlanner(pool)
	router := NewExecutionRouter(pool, planner)
	lifecycle := NewLifecycleManager(pool, hv)

	return &Fabric{
		Pool:       pool,
		Planner:    planner,
		Lifecycle:  lifecycle,
		Router:     router,
		Hypervisor: hv,
		startedAt:  time.Now(),
	}
}

// RegisterCell adds a compute cell (VPS, edge, container, etc.) to the fabric.
func (f *Fabric) RegisterCell(cellID, provider, region string, offering fleet.OfferingType, cpuCores int, ramGB float64, diskGB uint64, bw float64, cost float64) {
	f.Pool.AddOrUpdate(cellID, provider, region, offering, cpuCores, ramGB, diskGB, bw, cost)
	log.Printf("[UCF] Cell registered: %s (%s/%s/%s) %dc %0.1fGB",
		cellID, provider, region, offering, cpuCores, ramGB)

	// Recompute scores after registration
	f.Pool.RecomputeScores()
}

// ExecuteWorkload deploys a workload on the fabric.
// Returns the execution route (which cells handle it).
func (f *Fabric) ExecuteWorkload(workloadID string, reqs *WorkloadRequirements) *ExecutionRoute {
	return f.Router.Route(workloadID, reqs)
}

// HealthCheck runs a full health check on all cells.
func (f *Fabric) HealthCheck(ctx context.Context) (healthy, unhealthy, retired int) {
	return f.Lifecycle.HealthCheck(ctx)
}

// Rebalance recomputes all cell scores and balances placement.
func (f *Fabric) Rebalance() {
	f.Lifecycle.Rebalance()
}

// AggregateResources returns the total compute resources available.
func (f *Fabric) AggregateResources() (int, float64, uint64, int) {
	return f.Pool.AggregateResources()
}

// Status returns comprehensive fabric status.
func (f *Fabric) Status() map[string]interface{} {
	cores, ram, disk, cells := f.AggregateResources()
	poolStats := f.Pool.Stats()

	return map[string]interface{}{
		"started_at":     f.startedAt.Format(time.RFC3339),
		"uptime_seconds": int(time.Since(f.startedAt).Seconds()),
		"total_cells":    poolStats["total_cells"],
		"alive_cells":    poolStats["alive_cells"],
		"total_cores":    cores,
		"total_ram_gb":   ram,
		"total_disk_gb":  disk,
		"cells":          cells,
		"pool":           poolStats,
		"planner":        f.Planner.Stats(),
		"router":         f.Router.Stats(),
		"lifecycle":      f.Lifecycle.Stats(),
	}
}

var _ = context.Context(nil)
