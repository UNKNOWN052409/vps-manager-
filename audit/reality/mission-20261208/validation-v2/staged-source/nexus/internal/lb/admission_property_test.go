package lb

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

func admissionPropertyBalancer(t *testing.T, limit int) (*Balancer, *Backend) {
	t.Helper()
	bal := New()
	bal.UpdateBackend("admission", "backend.invalid:8080", "web", 10, 10, 0.1, "full", false, 100)
	be := bal.BestBackend("web")
	if be == nil {
		t.Fatal("missing test backend")
	}
	// Configure before starting workers. Neither rate refill nor fault expiry
	// can affect a bounded admission history with these budgets.
	be.MaxActiveConns = limit
	be.RateBurst = 1 << 20
	be.RateLimit = 0
	be.CircuitFaults = 1 << 20
	be.CircuitWindow = 24 * time.Hour
	return bal, be
}

func admissionPropertyCheck(t *testing.T, be *Backend, wantActive, wantFaults int) {
	t.Helper()
	be.mu.RLock()
	active, limit, faults := be.ActiveConns, be.MaxActiveConns, len(be.faults)
	be.mu.RUnlock()
	if active != int64(wantActive) || active < 0 || active > int64(limit) || faults != wantFaults {
		t.Errorf("ActiveConns=%d, unfinished=%d, limit=%d, faults=%d, want faults=%d", active, wantActive, limit, faults, wantFaults)
	}
}

func admissionPropertyResponse(t *testing.T, bal *Balancer, req *http.Request, status int) {
	t.Helper()
	resp := &http.Response{Request: req, StatusCode: status}
	if err := bal.modifyResponse(resp); err != nil || resp.StatusCode != status {
		t.Errorf("backend response status=%d: ModifyResponse err=%v, status=%d", status, err, resp.StatusCode)
	}
}

func admissionPropertyError(t *testing.T, bal *Balancer, req *http.Request, status int) {
	t.Helper()
	w := httptest.NewRecorder()
	bal.errorHandler(w, req, errors.New("generated admission test failure"))
	if w.Code != status {
		t.Errorf("ErrorHandler status=%d, want %d", w.Code, status)
	}
}

func admissionPropertyFinish(t *testing.T, bal *Balancer, req *http.Request, outcome int) {
	t.Helper()
	// Copies made before either hook runs must share the reservation's lifetime.
	copy := req.Clone(req.Context())
	switch outcome {
	case 0:
		admissionPropertyResponse(t, bal, req, http.StatusOK)
	case 1:
		admissionPropertyResponse(t, bal, req, http.StatusInternalServerError)
	case 2:
		admissionPropertyError(t, bal, req, http.StatusBadGateway)
	case 3:
		admissionPropertyResponse(t, bal, req, http.StatusNoContent)
		admissionPropertyError(t, bal, copy, http.StatusBadGateway)
	case 4:
		admissionPropertyError(t, bal, req, http.StatusBadGateway)
		admissionPropertyResponse(t, bal, copy, http.StatusInternalServerError)
		admissionPropertyError(t, bal, copy, http.StatusBadGateway)
	case 5:
		admissionPropertyResponse(t, bal, req, http.StatusInternalServerError)
		admissionPropertyResponse(t, bal, copy, http.StatusOK)
		admissionPropertyError(t, bal, copy, http.StatusBadGateway)
	}
}

