package middleware

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/omega-vps/nexus/internal/ddos"
)

func newOwnershipMiddleware(t *testing.T, cfg *ddos.Config) (*Middleware, *ddos.MiddlewareState) {
	t.Helper()
	state := ddos.NewMiddlewareState(cfg)
	state.Start()
	t.Cleanup(state.Stop)
	m := New()
	m.SetDDoS(state)
	return m, state
}

func ownershipRequest() *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/ownership", nil)
	r.RemoteAddr = "192.0.2.50:1234"
	return r
}

func TestDDoSSequentialRequestsBeyondConnectionCap(t *testing.T) {
	for _, cap := range []int{1, 64} {
		t.Run(fmt.Sprintf("cap_%d", cap), func(t *testing.T) {
			cfg := ddos.DefaultConfig()
			cfg.MaxConnectionsPerIP = cap
			m, _ := newOwnershipMiddleware(t, cfg)
			called := 0
			handler := m.DDoS(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				called++
				w.WriteHeader(http.StatusNoContent)
			}))
			for i := 0; i < 128; i++ {
				rr := httptest.NewRecorder()
				handler.ServeHTTP(rr, ownershipRequest())
				if rr.Code != http.StatusNoContent || rr.Header().Get("X-DDoS-Status") != "" {
					t.Fatalf("request %d: status=%d ddos=%q", i, rr.Code, rr.Header().Get("X-DDoS-Status"))
				}
			}
			if called != 128 {
				t.Fatalf("application handled %d requests, want 128", called)
			}
		})
	}
}

func TestDDoSConcurrentRequestsHoldLimitAndDeniedRequestsOwnNothing(t *testing.T) {
	const cap = 4
	cfg := ddos.DefaultConfig()
	cfg.MaxConnectionsPerIP = cap
	m, state := newOwnershipMiddleware(t, cfg)
	entered := make(chan struct{}, cap)
	unblock := make(chan struct{})
	var unblockOnce sync.Once
	release := func() { unblockOnce.Do(func() { close(unblock) }) }
	var workers sync.WaitGroup
	t.Cleanup(func() { release(); workers.Wait() })
	responses := make(chan int, cap)
	handler := m.DDoS(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		entered <- struct{}{}
		<-unblock
		w.WriteHeader(http.StatusNoContent)
	}))
	workers.Add(cap)
	for i := 0; i < cap; i++ {
		go func() {
			defer workers.Done()
			rr := httptest.NewRecorder()
			handler.ServeHTTP(rr, ownershipRequest())
			responses <- rr.Code
		}()
	}
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	for i := 0; i < cap; i++ {
		select {
		case <-entered:
		case <-deadline.C:
			t.Fatal("concurrent handlers did not acquire the available slots")
		}
	}
	for i := 0; i < 8; i++ {
		rr := httptest.NewRecorder()
		m.DDoS(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			t.Error("request entered application while all slots were held")
		})).ServeHTTP(rr, ownershipRequest())
		if rr.Code != http.StatusForbidden || rr.Header().Get("X-DDoS-Status") != "blocked" {
			t.Fatalf("over-cap request %d: status=%d ddos=%q", i, rr.Code, rr.Header().Get("X-DDoS-Status"))
		}
	}
	state.Disconnect("192.0.2.50")
	rr := httptest.NewRecorder()
	m.DDoS(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("legacy disconnect released an active request's lease")
	})).ServeHTTP(rr, ownershipRequest())
	if rr.Code != http.StatusForbidden {
		t.Fatalf("legacy disconnect changed the cap: status=%d", rr.Code)
	}
	release()
	workers.Wait()
	for i := 0; i < cap; i++ {
		if code := <-responses; code != http.StatusNoContent {
			t.Fatalf("admitted handler status=%d", code)
		}
	}
	probe := httptest.NewRecorder()
	m.DDoS(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})).ServeHTTP(probe, ownershipRequest())
	if probe.Code != http.StatusNoContent {
		t.Fatalf("completed requests did not release their slots: %d", probe.Code)
	}
}

