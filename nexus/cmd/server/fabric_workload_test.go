package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/omega-vps/nexus/cmd/server/middleware"
	"github.com/omega-vps/nexus/internal/auth"
	"github.com/omega-vps/nexus/internal/executor"
	"github.com/omega-vps/nexus/internal/fleet"
	"github.com/omega-vps/nexus/internal/universalcomputefabric"
)

type fabricHTTPResult struct {
	code int
	body fabricWorkloadResponse
	raw  string
	err  error
}

func issueFabricHTTP(handler http.Handler, ctx context.Context, method, token, body string) fabricHTTPResult {
	r := httptest.NewRequest(method, "/api/compute-fabric/execute", strings.NewReader(body)).WithContext(ctx)
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	result := fabricHTTPResult{code: w.Code, raw: w.Body.String()}
	result.err = json.Unmarshal(w.Body.Bytes(), &result.body)
	return result
}

func requireFabricHTTP(t *testing.T, result fabricHTTPResult, status int) fabricWorkloadResponse {
	t.Helper()
	if result.err != nil || result.code != status {
		t.Fatalf("HTTP status=%d want=%d decode=%v body=%s", result.code, status, result.err, result.raw)
	}
	return result.body
}

func fabricHTTPBody(req fabricWorkloadRequest) string {
	body, err := json.Marshal(req)
	if err != nil {
		panic(err)
	}
	return string(body)
}

func newFabricHTTPPool(cells int) *universalcomputefabric.Fabric {
	fabric := universalcomputefabric.NewFabric(nil)
	for i := 0; i < cells; i++ {
		fabric.Pool.AddOrUpdate(fmt.Sprintf("cell-%d", i), "test-provider", "test-region", fleet.OfferingCPU, 4, 8, 16, 100, 0)
	}
	return fabric
}

func newFabricHTTPDependencies(fabric *universalcomputefabric.Fabric) fabricWorkloadDependencies {
	return fabricWorkloadDependencies{
		Verify: func(token string) bool { return token == "test-bearer" },
		Plan:   fabric.Router.Route, Admit: fabric.ExecuteWorkloadContext,
		Release: fabric.ReleaseWorkload, Lease: fabric.Pool.GetLease,
		RunDistributed: func(context.Context, []string, string, executor.ChunkStrategy, string, time.Duration) (string, error) {
			return "test-output", nil
		},
	}
}