// TestPropertyConcurrentAdmissionRespectsCapacity compares the production hooks
// with the independent set of admitted, unfinished requests in each wave. Every
// worker reaches a start barrier before admission; completions wait until all
// admissions have been observed, so an overshoot cannot disappear before checking.
// The worker pool and history are bounded, with no sleeps or network I/O.
func TestPropertyConcurrentAdmissionRespectsCapacity(t *testing.T) {
	const workers, rounds = 12, 64
	for _, limit := range []int{1, 2, 5} {
		t.Run(fmt.Sprintf("capacity_%d", limit), func(t *testing.T) {
			bal, be := admissionPropertyBalancer(t, limit)
			type admission struct {
				worker int
				req    *http.Request
			}
			ready := make(chan struct{}, workers)
			results := make(chan admission, workers)
			finished := make(chan struct{}, workers)
			starts := make([]chan struct{}, rounds)
			for round := range starts {
				starts[round] = make(chan struct{})
			}
			completions := make([]chan int, workers)
			for worker := range completions {
				completions[worker] = make(chan int, 1)
			}
			var wg sync.WaitGroup
			for worker := 0; worker < workers; worker++ {
				wg.Add(1)
				go func(worker int) {
					defer wg.Done()
					for round := 0; round < rounds; round++ {
						req := httptest.NewRequest(http.MethodGet, "http://frontend.invalid/work", nil)
						ready <- struct{}{}
						<-starts[round]
						if worker%2 == 0 {
							// Exercise the retained check API alongside real reservations.
							be.canAccept()
						}
						bal.director(req)
						results <- admission{worker: worker, req: req}
						if outcome := <-completions[worker]; outcome >= 0 {
							admissionPropertyFinish(t, bal, req, outcome)
						}
						finished <- struct{}{}
					}
				}(worker)
			}

			wantFaults := 0
			for round := 0; round < rounds; round++ {
				for worker := 0; worker < workers; worker++ {
					<-ready
				}
				close(starts[round])
				wave := make([]admission, 0, workers)
				unfinished := 0
				for worker := 0; worker < workers; worker++ {
					result := <-results
					wave = append(wave, result)
					if backend := result.req.Context().Value(lbBackendKey); backend != nil {
						unfinished++
						if backend != be || result.req.Context().Value(lbRejectReason) != nil {
							t.Errorf("round=%d worker=%d: invalid admitted context", round, result.worker)
						}
					} else {
						if reason := result.req.Context().Value(lbRejectReason); reason != "max connections reached" {
							t.Errorf("round=%d worker=%d: rejection reason=%v", round, result.worker, reason)
						}
						admissionPropertyError(t, bal, result.req, http.StatusServiceUnavailable)
					}
				}
				if unfinished != limit {
					t.Errorf("round=%d: admitted=%d, want exactly capacity %d", round, unfinished, limit)
				}
				admissionPropertyCheck(t, be, unfinished, wantFaults)

				outcome := round % 6
				for _, result := range wave {
					command := -1
					if result.req.Context().Value(lbBackendKey) != nil {
						command = outcome
						if outcome == 2 || outcome == 4 {
							wantFaults++
						}
					}
					completions[result.worker] <- command
				}
				for worker := 0; worker < workers; worker++ {
					<-finished
				}
				admissionPropertyCheck(t, be, 0, wantFaults)
			}
			wg.Wait()
		})
	}
}

// Keep a different reservation outstanding so a duplicate decrement cannot hide
// behind the defensive zero floor. Race terminal hooks on copies of one request.
func TestAdmissionConcurrentCompletionReleasesOnce(t *testing.T) {
	for _, mode := range []string{"responses", "errors", "mixed"} {
		t.Run(mode, func(t *testing.T) {
			bal, be := admissionPropertyBalancer(t, 2)
			held := httptest.NewRequest(http.MethodGet, "http://frontend.invalid/held", nil)
			req := httptest.NewRequest(http.MethodGet, "http://frontend.invalid/completing", nil)
			bal.director(held)
			bal.director(req)
			admissionPropertyCheck(t, be, 2, 0)
			copies := []*http.Request{req, req.Clone(req.Context())}
			ready := make(chan struct{}, len(copies))
			start := make(chan struct{})
			var wg sync.WaitGroup
			for i, copy := range copies {
				wg.Add(1)
				go func(i int, copy *http.Request) {
					defer wg.Done()
					ready <- struct{}{}
					<-start
					if mode == "errors" || (mode == "mixed" && i == 0) {
						admissionPropertyError(t, bal, copy, http.StatusBadGateway)
					} else {
						admissionPropertyResponse(t, bal, copy, http.StatusInternalServerError)
					}
				}(i, copy)
			}
			for range copies {
				<-ready
			}
			close(start)
			wg.Wait()
			be.mu.RLock()
			faults := len(be.faults)
			be.mu.RUnlock()
			if (mode == "responses" && faults != 0) || (mode == "errors" && faults != 1) || faults > 1 {
				t.Errorf("mode=%s: terminal faults=%d", mode, faults)
			}
			admissionPropertyCheck(t, be, 1, faults)
			admissionPropertyFinish(t, bal, req, 4)
			admissionPropertyCheck(t, be, 1, faults)
			admissionPropertyResponse(t, bal, held, http.StatusOK)
			admissionPropertyCheck(t, be, 0, faults)
		})
	}
}

