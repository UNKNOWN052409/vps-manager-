// Package datalocality implements the Data Locality Planner — a module that
// tracks where data resides across Cells and plans data movement for workload
// placement. This ensures workloads are scheduled near their data, and when
// data needs to move, it happens efficiently.
//
// Features:
//   - Data location tracking per Cell
//   - Locality scoring for placement decisions
//   - Replication planning for hot data
//   - Movement cost estimation
package datalocality

import (
	"log/slog"
	"math"
	"sync"
	"time"
)

// DataLocation records where a dataset resides.
type DataLocation struct {
	DatasetID string    `json:"dataset_id"`
	CellID    string    `json:"cell_id"`
	SizeGB    float64   `json:"size_gb"`
	Available bool      `json:"available"`
	LastSync  time.Time `json:"last_sync"`
}

// MovementCost estimates the cost of moving data.
type MovementCost struct {
	DatasetID      string  `json:"dataset_id"`
	FromCell       string  `json:"from_cell"`
	ToCell         string  `json:"to_cell"`
	SizeGB         float64 `json:"size_gb"`
	EstimatedTimeS float64 `json:"estimated_time_s"`
	EstimatedCost  float64 `json:"estimated_cost"`
	BandwidthMBps  float64 `json:"bandwidth_mbps"`
}

// Planner tracks data locations and plans movement.
type Planner struct {
	mu        sync.RWMutex
	locations map[string][]DataLocation // datasetID → locations
	bandwidth map[string]float64        // cellID → MB/s to/from this cell
}

// NewPlanner creates a data locality planner.
func NewPlanner() *Planner {
	return &Planner{
		locations: make(map[string][]DataLocation),
		bandwidth: make(map[string]float64),
	}
}

// RecordLocation records that a dataset exists on a cell.
func (p *Planner) RecordLocation(datasetID, cellID string, sizeGB float64) {
	p.mu.Lock()
	defer p.mu.Unlock()

	// Remove any stale entry for this dataset+cell
	existing := p.locations[datasetID]
	filtered := make([]DataLocation, 0, len(existing))
	for _, loc := range existing {
		if loc.CellID != cellID {
			filtered = append(filtered, loc)
		}
	}

	filtered = append(filtered, DataLocation{
		DatasetID: datasetID,
		CellID:    cellID,
		SizeGB:    sizeGB,
		Available: true,
		LastSync:  time.Now(),
	})
	p.locations[datasetID] = filtered

	slog.Info("DataLocality recorded", "dataset", datasetID, "size_gb", sizeGB, "cell", cellID)
}

// RemoveLocation removes a dataset location (e.g., after deletion).
func (p *Planner) RemoveLocation(datasetID, cellID string) {
	p.mu.Lock()
	defer p.mu.Unlock()

	existing := p.locations[datasetID]
	filtered := make([]DataLocation, 0, len(existing))
	for _, loc := range existing {
		if loc.CellID != cellID {
			filtered = append(filtered, loc)
		}
	}
	p.locations[datasetID] = filtered
}

// GetLocations returns where a dataset resides.
func (p *Planner) GetLocations(datasetID string) []DataLocation {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.locations[datasetID]
}

// ScoreLocality computes a 0.0–1.0 score for how local a dataset is to a cell.
// Returns 1.0 if data is already on the cell.
func (p *Planner) ScoreLocality(datasetID, cellID string) float64 {
	locations := p.GetLocations(datasetID)
	for _, loc := range locations {
		if loc.CellID == cellID && loc.Available {
			return 1.0
		}
	}
	return 0.0
}

// SetBandwidth records network bandwidth for a cell.
func (p *Planner) SetBandwidth(cellID string, mbps float64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.bandwidth[cellID] = mbps
}

// GetBandwidth returns bandwidth estimate for a cell.
func (p *Planner) GetBandwidth(cellID string) float64 {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if bw, ok := p.bandwidth[cellID]; ok && bw > 0 {
		return bw
	}
	return 100.0 // default 100 MB/s
}

// EstimateMovementCost estimates the cost of moving a dataset to a cell.
func (p *Planner) EstimateMovementCost(datasetID, toCell string) *MovementCost {
	locations := p.GetLocations(datasetID)
	if len(locations) == 0 {
		return nil
	}

	// Pick closest location (by bandwidth)
	bestBW := 0.0
	bestCell := ""
	bestSize := 0.0
	for _, loc := range locations {
		if !loc.Available {
			continue
		}
		bw := p.GetBandwidth(loc.CellID)
		if bw > bestBW {
			bestBW = bw
			bestCell = loc.CellID
			bestSize = loc.SizeGB
		}
	}

	if bestCell == "" || bestBW == 0 {
		return nil
	}

	sizeMB := bestSize * 1024
	timeS := sizeMB / bestBW
	cost := bestSize * 0.01 // $0.01/GB transfer cost estimate

	return &MovementCost{
		DatasetID:      datasetID,
		FromCell:       bestCell,
		ToCell:         toCell,
		SizeGB:         bestSize,
		EstimatedTimeS: math.Round(timeS*100) / 100,
		EstimatedCost:  math.Round(cost*100) / 100,
		BandwidthMBps:  bestBW,
	}
}

// BestCell returns the best cell to run a workload given dataset locality.
func (p *Planner) BestCell(datasetIDs []string, preferredCells []string) (string, float64) {
	p.mu.RLock()
	defer p.mu.RUnlock()

	cellScore := make(map[string]float64)

	for _, dsID := range datasetIDs {
		for _, loc := range p.locations[dsID] {
			if loc.Available {
				cellScore[loc.CellID] += loc.SizeGB
			}
		}
	}

	// Boost preferred cells
	for _, pc := range preferredCells {
		cellScore[pc] += 1000 // strong boost
	}

	bestCell := ""
	bestScore := 0.0
	for cell, score := range cellScore {
		if score > bestScore {
			bestScore = score
			bestCell = cell
		}
	}

	return bestCell, bestScore
}

// Stats returns planner statistics.
func (p *Planner) Stats() map[string]interface{} {
	p.mu.RLock()
	defer p.mu.RUnlock()
	datasets := len(p.locations)
	totalLocations := 0
	for _, locs := range p.locations {
		totalLocations += len(locs)
	}
	return map[string]interface{}{
		"datasets_tracked": datasets,
		"total_locations":  totalLocations,
		"cells_tracked":    len(p.bandwidth),
	}
}
