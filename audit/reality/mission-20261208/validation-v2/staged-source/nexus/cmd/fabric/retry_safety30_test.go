package main

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestRetrySafety30UnsafeRequestsAreNotReplayed(t *testing.T) {
	for _, tc := range []struct {
		method string
		path   string
		status int
	}{
		{http.MethodPost, "/api/intents", http.StatusInternalServerError},
		{http.MethodPost, "/api/intents", http.StatusBadGateway},
		{http.MethodPost, "/api/intents", http.StatusServiceUnavailable},
		{http.MethodPost, "/api/intents", http.StatusGatewayTimeout},
		{http.MethodPost, "/api/intents", http.StatusTooManyRequests},
		{http.MethodPost, "/api/blueprints/bp-test/execute", http.StatusTooManyRequests},
		{http.MethodPost, "/api/fleet/upgrade", http.StatusTooManyRequests},
		{http.MethodPost, "/api/bandwidth/proxy/start", http.StatusTooManyRequests},
		{http.MethodPost, "/api/bandwidth/proxy/stop", http.StatusTooManyRequests},
		{http.MethodDelete, "/api/blueprints/bp-test", http.StatusTooManyRequests},
		{http.MethodPut, "/api/intents/int-test", http.StatusTooManyRequests},
		{http.MethodPatch, "/api/intents/int-test", http.StatusTooManyRequests},
		{http.MethodOptions, "/api/intents", http.StatusTooManyRequests},
		{http.MethodTrace, "/api/intents", http.StatusTooManyRequests},
	} {
		t.Run(fmt.Sprintf("%s%s/%d", tc.method, tc.path, tc.status), func(t *testing.T) {
			var executions atomic.Int32
			const token = "retry30-secret-bearer-token"
			const password = "retry30-secret-password"
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != tc.method || r.URL.Path != tc.path {
					t.Errorf("request = %s %s, want %s %s", r.Method, r.URL.Path, tc.method, tc.path)
				}
				if r.Header.Get("Authorization") != "Bearer "+token || r.Header.Get("Content-Type") != "application/json" {
					t.Error("request authentication or JSON content type changed")
				}
				data, err := io.ReadAll(r.Body)
				if err != nil || string(data) != `{"command":"create-once"}` {
					t.Errorf("request body = %q, err = %v", data, err)
				}
				// The remote side effect happens BEFORE the error response. A replay
				// would create another workload and falsely appear to succeed.
				if executions.Add(1) > 1 {
					w.WriteHeader(http.StatusCreated)
					fmt.Fprint(w, `{"id":"duplicate-workload"}`)
					return
				}
				w.Header().Set("Retry-After", "0")
				w.WriteHeader(tc.status)
				fmt.Fprintf(w, "remote-execution-recorded Bearer %s password=%s %s", token, password, strings.Repeat("x", 700))
			}))
			defer srv.Close()

			cfg := Config{CoreAddr: strings.TrimPrefix(srv.URL, "http://"), Token: token}
			resp, err := doRequest(cfg, tc.method, tc.path, map[string]string{"command": "create-once"})
			if resp != nil {
				closeRespBody(resp)
				t.Error("unsafe operation returned a response after an error status")
			}
			if got := executions.Load(); got != 1 {
				t.Errorf("remote executions = %d, want exactly 1", got)
			}
			if err == nil {
				t.Fatal("unsafe operation hid the original error")
			}
			message := err.Error()
			for _, want := range []string{fmt.Sprintf("API error %d", tc.status), "remote-execution-recorded", "not retried", "remote completion uncertain"} {
				if !strings.Contains(message, want) {
					t.Errorf("error %q missing %q", message, want)
				}
			}
			if strings.Contains(message, token) || strings.Contains(message, password) || len(message) > 650 {
				t.Error("error snippet lost credential redaction or length bound")
			}
		})
	}
}

func TestRetrySafety30SafeReadsRetryOnce(t *testing.T) {
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		for _, status := range []int{http.StatusTooManyRequests, http.StatusServiceUnavailable} {
			for _, recover := range []bool{true, false} {
				t.Run(fmt.Sprintf("%s/%d/recover=%t", method, status, recover), func(t *testing.T) {
					var attempts atomic.Int32
					const token = "retry30-read-token"
					srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						if r.Method != method || r.URL.Path != "/api/intents/int-test" || r.Header.Get("Authorization") != "Bearer "+token {
							t.Error("retry changed the read request or authentication")
						}
						attempt := attempts.Add(1)
						w.Header().Set("Retry-After", "0")
						if recover && attempt == 2 {
							fmt.Fprint(w, `{"status":"completed"}`)
							return
						}
						w.WriteHeader(status)
						fmt.Fprint(w, "read-still-unavailable")
					}))
					defer srv.Close()
					cfg := Config{CoreAddr: strings.TrimPrefix(srv.URL, "http://"), Token: token}
					resp, err := doRequest(cfg, method, "/api/intents/int-test", nil)
					if got := attempts.Load(); got != 2 {
						t.Errorf("attempts = %d, want exactly 2", got)
					}
					if recover {
						if err != nil || resp == nil {
							t.Fatalf("safe retry failed: response=%v, err=%v", resp, err)
						}
						defer closeRespBody(resp)
						if resp.StatusCode != http.StatusOK {
							t.Errorf("status = %d, want 200", resp.StatusCode)
						}
					} else {
						if resp != nil {
							closeRespBody(resp)
						}
						if resp != nil || err == nil || !strings.Contains(err.Error(), fmt.Sprintf("API error %d", status)) {
							t.Fatalf("exhausted read: response=%v, err=%v", resp, err)
						}
						if status == http.StatusTooManyRequests && !strings.Contains(err.Error(), "retry exhausted") {
							t.Errorf("rate-limit exhaustion message changed: %v", err)
						}
					}
				})
			}
		}
	}
}