func TestFabricWorkloadHTTPPlanDoesNotReserve(t *testing.T) {
	fabric := newFabricHTTPPool(2)
	deps := newFabricHTTPDependencies(fabric)
	var plans, admissions, dispatches, releases int
	deps.Plan = func(id string, req *universalcomputefabric.WorkloadRequirements) *universalcomputefabric.ExecutionRoute {
		plans++
		if req.MaxCPUUsage != 0 || req.Constraints["region"] != "test-region" {
			t.Errorf("HTTP requirement forwarding differs: %+v", req)
		}
		return fabric.Router.Route(id, req)
	}
	deps.Admit = func(context.Context, string, *universalcomputefabric.WorkloadRequirements) *universalcomputefabric.ExecutionRoute {
		admissions++
		return nil
	}
	deps.RunDistributed = func(context.Context, []string, string, executor.ChunkStrategy, string, time.Duration) (string, error) {
		dispatches++
		return "", nil
	}
	deps.Release = func(string, string) bool { releases++; return false }
	handler := newFabricWorkloadHandler(deps)
	before := fabric.Pool.Snapshot()
	request := fabricWorkloadRequest{WorkloadID: "plan-only", MinCPUCores: 1, Replicas: 2, Strategy: "spread", Constraints: map[string]string{"region": "test-region"}}
	for i := 0; i < 2; i++ {
		result := issueFabricHTTP(handler, context.Background(), http.MethodPost, "test-bearer", fabricHTTPBody(request))
		response := requireFabricHTTP(t, result, http.StatusOK)
		if response.Status != "proposed" || response.RouteStatus != "proposed" || response.Admission != "not_requested" || response.Lease != nil || response.Replayed || response.Dispatched || response.LeaseReleased || len(response.CellIDs) != 2 {
			t.Fatalf("plan acquired ownership or execution state: %+v", response)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal([]byte(result.raw), &fields); err != nil {
			t.Fatal(err)
		}
		for _, key := range []string{"status", "route_status", "admission", "reason", "replayed", "lease", "lease_released", "remote_stop_confirmed"} {
			if _, ok := fields[key]; !ok {
				t.Errorf("missing response field %q", key)
			}
		}
	}
	after := fabric.Pool.Snapshot()
	if plans != 2 || admissions != 0 || dispatches != 0 || releases != 0 || before.Generation != after.Generation || after.LeaseRecords != 0 || after.ReservedCells != 0 {
		t.Fatalf("plan effects: plans=%d admit=%d dispatch=%d release=%d snapshot=%+v", plans, admissions, dispatches, releases, after)
	}
}

func TestFabricWorkloadHTTPInputAndDependencyGuards(t *testing.T) {
	for _, test := range []struct {
		name, method, token, body string
		status                    int
	}{
		{"missing_token", http.MethodPost, "", "{}", http.StatusUnauthorized},
		{"wrong_token", http.MethodPost, "wrong", "{}", http.StatusUnauthorized},
		{"method", http.MethodGet, "test-bearer", "{}", http.StatusMethodNotAllowed},
		{"invalid_json", http.MethodPost, "test-bearer", "{", http.StatusBadRequest},
		{"null", http.MethodPost, "test-bearer", "null", http.StatusBadRequest},
		{"array", http.MethodPost, "test-bearer", "[]", http.StatusBadRequest},
		{"trailing_json", http.MethodPost, "test-bearer", "{} {}", http.StatusBadRequest},
		{"trailing_garbage", http.MethodPost, "test-bearer", "{} !", http.StatusBadRequest},
		{"empty_id", http.MethodPost, "test-bearer", "{}", http.StatusBadRequest},
		{"long_id", http.MethodPost, "test-bearer", fabricHTTPBody(fabricWorkloadRequest{WorkloadID: strings.Repeat("a", 257)}), http.StatusBadRequest},
		{"body_limit", http.MethodPost, "test-bearer", fabricHTTPBody(fabricWorkloadRequest{WorkloadID: "large", Command: strings.Repeat("a", fabricWorkloadMaxBodyBytes)}), http.StatusRequestEntityTooLarge},
	} {
		t.Run(test.name, func(t *testing.T) {
			fabric := newFabricHTTPPool(1)
			deps := newFabricHTTPDependencies(fabric)
			var effects int
			deps.Admit = func(context.Context, string, *universalcomputefabric.WorkloadRequirements) *universalcomputefabric.ExecutionRoute {
				effects++
				return nil
			}
			deps.Plan = func(string, *universalcomputefabric.WorkloadRequirements) *universalcomputefabric.ExecutionRoute {
				effects++
				return nil
			}
			requireFabricHTTP(t, issueFabricHTTP(newFabricWorkloadHandler(deps), context.Background(), test.method, test.token, test.body), test.status)
			if effects != 0 || fabric.Pool.Snapshot().LeaseRecords != 0 {
				t.Fatal("invalid input reached fabric")
			}
		})
	}
	fabric := newFabricHTTPPool(1)
	deps := newFabricHTTPDependencies(fabric)
	deps.RunDistributed = nil
	response := requireFabricHTTP(t, issueFabricHTTP(newFabricWorkloadHandler(deps), context.Background(), http.MethodPost, "test-bearer", fabricHTTPBody(fabricWorkloadRequest{WorkloadID: "unavailable", Command: "test-command"})), http.StatusServiceUnavailable)
	if response.Reason != "execution_unavailable" || fabric.Pool.Snapshot().LeaseRecords != 0 {
		t.Fatal("unavailable dispatcher acquired a lease")
	}
}

func TestFabricWorkloadHTTPDispatchAndRelease(t *testing.T) {
	for _, test := range []struct {
		name    string
		err     error
		status  int
		outcome string
	}{
		{"success", nil, http.StatusOK, "completed"},
		{"failed", errors.New("test dispatch failure"), http.StatusBadGateway, "failed"},
		{"cancelled", fmt.Errorf("collector: %w", context.Canceled), http.StatusRequestTimeout, "cancelled"},
		{"timeout", fmt.Errorf("collector: %w", context.DeadlineExceeded), http.StatusGatewayTimeout, "failed"},
	} {
		t.Run(test.name, func(t *testing.T) {
			fabric := newFabricHTTPPool(2)
			deps := newFabricHTTPDependencies(fabric)
			var returned bool
			var calls, releases int
			var targets []string
			deps.RunDistributed = func(ctx context.Context, ids []string, command string, strategy executor.ChunkStrategy, reducer string, budget time.Duration) (string, error) {
				calls++
				deadline, ok := ctx.Deadline()
				lease := fabric.Pool.GetLease("dispatch")
				if !ok || budget <= 0 || budget > fabricWorkloadMaxTimeout || deadline.After(lease.ExpiresAt) || command != "test-command" || strategy != executor.SplitByNode || reducer != "concat" || lease.State != universalcomputefabric.LeaseActive || fabric.Pool.Snapshot().ReservedCells != 2 {
					t.Errorf("dispatch contract differs: budget=%v deadline=%v lease=%+v ids=%v", budget, deadline, lease, ids)
				}
				targets = append([]string(nil), ids...)
				ids[0] = "dispatcher-mutated-copy"
				returned = true
				return "partial-output", test.err
			}
			deps.Release = func(id, token string) bool {
				releases++
				if !returned {
					t.Error("released before dispatcher ceased")
				}
				return fabric.ReleaseWorkload(id, token)
			}
			request := fabricWorkloadRequest{WorkloadID: "dispatch", Command: "test-command", Replicas: 2, Strategy: "spread"}
			response := requireFabricHTTP(t, issueFabricHTTP(newFabricWorkloadHandler(deps), context.Background(), http.MethodPost, "test-bearer", fabricHTTPBody(request)), test.status)
			if response.Status != test.outcome || response.RouteStatus != "proposed" || response.Admission != universalcomputefabric.AdmissionAccepted || response.Replayed || !response.Dispatched || !response.DispatchReturned || !response.LeaseReleased || response.ReleaseScope != "local_accounting" || response.RemoteStopConfirmed || response.Output != "partial-output" || response.Lease == nil || response.Lease.State != universalcomputefabric.LeaseReleased || !reflect.DeepEqual(response.CellIDs, targets) || calls != 1 || releases != 1 {
				t.Fatalf("dispatch response/effects differ: %+v calls=%d releases=%d", response, calls, releases)
			}
			response.Lease.Reservations[0].CellID = "response-mutated-copy"
			if fabric.Pool.GetLease("dispatch").Reservations[0].CellID == "response-mutated-copy" || fabric.Pool.Snapshot().ReservedCells != 0 {
				t.Fatal("response aliases ownership or release leaked")
			}
		})
	}
}

func TestFabricWorkloadHTTPReplayAndConflictNeverDispatch(t *testing.T) {
	fabric := newFabricHTTPPool(1)
	lease := fabric.ExecuteWorkload("existing", &universalcomputefabric.WorkloadRequirements{}).Lease
	deps := newFabricHTTPDependencies(fabric)
	var dispatches, releases int
	deps.RunDistributed = func(context.Context, []string, string, executor.ChunkStrategy, string, time.Duration) (string, error) {
		dispatches++
		return "", nil
	}
	deps.Release = func(string, string) bool { releases++; return false }
	handler := newFabricWorkloadHandler(deps)
	request := fabricWorkloadRequest{WorkloadID: "existing", Command: "different-command-is-still-a-retry"}
	response := requireFabricHTTP(t, issueFabricHTTP(handler, context.Background(), http.MethodPost, "test-bearer", fabricHTTPBody(request)), http.StatusAccepted)
	if !response.Replayed || response.Admission != universalcomputefabric.AdmissionReplayed || response.Lease == nil || response.Lease.ID != lease.ID || !response.Lease.ExpiresAt.Equal(lease.ExpiresAt) || len(response.CellIDs) != 0 || response.Dispatched {
		t.Fatalf("active replay differs: %+v", response)
	}
	request.MinCPUCores = 2
	response = requireFabricHTTP(t, issueFabricHTTP(handler, context.Background(), http.MethodPost, "test-bearer", fabricHTTPBody(request)), http.StatusConflict)
	if response.Admission != universalcomputefabric.AdmissionConflict || response.Reason != "workload_id_conflict" || response.Dispatched {
		t.Fatalf("conflict differs: %+v", response)
	}
	if !fabric.ReleaseWorkload("existing", lease.ID) {
		t.Fatal("test owner could not release")
	}
	request.MinCPUCores = 0
	response = requireFabricHTTP(t, issueFabricHTTP(handler, context.Background(), http.MethodPost, "test-bearer", fabricHTTPBody(request)), http.StatusOK)
	if response.Status != "terminal" || response.Reason != "released" || response.Admission != universalcomputefabric.AdmissionTerminal || !response.Replayed || response.Lease.State != universalcomputefabric.LeaseReleased || response.Dispatched || response.LeaseReleased || dispatches != 0 || releases != 0 {
		t.Fatalf("terminal replay caused effects: %+v dispatch=%d release=%d", response, dispatches, releases)
	}
}

func awaitFabricHTTP(t *testing.T, results <-chan fabricHTTPResult) fabricHTTPResult {
	t.Helper()
	select {
	case result := <-results:
		return result
	case <-time.After(3 * time.Second):
		t.Fatal("HTTP handler did not return")
		return fabricHTTPResult{}
	}
}

func awaitFabricHTTPSignal(t *testing.T, signal <-chan struct{}) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(3 * time.Second):
		t.Fatal("dispatcher checkpoint did not arrive")
	}
}

