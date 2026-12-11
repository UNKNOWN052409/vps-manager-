// Package universalcomputefabric provides local cell inventory, placement proposals,
// and admission reservations. Command dispatch belongs to the caller; a route or
// reservation is not evidence of remote execution, quota enforcement, or completion.
package universalcomputefabric

import (
	"context"
	"log/slog"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/omega-vps/nexus/internal/cognitive"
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

	maxPoolSize           int
	freshnessTTL          time.Duration
	clock                 func() time.Time
	generation            uint64
	reservations          map[string]*workloadReservation
	cellLeases            map[string]cognitive.Reservation
	maxLeaseRecords       int
	reservationEntries    int
	maxReservationEntries int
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
		cells:                 make(map[string]*PooledCell),
		byProvider:            make(map[string]map[string]bool),
		byRegion:              make(map[string]map[string]bool),
		byOffering:            make(map[string]map[string]bool),
		maxPoolSize:           10000,
		freshnessTTL:          DefaultCellFreshnessTTL,
		clock:                 time.Now,
		reservations:          make(map[string]*workloadReservation),
		cellLeases:            make(map[string]cognitive.Reservation),
		maxLeaseRecords:       DefaultMaxLeaseRecords,
		maxReservationEntries: DefaultMaxReservationEntries,
	}
}

// AddOrUpdate adds or updates a cell in the pool.
func (cp *CellPool) AddOrUpdate(cellID, provider, region string, offering fleet.OfferingType, cpuCores int, ramGB float64, diskGB uint64, bw float64, cost float64) {
	cp.mu.Lock()
	defer cp.mu.Unlock()

	now := cp.nowLocked()
	cell, ok := cp.cells[cellID]
	if ok {
		cp.unindexLocked(cell)
	} else {
		cell = &PooledCell{ID: cellID, JoinedAt: now, Score: 1.0}
		cp.cells[cellID] = cell
	}
	cell.Provider = provider
	cell.Region = region
	cell.Offering = offering
	cell.CPUCores = cpuCores
	cell.RAMGB = ramGB
	cell.DiskGB = diskGB
	cell.Bandwidth = bw
	cell.CostPerHour = cost
	cell.LastSeen = now
	cell.Status = fleet.StatusAlive
	cp.indexLocked(cell)
	cp.generation++

	if len(cp.cells) > cp.maxPoolSize {
		cp.pruneOldest()
	}
}

// Remove removes a cell from the pool.
func (cp *CellPool) Remove(cellID string) {
	cp.mu.Lock()
	defer cp.mu.Unlock()
	cp.removeLocked(cellID)
}

// Get returns an independent snapshot of a cell, or nil if absent.
func (cp *CellPool) Get(cellID string) *PooledCell {
	cp.mu.RLock()
	defer cp.mu.RUnlock()
	return cloneCell(cp.cells[cellID])
}