func TestDDoSDownstreamReturnsAndPanicsReleaseSlot(t *testing.T) {
	for _, kind := range []string{"success", "http_error", "write_error", "auth_denial", "panic"} {
		t.Run(kind, func(t *testing.T) {
			cfg := ddos.DefaultConfig()
			cfg.MaxConnectionsPerIP = 1
			m, _ := newOwnershipMiddleware(t, cfg)
			rr := httptest.NewRecorder()
			var writer http.ResponseWriter = rr
			wantStatus := http.StatusNoContent
			var handler http.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusNoContent)
			})
			switch kind {
			case "http_error":
				wantStatus = http.StatusInternalServerError
				handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					http.Error(w, "fixture error", http.StatusInternalServerError)
				})
			case "write_error":
				writer = &ownershipWriteError{ResponseRecorder: rr}
				handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if _, err := w.Write([]byte("fixture")); err == nil {
						t.Error("write error was hidden")
					}
				})
			case "auth_denial":
				wantStatus = http.StatusUnauthorized
				handler = m.Auth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					t.Error("unauthenticated request entered application")
				}))
			case "panic":
				handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { panic("fixture panic") })
			}
			var failure interface{}
			func() {
				defer func() { failure = recover() }()
				r := ownershipRequest()
				if kind == "auth_denial" {
					r.URL.Path = "/api/test"
				}
				m.DDoS(handler).ServeHTTP(writer, r)
			}()
			if kind == "panic" {
				if failure != "fixture panic" {
					t.Fatalf("panic did not propagate unchanged: %v", failure)
				}
			} else if failure != nil {
				t.Fatalf("unexpected panic: %v", failure)
			} else if kind != "write_error" && rr.Code != wantStatus {
				t.Fatalf("response status=%d want=%d", rr.Code, wantStatus)
			}
			probe := httptest.NewRecorder()
			m.DDoS(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusNoContent)
			})).ServeHTTP(probe, ownershipRequest())
			if probe.Code != http.StatusNoContent {
				t.Fatalf("%s leaked its request slot: %d", kind, probe.Code)
			}
		})
	}
}

type ownershipWriteError struct{ *httptest.ResponseRecorder }

func (w *ownershipWriteError) Write([]byte) (int, error) {
	return 0, errors.New("fixture write failure")
}

func TestDDoSRequestCancellationKeepsSlotUntilHandlerReturns(t *testing.T) {
	cfg := ddos.DefaultConfig()
	cfg.MaxConnectionsPerIP = 1
	m, _ := newOwnershipMiddleware(t, cfg)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	canceled := make(chan struct{})
	unblock := make(chan struct{})
	done := make(chan struct{})
	var unblockOnce sync.Once
	release := func() { unblockOnce.Do(func() { close(unblock) }) }
	t.Cleanup(func() { cancel(); release(); <-done })
	handler := m.DDoS(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
		close(canceled)
		<-unblock
		w.WriteHeader(http.StatusNoContent)
	}))
	go func() {
		defer close(done)
		handler.ServeHTTP(httptest.NewRecorder(), ownershipRequest().WithContext(ctx))
	}()
	cancel()
	select {
	case <-canceled:
	case <-time.After(5 * time.Second):
		t.Fatal("handler did not observe context cancellation")
	}
	probe := m.DDoS(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	rr := httptest.NewRecorder()
	probe.ServeHTTP(rr, ownershipRequest())
	if rr.Code != http.StatusForbidden {
		t.Fatalf("canceled but still-running handler lost its slot: %d", rr.Code)
	}
	release()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("canceled handler did not finish")
	}
	rr = httptest.NewRecorder()
	probe.ServeHTTP(rr, ownershipRequest())
	if rr.Code != http.StatusNoContent {
		t.Fatalf("canceled handler leaked its slot after return: %d", rr.Code)
	}
}

type ownershipHijacker struct {
	*httptest.ResponseRecorder
	conn net.Conn
	err  error
}

