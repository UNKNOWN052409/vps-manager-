package universalcomputefabric

import (
	"context"
	"fmt"
	"math"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/omega-vps/nexus/internal/fleet"
)

type repairClock struct {
	mu  sync.Mutex
	now time.Time
}

func (clock *repairClock) read() time.Time {
	clock.mu.Lock()
	defer clock.mu.Unlock()
	return clock.now
}

func (clock *repairClock) advance(delta time.Duration) {
	clock.mu.Lock()
	clock.now = clock.now.Add(delta)
	clock.mu.Unlock()
}

func newRepairFabric() (*Fabric, *repairClock) {
	f := NewFabric(nil)
	clock := &repairClock{now: time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)}
	f.Pool.clock = clock.read
	return f, clock
}

func addRepairCell(pool *CellPool, id string) {
	pool.AddOrUpdate(id, "p0", "r0", fleet.OfferingCPU, 4, 8, 16, 100, 0.1)
}

func assertRepairIndexes(t *testing.T, pool *CellPool) {
	t.Helper()
	pool.mu.RLock()
	defer pool.mu.RUnlock()
	providers := make(map[string]map[string]bool)
	regions := make(map[string]map[string]bool)
	offerings := make(map[string]map[string]bool)
	for id, cell := range pool.cells {
		if cell.ID != id {
			t.Fatalf("cell key %q has ID %q", id, cell.ID)
		}
		for _, index := range []struct {
			values map[string]map[string]bool
			key    string
		}{
			{providers, cell.Provider},
			{regions, cell.Region},
			{offerings, string(cell.Offering)},
		} {
			if index.values[index.key] == nil {
				index.values[index.key] = make(map[string]bool)
			}
			index.values[index.key][id] = true
		}
	}
	if !reflect.DeepEqual(pool.byProvider, providers) ||
		!reflect.DeepEqual(pool.byRegion, regions) ||
		!reflect.DeepEqual(pool.byOffering, offerings) {
		t.Fatalf("indexes differ from inventory: providers=%v regions=%v offerings=%v", pool.byProvider, pool.byRegion, pool.byOffering)
	}
}

func TestRepairSnapshotsAndIndexOwnership(t *testing.T) {
	f, clock := newRepairFabric()
	addRepairCell(f.Pool, "a")
	before := f.Pool.Snapshot()
	joined := f.Pool.Get("a").JoinedAt
	get := f.Pool.Get("a")
	get.Provider, get.CPUCores, get.LastSeen = "poison", -1, time.Time{}
	list := f.Pool.List("", "", "", false)
	list[0].ID, list[0].Offering = "poison", fleet.OfferingGPU
	before.Cells[0].Region = "snapshot-only"
	before.ByProvider["p0"] = 99
	stats := before.Stats()
	stats["by_provider"].(map[string]int)["p0"] = -1
	if before.ByProvider["p0"] != 99 {
		t.Fatal("Stats aliases snapshot map")
	}
	cell := f.Pool.Get("a")
	if cell.Provider != "p0" || cell.CPUCores != 4 || cell.Region != "r0" || cell.Offering != fleet.OfferingCPU {
		t.Fatalf("returned pointer mutated inventory: %+v", cell)
	}

	clock.advance(time.Second)
	f.Pool.AddOrUpdate("a", "p1", "r1", fleet.OfferingGPU, 8, 16, 32, 200, 0.2)
	cell = f.Pool.Get("a")
	if cell.Provider != "p1" || cell.Region != "r1" || cell.Offering != fleet.OfferingGPU || !cell.JoinedAt.Equal(joined) {
		t.Fatalf("update lost identity or offering: %+v", cell)
	}
	assertRepairIndexes(t, f.Pool)
	if before.Cells[0].CPUCores != 4 || before.Cells[0].Provider != "p0" {
		t.Fatal("old snapshot changed after update")
	}
	if f.Pool.Get("missing") != nil {
		t.Fatal("missing Get must be nil")
	}
	f.Pool.Remove("a")
	assertRepairIndexes(t, f.Pool)
	if f.Pool.Stats()["total_cells"] != 0 {
		t.Fatal("Remove retained inventory")
	}
}

