package universalcomputefabric

import (
	"context"
	"math"
	"sort"
	"time"

	"github.com/omega-vps/nexus/internal/fleet"
)

// DefaultCellFreshnessTTL matches the default lifecycle retirement interval.
// Registration and new metric observations advance LastSeen; reads do not.
const DefaultCellFreshnessTTL = 10 * time.Minute

// PoolSnapshot owns all its slices and maps. Its capacity fields describe fresh
// Alive inventory as advertised by registration, not measured effective quotas.
// All pool-derived fields use one lock acquisition and one observation time.
type PoolSnapshot struct {
	ObservedAt         time.Time      `json:"observed_at"`
	Generation         uint64         `json:"generation"`
	FreshnessTTL       time.Duration  `json:"freshness_ttl_ns"`
	CapacityBasis      string         `json:"capacity_basis"`
	Cells              []PooledCell   `json:"cells"`
	TotalCells         int            `json:"total_cells"`
	AliveCells         int            `json:"alive_cells"`
	TotalCores         int            `json:"total_cores"`
	TotalRAMGB         float64        `json:"total_ram_gb"`
	TotalDiskGB        uint64         `json:"total_disk_gb"`
	AvailableCells     int            `json:"available_cells"`
	AvailableCores     int            `json:"available_cores"`
	AvailableRAMGB     float64        `json:"available_ram_gb"`
	AvailableDiskGB    uint64         `json:"available_disk_gb"`
	ReservedCells      int            `json:"reserved_cells"`
	ActiveLeases       int            `json:"active_leases"`
	LeaseRecords       int            `json:"lease_records"`
	ReservationEntries int            `json:"reservation_entries"`
	ByProvider         map[string]int `json:"by_provider"`
}

func (cp *CellPool) nowLocked() time.Time {
	if cp.clock != nil {
		return cp.clock()
	}
	return time.Now()
}

func (cp *CellPool) freshnessLocked() time.Duration {
	if cp.freshnessTTL > 0 {
		return cp.freshnessTTL
	}
	return DefaultCellFreshnessTTL
}

func (cp *CellPool) eligibleLocked(cell *PooledCell, now time.Time) bool {
	return cell != nil && cell.Status == fleet.StatusAlive &&
		!cell.LastSeen.IsZero() && !cell.LastSeen.After(now) &&
		now.Sub(cell.LastSeen) < cp.freshnessLocked()
}

func cloneCell(cell *PooledCell) *PooledCell {
	if cell == nil {
		return nil
	}
	copy := *cell
	return &copy
}

func addCellIndex(index map[string]map[string]bool, key, cellID string) {
	if index[key] == nil {
		index[key] = make(map[string]bool)
	}
	index[key][cellID] = true
}

func removeCellIndex(index map[string]map[string]bool, key, cellID string) {
	delete(index[key], cellID)
	if len(index[key]) == 0 {
		delete(index, key)
	}
}

func (cp *CellPool) indexLocked(cell *PooledCell) {
	addCellIndex(cp.byProvider, cell.Provider, cell.ID)
	addCellIndex(cp.byRegion, cell.Region, cell.ID)
	addCellIndex(cp.byOffering, string(cell.Offering), cell.ID)
}

func (cp *CellPool) unindexLocked(cell *PooledCell) {
	removeCellIndex(cp.byProvider, cell.Provider, cell.ID)
	removeCellIndex(cp.byRegion, cell.Region, cell.ID)
	removeCellIndex(cp.byOffering, string(cell.Offering), cell.ID)
}

func (cp *CellPool) removeLocked(cellID string) {
	if cell := cp.cells[cellID]; cell != nil {
		cp.unindexLocked(cell)
		delete(cp.cells, cellID)
		cp.generation++
	}
	// Inventory removal does not release an active lease. Keeping ownership of
	// the ID prevents remove/re-register from admitting a second workload.
}