func TestAdmissionGuardCompatibility(t *testing.T) {
	t.Run("canAccept_does_not_reserve", func(t *testing.T) {
		bal, be := admissionPropertyBalancer(t, 1)
		be.RateBurst = 1
		if ok, reason := be.canAccept(); !ok || reason != "" {
			t.Fatalf("canAccept=(%v, %q), want allowed", ok, reason)
		}
		admissionPropertyCheck(t, be, 0, 0)
		req := httptest.NewRequest(http.MethodGet, "http://frontend.invalid/work", nil)
		bal.director(req)
		if req.Context().Value(lbBackendKey) != nil || req.Context().Value(lbRejectReason) != "rate limit exceeded" {
			t.Fatal("canAccept must consume a rate token without reserving capacity")
		}
		admissionPropertyError(t, bal, req, http.StatusTooManyRequests)
		admissionPropertyCheck(t, be, 0, 0)
	})

	t.Run("capacity_rejection_keeps_rate_token", func(t *testing.T) {
		bal, be := admissionPropertyBalancer(t, 1)
		be.RateBurst = 2
		first := httptest.NewRequest(http.MethodGet, "http://frontend.invalid/first", nil)
		bal.director(first)
		admissionPropertyCheck(t, be, 1, 0)
		rejected := httptest.NewRequest(http.MethodGet, "http://frontend.invalid/full", nil)
		bal.director(rejected)
		if rejected.Context().Value(lbBackendKey) != nil || rejected.Context().Value(lbRejectReason) != "max connections reached" {
			t.Fatal("full backend did not reject without reserving")
		}
		admissionPropertyError(t, bal, rejected, http.StatusServiceUnavailable)
		admissionPropertyCheck(t, be, 1, 0)
		admissionPropertyResponse(t, bal, first, http.StatusInternalServerError)
		admissionPropertyCheck(t, be, 0, 0)
		second := httptest.NewRequest(http.MethodGet, "http://frontend.invalid/second", nil)
		bal.director(second)
		if second.Context().Value(lbBackendKey) != be {
			t.Fatal("capacity rejection consumed the remaining rate token")
		}
		admissionPropertyCheck(t, be, 1, 0)
		admissionPropertyResponse(t, bal, second, http.StatusOK)
		exhausted := httptest.NewRequest(http.MethodGet, "http://frontend.invalid/exhausted", nil)
		bal.director(exhausted)
		if exhausted.Context().Value(lbBackendKey) != nil || exhausted.Context().Value(lbRejectReason) != "rate limit exceeded" {
			t.Fatal("exhausted rate budget did not reject without reserving")
		}
		admissionPropertyError(t, bal, exhausted, http.StatusTooManyRequests)
		admissionPropertyCheck(t, be, 0, 0)
	})

	t.Run("circuit_rejection_and_response_recovery", func(t *testing.T) {
		bal, be := admissionPropertyBalancer(t, 1)
		be.RateBurst = 1
		be.circuitState = circuitOpen
		be.circuitOpenedAt = time.Now().Add(time.Hour)
		rejected := httptest.NewRequest(http.MethodGet, "http://frontend.invalid/open", nil)
		bal.director(rejected)
		if rejected.Context().Value(lbBackendKey) != nil || rejected.Context().Value(lbRejectReason) != "circuit open" {
			t.Fatal("open circuit did not reject without reserving")
		}
		admissionPropertyError(t, bal, rejected, http.StatusServiceUnavailable)
		admissionPropertyCheck(t, be, 0, 0)
		be.circuitState = circuitHalfOpen
		probe := httptest.NewRequest(http.MethodGet, "http://frontend.invalid/probe", nil)
		bal.director(probe)
		if probe.Context().Value(lbBackendKey) != be {
			t.Fatal("circuit rejection consumed the probe's rate token")
		}
		admissionPropertyResponse(t, bal, probe, http.StatusInternalServerError)
		admissionPropertyCheck(t, be, 0, 0)
		if be.circuitState != circuitClosed {
			t.Error("backend HTTP response did not preserve circuit recovery")
		}
	})

	t.Run("transport_error_opens_circuit", func(t *testing.T) {
		bal, be := admissionPropertyBalancer(t, 1)
		be.CircuitFaults = 1
		be.CircuitCooldown = 24 * time.Hour
		req := httptest.NewRequest(http.MethodGet, "http://frontend.invalid/failure", nil)
		bal.director(req)
		admissionPropertyFinish(t, bal, req, 4)
		admissionPropertyCheck(t, be, 0, 1)
		if be.circuitState != circuitOpen {
			t.Fatal("transport error did not open the circuit exactly once")
		}
		rejected := httptest.NewRequest(http.MethodGet, "http://frontend.invalid/open", nil)
		bal.director(rejected)
		if rejected.Context().Value(lbBackendKey) != nil || rejected.Context().Value(lbRejectReason) != "circuit open" {
			t.Fatal("opened circuit allowed a new reservation")
		}
		admissionPropertyError(t, bal, rejected, http.StatusServiceUnavailable)
		admissionPropertyCheck(t, be, 0, 1)
	})
}