func TestRepairFreshnessOracleBoundaries(t *testing.T) {
	f, clock := newRepairFabric()
	now := clock.read()
	cases := []struct {
		id       string
		seen     time.Time
		status   fleet.NodeStatus
		eligible bool
	}{
		{"fresh", now, fleet.StatusAlive, true},
		{"near", now.Add(-DefaultCellFreshnessTTL + time.Nanosecond), fleet.StatusAlive, true},
		{"boundary", now.Add(-DefaultCellFreshnessTTL), fleet.StatusAlive, false},
		{"old", now.Add(-DefaultCellFreshnessTTL - time.Nanosecond), fleet.StatusAlive, false},
		{"future", now.Add(time.Nanosecond), fleet.StatusAlive, false},
		{"zero", time.Time{}, fleet.StatusAlive, false},
		{"crashed", now, fleet.StatusCrashed, false},
	}
	var expected []string
	for _, tc := range cases {
		addRepairCell(f.Pool, tc.id)
		f.Pool.mu.Lock()
		f.Pool.cells[tc.id].LastSeen = tc.seen
		f.Pool.cells[tc.id].Status = tc.status
		f.Pool.mu.Unlock()
		if tc.eligible {
			expected = append(expected, tc.id)
		}
	}
	sort.Strings(expected)
	var actual []string
	for _, cell := range f.Pool.List("", "", "", true) {
		actual = append(actual, cell.ID)
	}
	sort.Strings(actual)
	if !reflect.DeepEqual(actual, expected) {
		t.Fatalf("freshness oracle: got %v want %v", actual, expected)
	}
	cores, ram, disk, cells := f.AggregateResources()
	if cells != len(expected) || cores != 4*cells || ram != float64(8*cells) || disk != uint64(16*cells) {
		t.Fatalf("aggregate includes stale inventory: %d %v %d %d", cores, ram, disk, cells)
	}
	snapshot := f.Pool.Snapshot()
	if snapshot.TotalCells != len(cases) || snapshot.AliveCells != cells || snapshot.CapacityBasis != "advertised" {
		t.Fatalf("incorrect snapshot: %+v", snapshot)
	}
	reqs := &WorkloadRequirements{MinCPUCores: 1, MinRAMGB: 1, Replicas: len(expected), Strategy: "spread"}
	proposal := f.Router.Route("proposal", reqs)
	if proposal.Status != "proposed" || proposal.Lease != nil || proposal.Admission != "" || len(proposal.CellIDs) != len(expected) {
		t.Fatalf("static route is not clearly a proposal: %+v", proposal)
	}
	if f.Pool.Snapshot().ReservedCells != 0 {
		t.Fatal("static planning acquired ownership")
	}
	route := f.ExecuteWorkload("fresh-only", reqs)
	if route.Admission != AdmissionAccepted || !reflect.DeepEqual(route.CellIDs, expected) {
		t.Fatalf("admission disagrees with freshness oracle: %+v", route)
	}
	if f.Pool.Snapshot().AvailableCells != 0 {
		t.Fatal("reserved fresh cells remain available")
	}
	for _, tc := range cases {
		if !f.Pool.Get(tc.id).LastSeen.Equal(tc.seen) {
			t.Fatalf("read or admission refreshed %s", tc.id)
		}
	}
}

func TestRepairHealthDoesNotRefreshCachedMetrics(t *testing.T) {
	f, clock := newRepairFabric()
	addRepairCell(f.Pool, "busy")
	f.Pool.UpdateMetrics("busy", 0.99, 0.2, 1)
	observed := f.Pool.Get("busy").LastSeen
	clock.advance(4 * time.Minute)
	healthy, unhealthy, retired := f.HealthCheck(context.Background())
	if healthy != 0 || unhealthy != 1 || retired != 0 || !f.Pool.Get("busy").LastSeen.Equal(observed) {
		t.Fatalf("health fabricated an observation: h=%d u=%d r=%d", healthy, unhealthy, retired)
	}
	f.Rebalance()
	if !f.Pool.Get("busy").LastSeen.Equal(observed) {
		t.Fatal("rebalance refreshed observation")
	}
	clock.advance(6 * time.Minute)
	if len(f.Pool.List("", "", "", true)) != 0 || f.Pool.Stats()["alive_cells"] != 0 {
		t.Fatal("stale Alive cell remains eligible at the TTL boundary")
	}
	healthy, unhealthy, retired = f.HealthCheck(context.Background())
	if healthy != 0 || unhealthy != 0 || retired != 1 || f.Pool.Get("busy") != nil {
		t.Fatalf("stale cell not retired: h=%d u=%d r=%d", healthy, unhealthy, retired)
	}
	assertRepairIndexes(t, f.Pool)
}