// Snapshot returns independent inventory and accounting data. Expired leases do
// not count as active even before lazy ledger cleanup on the next mutation.
func (cp *CellPool) Snapshot() PoolSnapshot {
	cp.mu.RLock()
	defer cp.mu.RUnlock()
	now := cp.nowLocked()
	snapshot := PoolSnapshot{
		ObservedAt:         now,
		Generation:         cp.generation,
		FreshnessTTL:       cp.freshnessLocked(),
		CapacityBasis:      "advertised",
		TotalCells:         len(cp.cells),
		LeaseRecords:       len(cp.reservations),
		ReservationEntries: cp.reservationEntries,
		ByProvider:         make(map[string]int),
	}
	for _, record := range cp.reservations {
		if record.lease.State == LeaseActive && now.Before(record.lease.ExpiresAt) {
			snapshot.ActiveLeases++
			snapshot.ReservedCells += len(record.lease.Reservations)
		}
	}
	for _, cell := range cp.cells {
		snapshot.Cells = append(snapshot.Cells, *cell)
		snapshot.ByProvider[cell.Provider]++
		if !cp.eligibleLocked(cell, now) {
			continue
		}
		snapshot.AliveCells++
		// Invalid advertisements never contribute negative or nonfinite capacity.
		cores, ram, disk := advertisedResources(cell)
		snapshot.TotalCores = addCoresBounded(snapshot.TotalCores, cores)
		snapshot.TotalRAMGB = addRAMBounded(snapshot.TotalRAMGB, ram)
		snapshot.TotalDiskGB = addDiskBounded(snapshot.TotalDiskGB, disk)
		if !cp.reservedLocked(cell.ID, now) {
			snapshot.AvailableCells++
			snapshot.AvailableCores = addCoresBounded(snapshot.AvailableCores, cores)
			snapshot.AvailableRAMGB = addRAMBounded(snapshot.AvailableRAMGB, ram)
			snapshot.AvailableDiskGB = addDiskBounded(snapshot.AvailableDiskGB, disk)
		}
	}
	sort.Slice(snapshot.Cells, func(i, j int) bool { return snapshot.Cells[i].ID < snapshot.Cells[j].ID })
	return snapshot
}

func advertisedResources(cell *PooledCell) (int, float64, uint64) {
	cores := cell.CPUCores
	if cores < 0 {
		cores = 0
	}
	ram := cell.RAMGB
	if math.IsNaN(ram) || math.IsInf(ram, 0) || ram < 0 {
		ram = 0
	}
	return cores, ram, cell.DiskGB
}

func addCoresBounded(a, b int) int {
	max := int(^uint(0) >> 1)
	if b > max-a {
		return max
	}
	return a + b
}

func addRAMBounded(a, b float64) float64 {
	if b > math.MaxFloat64-a {
		return math.MaxFloat64
	}
	return a + b
}

func addDiskBounded(a, b uint64) uint64 {
	if b > ^uint64(0)-a {
		return ^uint64(0)
	}
	return a + b
}

// Stats returns a new map, including a separate provider breakdown each time.
func (snapshot PoolSnapshot) Stats() map[string]interface{} {
	providers := make(map[string]int, len(snapshot.ByProvider))
	for provider, count := range snapshot.ByProvider {
		providers[provider] = count
	}
	return map[string]interface{}{
		"observed_at":         snapshot.ObservedAt.Format(time.RFC3339Nano),
		"generation":          snapshot.Generation,
		"freshness_ttl_s":     snapshot.FreshnessTTL.Seconds(),
		"capacity_basis":      snapshot.CapacityBasis,
		"total_cells":         snapshot.TotalCells,
		"alive_cells":         snapshot.AliveCells,
		"total_cores":         snapshot.TotalCores,
		"total_ram_gb":        snapshot.TotalRAMGB,
		"total_disk_gb":       snapshot.TotalDiskGB,
		"available_cells":     snapshot.AvailableCells,
		"available_cores":     snapshot.AvailableCores,
		"available_ram_gb":    snapshot.AvailableRAMGB,
		"available_disk_gb":   snapshot.AvailableDiskGB,
		"reserved_cells":      snapshot.ReservedCells,
		"active_leases":       snapshot.ActiveLeases,
		"lease_records":       snapshot.LeaseRecords,
		"reservation_entries": snapshot.ReservationEntries,
		"by_provider":         providers,
	}
}

func (cp *CellPool) healthCheck(ctx context.Context, retireAfter time.Duration) (healthy, unhealthy, retired int) {
	cp.mu.Lock()
	defer cp.mu.Unlock()
	if ctx.Err() != nil {
		return
	}
	if retireAfter <= 0 {
		retireAfter = DefaultCellFreshnessTTL
	}
	now := cp.nowLocked()
	for id, cell := range cp.cells {
		if ctx.Err() != nil {
			return
		}
		if cell.Status != fleet.StatusAlive {
			continue
		}
		if cell.LastSeen.IsZero() || now.Sub(cell.LastSeen) >= retireAfter {
			// Check and removal use the same lock as new observations.
			cp.removeLocked(id)
			retired++
			continue
		}
		if !cp.eligibleLocked(cell, now) || math.IsNaN(cell.CPUUsage) ||
			math.IsInf(cell.CPUUsage, 0) || cell.CPUUsage < 0 || cell.CPUUsage > 0.95 {
			unhealthy++
		} else {
			healthy++
		}
	}
	return
}
