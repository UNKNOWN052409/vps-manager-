package universalcomputefabric

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/omega-vps/nexus/internal/cognitive"
)

const (
	DefaultReservationTTL        = 3 * time.Minute
	DefaultLeaseRetention        = 10 * time.Minute
	DefaultMaxLeaseRecords       = 10000
	DefaultMaxReservationEntries = 10000
	maxWorkloadIDBytes           = 256
	maxConstraintCount           = 32
	maxConstraintKeyBytes        = 128
	maxConstraintValueBytes      = 512
)

// AdmissionStatus describes local ownership, never remote execution state.
type AdmissionStatus string

const (
	AdmissionAccepted  AdmissionStatus = "admitted"
	AdmissionReplayed  AdmissionStatus = "already_admitted"
	AdmissionTerminal  AdmissionStatus = "terminal"
	AdmissionConflict  AdmissionStatus = "conflict"
	AdmissionRejected  AdmissionStatus = "rejected"
	AdmissionCancelled AdmissionStatus = "cancelled"
)

type LeaseState string

const (
	LeaseActive    LeaseState = "active"
	LeaseReleased  LeaseState = "released"
	LeaseCancelled LeaseState = "cancelled"
	LeaseExpired   LeaseState = "expired"
)

// WorkloadLease contains independent copies of existing typed TTL reservations.
// Each reservation exclusively owns one whole cell. Expiry releases local
// accounting only: callers must bound execution by the TTL and stop work before
// release/cancel. This package cannot stop or fence a remote process.
type WorkloadLease struct {
	ID           string                  `json:"lease_id"`
	WorkloadID   string                  `json:"workload_id"`
	State        LeaseState              `json:"state"`
	CreatedAt    time.Time               `json:"created_at"`
	ExpiresAt    time.Time               `json:"expires_at"`
	EndedAt      time.Time               `json:"ended_at,omitempty"`
	ForgetAfter  time.Time               `json:"forget_after"`
	Reservations []cognitive.Reservation `json:"reservations"`
}

type workloadReservation struct {
	lease       WorkloadLease
	fingerprint [sha256.Size]byte
	stopCancel  func() bool
}

func cloneLease(lease WorkloadLease) *WorkloadLease {
	lease.Reservations = append([]cognitive.Reservation(nil), lease.Reservations...)
	return &lease
}

func copyConstraints(constraints map[string]string) map[string]string {
	if len(constraints) == 0 {
		return nil
	}
	copy := make(map[string]string, len(constraints))
	for key, value := range constraints {
		copy[key] = value
	}
	return copy
}

func normalizeRequirements(input *WorkloadRequirements) (WorkloadRequirements, string) {
	var reqs WorkloadRequirements
	if input != nil {
		reqs = *input
	}
	if reqs.MinCPUCores < 0 || reqs.MinRAMGB < 0 || math.IsNaN(reqs.MinRAMGB) ||
		math.IsInf(reqs.MinRAMGB, 0) || reqs.MaxCPUUsage < 0 ||
		math.IsNaN(reqs.MaxCPUUsage) || math.IsInf(reqs.MaxCPUUsage, 0) ||
		reqs.Replicas < 0 || reqs.Replicas > DefaultMaxLeaseRecords {
		return WorkloadRequirements{}, "invalid_requirements"
	}
	if reqs.MaxCPUUsage == 0 || reqs.MaxCPUUsage > 1 {
		// Metrics use fractions. Values above one are capped, including legacy
		// callers that supplied percentage-like upper bounds.
		reqs.MaxCPUUsage = 1
	}
	if reqs.MinRAMGB == 0 {
		reqs.MinRAMGB = 0 // canonicalize negative zero for idempotency
	}
	if reqs.Replicas == 0 {
		reqs.Replicas = 1
	}
	if reqs.Strategy == "" {
		reqs.Strategy = "any"
	}
	switch reqs.Strategy {
	case "single", "any":
		if reqs.Replicas != 1 {
			return WorkloadRequirements{}, "invalid_requirements"
		}
	case "spread", "pack":
	default:
		return WorkloadRequirements{}, "invalid_requirements"
	}
	if len(reqs.Constraints) > maxConstraintCount {
		return WorkloadRequirements{}, "invalid_requirements"
	}
	for key, value := range reqs.Constraints {
		if len(key) > maxConstraintKeyBytes || len(value) > maxConstraintValueBytes {
			return WorkloadRequirements{}, "invalid_requirements"
		}
	}
	reqs.Constraints = copyConstraints(reqs.Constraints)
	return reqs, ""
}

func scoreForOrder(score float64) float64 {
	if math.IsNaN(score) {
		return math.Inf(-1)
	}
	return score
}

