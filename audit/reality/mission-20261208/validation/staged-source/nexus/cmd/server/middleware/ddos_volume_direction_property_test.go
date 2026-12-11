package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/omega-vps/nexus/internal/ddos"
)

func TestDDoSEnrollmentToSmallerCommandsDoesNotBlacklistClient(t *testing.T) {
	cfg := ddos.DefaultConfig()
	cfg.MaxRequestRate = 10000
	cfg.RateLimitRate = 10000
	cfg.RateLimitBurst = 10000
	d := ddos.NewMiddlewareState(cfg)
	d.Start()
	defer d.Stop()
	m := newTestMiddleware()
	m.SetDDoS(d)
	called := 0
	handler := m.DDoS(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called++
		w.WriteHeader(http.StatusOK)
	}))
	for i, size := range []int{256, 256, 256, 173, 173, 129, 0} {
		r := httptest.NewRequest(http.MethodPost, "/api/test", strings.NewReader(strings.Repeat("x", size)))
		r.RemoteAddr = "192.0.2.9:4567"
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("request %d size=%d blocked after smaller body: status=%d ddos=%q", i, size, w.Code, w.Header().Get("X-DDoS-Status"))
		}
	}
	if called != 7 {
		t.Fatalf("handler called %d times, want 7", called)
	}
}