func (w *ownershipHijacker) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if w.err != nil {
		return nil, nil, w.err
	}
	return w.conn, bufio.NewReadWriter(bufio.NewReader(w.conn), bufio.NewWriter(w.conn)), nil
}

func TestDDoSHijackedConnectionOwnsSlotUntilClose(t *testing.T) {
	cfg := ddos.DefaultConfig()
	cfg.MaxConnectionsPerIP = 1
	m, _ := newOwnershipMiddleware(t, cfg)
	server, client := net.Pipe()
	t.Cleanup(func() { _ = server.Close(); _ = client.Close() })
	writer := &ownershipHijacker{ResponseRecorder: httptest.NewRecorder(), conn: server}
	var conn net.Conn
	m.DDoS(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var err error
		conn, _, err = http.NewResponseController(w).Hijack()
		if err != nil {
			t.Errorf("hijack failed: %v", err)
		}
	})).ServeHTTP(writer, ownershipRequest())
	if conn == nil {
		t.Fatal("handler did not receive hijacked connection")
	}
	t.Cleanup(func() { _ = conn.Close() })
	probe := m.DDoS(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	rr := httptest.NewRecorder()
	probe.ServeHTTP(rr, ownershipRequest())
	if rr.Code != http.StatusForbidden {
		t.Fatalf("handler return released live upgraded connection: %d", rr.Code)
	}
	if err := conn.Close(); err != nil {
		t.Fatalf("close upgraded connection: %v", err)
	}
	var replacement net.Conn
	server2, client2 := net.Pipe()
	t.Cleanup(func() { _ = server2.Close(); _ = client2.Close() })
	writer2 := &ownershipHijacker{ResponseRecorder: httptest.NewRecorder(), conn: server2}
	m.DDoS(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var err error
		replacement, _, err = w.(http.Hijacker).Hijack()
		if err != nil {
			t.Errorf("replacement hijack failed: %v", err)
		}
	})).ServeHTTP(writer2, ownershipRequest())
	if replacement == nil {
		t.Fatal("closed upgrade did not release its slot")
	}
	t.Cleanup(func() { _ = replacement.Close() })
	var closes sync.WaitGroup
	closes.Add(8)
	for i := 0; i < 8; i++ {
		go func() { defer closes.Done(); _ = conn.Close() }()
	}
	closes.Wait()
	rr = httptest.NewRecorder()
	probe.ServeHTTP(rr, ownershipRequest())
	if rr.Code != http.StatusForbidden {
		t.Fatalf("duplicate old Close released replacement ownership: %d", rr.Code)
	}
	_ = replacement.Close()
	rr = httptest.NewRecorder()
	probe.ServeHTTP(rr, ownershipRequest())
	if rr.Code != http.StatusNoContent {
		t.Fatalf("upgraded connection cleanup leaked a slot: %d", rr.Code)
	}
}

type ownershipCloseError struct {
	net.Conn
	err error
}

func (c *ownershipCloseError) Close() error {
	_ = c.Conn.Close()
	return c.err
}

func TestDDoSHijackedCloseErrorReturnsSlot(t *testing.T) {
	cfg := ddos.DefaultConfig()
	cfg.MaxConnectionsPerIP = 1
	m, _ := newOwnershipMiddleware(t, cfg)
	server, client := net.Pipe()
	t.Cleanup(func() { _ = server.Close(); _ = client.Close() })
	wantErr := errors.New("fixture close failure")
	writer := &ownershipHijacker{
		ResponseRecorder: httptest.NewRecorder(),
		conn:             &ownershipCloseError{Conn: server, err: wantErr},
	}
	var conn net.Conn
	m.DDoS(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var err error
		conn, _, err = w.(http.Hijacker).Hijack()
		if err != nil {
			t.Errorf("hijack failed: %v", err)
		}
	})).ServeHTTP(writer, ownershipRequest())
	if conn == nil {
		t.Fatal("handler did not receive upgraded connection")
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err := conn.Close(); !errors.Is(err, wantErr) {
		t.Fatalf("close error=%v want=%v", err, wantErr)
	}
	probe := httptest.NewRecorder()
	m.DDoS(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})).ServeHTTP(probe, ownershipRequest())
	if probe.Code != http.StatusNoContent {
		t.Fatalf("close error leaked its slot: %d", probe.Code)
	}
}