func sortCandidates(cells []*PooledCell, strategy string) {
	sort.Slice(cells, func(i, j int) bool {
		if strategy == "pack" && cells[i].CPUCores != cells[j].CPUCores {
			return cells[i].CPUCores > cells[j].CPUCores
		}
		left, right := scoreForOrder(cells[i].Score), scoreForOrder(cells[j].Score)
		if left != right {
			return left > right
		}
		return cells[i].ID < cells[j].ID
	})
}

func cellFits(cell *PooledCell, reqs WorkloadRequirements) bool {
	return strings.TrimSpace(cell.ID) != "" && cell.CPUCores > 0 && cell.CPUCores >= reqs.MinCPUCores &&
		!math.IsNaN(cell.RAMGB) && !math.IsInf(cell.RAMGB, 0) &&
		cell.RAMGB >= 0 && cell.RAMGB >= reqs.MinRAMGB &&
		!math.IsNaN(cell.CPUUsage) && !math.IsInf(cell.CPUUsage, 0) &&
		cell.CPUUsage >= 0 && cell.CPUUsage < reqs.MaxCPUUsage &&
		matchesConstraints(cell, reqs.Constraints)
}

func (cp *CellPool) candidatesLocked(reqs WorkloadRequirements, now time.Time) []*PooledCell {
	var candidates []*PooledCell
	for _, cell := range cp.cells {
		if cp.eligibleLocked(cell, now) && !cp.reservedLocked(cell.ID, now) && cellFits(cell, reqs) {
			candidates = append(candidates, cell)
		}
	}
	sortCandidates(candidates, reqs.Strategy)
	return candidates
}

func (cp *CellPool) reservedLocked(cellID string, now time.Time) bool {
	owner, ok := cp.cellLeases[cellID]
	if !ok {
		return false
	}
	record := cp.reservations[owner.PlanID]
	return record != nil && record.lease.ID == owner.HeldBy &&
		record.lease.State == LeaseActive && now.Before(record.lease.ExpiresAt)
}

func (cp *CellPool) finishReservationLocked(record *workloadReservation, state LeaseState, now time.Time) {
	if record.lease.State != LeaseActive {
		return
	}
	for _, reservation := range record.lease.Reservations {
		if cp.cellLeases[reservation.CellID].HeldBy == record.lease.ID {
			delete(cp.cellLeases, reservation.CellID)
		}
	}
	record.lease.State = state
	record.lease.EndedAt = now
	record.lease.ForgetAfter = now.Add(DefaultLeaseRetention)
	if record.stopCancel != nil {
		record.stopCancel()
		record.stopCancel = nil
	}
	cp.generation++
}

func (cp *CellPool) cleanupReservationsLocked(now time.Time) {
	for workloadID, record := range cp.reservations {
		if record.lease.State == LeaseActive && !now.Before(record.lease.ExpiresAt) {
			cp.finishReservationLocked(record, LeaseExpired, record.lease.ExpiresAt)
		}
		if record.lease.State != LeaseActive && !now.Before(record.lease.ForgetAfter) {
			cp.reservationEntries -= len(record.lease.Reservations)
			delete(cp.reservations, workloadID)
			cp.generation++
		}
	}
}

// GetLease returns an independent lease snapshot. Terminal IDs are retained for
// DefaultLeaseRetention; after that horizon the same ID may acquire a new token.
func (cp *CellPool) GetLease(workloadID string) *WorkloadLease {
	cp.mu.Lock()
	defer cp.mu.Unlock()
	cp.cleanupReservationsLocked(cp.nowLocked())
	if record := cp.reservations[workloadID]; record != nil {
		return cloneLease(record.lease)
	}
	return nil
}

func (cp *CellPool) finishLease(workloadID, leaseID string, state LeaseState) bool {
	if leaseID == "" {
		return false
	}
	cp.mu.Lock()
	defer cp.mu.Unlock()
	now := cp.nowLocked()
	cp.cleanupReservationsLocked(now)
	record := cp.reservations[workloadID]
	if record == nil || record.lease.ID != leaseID {
		return false
	}
	if record.lease.State != LeaseActive {
		return record.lease.State == state
	}
	cp.finishReservationLocked(record, state, now)
	return true
}