func TestFabricWorkloadHTTPConcurrentAdmissionDispatchesOnce(t *testing.T) {
	fabric := newFabricHTTPPool(1)
	deps := newFabricHTTPDependencies(fabric)
	var calls atomic.Int32
	started, finish := make(chan struct{}), make(chan struct{})
	var once sync.Once
	defer once.Do(func() { close(finish) })
	deps.RunDistributed = func(context.Context, []string, string, executor.ChunkStrategy, string, time.Duration) (string, error) {
		if calls.Add(1) == 1 {
			close(started)
		}
		<-finish
		return "single-effect", nil
	}
	handler := newFabricWorkloadHandler(deps)
	body := fabricHTTPBody(fabricWorkloadRequest{WorkloadID: "one-id", Command: "test-command"})
	const count = 32
	results := make(chan fabricHTTPResult, count)
	start := make(chan struct{})
	for i := 0; i < count; i++ {
		go func() {
			<-start
			results <- issueFabricHTTP(handler, context.Background(), http.MethodPost, "test-bearer", body)
		}()
	}
	close(start)
	awaitFabricHTTPSignal(t, started)
	for i := 0; i < count-1; i++ {
		response := requireFabricHTTP(t, awaitFabricHTTP(t, results), http.StatusAccepted)
		if !response.Replayed || response.Dispatched || len(response.CellIDs) != 0 {
			t.Fatalf("retry dispatched: %+v", response)
		}
	}
	if calls.Load() != 1 || fabric.Pool.Snapshot().ReservedCells != 1 {
		t.Fatal("duplicate effect or lost ownership before completion")
	}
	once.Do(func() { close(finish) })
	response := requireFabricHTTP(t, awaitFabricHTTP(t, results), http.StatusOK)
	if !response.Dispatched || !response.LeaseReleased || fabric.Pool.Snapshot().ReservedCells != 0 || calls.Load() != 1 {
		t.Fatalf("first admission did not finish cleanly: %+v", response)
	}
	terminal := requireFabricHTTP(t, issueFabricHTTP(handler, context.Background(), http.MethodPost, "test-bearer", body), http.StatusOK)
	if terminal.Status != "terminal" || terminal.Dispatched || calls.Load() != 1 {
		t.Fatalf("late retry dispatched: %+v", terminal)
	}
}