func TestRepairCPUDefaultAndInputBounds(t *testing.T) {
	cases := []struct {
		name string
		cpu  float64
		reqs WorkloadRequirements
		want bool
	}{
		{"omitted-idle", 0, WorkloadRequirements{MinCPUCores: 2, MinRAMGB: 4}, true},
		{"explicit-fraction", 0.5, WorkloadRequirements{MaxCPUUsage: 0.6}, true},
		{"strict-boundary", 0.6, WorkloadRequirements{MaxCPUUsage: 0.6}, false},
		{"legacy-upper-bound", 0.5, WorkloadRequirements{MaxCPUUsage: 99}, true},
		{"busy-default", 1, WorkloadRequirements{}, false},
		{"negative-minimum", 0, WorkloadRequirements{MinCPUCores: -1}, false},
		{"negative-threshold", 0, WorkloadRequirements{MaxCPUUsage: -1}, false},
		{"nan-ram", 0, WorkloadRequirements{MinRAMGB: math.NaN()}, false},
		{"infinite-threshold", 0, WorkloadRequirements{MaxCPUUsage: math.Inf(1)}, false},
		{"negative-metric", -0.1, WorkloadRequirements{}, false},
		{"nan-metric", math.NaN(), WorkloadRequirements{}, false},
		{"replica-overflow", 0, WorkloadRequirements{Replicas: DefaultMaxLeaseRecords + 1, Strategy: "spread"}, false},
		{"single-many", 0, WorkloadRequirements{Replicas: 2, Strategy: "single"}, false},
		{"unknown-strategy", 0, WorkloadRequirements{Strategy: "unknown"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, _ := newRepairFabric()
			addRepairCell(f.Pool, "a")
			f.Pool.UpdateMetrics("a", tc.cpu, 0, 0)
			plan := f.Planner.Plan("plan", "generic", &tc.reqs)
			route := f.ExecuteWorkload("admit", &tc.reqs)
			if (len(plan.TargetCells) == 1) != tc.want || (route.Admission == AdmissionAccepted) != tc.want {
				t.Fatalf("planner/admission mismatch: plan=%+v route=%+v", plan, route)
			}
		})
	}
	f, _ := newRepairFabric()
	addRepairCell(f.Pool, "a")
	reqs := &WorkloadRequirements{Constraints: map[string]string{"provider": "p0"}}
	plan := f.Planner.Plan("p", "generic", reqs)
	plan.Constraints["provider"] = "changed"
	if reqs.Constraints["provider"] != "p0" {
		t.Fatal("planner aliases caller constraints")
	}
	if f.ExecuteWorkload("nil-requirements", nil).Admission != AdmissionAccepted {
		t.Fatal("nil requirements should use safe defaults")
	}
}

