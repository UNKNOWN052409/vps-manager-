package universalcomputefabric

import (
	"context"
	"fmt"
	"math/rand"
	"reflect"
	"sort"
	"testing"
	"time"

	"github.com/omega-vps/nexus/internal/fleet"
)

// The oracle owns value records and implements the contract independently of
// CellPool helpers. Fixed seeds generate operation sequences, not wall-clock work.
type repairModelCell struct {
	id, provider, region string
	offering             fleet.OfferingType
	cores                int
	ram                  float64
	disk                 uint64
	usage                float64
	seen                 time.Time
	status               fleet.NodeStatus
}

type repairModelLease struct {
	token, key                      string
	cells                           []string
	state                           LeaseState
	created, expires, ended, forget time.Time
}

type repairModel struct {
	cells  map[string]repairModelCell
	leases map[string]*repairModelLease
}

func (model *repairModel) cleanup(now time.Time) {
	for id, lease := range model.leases {
		if lease.state == LeaseActive && !now.Before(lease.expires) {
			lease.state = LeaseExpired
			lease.ended = lease.expires
			lease.forget = lease.expires.Add(DefaultLeaseRetention)
		}
		if lease.state != LeaseActive && !now.Before(lease.forget) {
			delete(model.leases, id)
		}
	}
}

func (model *repairModel) owners() map[string]string {
	owners := make(map[string]string)
	for id, lease := range model.leases {
		if lease.state == LeaseActive {
			for _, cell := range lease.cells {
				owners[cell] = id
			}
		}
	}
	return owners
}

func (model *repairModel) entries() int {
	n := 0
	for _, lease := range model.leases {
		n += len(lease.cells)
	}
	return n
}

func repairModelFresh(cell repairModelCell, now time.Time) bool {
	age := now.Sub(cell.seen)
	return cell.status == fleet.StatusAlive && !cell.seen.IsZero() && age >= 0 && age < DefaultCellFreshnessTTL
}

func repairModelRequirements(req WorkloadRequirements) (WorkloadRequirements, string) {
	if req.Replicas == 0 {
		req.Replicas = 1
	}
	if req.Strategy == "" {
		req.Strategy = "any"
	}
	if req.MaxCPUUsage == 0 || req.MaxCPUUsage > 1 {
		req.MaxCPUUsage = 1
	}
	key := fmt.Sprintf("%d/%g/%g/%d/%s/%s", req.MinCPUCores, req.MinRAMGB, req.MaxCPUUsage, req.Replicas, req.Strategy, req.Constraints["provider"])
	return req, key
}

func (model *repairModel) candidates(req WorkloadRequirements, now time.Time) []string {
	req, _ = repairModelRequirements(req)
	owners := model.owners()
	var ids []string
	for id, cell := range model.cells {
		if !repairModelFresh(cell, now) || owners[id] != "" || cell.cores <= 0 ||
			cell.cores < req.MinCPUCores || cell.ram < req.MinRAMGB || cell.usage < 0 || cell.usage >= req.MaxCPUUsage {
			continue
		}
		if provider := req.Constraints["provider"]; provider != "" && provider != cell.provider {
			continue
		}
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		if req.Strategy == "pack" && model.cells[ids[i]].cores != model.cells[ids[j]].cores {
			return model.cells[ids[i]].cores > model.cells[ids[j]].cores
		}
		return ids[i] < ids[j]
	})
	return ids
}

func (model *repairModel) upsert(cell repairModelCell, now time.Time) {
	if previous, ok := model.cells[cell.id]; ok {
		cell.usage = previous.usage
	}
	cell.seen, cell.status = now, fleet.StatusAlive
	model.cells[cell.id] = cell
	if len(model.cells) <= 6 {
		return
	}
	owners := model.owners()
	oldest := ""
	for id, candidate := range model.cells {
		if owners[id] != "" {
			continue
		}
		previous := model.cells[oldest]
		if oldest == "" || candidate.seen.Before(previous.seen) || (candidate.seen.Equal(previous.seen) && id < oldest) {
			oldest = id
		}
	}
	if oldest != "" {
		delete(model.cells, oldest)
	}
}

