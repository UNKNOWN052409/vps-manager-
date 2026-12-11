package lb

import (
	"errors"
	"fmt"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestPropertyActiveConnectionsFollowRequestLifecycle compares production proxy
// hooks with an independent count of admitted, unfinished requests. Histories are
// sequential interleavings across two services, without network I/O or sleeps.
func TestPropertyActiveConnectionsFollowRequestLifecycle(t *testing.T) {
	for _, seed := range []int64{1, 7, 42, 20261207} {
		t.Run(fmt.Sprintf("seed_%d", seed), func(t *testing.T) {
			rng := rand.New(rand.NewSource(seed))
			bal := New()
			type serviceState struct {
				backend *Backend
				pending []*http.Request
			}
			services := []string{"web", "api"}
			states := make([]serviceState, len(services))
			for i, service := range services {
				bal.UpdateBackend(service, "127.0.0.1:1", service, 10, 10, 0.1, "full", false, 100)
				be := bal.BestBackend(service)
				if be == nil {
					t.Fatalf("seed=%d: missing initial backend for %s", seed, service)
				}
				be.mu.Lock()
				be.MaxActiveConns = 3 + rng.Intn(6)
				// These budgets exceed the entire history, keeping admission decisions
				// independent of rate-limiter refill and circuit-breaker timing.
				be.RateBurst = 8192
				be.RateLimit = 1e9
				be.CircuitFaults = 8192
				be.mu.Unlock()
				states[i].backend = be
			}
			step := 0
			check := func() {
				t.Helper()
				for i, state := range states {
					state.backend.mu.RLock()
					got, limit := state.backend.ActiveConns, state.backend.MaxActiveConns
					state.backend.mu.RUnlock()
					if got != int64(len(state.pending)) || got < 0 || got > int64(limit) {
						t.Fatalf("seed=%d step=%d service=%s: ActiveConns=%d, unfinished=%d, limit=%d", seed, step, services[i], got, len(state.pending), limit)
					}
				}
			}
			begin := func(i int) {
				t.Helper()
				step++
				state := &states[i]
				req := httptest.NewRequest(http.MethodGet, "http://frontend.invalid/work", nil)
				req.Header.Set("X-Service", services[i])
				bal.director(req)
				if len(state.pending) < state.backend.MaxActiveConns {
					if req.Context().Value(lbBackendKey) != state.backend || req.Context().Value(lbRejectReason) != nil {
						t.Fatalf("seed=%d step=%d: available backend was not admitted", seed, step)
					}
					state.pending = append(state.pending, req)
				} else {
					if req.Context().Value(lbBackendKey) != nil || req.Context().Value(lbRejectReason) != "max connections reached" {
						t.Fatalf("seed=%d step=%d: full backend did not reject without admission", seed, step)
					}
					response := httptest.NewRecorder()
					bal.errorHandler(response, req, errors.New("generated capacity rejection"))
					if response.Code != http.StatusServiceUnavailable {
						t.Fatalf("seed=%d step=%d: capacity status=%d, want 503", seed, step, response.Code)
					}
				}
				check()
			}
			finish := func(i, outcome int) {
				t.Helper()
				step++
				state := &states[i]
				index := rng.Intn(len(state.pending))
				req := state.pending[index]
				if outcome != 2 {
					// Even an HTTP 500 from the backend is a completed transport response.
					status := []int{http.StatusOK, http.StatusNoContent, http.StatusInternalServerError}[rng.Intn(3)]
					if err := bal.modifyResponse(&http.Response{Request: req, StatusCode: status}); err != nil {
						t.Fatalf("seed=%d step=%d: ModifyResponse: %v", seed, step, err)
					}
				}
				if outcome != 0 {
					response := httptest.NewRecorder()
					bal.errorHandler(response, req, errors.New("generated transport failure"))
					if response.Code != http.StatusBadGateway {
						t.Fatalf("seed=%d step=%d: transport failure status=%d, want 502", seed, step, response.Code)
					}
				}
				state.pending = append(state.pending[:index], state.pending[index+1:]...)
				check()
			}

			check()
			// Guarantee cap rejection and each terminal path with other requests
			// outstanding, so an erroneous second decrement cannot hide at zero.
			for i := range states {
				for n := 0; n <= states[i].backend.MaxActiveConns; n++ {
					begin(i)
				}
				for outcome := 0; outcome < 3; outcome++ {
					finish(i, outcome)
				}
			}
			for operation := 0; operation < 512; operation++ {
				i := rng.Intn(len(states))
				switch rng.Intn(4) {
				case 0, 1:
					begin(i)
				case 2:
					if len(states[i].pending) == 0 {
						begin(i)
					} else {
						finish(i, rng.Intn(3))
					}
				case 3:
					step++
					req := httptest.NewRequest(http.MethodGet, "http://frontend.invalid/missing", nil)
					req.Header.Set("X-Service", "unknown-service")
					bal.director(req)
					if req.Context().Value(lbBackendKey) != nil {
						t.Fatalf("seed=%d step=%d: unknown service selected a backend", seed, step)
					}
					response := httptest.NewRecorder()
					bal.errorHandler(response, req, errors.New("generated missing backend"))
					if response.Code != http.StatusBadGateway {
						t.Fatalf("seed=%d step=%d: missing backend status=%d, want 502", seed, step, response.Code)
					}
					check()
				}
			}
			for i := range states {
				for len(states[i].pending) > 0 {
					finish(i, rng.Intn(3))
				}
			}
			check()
		})
	}
}