func TestRepairAdmissionAtomicReplayAndRelease(t *testing.T) {
	f, clock := newRepairFabric()
	addRepairCell(f.Pool, "a")
	addRepairCell(f.Pool, "b")
	rejected := f.ExecuteWorkload("too-many", &WorkloadRequirements{Replicas: 3, Strategy: "spread"})
	if rejected.Admission != AdmissionRejected || f.Pool.Snapshot().ReservedCells != 0 {
		t.Fatal("insufficient replicas acquired a partial reservation")
	}
	reqs := &WorkloadRequirements{MinCPUCores: 2, MinRAMGB: 4, Replicas: 2, Strategy: "spread", Constraints: map[string]string{"provider": "p0"}}
	route := f.ExecuteWorkload("owner", reqs)
	if route.Admission != AdmissionAccepted || route.Status != "proposed" || len(route.CellIDs) != 2 || !route.Parallel || route.Lease == nil {
		t.Fatalf("expected local admission: %+v", route)
	}
	lease := f.Pool.GetLease("owner")
	clock.advance(30 * time.Second)
	replay := f.ExecuteWorkload("owner", reqs)
	if replay.Admission != AdmissionReplayed || !replay.Replayed || len(replay.CellIDs) != 0 || replay.Lease.ID != lease.ID || !replay.Lease.ExpiresAt.Equal(lease.ExpiresAt) {
		t.Fatalf("replay extended or dispatched ownership: %+v", replay)
	}
	if f.ExecuteWorkload("other", nil).Admission != AdmissionRejected {
		t.Fatal("second workload overcommitted a cell")
	}
	changed := *reqs
	changed.MinCPUCores++
	if f.ExecuteWorkload("owner", &changed).Admission != AdmissionConflict {
		t.Fatal("same ID with different requirements must conflict")
	}
	route.CellIDs[0] = "poison"
	route.Lease.Reservations[0].CellID = "poison"
	route.Lease.Reservations[0].HeldBy = "poison"
	route.Lease.ExpiresAt = time.Time{}
	copy := f.Pool.GetLease("owner")
	copy.Reservations[0].PlanID = "poison"
	if f.Pool.GetLease("owner").Reservations[0].PlanID != "owner" || f.Pool.GetLease("owner").Reservations[0].CellID != "a" {
		t.Fatal("route or lease snapshot aliases ledger")
	}
	if f.ReleaseWorkload("owner", "wrong-token") || !f.ReleaseWorkload("owner", lease.ID) || !f.ReleaseWorkload("owner", lease.ID) {
		t.Fatal("token-checked idempotent release failed")
	}
	if terminal := f.ExecuteWorkload("owner", reqs); terminal.Admission != AdmissionTerminal || len(terminal.CellIDs) != 0 {
		t.Fatalf("released ID dispatched again inside retention: %+v", terminal)
	}
	if snapshot := f.Pool.Snapshot(); snapshot.ReservedCells != 0 || snapshot.AvailableCells != 2 {
		t.Fatalf("release left invalid accounting: %+v", snapshot)
	}
}

func TestRepairExpiryRetentionAndReRegistration(t *testing.T) {
	f, clock := newRepairFabric()
	addRepairCell(f.Pool, "a")
	first := f.ExecuteWorkload("owner", nil)
	oldToken := first.Lease.ID
	f.Pool.Remove("a")
	addRepairCell(f.Pool, "a")
	if f.ExecuteWorkload("second", nil).Admission != AdmissionRejected {
		t.Fatal("remove/re-register bypassed active ownership")
	}
	clock.advance(DefaultReservationTTL)
	if snapshot := f.Pool.Snapshot(); snapshot.ReservedCells != 0 || snapshot.AvailableCells != 1 {
		t.Fatalf("expiry boundary accounting is wrong: %+v", snapshot)
	}
	if lease := f.Pool.GetLease("owner"); lease.State != LeaseExpired || !lease.EndedAt.Equal(first.Lease.ExpiresAt) {
		t.Fatalf("expiry is not fixed to original TTL: %+v", lease)
	}
	if f.ExecuteWorkload("owner", nil).Admission != AdmissionTerminal {
		t.Fatal("expired ID replayed inside retention")
	}
	clock.advance(DefaultLeaseRetention)
	f.Pool.UpdateMetrics("a", 0, 0, 0)
	second := f.ExecuteWorkload("owner", nil)
	if second.Admission != AdmissionAccepted || second.Lease.ID == oldToken {
		t.Fatalf("retention boundary did not create a new token: %+v", second)
	}
	if f.ReleaseWorkload("owner", oldToken) || f.CancelWorkload("owner", oldToken) {
		t.Fatal("stale token released new ownership")
	}
	if !f.CancelWorkload("owner", second.Lease.ID) || !f.CancelWorkload("owner", second.Lease.ID) {
		t.Fatal("matching cancellation is not idempotent")
	}
}