func (model *repairModel) assert(t *testing.T, f *Fabric, now time.Time) {
	t.Helper()
	assertRepairIndexes(t, f.Pool)
	snapshot := f.Pool.Snapshot()
	if !snapshot.ObservedAt.Equal(now) || snapshot.TotalCells != len(model.cells) || len(snapshot.Cells) != len(model.cells) || snapshot.CapacityBasis != "advertised" {
		t.Fatalf("snapshot identity mismatch: %+v", snapshot)
	}
	owners := model.owners()
	providers := make(map[string]int)
	alive, available, cores, availableCores := 0, 0, 0, 0
	ram, availableRAM := 0.0, 0.0
	var disk, availableDisk uint64
	for id, cell := range model.cells {
		providers[cell.provider]++
		actual := f.Pool.Get(id)
		if actual == nil || actual.Provider != cell.provider || actual.Region != cell.region || actual.Offering != cell.offering || actual.Status != cell.status ||
			actual.CPUCores != cell.cores || actual.RAMGB != cell.ram || actual.CPUUsage != cell.usage || !actual.LastSeen.Equal(cell.seen) {
			t.Fatalf("inventory differs for %s: actual=%+v model=%+v", id, actual, cell)
		}
		if repairModelFresh(cell, now) {
			alive++
			cores += cell.cores
			ram += cell.ram
			disk += cell.disk
			if owners[id] == "" {
				available++
				availableCores += cell.cores
				availableRAM += cell.ram
				availableDisk += cell.disk
			}
		}
	}
	active, reserved := 0, 0
	unique := make(map[string]string)
	for id, lease := range model.leases {
		actual := f.Pool.GetLease(id)
		if actual == nil || actual.ID != lease.token || actual.State != lease.state || !actual.CreatedAt.Equal(lease.created) ||
			!actual.ExpiresAt.Equal(lease.expires) || !actual.EndedAt.Equal(lease.ended) || !actual.ForgetAfter.Equal(lease.forget) || len(actual.Reservations) != len(lease.cells) {
			t.Fatalf("lease differs for %s: actual=%+v model=%+v", id, actual, lease)
		}
		for i, reservation := range actual.Reservations {
			if reservation.PlanID != id || reservation.CellID != lease.cells[i] || reservation.HeldBy != lease.token || !reservation.ExpiresAt.Equal(lease.expires) {
				t.Fatalf("typed reservation mismatch: %+v", reservation)
			}
		}
		if lease.state == LeaseActive {
			active++
			reserved += len(lease.cells)
			for _, cellID := range lease.cells {
				if previous := unique[cellID]; previous != "" {
					t.Fatalf("oracle detected overlapping ownership: %s %s %s", cellID, previous, id)
				}
				unique[cellID] = id
			}
		}
	}
	if snapshot.AliveCells != alive || snapshot.AvailableCells != available || snapshot.TotalCores != cores || snapshot.AvailableCores != availableCores ||
		snapshot.TotalRAMGB != ram || snapshot.AvailableRAMGB != availableRAM || snapshot.TotalDiskGB != disk || snapshot.AvailableDiskGB != availableDisk ||
		snapshot.ActiveLeases != active || snapshot.ReservedCells != reserved || snapshot.LeaseRecords != len(model.leases) || snapshot.ReservationEntries != model.entries() ||
		!reflect.DeepEqual(snapshot.ByProvider, providers) {
		t.Fatalf("accounting differs: snapshot=%+v alive=%d available=%d active=%d reserved=%d entries=%d", snapshot, alive, available, active, reserved, model.entries())
	}
	if snapshot.AvailableCells < 0 || snapshot.AvailableCells > snapshot.AliveCells || snapshot.AliveCells > snapshot.TotalCells ||
		snapshot.AvailableCores < 0 || snapshot.AvailableCores > snapshot.TotalCores || snapshot.AvailableRAMGB < 0 || snapshot.AvailableRAMGB > snapshot.TotalRAMGB ||
		snapshot.ReservedCells < 0 || snapshot.ReservedCells > 12 || snapshot.ReservationEntries < 0 || snapshot.ReservationEntries > 12 || snapshot.LeaseRecords < 0 || snapshot.LeaseRecords > 8 {
		t.Fatalf("nonnegative/bounded invariant failed: %+v", snapshot)
	}
	f.Pool.mu.RLock()
	if len(f.Pool.cellLeases) != len(unique) {
		f.Pool.mu.RUnlock()
		t.Fatal("owner index size differs from active lease ownership")
	}
	for cellID, owner := range unique {
		actual := f.Pool.cellLeases[cellID]
		if actual.PlanID != owner || actual.HeldBy != model.leases[owner].token {
			f.Pool.mu.RUnlock()
			t.Fatalf("owner index drift for %s", cellID)
		}
	}
	f.Pool.mu.RUnlock()
	status := f.Status()
	poolStats := status["pool"].(map[string]interface{})
	lifecyclePool := status["lifecycle"].(map[string]interface{})["pool"]
	if status["alive_cells"] != alive || status["total_cores"] != cores || poolStats["generation"] != snapshot.Generation ||
		poolStats["observed_at"] != now.Format(time.RFC3339Nano) || !reflect.DeepEqual(poolStats, lifecyclePool) {
		t.Fatalf("API snapshot fields disagree: %+v", status)
	}
}

