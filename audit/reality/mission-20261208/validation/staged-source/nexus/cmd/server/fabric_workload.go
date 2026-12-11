package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/omega-vps/nexus/internal/executor"
	"github.com/omega-vps/nexus/internal/universalcomputefabric"
)

const (
	fabricWorkloadMaxTimeout   = 120 * time.Second
	fabricWorkloadMaxBodyBytes = 1 << 20
)

// Functions bind the existing fabric, token store and executor without globals.
// RunDistributed is synchronous at the collector boundary. Registry transport
// writes and remote processes may outlive it; release is local accounting only.
type fabricWorkloadDependencies struct {
	Verify         func(string) bool
	Plan           func(string, *universalcomputefabric.WorkloadRequirements) *universalcomputefabric.ExecutionRoute
	Admit          func(context.Context, string, *universalcomputefabric.WorkloadRequirements) *universalcomputefabric.ExecutionRoute
	Release        func(string, string) bool
	Lease          func(string) *universalcomputefabric.WorkloadLease
	RunDistributed func(context.Context, []string, string, executor.ChunkStrategy, string, time.Duration) (string, error)
	Timeout        time.Duration
}

type fabricWorkloadRequest struct {
	WorkloadID  string            `json:"workload_id"`
	Command     string            `json:"command"`
	MinCPUCores int               `json:"min_cpu_cores"`
	MinRAMGB    float64           `json:"min_ram_gb"`
	MaxCPUUsage float64           `json:"max_cpu_usage"`
	Replicas    int               `json:"replicas"`
	Strategy    string            `json:"strategy"`
	Constraints map[string]string `json:"constraints,omitempty"`
}

type fabricWorkloadResponse struct {
	WorkloadID          string                                 `json:"workload_id"`
	CellIDs             []string                               `json:"cell_ids"`
	Provider            string                                 `json:"provider,omitempty"`
	Parallel            bool                                   `json:"parallel"`
	Status              string                                 `json:"status"`
	RouteStatus         string                                 `json:"route_status"`
	Admission           universalcomputefabric.AdmissionStatus `json:"admission"`
	Reason              string                                 `json:"reason"`
	Replayed            bool                                   `json:"replayed"`
	Lease               *universalcomputefabric.WorkloadLease  `json:"lease"`
	Dispatched          bool                                   `json:"dispatched"`
	DispatchReturned    bool                                   `json:"dispatch_returned"`
	LeaseReleased       bool                                   `json:"lease_released"`
	ReleaseScope        string                                 `json:"release_scope"`
	RemoteStopConfirmed bool                                   `json:"remote_stop_confirmed"`
	Output              string                                 `json:"output,omitempty"`
	Error               string                                 `json:"error,omitempty"`
}

func copyFabricWorkloadLease(lease *universalcomputefabric.WorkloadLease) *universalcomputefabric.WorkloadLease {
	if lease == nil {
		return nil
	}
	copy := *lease
	copy.Reservations = append(lease.Reservations[:0:0], lease.Reservations...)
	return &copy
}

func fabricWorkloadRouteResponse(route *universalcomputefabric.ExecutionRoute) fabricWorkloadResponse {
	response := fabricWorkloadResponse{
		CellIDs: []string{}, Status: "failed", RouteStatus: "proposed",
		ReleaseScope: "local_accounting",
	}
	if route != nil {
		response.WorkloadID = route.WorkloadID
		response.CellIDs = append(response.CellIDs, route.CellIDs...)
		response.Provider, response.Parallel = route.Provider, route.Parallel
		response.RouteStatus, response.Admission = route.Status, route.Admission
		response.Reason, response.Replayed = route.Reason, route.Replayed
		response.Lease = copyFabricWorkloadLease(route.Lease)
	}
	return response
}

func writeFabricWorkloadResponse(w http.ResponseWriter, status int, response fabricWorkloadResponse) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(response)
}