func (cp *CellPool) admit(ctx context.Context, workloadID string, input *WorkloadRequirements) *ExecutionRoute {
	route := &ExecutionRoute{WorkloadID: workloadID, Status: "proposed", Admission: AdmissionRejected}
	if strings.TrimSpace(workloadID) == "" || len(workloadID) > maxWorkloadIDBytes {
		route.Reason = "invalid_workload_id"
		return route
	}
	reqs, reason := normalizeRequirements(input)
	if reason != "" {
		route.Reason = reason
		return route
	}
	route.Parallel = reqs.Replicas > 1
	encoded, err := json.Marshal(reqs)
	if err != nil {
		route.Reason = "invalid_requirements"
		return route
	}
	fingerprint := sha256.Sum256(encoded)

	cp.mu.Lock()
	defer cp.mu.Unlock()
	now := cp.nowLocked()
	cp.cleanupReservationsLocked(now)
	if ctx.Err() != nil {
		route.Admission = AdmissionCancelled
		route.Reason = "context_cancelled"
		return route
	}
	if existing := cp.reservations[workloadID]; existing != nil {
		if existing.fingerprint != fingerprint {
			route.Admission = AdmissionConflict
			route.Reason = "workload_id_conflict"
			return route
		}
		route.Replayed = true
		route.Lease = cloneLease(existing.lease)
		if existing.lease.State == LeaseActive {
			route.Admission = AdmissionReplayed
		} else {
			route.Admission = AdmissionTerminal
			route.Reason = string(existing.lease.State)
		}
		// No dispatch targets: the existing caller dispatches every returned ID.
		return route
	}
	if len(cp.reservations) >= cp.maxLeaseRecords ||
		reqs.Replicas > cp.maxReservationEntries-cp.reservationEntries {
		route.Reason = "reservation_ledger_full"
		return route
	}
	candidates := cp.candidatesLocked(reqs, now)
	if len(candidates) < reqs.Replicas {
		route.Reason = "insufficient_capacity"
		return route
	}
	var token [16]byte
	if _, err := rand.Read(token[:]); err != nil {
		route.Reason = "reservation_token_unavailable"
		return route
	}
	if ctx.Err() != nil {
		route.Admission = AdmissionCancelled
		route.Reason = "context_cancelled"
		return route
	}
	leaseID := hex.EncodeToString(token[:])
	expires := now.Add(DefaultReservationTTL)
	record := &workloadReservation{
		fingerprint: fingerprint,
		lease: WorkloadLease{
			ID:          leaseID,
			WorkloadID:  workloadID,
			State:       LeaseActive,
			CreatedAt:   now,
			ExpiresAt:   expires,
			ForgetAfter: expires.Add(DefaultLeaseRetention),
		},
	}
	for _, cell := range candidates[:reqs.Replicas] {
		reservation := cognitive.Reservation{
			PlanID:    workloadID,
			CellID:    cell.ID,
			ExpiresAt: expires,
			HeldBy:    leaseID,
		}
		record.lease.Reservations = append(record.lease.Reservations, reservation)
		cp.cellLeases[cell.ID] = reservation
		route.CellIDs = append(route.CellIDs, cell.ID)
	}
	cp.reservations[workloadID] = record
	cp.reservationEntries += len(record.lease.Reservations)
	cp.generation++
	route.Provider = candidates[0].Provider
	route.Admission = AdmissionAccepted
	if ctx.Done() != nil {
		// Only the first successful admission binds a cancellation callback.
		// Retries neither replace its owner nor add another callback.
		record.stopCancel = context.AfterFunc(ctx, func() {
			cp.finishLease(workloadID, leaseID, LeaseCancelled)
		})
	}
	if ctx.Err() != nil {
		cp.finishReservationLocked(record, LeaseCancelled, now)
		route.CellIDs = nil
		route.Admission = AdmissionCancelled
		route.Reason = "context_cancelled"
	}
	route.Lease = cloneLease(record.lease)
	return route
}

// ExecuteWorkloadContext reserves all requested replicas atomically. Cancellation
// releases local ownership, so use a context whose cancellation also stops dispatch.
// Neither this method nor ExecuteWorkload executes commands. Replays return the
// original lease without extending it and with no CellIDs to dispatch again.
func (f *Fabric) ExecuteWorkloadContext(ctx context.Context, workloadID string, reqs *WorkloadRequirements) *ExecutionRoute {
	if ctx == nil {
		ctx = context.Background()
	}
	route := f.Pool.admit(ctx, workloadID, reqs)
	accepted := route.Admission == AdmissionAccepted || route.Admission == AdmissionReplayed
	f.Router.recordRoute(accepted)
	if !route.Replayed {
		f.Planner.recordPlan(route.Admission == AdmissionAccepted)
	}
	return route
}

// ReleaseWorkload ends a lease only when its token matches. Call after dispatch
// has stopped; true also means an identical release was already applied.
func (f *Fabric) ReleaseWorkload(workloadID, leaseID string) bool {
	return f.Pool.finishLease(workloadID, leaseID, LeaseReleased)
}

// CancelWorkload ends local admission only; the caller must stop remote work.
func (f *Fabric) CancelWorkload(workloadID, leaseID string) bool {
	return f.Pool.finishLease(workloadID, leaseID, LeaseCancelled)
}