// List returns independent snapshots matching optional filters. aliveOnly also
// requires LastSeen to be within the observation freshness window.
func (cp *CellPool) List(provider, region, offering string, aliveOnly bool) []*PooledCell {
	cp.mu.RLock()
	defer cp.mu.RUnlock()

	now := cp.nowLocked()
	var result []*PooledCell
	for _, cell := range cp.cells {
		if aliveOnly && !cp.eligibleLocked(cell, now) {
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
		result = append(result, cloneCell(cell))
	}

	sortCandidates(result, "any")
	return result
}

// AggregateResources returns advertised resources across fresh Alive cells.
// These totals do not measure cgroup quotas or subtract active reservations.
func (cp *CellPool) AggregateResources() (cores int, ramGB float64, diskGB uint64, cells int) {
	snapshot := cp.Snapshot()
	return snapshot.TotalCores, snapshot.TotalRAMGB, snapshot.TotalDiskGB, snapshot.AliveCells
}

// UpdateMetrics records a new observation. CPUUsage is a fraction of capacity.
// Callers must not pass cached metrics merely to keep LastSeen fresh.
func (cp *CellPool) UpdateMetrics(cellID string, cpuUsage, ramUsage, loadAvg1 float64) {
	cp.mu.Lock()
	defer cp.mu.Unlock()

	if cell, ok := cp.cells[cellID]; ok {
		cell.CPUUsage = cpuUsage
		cell.RAMUsage = ramUsage
		cell.LoadAvg1 = loadAvg1
		cell.LastSeen = cp.nowLocked()
		cp.generation++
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

	now := cp.nowLocked()
	for _, cell := range cp.cells {
		// Score components (0-1 each)
		reliability := 1.0 - math.Min(cell.CPUUsage, 1.0)*0.5
		capability := math.Min(float64(cell.CPUCores)/16.0+cell.RAMGB/32.0, 1.0)
		freshness := 1.0
		if now.Sub(cell.LastSeen) > 5*time.Minute {
			freshness = 0.5
		}
		if now.Sub(cell.LastSeen) > 15*time.Minute {
			freshness = 0.2
		}

		cost := 1.0 - math.Min(cell.CostPerHour/5.0, 1.0)

		cell.Score = reliability*relWeight +
			capability*0.25 +
			freshness*0.25 +
			cost*(1-relWeight-0.25-0.25)
	}
	cp.generation++
}

// pruneOldest removes the least-recently-seen unreserved cell. The pool lock
// must be held. An active lease keeps its cell ID owned even if inventory is removed.
func (cp *CellPool) pruneOldest() {
	var oldest *PooledCell
	now := cp.nowLocked()
	for _, cell := range cp.cells {
		if cp.reservedLocked(cell.ID, now) {
			continue
		}
		if oldest == nil || cell.LastSeen.Before(oldest.LastSeen) ||
			(cell.LastSeen.Equal(oldest.LastSeen) && cell.ID < oldest.ID) {
			oldest = cell
		}
	}
	if oldest != nil {
		cp.removeLocked(oldest.ID)
	}
}

// Stats returns cell pool statistics.
func (cp *CellPool) Stats() map[string]interface{} {
	return cp.Snapshot().Stats()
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
	Status       string            `json:"status"` // always "proposed"
	Reason       string            `json:"reason,omitempty"`
	provider     string
}

// PlacementPlanner produces deterministic local placement proposals.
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
	reqs, reason := normalizeRequirements(requirements)
	plan := &PlacementPlan{
		WorkloadID:   workloadID,
		WorkloadType: workloadType,
		Status:       "proposed",
		Reason:       reason,
	}
	if reason != "" {
		pp.recordPlan(false)
		return plan
	}
	plan.Strategy = reqs.Strategy
	plan.Replicas = reqs.Replicas
	plan.Constraints = copyConstraints(reqs.Constraints)

	pp.pool.mu.RLock()
	now := pp.pool.nowLocked()
	candidates := pp.pool.candidatesLocked(reqs, now)
	if len(candidates) >= reqs.Replicas {
		plan.provider = candidates[0].Provider
		for _, cell := range candidates[:reqs.Replicas] {
			plan.TargetCells = append(plan.TargetCells, cell.ID)
		}
	} else {
		plan.Reason = "insufficient_capacity"
	}
	pp.pool.mu.RUnlock()
	pp.recordPlan(len(plan.TargetCells) > 0)
	return plan
}

func (pp *PlacementPlanner) recordPlan(accepted bool) {
	pp.mu.Lock()
	defer pp.mu.Unlock()
	if accepted {
		pp.totalPlans++
	} else {
		pp.totalRejected++
	}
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
	MaxCPUUsage float64           `json:"max_cpu_usage"` // fraction; zero defaults to 1.0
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

// LifecycleManager evaluates cached observations and recomputes placement scores.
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
	lm.mu.Lock()
	lm.autoProvision = enabled
	lm.mu.Unlock()
	if enabled {
		slog.Info("UCF auto-provision enabled")
	}
}

// HealthCheck evaluates cached observations and retires stale entries. It does
// not probe providers or manufacture a new LastSeen timestamp.
func (lm *LifecycleManager) HealthCheck(ctx context.Context) (healthy, unhealthy, retired int) {
	if ctx == nil {
		ctx = context.Background()
	}
	lm.mu.Lock()
	retireAfter := lm.retireAfter
	lm.mu.Unlock()
	return lm.pool.healthCheck(ctx, retireAfter)
}

// Rebalance triggers a score-based rebalance of cells.
func (lm *LifecycleManager) Rebalance() {
	lm.pool.RecomputeScores()
	lm.mu.Lock()
	lm.lastRebalance = time.Now()
	lm.mu.Unlock()
	slog.Info("UCF rebalance complete", "cells", len(lm.pool.List("", "", "", true)))
}

// Stats returns lifecycle manager statistics.
func (lm *LifecycleManager) Stats() map[string]interface{} {
	return lm.statsWithPool(lm.pool.Stats())
}

func (lm *LifecycleManager) statsWithPool(poolStats map[string]interface{}) map[string]interface{} {
	lm.mu.Lock()
	defer lm.mu.Unlock()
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

// ExecutionRoute is a local proposal, optionally backed by an admission lease.
// Route returns proposed CellIDs. ExecuteWorkload returns dispatch targets only
// on first admission; replays carry no targets. No command is executed here.
type ExecutionRoute struct {
	WorkloadID string          `json:"workload_id"`
	CellIDs    []string        `json:"cell_ids"`
	Provider   string          `json:"provider,omitempty"`
	Parallel   bool            `json:"parallel"`
	Status     string          `json:"status"` // always "proposed"
	Admission  AdmissionStatus `json:"admission,omitempty"`
	Reason     string          `json:"reason,omitempty"`
	Replayed   bool            `json:"replayed,omitempty"`
	Lease      *WorkloadLease  `json:"lease,omitempty"`
}

// ExecutionRouter reports local placement and admission outcomes.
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

// Route proposes cells without reserving them. Use Fabric.ExecuteWorkload for
// atomic admission; a static route must not be treated as an admitted execution.
func (er *ExecutionRouter) Route(workloadID string, reqs *WorkloadRequirements) *ExecutionRoute {
	plan := er.planner.Plan(workloadID, "generic", reqs)
	route := &ExecutionRoute{
		WorkloadID: workloadID,
		CellIDs:    append([]string(nil), plan.TargetCells...),
		Provider:   plan.provider,
		Parallel:   plan.Replicas > 1,
		Status:     "proposed",
		Reason:     plan.Reason,
	}
	er.recordRoute(len(route.CellIDs) > 0)
	return route
}

func (er *ExecutionRouter) recordRoute(accepted bool) {
	er.mu.Lock()
	defer er.mu.Unlock()
	er.totalRouted++
	if !accepted {
		er.totalFailures++
	}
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
	slog.Info("UCF cell registered", "cell", cellID, "provider", provider, "region", region, "offering", offering, "cores", cpuCores, "ram_gb", ramGB)

	// Recompute scores after registration
	f.Pool.RecomputeScores()
}

// ExecuteWorkload atomically admits a local route with a bounded TTL lease.
// The caller owns dispatch and must release the lease after execution stops.
func (f *Fabric) ExecuteWorkload(workloadID string, reqs *WorkloadRequirements) *ExecutionRoute {
	return f.ExecuteWorkloadContext(context.Background(), workloadID, reqs)
}

// HealthCheck evaluates cached observations; it does not probe remote cells.
func (f *Fabric) HealthCheck(ctx context.Context) (healthy, unhealthy, retired int) {
	return f.Lifecycle.HealthCheck(ctx)
}

// Rebalance recomputes placement scores; it does not migrate workloads.
func (f *Fabric) Rebalance() {
	f.Lifecycle.Rebalance()
}

// AggregateResources returns advertised resources across fresh Alive inventory.
func (f *Fabric) AggregateResources() (int, float64, uint64, int) {
	return f.Pool.AggregateResources()
}

// Status returns comprehensive fabric status.
func (f *Fabric) Status() map[string]interface{} {
	snapshot := f.Pool.Snapshot()
	poolStats := snapshot.Stats()
	return map[string]interface{}{
		"started_at":       f.startedAt.Format(time.RFC3339),
		"uptime_seconds":   int(time.Since(f.startedAt).Seconds()),
		"total_cells":      snapshot.TotalCells,
		"alive_cells":      snapshot.AliveCells,
		"total_cores":      snapshot.TotalCores,
		"total_ram_gb":     snapshot.TotalRAMGB,
		"total_disk_gb":    snapshot.TotalDiskGB,
		"cells":            snapshot.AliveCells,
		"capacity_basis":   snapshot.CapacityBasis,
		"execution_status": "proposed",
		"pool":             poolStats,
		"planner":          f.Planner.Stats(),
		"router":           f.Router.Stats(),
		"lifecycle":        f.Lifecycle.statsWithPool(poolStats),
	}
}