func TestRepairLedgerMemoryBounds(t *testing.T) {
	f, clock := newRepairFabric()
	f.Pool.maxLeaseRecords = 2
	f.Pool.maxReservationEntries = 3
	for _, id := range []string{"a", "b", "c"} {
		addRepairCell(f.Pool, id)
	}
	first := f.ExecuteWorkload("first", &WorkloadRequirements{Replicas: 2, Strategy: "spread"})
	if first.Admission != AdmissionAccepted || !f.ReleaseWorkload("first", first.Lease.ID) {
		t.Fatal("setup failed")
	}
	if route := f.ExecuteWorkload("large", &WorkloadRequirements{Replicas: 2, Strategy: "spread"}); route.Reason != "reservation_ledger_full" {
		t.Fatalf("retained entry bound was bypassed: %+v", route)
	}
	second := f.ExecuteWorkload("second", nil)
	if second.Admission != AdmissionAccepted || !f.ReleaseWorkload("second", second.Lease.ID) {
		t.Fatal("remaining ledger slot was not usable")
	}
	if route := f.ExecuteWorkload("third", nil); route.Reason != "reservation_ledger_full" {
		t.Fatalf("record bound was bypassed: %+v", route)
	}
	snapshot := f.Pool.Snapshot()
	if snapshot.LeaseRecords != 2 || snapshot.ReservationEntries != 3 || snapshot.ReservedCells != 0 {
		t.Fatalf("unexpected retained accounting: %+v", snapshot)
	}
	clock.advance(DefaultLeaseRetention)
	for _, id := range []string{"a", "b", "c"} {
		f.Pool.UpdateMetrics(id, 0, 0, 0)
	}
	if route := f.ExecuteWorkload("third", nil); route.Admission != AdmissionAccepted {
		t.Fatalf("expired terminal records did not free bounded storage: %+v", route)
	}
}

func waitRepairLease(t *testing.T, pool *CellPool, id string, state LeaseState) {
	t.Helper()
	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for {
		if lease := pool.GetLease(id); lease != nil && lease.State == state {
			return
		}
		select {
		case <-deadline.C:
			t.Fatalf("lease %s did not reach %s", id, state)
		case <-tick.C:
		}
	}
}

func TestRepairContextCancellationAndRetryOwnership(t *testing.T) {
	f, _ := newRepairFabric()
	addRepairCell(f.Pool, "a")
	cancelled, stop := context.WithCancel(context.Background())
	stop()
	if route := f.ExecuteWorkloadContext(cancelled, "pre-cancelled", nil); route.Admission != AdmissionCancelled || route.Lease != nil || len(route.CellIDs) != 0 {
		t.Fatalf("cancelled request acquired a lease: %+v", route)
	}
	owner, cancelOwner := context.WithCancel(context.Background())
	defer cancelOwner()
	first := f.ExecuteWorkloadContext(owner, "owner", nil)
	if first.Admission != AdmissionAccepted {
		t.Fatalf("owner was not admitted: %+v", first)
	}
	retry, cancelRetry := context.WithCancel(context.Background())
	if replay := f.ExecuteWorkloadContext(retry, "owner", nil); replay.Admission != AdmissionReplayed || len(replay.CellIDs) != 0 {
		t.Fatalf("retry should reuse metadata only: %+v", replay)
	}
	cancelRetry()
	if lease := f.Pool.GetLease("owner"); lease.State != LeaseActive {
		t.Fatal("retry context took over original cancellation ownership")
	}
	cancelOwner()
	waitRepairLease(t, f.Pool, "owner", LeaseCancelled)
	if snapshot := f.Pool.Snapshot(); snapshot.ReservedCells != 0 || snapshot.AvailableCells != 1 {
		t.Fatalf("context cancellation leaked ownership: %+v", snapshot)
	}
	if f.ExecuteWorkload("next", nil).Admission != AdmissionAccepted {
		t.Fatal("cancelled admission did not release the cell")
	}
}