func TestFabricWorkloadHTTPCancellationRetainsOwnershipUntilReturn(t *testing.T) {
	for _, timeout := range []bool{false, true} {
		t.Run(fmt.Sprintf("timeout_%v", timeout), func(t *testing.T) {
			fabric := newFabricHTTPPool(1)
			deps := newFabricHTTPDependencies(fabric)
			if timeout {
				deps.Timeout = 15 * time.Millisecond
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			started, cancelled, finish := make(chan struct{}), make(chan struct{}), make(chan struct{})
			var once sync.Once
			defer once.Do(func() { close(finish) })
			var releases atomic.Int32
			deps.RunDistributed = func(ctx context.Context, _ []string, _ string, _ executor.ChunkStrategy, _ string, _ time.Duration) (string, error) {
				close(started)
				<-ctx.Done()
				close(cancelled)
				<-finish // Delayed collector teardown: ctx cancellation alone is insufficient.
				return "partial-before-cancel", ctx.Err()
			}
			deps.Release = func(id, token string) bool { releases.Add(1); return fabric.ReleaseWorkload(id, token) }
			handler := newFabricWorkloadHandler(deps)
			body := fabricHTTPBody(fabricWorkloadRequest{WorkloadID: "cancel-owner", Command: "test-command"})
			results := make(chan fabricHTTPResult, 1)
			go func() { results <- issueFabricHTTP(handler, ctx, http.MethodPost, "test-bearer", body) }()
			awaitFabricHTTPSignal(t, started)
			if !timeout {
				cancel()
			}
			awaitFabricHTTPSignal(t, cancelled)
			if releases.Load() != 0 || fabric.Pool.GetLease("cancel-owner").State != universalcomputefabric.LeaseActive || fabric.Pool.Snapshot().ReservedCells != 1 {
				t.Fatal("cancellation released before collector return")
			}
			select {
			case result := <-results:
				t.Fatalf("handler abandoned live dispatcher: %+v", result)
			default:
			}
			blocked := requireFabricHTTP(t, issueFabricHTTP(handler, context.Background(), http.MethodPost, "test-bearer", fabricHTTPBody(fabricWorkloadRequest{WorkloadID: "competing", Command: "test-command"})), http.StatusServiceUnavailable)
			if blocked.Reason != "insufficient_capacity" || blocked.Dispatched {
				t.Fatalf("cancelled collector overcommitted: %+v", blocked)
			}
			once.Do(func() { close(finish) })
			status := http.StatusRequestTimeout
			if timeout {
				status = http.StatusGatewayTimeout
			}
			response := requireFabricHTTP(t, awaitFabricHTTP(t, results), status)
			if !response.DispatchReturned || !response.LeaseReleased || response.RemoteStopConfirmed || response.Lease.State != universalcomputefabric.LeaseReleased || releases.Load() != 1 || fabric.Pool.Snapshot().ReservedCells != 0 {
				t.Fatalf("cancel release differs: %+v releases=%d", response, releases.Load())
			}
		})
	}
}

func TestFabricWorkloadHTTPPreCancelledRequestDoesNotAdmit(t *testing.T) {
	fabric := newFabricHTTPPool(1)
	deps := newFabricHTTPDependencies(fabric)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	response := requireFabricHTTP(t, issueFabricHTTP(newFabricWorkloadHandler(deps), ctx, http.MethodPost, "test-bearer", fabricHTTPBody(fabricWorkloadRequest{WorkloadID: "pre-cancel", Command: "test-command"})), http.StatusRequestTimeout)
	if response.Admission != universalcomputefabric.AdmissionCancelled || response.Dispatched || fabric.Pool.Snapshot().LeaseRecords != 0 {
		t.Fatalf("pre-cancelled request admitted: %+v", response)
	}
}

func TestFabricWorkloadHTTPDeadlineBoundsAndAdmissionGuards(t *testing.T) {
	for _, configured := range []time.Duration{0, -time.Second, time.Hour, 2 * time.Second} {
		t.Run(configured.String(), func(t *testing.T) {
			fabric := newFabricHTTPPool(1)
			deps := newFabricHTTPDependencies(fabric)
			deps.Timeout = configured
			var expires time.Time
			deps.Admit = func(ctx context.Context, id string, req *universalcomputefabric.WorkloadRequirements) *universalcomputefabric.ExecutionRoute {
				route := fabric.ExecuteWorkloadContext(ctx, id, req)
				expires = time.Now().Add(5 * time.Second)
				route.Lease.ExpiresAt = expires
				return route
			}
			deps.RunDistributed = func(ctx context.Context, _ []string, _ string, _ executor.ChunkStrategy, _ string, budget time.Duration) (string, error) {
				deadline, ok := ctx.Deadline()
				limit := fabricWorkloadMaxTimeout
				if configured > 0 && configured < limit {
					limit = configured
				}
				if !ok || deadline.After(expires) || budget <= 0 || budget > limit {
					t.Errorf("unbounded dispatch: deadline=%v expiry=%v budget=%v limit=%v", deadline, expires, budget, limit)
				}
				return "", nil
			}
			response := requireFabricHTTP(t, issueFabricHTTP(newFabricWorkloadHandler(deps), context.Background(), http.MethodPost, "test-bearer", fabricHTTPBody(fabricWorkloadRequest{WorkloadID: "bounded", Command: "test-command"})), http.StatusOK)
			if !response.LeaseReleased {
				t.Fatal("bounded dispatch did not release")
			}
		})
	}
	for _, kind := range []string{"empty_targets", "duplicate_targets", "wrong_owner", "expired", "replayed_targets"} {
		t.Run(kind, func(t *testing.T) {
			fabric := newFabricHTTPPool(1)
			deps := newFabricHTTPDependencies(fabric)
			deps.Admit = func(ctx context.Context, id string, req *universalcomputefabric.WorkloadRequirements) *universalcomputefabric.ExecutionRoute {
				route := fabric.ExecuteWorkloadContext(ctx, id, req)
				switch kind {
				case "empty_targets":
					route.CellIDs = nil
				case "duplicate_targets":
					route.CellIDs = append(route.CellIDs, route.CellIDs[0])
				case "wrong_owner":
					route.Lease.Reservations[0].HeldBy = "wrong-token"
				case "expired":
					route.Lease.ExpiresAt = time.Now().Add(-time.Second)
				case "replayed_targets":
					route.Replayed = true
				}
				return route
			}
			var calls int
			deps.RunDistributed = func(context.Context, []string, string, executor.ChunkStrategy, string, time.Duration) (string, error) {
				calls++
				return "", nil
			}
			status := http.StatusInternalServerError
			if kind == "expired" {
				status = http.StatusServiceUnavailable
			}
			response := requireFabricHTTP(t, issueFabricHTTP(newFabricWorkloadHandler(deps), context.Background(), http.MethodPost, "test-bearer", fabricHTTPBody(fabricWorkloadRequest{WorkloadID: "bad-admission", Command: "test-command"})), status)
			if response.Dispatched || calls != 0 || !response.LeaseReleased || fabric.Pool.Snapshot().ReservedCells != 0 {
				t.Fatalf("invalid admission dispatched/leaked: %+v", response)
			}
		})
	}
}

// Generated HTTP operations use an independent ownership oracle over a real
// CellPool. No commands, network connections or clock-advancing sleeps run here.
func TestFabricWorkloadHTTPGeneratedOwnershipSequences(t *testing.T) {
	type record struct {
		version int
		token   string
		active  bool
	}
	for seed := int64(0); seed < 16; seed++ {
		t.Run(fmt.Sprintf("seed_%d", seed), func(t *testing.T) {
			rng := rand.New(rand.NewSource(seed))
			fabric := newFabricHTTPPool(2)
			deps := newFabricHTTPDependencies(fabric)
			model := make(map[string]record)
			effects := make(map[string]int)
			deps.RunDistributed = func(_ context.Context, ids []string, command string, _ executor.ChunkStrategy, _ string, _ time.Duration) (string, error) {
				effects[command]++
				if effects[command] > 1 || len(ids) != 1 {
					t.Errorf("duplicate or unexpected dispatch: %q %v", command, ids)
				}
				return "generated-output", nil
			}
			handler := newFabricWorkloadHandler(deps)
			for step := 0; step < 128; step++ {
				id := fmt.Sprintf("generated-%d", rng.Intn(12))
				version := rng.Intn(2)
				reqs := &universalcomputefabric.WorkloadRequirements{MinCPUCores: version + 1}
				request := fabricWorkloadRequest{WorkloadID: id, Command: id, MinCPUCores: version + 1}
				existing, present := model[id]
				active := 0
				for _, entry := range model {
					if entry.active {
						active++
					}
				}
				switch rng.Intn(5) {
				case 0: // Proposal must leave the ownership snapshot unchanged.
					before := fabric.Pool.Snapshot()
					request.Command = ""
					response := requireFabricHTTP(t, issueFabricHTTP(handler, context.Background(), http.MethodPost, "test-bearer", fabricHTTPBody(request)), http.StatusOK)
					after := fabric.Pool.Snapshot()
					if response.Admission != "not_requested" || response.Lease != nil || response.Dispatched || before.Generation != after.Generation || before.ReservationEntries != after.ReservationEntries {
						t.Fatalf("step=%d proposal mutated ownership", step)
					}
				case 1: // HTTP execution, active/terminal replay or requirements conflict.
					want := http.StatusOK
					if present && existing.version != version {
						want = http.StatusConflict
					} else if present && existing.active {
						want = http.StatusAccepted
					} else if !present && active == 2 {
						want = http.StatusServiceUnavailable
					}
					response := requireFabricHTTP(t, issueFabricHTTP(handler, context.Background(), http.MethodPost, "test-bearer", fabricHTTPBody(request)), want)
					first := !present && active < 2
					if response.Dispatched != first || response.LeaseReleased != first {
						t.Fatalf("step=%d dispatch differs from oracle: %+v", step, response)
					}
					if first {
						if response.Lease == nil || response.Lease.State != universalcomputefabric.LeaseReleased {
							t.Fatalf("step=%d missing terminal lease", step)
						}
						model[id] = record{version: version, token: response.Lease.ID}
					}
				case 2: // Another existing caller can hold admission without dispatch.
					route := fabric.ExecuteWorkload(id, reqs)
					want := universalcomputefabric.AdmissionAccepted
					if present && existing.version != version {
						want = universalcomputefabric.AdmissionConflict
					} else if present && existing.active {
						want = universalcomputefabric.AdmissionReplayed
					} else if present {
						want = universalcomputefabric.AdmissionTerminal
					} else if active == 2 {
						want = universalcomputefabric.AdmissionRejected
					}
					if route.Admission != want {
						t.Fatalf("step=%d external admission=%s want=%s", step, route.Admission, want)
					}
					if want == universalcomputefabric.AdmissionAccepted {
						model[id] = record{version: version, token: route.Lease.ID, active: true}
					}
				case 3: // Token fencing and idempotent local release.
					token := existing.token
					wrong := rng.Intn(2) == 0
					if wrong {
						token = "stale-token"
					}
					ok := fabric.ReleaseWorkload(id, token)
					if ok != (present && !wrong) {
						t.Fatalf("step=%d release=%v present=%v wrong=%v", step, ok, present, wrong)
					}
					if ok {
						existing.active = false
						model[id] = existing
					}
				case 4: // A cancelled request cannot acquire/release somebody's lease.
					ctx, cancel := context.WithCancel(context.Background())
					cancel()
					response := requireFabricHTTP(t, issueFabricHTTP(handler, ctx, http.MethodPost, "test-bearer", fabricHTTPBody(request)), http.StatusRequestTimeout)
					if response.Dispatched || response.LeaseReleased {
						t.Fatalf("step=%d cancelled request had effects", step)
					}
				}
				active = 0
				for workloadID, entry := range model {
					lease := fabric.Pool.GetLease(workloadID)
					if lease == nil || lease.ID != entry.token || (lease.State == universalcomputefabric.LeaseActive) != entry.active {
						t.Fatalf("step=%d lease differs from oracle for %q: %+v", step, workloadID, lease)
					}
					if entry.active {
						active++
					}
				}
				snapshot := fabric.Pool.Snapshot()
				if snapshot.ActiveLeases != active || snapshot.ReservedCells != active || active > 2 || snapshot.AvailableCells != 2-active || snapshot.AvailableCores < 0 || snapshot.AvailableRAMGB < 0 || snapshot.LeaseRecords != len(model) || snapshot.ReservationEntries != len(model) {
					t.Fatalf("step=%d accounting differs from bounded oracle: active=%d records=%d snapshot=%+v", step, active, len(model), snapshot)
				}
			}
		})
	}
}

func TestFabricWorkloadHTTPPreservesOuterAuthorization(t *testing.T) {
	fabric := newFabricHTTPPool(1)
	deps := newFabricHTTPDependencies(fabric)
	store := newAuthTokenStore("test-admin-token")
	store.BindLookup(func(token string) (string, bool) {
		if token == "test-guest-token" {
			return "test-guest", true
		}
		return "", false
	})
	deps.Verify = store.Verify
	var dispatches int
	deps.RunDistributed = func(ctx context.Context, _ []string, _ string, _ executor.ChunkStrategy, _ string, _ time.Duration) (string, error) {
		dispatches++
		principal, ok := ctx.Value(auth.ContextKeyUser).(string)
		if !ok || principal != auth.RoleAdmin {
			t.Errorf("missing administrator request identity: %q", principal)
		}
		return "", nil
	}
	mid := middleware.New()
	mid.SetAuthTokens(store)
	handler := mid.Auth(newFabricWorkloadHandler(deps))
	body := fabricHTTPBody(fabricWorkloadRequest{WorkloadID: "secured-command", Command: "test-command"})
	unauthenticated := issueFabricHTTP(handler, context.Background(), http.MethodPost, "", body)
	if unauthenticated.code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status=%d", unauthenticated.code)
	}
	forbidden := issueFabricHTTP(handler, context.Background(), http.MethodPost, "test-guest-token", body)
	if forbidden.code != http.StatusForbidden || dispatches != 0 || fabric.Pool.Snapshot().LeaseRecords != 0 {
		t.Fatalf("guest bypassed existing middleware: status=%d dispatches=%d", forbidden.code, dispatches)
	}
	response := requireFabricHTTP(t, issueFabricHTTP(handler, context.Background(), http.MethodPost, "test-admin-token", body), http.StatusOK)
	if dispatches != 1 || !response.LeaseReleased {
		t.Fatalf("administrator dispatch differs: %+v calls=%d", response, dispatches)
	}
}