// newFabricWorkloadHandler preserves the endpoint's bearer-token check. The
// server's existing auth/role middleware must continue to wrap this handler.
// An empty command is a proposal only and never creates a reservation.
func newFabricWorkloadHandler(deps fabricWorkloadDependencies) http.HandlerFunc {
	timeout := deps.Timeout
	if timeout <= 0 || timeout > fabricWorkloadMaxTimeout {
		timeout = fabricWorkloadMaxTimeout
	}
	return func(w http.ResponseWriter, r *http.Request) {
		response := fabricWorkloadRouteResponse(nil)
		fail := func(status int, reason string) {
			response.Reason, response.Error = reason, reason
			writeFabricWorkloadResponse(w, status, response)
		}
		bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if deps.Verify == nil || !deps.Verify(bearer) {
			fail(http.StatusUnauthorized, "unauthorized")
			return
		}
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			fail(http.StatusMethodNotAllowed, "use_POST")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, fabricWorkloadMaxBodyBytes)
		decoder := json.NewDecoder(r.Body)
		var req *fabricWorkloadRequest
		if err := decoder.Decode(&req); err != nil {
			var limit *http.MaxBytesError
			if errors.As(err, &limit) {
				fail(http.StatusRequestEntityTooLarge, "request_too_large")
			} else {
				fail(http.StatusBadRequest, "invalid_request")
			}
			return
		}
		if req == nil {
			fail(http.StatusBadRequest, "invalid_request")
			return
		}
		if err := decoder.Decode(new(interface{})); err != io.EOF {
			var limit *http.MaxBytesError
			if errors.As(err, &limit) {
				fail(http.StatusRequestEntityTooLarge, "request_too_large")
			} else {
				fail(http.StatusBadRequest, "invalid_request")
			}
			return
		}
		response.WorkloadID = req.WorkloadID
		if strings.TrimSpace(req.WorkloadID) == "" || len(req.WorkloadID) > 256 {
			fail(http.StatusBadRequest, "invalid_workload_id")
			return
		}
		reqs := &universalcomputefabric.WorkloadRequirements{
			MinCPUCores: req.MinCPUCores, MinRAMGB: req.MinRAMGB,
			MaxCPUUsage: req.MaxCPUUsage, Replicas: req.Replicas,
			Strategy: req.Strategy, Constraints: req.Constraints,
		}
		if req.Command == "" {
			if deps.Plan == nil {
				fail(http.StatusServiceUnavailable, "planner_unavailable")
				return
			}
			route := deps.Plan(req.WorkloadID, reqs)
			if route == nil {
				fail(http.StatusInternalServerError, "invalid_plan")
				return
			}
			response = fabricWorkloadRouteResponse(route)
			// The HTTP plan contract cannot turn a proposal into ownership.
			response.Status, response.RouteStatus = "proposed", "proposed"
			response.Admission, response.Replayed, response.Lease = "not_requested", false, nil
			status := http.StatusOK
			if response.Reason == "invalid_requirements" {
				status = http.StatusBadRequest
			}
			writeFabricWorkloadResponse(w, status, response)
			return
		}
		if deps.Admit == nil || deps.Release == nil || deps.Lease == nil || deps.RunDistributed == nil {
			fail(http.StatusServiceUnavailable, "execution_unavailable")
			return
		}
		response, status := runFabricWorkload(r.Context(), deps, timeout, req, reqs)
		writeFabricWorkloadResponse(w, status, response)
	}
}