func TestRepairAdvertisedTotalsAreNonnegativeAndBounded(t *testing.T) {
	f, _ := newRepairFabric()
	maxInt := int(^uint(0) >> 1)
	f.Pool.AddOrUpdate("negative", "p0", "r0", fleet.OfferingCPU, -1, math.NaN(), 0, 0, 0)
	f.Pool.AddOrUpdate("huge-a", "p0", "r0", fleet.OfferingCPU, maxInt, math.MaxFloat64, ^uint64(0), 0, 0)
	f.Pool.AddOrUpdate("huge-b", "p0", "r0", fleet.OfferingCPU, maxInt, math.MaxFloat64, ^uint64(0), 0, 0)
	snapshot := f.Pool.Snapshot()
	if snapshot.TotalCores != maxInt || snapshot.TotalRAMGB != math.MaxFloat64 || snapshot.TotalDiskGB != ^uint64(0) ||
		snapshot.AvailableCores < 0 || math.IsNaN(snapshot.AvailableRAMGB) || math.IsInf(snapshot.AvailableRAMGB, 0) {
		t.Fatalf("advertised totals overflowed: %+v", snapshot)
	}
	plan := f.Planner.Plan("negative", "generic", &WorkloadRequirements{Constraints: map[string]string{"tag:negative": ""}})
	if len(plan.TargetCells) != 0 {
		t.Fatal("invalid capacity was admitted by planner")
	}
}

func TestRepairConcurrentAdmissionDoesNotOverlap(t *testing.T) {
	f, _ := newRepairFabric()
	for i := 0; i < 4; i++ {
		addRepairCell(f.Pool, fmt.Sprintf("c%d", i))
	}
	const contenders = 64
	start := make(chan struct{})
	routes := make(chan *ExecutionRoute, contenders)
	var group sync.WaitGroup
	for i := 0; i < contenders; i++ {
		group.Add(1)
		go func(i int) {
			defer group.Done()
			<-start
			routes <- f.ExecuteWorkload(fmt.Sprintf("w%d", i), nil)
		}(i)
	}
	close(start)
	group.Wait()
	close(routes)
	owners := make(map[string]string)
	var admitted []*ExecutionRoute
	for route := range routes {
		if route.Admission != AdmissionAccepted {
			if len(route.CellIDs) != 0 || route.Lease != nil {
				t.Fatalf("rejection acquired partial ownership: %+v", route)
			}
			continue
		}
		admitted = append(admitted, route)
		for _, cellID := range route.CellIDs {
			if previous := owners[cellID]; previous != "" {
				t.Fatalf("overlap: %s owned by %s and %s", cellID, previous, route.WorkloadID)
			}
			owners[cellID] = route.WorkloadID
		}
	}
	if len(admitted) != 4 || f.Pool.Snapshot().ReservedCells != 4 {
		t.Fatalf("admission count = %d, want 4", len(admitted))
	}
	for _, route := range admitted {
		if !f.ReleaseWorkload(route.WorkloadID, route.Lease.ID) {
			t.Fatal("failed to release admitted owner")
		}
	}
	if snapshot := f.Pool.Snapshot(); snapshot.ReservedCells != 0 || snapshot.AvailableCells != 4 {
		t.Fatalf("nonzero accounting after releases: %+v", snapshot)
	}
}

func TestRepairConcurrentSnapshotsAndUpdates(t *testing.T) {
	f, _ := newRepairFabric()
	var group sync.WaitGroup
	for worker := 0; worker < 8; worker++ {
		group.Add(1)
		go func(worker int) {
			defer group.Done()
			for step := 0; step < 100; step++ {
				id := fmt.Sprintf("c%d", step%8)
				f.Pool.AddOrUpdate(id, fmt.Sprintf("p%d", worker%2), fmt.Sprintf("r%d", step%2), fleet.OfferingCPU, 4, 8, 16, 100, 0.1)
				f.Pool.UpdateMetrics(id, 0.5, 0.2, 1)
				if cell := f.Pool.Get(id); cell != nil {
					cell.Provider = "snapshot-only"
				}
				for _, cell := range f.Pool.List("", "", "", true) {
					cell.Region = "snapshot-only"
				}
				snapshot := f.Pool.Snapshot()
				if len(snapshot.Cells) > 0 {
					snapshot.Cells[0].ID = "snapshot-only"
				}
				snapshot.ByProvider["snapshot-only"] = -1
				f.Lifecycle.SetAutoProvision(step%2 == 0)
				f.Lifecycle.Stats()
				f.Status()
				if step%5 == 0 {
					f.Pool.Remove(id)
				}
			}
		}(worker)
	}
	group.Wait()
	assertRepairIndexes(t, f.Pool)
}