func TestRepairGeneratedOperationSequences(t *testing.T) {
	for seed := int64(1); seed <= 24; seed++ {
		t.Run(fmt.Sprintf("seed_%02d", seed), func(t *testing.T) {
			rng := rand.New(rand.NewSource(seed))
			f, clock := newRepairFabric()
			f.Pool.maxPoolSize = 6
			f.Pool.maxLeaseRecords = 8
			f.Pool.maxReservationEntries = 12
			model := &repairModel{cells: make(map[string]repairModelCell), leases: make(map[string]*repairModelLease)}
			for step := 0; step < 384; step++ {
				id := fmt.Sprintf("c%d", rng.Intn(8))
				workload := fmt.Sprintf("w%d", rng.Intn(10))
				now := clock.read()
				model.cleanup(now)
				f.Pool.GetLease("_cleanup_")
				req := WorkloadRequirements{MinCPUCores: []int{1, 4, 16}[rng.Intn(3)], MinRAMGB: []float64{0, 4, 16}[rng.Intn(3)], MaxCPUUsage: []float64{0, 0.6, 1}[rng.Intn(3)], Replicas: 1 + rng.Intn(2), Strategy: []string{"spread", "pack"}[rng.Intn(2)]}
				if rng.Intn(3) == 0 {
					req.Constraints = map[string]string{"provider": fmt.Sprintf("p%d", rng.Intn(2))}
				}
				switch operation := rng.Intn(13); operation {
				case 0, 1:
					cell := repairModelCell{id: id, provider: fmt.Sprintf("p%d", rng.Intn(2)), region: fmt.Sprintf("r%d", rng.Intn(2)), offering: []fleet.OfferingType{fleet.OfferingCPU, fleet.OfferingGPU}[rng.Intn(2)], cores: []int{2, 4, 8}[rng.Intn(3)], ram: []float64{4, 8, 16}[rng.Intn(3)], disk: 16}
					f.Pool.AddOrUpdate(id, cell.provider, cell.region, cell.offering, cell.cores, cell.ram, cell.disk, 100, 0.1)
					model.upsert(cell, now)
				case 2:
					f.Pool.Remove(id)
					delete(model.cells, id)
				case 3:
					usage := []float64{0, 0.5, 0.99, 1}[rng.Intn(4)]
					f.Pool.UpdateMetrics(id, usage, 0.2, 1)
					if cell, ok := model.cells[id]; ok {
						cell.usage, cell.seen = usage, now
						model.cells[id] = cell
					}
				case 4:
					clock.advance([]time.Duration{time.Nanosecond, time.Second, DefaultReservationTTL, DefaultCellFreshnessTTL, DefaultReservationTTL + DefaultLeaseRetention}[rng.Intn(5)])
				case 5:
					normal, key := repairModelRequirements(req)
					route := f.ExecuteWorkload(workload, &req)
					want := AdmissionAccepted
					var expected []string
					if previous := model.leases[workload]; previous != nil {
						if previous.key != key {
							want = AdmissionConflict
						} else if previous.state == LeaseActive {
							want = AdmissionReplayed
						} else {
							want = AdmissionTerminal
						}
					} else if len(model.leases) >= 8 || model.entries()+normal.Replicas > 12 {
						want = AdmissionRejected
					} else {
						candidates := model.candidates(normal, now)
						if len(candidates) < normal.Replicas {
							want = AdmissionRejected
						} else {
							expected = append(expected, candidates[:normal.Replicas]...)
						}
					}
					if route.Admission != want || route.Status != "proposed" || !reflect.DeepEqual(route.CellIDs, expected) {
						t.Fatalf("seed=%d step=%d admission=%+v want=%s cells=%v", seed, step, route, want, expected)
					}
					if want == AdmissionAccepted {
						if route.Lease == nil || route.Lease.ID == "" || route.Provider != model.cells[expected[0]].provider {
							t.Fatalf("seed=%d step=%d missing admission metadata", seed, step)
						}
						model.leases[workload] = &repairModelLease{token: route.Lease.ID, key: key, cells: append([]string(nil), expected...), state: LeaseActive, created: now, expires: now.Add(DefaultReservationTTL), forget: now.Add(DefaultReservationTTL + DefaultLeaseRetention)}
					} else if want == AdmissionReplayed || want == AdmissionTerminal {
						if !route.Replayed || route.Lease == nil || route.Lease.ID != model.leases[workload].token {
							t.Fatalf("seed=%d step=%d replay changed token", seed, step)
						}
					}
					if route.Lease != nil && len(route.Lease.Reservations) > 0 {
						route.Lease.Reservations[0].CellID = "snapshot-only"
					}
				case 6, 7:
					state := LeaseReleased
					if operation == 7 {
						state = LeaseCancelled
					}
					token, want := "wrong-token", false
					if previous := model.leases[workload]; previous != nil && rng.Intn(3) != 0 {
						token = previous.token
						want = previous.state == LeaseActive || previous.state == state
						if previous.state == LeaseActive {
							previous.state, previous.ended, previous.forget = state, now, now.Add(DefaultLeaseRetention)
						}
					}
					var actual bool
					if state == LeaseReleased {
						actual = f.ReleaseWorkload(workload, token)
					} else {
						actual = f.CancelWorkload(workload, token)
					}
					if actual != want {
						t.Fatalf("seed=%d step=%d finish=%v want=%v", seed, step, actual, want)
					}
				case 8:
					healthy, unhealthy, retired := 0, 0, 0
					for id, cell := range model.cells {
						if cell.status != fleet.StatusAlive {
							continue
						}
						if now.Sub(cell.seen) >= DefaultCellFreshnessTTL {
							delete(model.cells, id)
							retired++
						} else if cell.usage > 0.95 {
							unhealthy++
						} else {
							healthy++
						}
					}
					h, u, r := f.HealthCheck(context.Background())
					if h != healthy || u != unhealthy || r != retired {
						t.Fatalf("seed=%d step=%d health=%d/%d/%d want=%d/%d/%d", seed, step, h, u, r, healthy, unhealthy, retired)
					}
				case 9:
					if cell := f.Pool.Get(id); cell != nil {
						cell.ID, cell.Provider, cell.CPUCores = "snapshot-only", "snapshot-only", -1
					}
					for _, cell := range f.Pool.List("", "", "", false) {
						cell.Status, cell.LastSeen = fleet.StatusCrashed, time.Time{}
					}
					snapshot := f.Pool.Snapshot()
					if len(snapshot.Cells) > 0 {
						snapshot.Cells[0].CPUCores = -1
					}
					snapshot.ByProvider["snapshot-only"] = -1
					if lease := f.Pool.GetLease(workload); lease != nil && len(lease.Reservations) > 0 {
						lease.Reservations[0].HeldBy = "snapshot-only"
					}
				case 10:
					candidates := model.candidates(req, now)
					var expected []string
					if len(candidates) >= req.Replicas {
						expected = candidates[:req.Replicas]
					}
					plan := f.Planner.Plan("proposal", "generic", &req)
					if plan.Status != "proposed" || !reflect.DeepEqual(plan.TargetCells, expected) {
						t.Fatalf("seed=%d step=%d planner disagrees with oracle: %+v want=%v", seed, step, plan, expected)
					}
				case 11:
					ctx, cancel := context.WithCancel(context.Background())
					cancel()
					route := f.ExecuteWorkloadContext(ctx, workload, &req)
					if route.Admission != AdmissionCancelled || len(route.CellIDs) != 0 || route.Lease != nil {
						t.Fatalf("seed=%d step=%d pre-cancel acquired ownership", seed, step)
					}
				case 12:
					if cell, ok := model.cells[id]; ok {
						cell.status = fleet.StatusCrashed
						model.cells[id] = cell
						f.Pool.mu.Lock()
						f.Pool.cells[id].Status = fleet.StatusCrashed
						f.Pool.mu.Unlock()
					}
				}
				now = clock.read()
				model.cleanup(now)
				f.Pool.GetLease("_cleanup_")
				model.assert(t, f, now)
			}
		})
	}
}