func TestDDoSHijackFailuresAndPanicReleaseSlot(t *testing.T) {
	for _, kind := range []string{"unsupported", "failed", "panic_after_hijack"} {
		t.Run(kind, func(t *testing.T) {
			cfg := ddos.DefaultConfig()
			cfg.MaxConnectionsPerIP = 1
			m, _ := newOwnershipMiddleware(t, cfg)
			var writer http.ResponseWriter = httptest.NewRecorder()
			var peer net.Conn
			if kind != "unsupported" {
				server, client := net.Pipe()
				t.Cleanup(func() { _ = server.Close(); _ = client.Close() })
				peer = client
				hijacker := &ownershipHijacker{ResponseRecorder: httptest.NewRecorder(), conn: server}
				if kind == "failed" {
					hijacker.err = errors.New("fixture hijack failure")
				}
				writer = hijacker
			}
			var failure interface{}
			func() {
				defer func() { failure = recover() }()
				m.DDoS(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					_, _, err := w.(http.Hijacker).Hijack()
					if kind == "panic_after_hijack" {
						if err != nil {
							t.Errorf("hijack before panic failed: %v", err)
						}
						panic("upgrade panic")
					}
					if err == nil {
						t.Error("expected unsuccessful hijack")
					}
				})).ServeHTTP(writer, ownershipRequest())
			}()
			if kind == "panic_after_hijack" {
				if failure != "upgrade panic" {
					t.Fatalf("upgrade panic did not propagate: %v", failure)
				}
				_ = peer.SetReadDeadline(time.Now().Add(time.Second))
				var data [1]byte
				if _, err := peer.Read(data[:]); err == nil {
					t.Fatal("panicking handler left hijacked connection open")
				} else if timeout, ok := err.(net.Error); ok && timeout.Timeout() {
					t.Fatal("panicking handler did not close hijacked connection")
				}
			} else if failure != nil {
				t.Fatalf("unexpected panic: %v", failure)
			}
			probe := httptest.NewRecorder()
			m.DDoS(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusNoContent)
			})).ServeHTTP(probe, ownershipRequest())
			if probe.Code != http.StatusNoContent {
				t.Fatalf("%s leaked its slot: %d", kind, probe.Code)
			}
		})
	}
}

func TestDDoSResponseWriterPreservesFlush(t *testing.T) {
	m, _ := newOwnershipMiddleware(t, ddos.DefaultConfig())
	rr := httptest.NewRecorder()
	m.DDoS(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := http.NewResponseController(w).Flush(); err != nil {
			t.Errorf("flush failed: %v", err)
		}
	})).ServeHTTP(rr, ownershipRequest())
	if !rr.Flushed {
		t.Fatal("DDoS wrapper hid response flushing")
	}
}

func TestDDoSResponseWriterPreservesUnsupportedFlush(t *testing.T) {
	cfg := ddos.DefaultConfig()
	cfg.MaxConnectionsPerIP = 1
	m, _ := newOwnershipMiddleware(t, cfg)
	rr := httptest.NewRecorder()
	// Expose only the base ResponseWriter methods, with no flush support.
	writer := &struct{ http.ResponseWriter }{ResponseWriter: rr}
	m.DDoS(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := http.NewResponseController(w).Flush(); !errors.Is(err, http.ErrNotSupported) {
			t.Errorf("unsupported flush error=%v", err)
		}
	})).ServeHTTP(writer, ownershipRequest())
	if rr.Flushed {
		t.Fatal("unsupported writer was flushed")
	}
	probe := httptest.NewRecorder()
	m.DDoS(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})).ServeHTTP(probe, ownershipRequest())
	if probe.Code != http.StatusNoContent {
		t.Fatalf("unsupported flush leaked its slot: %d", probe.Code)
	}
}