func TestRetrySafety30RetryDepthIsBounded(t *testing.T) {
	for _, tc := range []struct {
		depth int
		want  int32
	}{{-3, 2}, {0, 2}, {1, 1}, {10, 1}} {
		t.Run(fmt.Sprintf("depth=%d", tc.depth), func(t *testing.T) {
			var attempts atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				attempts.Add(1)
				w.Header().Set("Retry-After", "0")
				w.WriteHeader(http.StatusTooManyRequests)
				fmt.Fprint(w, "still-limited")
			}))
			defer srv.Close()
			cfg := Config{CoreAddr: strings.TrimPrefix(srv.URL, "http://")}
			resp, err := doRequestWithRetry(cfg, http.MethodGet, "/api/nodes", nil, tc.depth)
			if resp != nil {
				closeRespBody(resp)
			}
			if resp != nil || err == nil {
				t.Errorf("rate limit must remain an error: response=%v, err=%v", resp, err)
			}
			if got := attempts.Load(); got != tc.want {
				t.Errorf("attempts = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestRetrySafety30OrdinaryClientErrorsAreNotRetried(t *testing.T) {
	for _, status := range []int{http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			var attempts atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				attempts.Add(1)
				w.WriteHeader(status)
				fmt.Fprint(w, "original-client-error")
			}))
			defer srv.Close()
			resp, err := doRequest(Config{CoreAddr: strings.TrimPrefix(srv.URL, "http://")}, http.MethodGet, "/api/nodes", nil)
			if resp != nil {
				closeRespBody(resp)
			}
			if attempts.Load() != 1 || resp != nil || err == nil || err.Error() != fmt.Sprintf("API error %d: original-client-error", status) {
				t.Errorf("attempts=%d, response=%v, err=%v", attempts.Load(), resp, err)
			}
		})
	}
}

func TestRetrySafety30TransportFailureIsUncertain(t *testing.T) {
	var executions atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		executions.Add(1)
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		conn.Close()
	}))
	defer srv.Close()
	resp, err := doRequest(Config{CoreAddr: strings.TrimPrefix(srv.URL, "http://")}, http.MethodPost, "/api/intents", map[string]string{"command": "create-once"})
	if resp != nil {
		closeRespBody(resp)
	}
	if executions.Load() != 1 || resp != nil || err == nil || !strings.Contains(err.Error(), "remote completion uncertain") || !strings.Contains(err.Error(), "EOF") {
		t.Errorf("executions=%d, response=%v, err=%v", executions.Load(), resp, err)
	}
}

func TestRetrySafety30TLSVerificationIsPreserved(t *testing.T) {
	t.Setenv("FABRIC_TLS_INSECURE", "")
	t.Setenv("OMEGAVPS_TLS_INSECURE", "")
	var attempts atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	resp, err := doRequest(Config{CoreAddr: strings.TrimPrefix(srv.URL, "https://"), UseTLS: true}, http.MethodGet, "/api/nodes", nil)
	if resp != nil {
		closeRespBody(resp)
	}
	if resp != nil || err == nil || attempts.Load() != 0 {
		t.Errorf("untrusted TLS server accepted: attempts=%d, response=%v, err=%v", attempts.Load(), resp, err)
	}
}

func TestRetrySafety30ParseRetryAfter(t *testing.T) {
	for _, tc := range []struct {
		value string
		want  time.Duration
	}{
		{"", 500 * time.Millisecond},
		{"0", 0},
		{"2", 2 * time.Second},
		{"30", 30 * time.Second},
		{"31", 30 * time.Second},
		{"9223372036854775807", 30 * time.Second},
		{"18446744073709551616", 500 * time.Millisecond},
		{"-1", 500 * time.Millisecond},
		{"-9223372036854775808", 500 * time.Millisecond},
		{"+2", 500 * time.Millisecond},
		{"1.5", 500 * time.Millisecond},
		{"invalid", 500 * time.Millisecond},
		{" 2 ", 2 * time.Second},
		{"Wed, 21 Oct 2015 07:28:00 GMT", 0},
		{time.Now().Add(24 * time.Hour).UTC().Format(http.TimeFormat), 30 * time.Second},
	} {
		t.Run(tc.value, func(t *testing.T) {
			got := parseRetryAfter(tc.value)
			if got != tc.want || got < 0 || got > 30*time.Second {
				t.Errorf("parseRetryAfter(%q) = %v, want %v within [0, 30s]", tc.value, got, tc.want)
			}
		})
	}
}