func TestFabricWorkloadHTTPActualExecutorFailure(t *testing.T) {
	fabric := newFabricHTTPPool(1)
	deps := newFabricHTTPDependencies(fabric)
	// Exercise the exact concrete executor method used by main, with no registry
	// or network connection. It must report failure, including partial diagnostics.
	deps.RunDistributed = executor.New(nil, nil).RunDistributed
	response := requireFabricHTTP(t, issueFabricHTTP(newFabricWorkloadHandler(deps), context.Background(), http.MethodPost, "test-bearer", fabricHTTPBody(fabricWorkloadRequest{WorkloadID: "offline", Command: "test-command"})), http.StatusBadGateway)
	if response.Status != "failed" || !response.Dispatched || !response.DispatchReturned || !response.LeaseReleased || response.RemoteStopConfirmed || response.Error == "" || response.Output == "" || fabric.Pool.Snapshot().ReservedCells != 0 {
		t.Fatalf("actual executor failure was hidden or leaked admission: %+v", response)
	}
}

func TestFabricWorkloadHTTPParentDeadlineAndCancelDuringAdmission(t *testing.T) {
	for _, cancelDuringAdmission := range []bool{false, true} {
		t.Run(fmt.Sprintf("cancel_during_admission_%v", cancelDuringAdmission), func(t *testing.T) {
			fabric := newFabricHTTPPool(1)
			deps := newFabricHTTPDependencies(fabric)
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			parentDeadline, _ := ctx.Deadline()
			deps.Admit = func(owner context.Context, id string, req *universalcomputefabric.WorkloadRequirements) *universalcomputefabric.ExecutionRoute {
				if owner.Done() == ctx.Done() {
					t.Error("request context incorrectly owns reservation")
				}
				route := fabric.ExecuteWorkloadContext(owner, id, req)
				if cancelDuringAdmission {
					cancel()
				}
				return route
			}
			var calls int
			deps.RunDistributed = func(dispatch context.Context, _ []string, _ string, _ executor.ChunkStrategy, _ string, budget time.Duration) (string, error) {
				calls++
				deadline, ok := dispatch.Deadline()
				if !ok || deadline.After(parentDeadline) || budget <= 0 || budget > time.Second {
					t.Errorf("request deadline was not propagated: %v budget=%v", deadline, budget)
				}
				return "", nil
			}
			status := http.StatusOK
			if cancelDuringAdmission {
				status = http.StatusRequestTimeout
			}
			response := requireFabricHTTP(t, issueFabricHTTP(newFabricWorkloadHandler(deps), ctx, http.MethodPost, "test-bearer", fabricHTTPBody(fabricWorkloadRequest{WorkloadID: "parent-deadline", Command: "test-command"})), status)
			if !response.LeaseReleased || fabric.Pool.Snapshot().ReservedCells != 0 || (calls == 1) == cancelDuringAdmission {
				t.Fatalf("deadline/cancel behavior differs: %+v calls=%d", response, calls)
			}
		})
	}
}