func TestRepairReservationRequestBoundsAndCanonicalReplay(t *testing.T) {
	f, _ := newRepairFabric()
	addRepairCell(f.Pool, "a")
	tooMany := make(map[string]string)
	for i := 0; i <= maxConstraintCount; i++ {
		tooMany[fmt.Sprintf("key%d", i)] = "value"
	}
	cases := []struct {
		id  string
		req *WorkloadRequirements
	}{
		{"", nil},
		{"   ", nil},
		{strings.Repeat("x", maxWorkloadIDBytes+1), nil},
		{"constraints", &WorkloadRequirements{Constraints: tooMany}},
		{"key", &WorkloadRequirements{Constraints: map[string]string{strings.Repeat("k", maxConstraintKeyBytes+1): "value"}}},
		{"value", &WorkloadRequirements{Constraints: map[string]string{"provider": strings.Repeat("v", maxConstraintValueBytes+1)}}},
	}
	for _, tc := range cases {
		if route := f.ExecuteWorkload(tc.id, tc.req); route.Admission != AdmissionRejected || route.Lease != nil || len(route.CellIDs) != 0 {
			t.Fatalf("unbounded input acquired ownership: %+v", route)
		}
	}
	first := f.ExecuteWorkload("canonical", &WorkloadRequirements{Constraints: map[string]string{"provider": "p0", "region": "r0"}})
	if first.Admission != AdmissionAccepted {
		t.Fatalf("canonical first request was not admitted: %+v", first)
	}
	replay := f.ExecuteWorkload("canonical", &WorkloadRequirements{MaxCPUUsage: 1, Replicas: 1, Strategy: "any", Constraints: map[string]string{"region": "r0", "provider": "p0"}})
	if replay.Admission != AdmissionReplayed || replay.Lease.ID != first.Lease.ID || len(replay.CellIDs) != 0 {
		t.Fatalf("normalized replay differs by defaults or map order: %+v", replay)
	}
	if snapshot := f.Pool.Snapshot(); snapshot.LeaseRecords != 1 || snapshot.ReservationEntries != 1 {
		t.Fatalf("invalid requests grew ledger: %+v", snapshot)
	}
}

func TestRepairConcurrentDuplicateIDs(t *testing.T) {
	f, _ := newRepairFabric()
	addRepairCell(f.Pool, "a")
	addRepairCell(f.Pool, "b")
	const contenders = 32
	start := make(chan struct{})
	routes := make(chan *ExecutionRoute, contenders)
	var group sync.WaitGroup
	for i := 0; i < contenders; i++ {
		group.Add(1)
		go func() {
			defer group.Done()
			<-start
			routes <- f.ExecuteWorkload("same-id", nil)
		}()
	}
	close(start)
	group.Wait()
	close(routes)
	accepted, replayed := 0, 0
	token := ""
	for route := range routes {
		if route.Lease == nil || (token != "" && token != route.Lease.ID) {
			t.Fatalf("duplicate requests acquired different tokens: %+v", route)
		}
		token = route.Lease.ID
		switch route.Admission {
		case AdmissionAccepted:
			accepted++
			if len(route.CellIDs) != 1 {
				t.Fatalf("first admission has no target: %+v", route)
			}
		case AdmissionReplayed:
			replayed++
			if len(route.CellIDs) != 0 {
				t.Fatal("duplicate returned a second dispatch target")
			}
		default:
			t.Fatalf("unexpected duplicate outcome: %+v", route)
		}
	}
	if accepted != 1 || replayed != contenders-1 || f.Pool.Snapshot().ReservedCells != 1 {
		t.Fatalf("duplicate accounting: accepted=%d replayed=%d", accepted, replayed)
	}
	if !f.CancelWorkload("same-id", token) || f.Pool.Snapshot().AvailableCells != 2 {
		t.Fatal("duplicate ownership did not cancel cleanly")
	}
}