// Only a first admission may reach RunDistributed. Replays intentionally do not
// cache outputs: they report lease state, without repeating command effects.
// Workload IDs deduplicate placement requirements, not command bytes, until the
// pool's terminal-retention horizon; callers must use a new ID for new work.
func runFabricWorkload(ctx context.Context, deps fabricWorkloadDependencies, timeout time.Duration, req *fabricWorkloadRequest, reqs *universalcomputefabric.WorkloadRequirements) (response fabricWorkloadResponse, status int) {
	response = fabricWorkloadRouteResponse(nil)
	response.WorkloadID = req.WorkloadID
	if err := ctx.Err(); err != nil {
		response.Status, response.Admission, response.Reason = "cancelled", universalcomputefabric.AdmissionCancelled, "context_cancelled"
		return response, http.StatusRequestTimeout
	}
	// Request cancellation must stop the collector before ownership is released.
	// Binding admission directly to ctx would trigger the pool's AfterFunc early.
	ownershipCtx, stopOwnership := context.WithCancel(context.Background())
	defer stopOwnership()
	route := deps.Admit(ownershipCtx, req.WorkloadID, reqs)
	if route == nil {
		response.Reason, response.Error = "invalid_admission", "invalid_admission"
		return response, http.StatusInternalServerError
	}
	response = fabricWorkloadRouteResponse(route)
	switch route.Admission {
	case universalcomputefabric.AdmissionReplayed:
		response.Status = "already_admitted"
		response.CellIDs = []string{}
		return response, http.StatusAccepted
	case universalcomputefabric.AdmissionTerminal:
		response.Status = "terminal"
		response.CellIDs = []string{}
		return response, http.StatusOK
	case universalcomputefabric.AdmissionConflict:
		response.Status = "conflict"
		response.CellIDs = []string{}
		return response, http.StatusConflict
	case universalcomputefabric.AdmissionCancelled:
		response.Status = "cancelled"
		response.CellIDs = []string{}
		return response, http.StatusRequestTimeout
	case universalcomputefabric.AdmissionRejected:
		response.Status = "rejected"
		response.CellIDs = []string{}
		if route.Reason == "invalid_workload_id" || route.Reason == "invalid_requirements" {
			return response, http.StatusBadRequest
		}
		return response, http.StatusServiceUnavailable
	case universalcomputefabric.AdmissionAccepted:
	default:
		response.Reason, response.Error = "invalid_admission", "invalid_admission"
		response.CellIDs = []string{}
		return response, http.StatusInternalServerError
	}
	lease := response.Lease
	if lease == nil || lease.ID == "" || lease.WorkloadID != req.WorkloadID || route.WorkloadID != req.WorkloadID {
		response.Reason, response.Error = "invalid_lease", "invalid_lease"
		return response, http.StatusInternalServerError
	}
	leaseID := lease.ID
	defer func() {
		// This runs after synchronous collection returns, including error/cancel.
		response.LeaseReleased = deps.Release(req.WorkloadID, leaseID)
		if current := deps.Lease(req.WorkloadID); current != nil && current.ID == leaseID {
			response.Lease = copyFabricWorkloadLease(current)
		}
	}()
	if !validFabricWorkloadTargets(response.CellIDs, lease) || route.Replayed {
		response.Reason, response.Error = "invalid_admitted_targets", "invalid_admitted_targets"
		return response, http.StatusInternalServerError
	}
	if lease.State != universalcomputefabric.LeaseActive || !time.Now().Before(lease.ExpiresAt) {
		response.Status, response.Reason = "failed", "lease_not_active"
		return response, http.StatusServiceUnavailable
	}
	deadline := time.Now().Add(timeout)
	if lease.ExpiresAt.Before(deadline) {
		deadline = lease.ExpiresAt
	}
	dispatchCtx, stopDispatch := context.WithDeadline(ctx, deadline)
	defer stopDispatch()
	deadline, _ = dispatchCtx.Deadline()
	budget := time.Until(deadline)
	if err := dispatchCtx.Err(); err != nil || budget <= 0 {
		response.Status, response.Reason = "cancelled", "context_cancelled"
		if errors.Is(err, context.DeadlineExceeded) || budget <= 0 {
			response.Reason = "dispatch_timeout"
			return response, http.StatusGatewayTimeout
		}
		return response, http.StatusRequestTimeout
	}
	response.Dispatched = true
	// Do not abandon this call in a goroutine on timeout: ownership must outlive
	// the collector. The existing executor observes ctx and joins its workers,
	// but cannot drain asynchronous registry writes or confirm remote process stop.
	output, err := deps.RunDistributed(dispatchCtx, append([]string(nil), response.CellIDs...), req.Command, executor.SplitByNode, "concat", budget)
	response.DispatchReturned, response.Output = true, output
	if err == nil {
		err = dispatchCtx.Err()
	}
	if err != nil {
		response.Status, response.Reason, response.Error = "failed", "dispatch_failed", err.Error()
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(dispatchCtx.Err(), context.DeadlineExceeded) {
			response.Reason = "dispatch_timeout"
			return response, http.StatusGatewayTimeout
		}
		if errors.Is(err, context.Canceled) || errors.Is(dispatchCtx.Err(), context.Canceled) {
			response.Status, response.Reason = "cancelled", "context_cancelled"
			return response, http.StatusRequestTimeout
		}
		return response, http.StatusBadGateway
	}
	response.Status = "completed"
	return response, http.StatusOK
}

func validFabricWorkloadTargets(ids []string, lease *universalcomputefabric.WorkloadLease) bool {
	if len(ids) == 0 || len(ids) != len(lease.Reservations) {
		return false
	}
	reserved := make(map[string]bool, len(lease.Reservations))
	for _, reservation := range lease.Reservations {
		if reservation.CellID == "" || reserved[reservation.CellID] || reservation.PlanID != lease.WorkloadID || reservation.HeldBy != lease.ID {
			return false
		}
		reserved[reservation.CellID] = true
	}
	for _, id := range ids {
		if !reserved[id] {
			return false
		}
		delete(reserved, id)
	}
	return len(reserved) == 0
}