func TestFabricWorkloadHTTPInvalidRequirementsAndEmptyProposal(t *testing.T) {
	for _, command := range []string{"", "test-command"} {
		fabric := newFabricHTTPPool(0)
		handler := newFabricWorkloadHandler(newFabricHTTPDependencies(fabric))
		response := requireFabricHTTP(t, issueFabricHTTP(handler, context.Background(), http.MethodPost, "test-bearer", fabricHTTPBody(fabricWorkloadRequest{WorkloadID: "invalid-req", Command: command, MinCPUCores: -1})), http.StatusBadRequest)
		if response.Reason != "invalid_requirements" || response.Dispatched || response.Lease != nil || fabric.Pool.Snapshot().LeaseRecords != 0 {
			t.Fatalf("invalid request acquired ownership: %+v", response)
		}
	}
	fabric := newFabricHTTPPool(0)
	response := requireFabricHTTP(t, issueFabricHTTP(newFabricWorkloadHandler(newFabricHTTPDependencies(fabric)), context.Background(), http.MethodPost, "test-bearer", fabricHTTPBody(fabricWorkloadRequest{WorkloadID: "empty-plan"})), http.StatusOK)
	if response.Status != "proposed" || response.Reason != "insufficient_capacity" || response.Admission != "not_requested" || response.Lease != nil || response.Dispatched {
		t.Fatalf("empty proposal overstated execution: %+v", response)
	}
}
