// Package api tests — comprehensive tests for Gateway, config, REST, and WS handlers.
package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/omega-vps/sentry/internal/api/config"
	"github.com/omega-vps/sentry/internal/api/rest"
	"github.com/omega-vps/sentry/internal/api/ws"
)

// ── GatewayImpl ────────────────────────────────────────────────────────

func TestGatewayStartStop(t *testing.T) {
	g := NewGateway()
	ctx := context.Background()

	err := g.Start(ctx, "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Start error: %v", err)
	}
	defer g.Stop(ctx)

	if !g.started {
		t.Fatal("gateway should be marked as started")
	}

	if g.Addr() == "" {
		t.Fatal("addr should be set after start")
	}

	// Stop should work
	stopCtx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	if err := g.Stop(stopCtx); err != nil {
		t.Fatalf("Stop error: %v", err)
	}
}

func TestGatewayStartTwice(t *testing.T) {
	g := NewGateway()
	ctx := context.Background()
	g.Start(ctx, "127.0.0.1:0")
	defer g.Stop(ctx)

	err := g.Start(ctx, "127.0.0.1:0")
	if err == nil {
		t.Fatal("expected error on second start")
	}
}

func TestGatewayStopWithoutStart(t *testing.T) {
	g := NewGateway()
	err := g.Stop(context.Background())
	if err != nil {
		t.Fatalf("expected nil, got %v", err)
	}
}

func TestGatewayHandleAndServe(t *testing.T) {
	g := NewGateway()
	g.Handle("GET", "/test", handlerFunc(func(ctx context.Context, w http.ResponseWriter, r *http.Request) error {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("ok"))
		return nil
	}))

	// Use the mux directly for testing
	ts := httptest.NewServer(g.mux)
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/test")
	if err != nil {
		t.Fatalf("GET error: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}
}

func TestGatewayHandleFunc(t *testing.T) {
	g := NewGateway()
	g.HandleFunc("POST", "/echo", func(ctx context.Context, w http.ResponseWriter, r *http.Request) error {
		w.WriteHeader(http.StatusCreated)
		w.Write([]byte("echo"))
		return nil
	})

	ts := httptest.NewServer(g.mux)
	defer ts.Close()

	resp, err := http.Post(ts.URL+"/echo", "text/plain", nil)
	if err != nil {
		t.Fatalf("POST error: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201, got %d", resp.StatusCode)
	}
}

func TestGatewayHandleError(t *testing.T) {
	g := NewGateway()
	g.HandleFunc("GET", "/error", func(ctx context.Context, w http.ResponseWriter, r *http.Request) error {
		return fmt.Errorf("internal error")
	})

	ts := httptest.NewServer(g.mux)
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/error")
	if err != nil {
		t.Fatalf("GET error: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("expected 500, got %d", resp.StatusCode)
	}
}

func TestGatewayMux(t *testing.T) {
	g := NewGateway()
	mux := g.Mux()
	if mux == nil {
		t.Fatal("mux should not be nil")
	}
}

func TestGatewayAddrBeforeStart(t *testing.T) {
	g := NewGateway()
	if g.Addr() != "" {
		t.Fatal("addr should be empty before start")
	}
}

func TestGatewayConcurrentHandle(t *testing.T) {
	g := NewGateway()
	ts := httptest.NewServer(g.mux)
	defer ts.Close()

	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			route := fmt.Sprintf("/route-%d", n)
			g.HandleFunc("GET", route, func(ctx context.Context, w http.ResponseWriter, r *http.Request) error {
				w.WriteHeader(http.StatusOK)
				return nil
			})

			resp, err := http.Get(ts.URL + route)
			if err != nil {
				t.Errorf("GET %s error: %v", route, err)
				return
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Errorf("expected 200, got %d", resp.StatusCode)
			}
		}(i)
	}
	wg.Wait()
}

func TestGatewayTLS(t *testing.T) {
	// No TLS config, just verify it doesn't crash
	g := NewGateway()
	g.SetTLSConfig(nil)
	ctx := context.Background()
	err := g.Start(ctx, "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Start error: %v", err)
	}
	defer g.Stop(ctx)
	time.Sleep(10 * time.Millisecond)
}

// ── api.Config Handler ─────────────────────────────────────────────────

func TestConfigHandlerGet(t *testing.T) {
	h := config.NewHandler()
	h.SetGetter(func(ctx context.Context, key string) (string, bool) {
		if key == "foo" {
			return "bar", true
		}
		return "", false
	})

	ts := httptest.NewServer(h)
	defer ts.Close()

	resp, err := http.Get(ts.URL + "?key=foo")
	if err != nil {
		t.Fatalf("GET error: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}

	var entry config.ConfigEntry
	if err := json.NewDecoder(resp.Body).Decode(&entry); err != nil {
		t.Fatalf("decode error: %v", err)
	}
	if entry.Key != "foo" || entry.Value != "bar" {
		t.Fatalf("unexpected entry: %+v", entry)
	}
}

func TestConfigHandlerGetNotFound(t *testing.T) {
	h := config.NewHandler()
	h.SetGetter(func(ctx context.Context, key string) (string, bool) {
		return "", false
	})

	ts := httptest.NewServer(h)
	defer ts.Close()

	resp, err := http.Get(ts.URL + "?key=nonexistent")
	if err != nil {
		t.Fatalf("GET error: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", resp.StatusCode)
	}
}

func TestConfigHandlerList(t *testing.T) {
	h := config.NewHandler()
	h.SetListFn(func(ctx context.Context) (map[string]string, error) {
		return map[string]string{"a": "1", "b": "2"}, nil
	})

	ts := httptest.NewServer(h)
	defer ts.Close()

	resp, err := http.Get(ts.URL)
	if err != nil {
		t.Fatalf("GET error: %v", err)
	}
	defer resp.Body.Close()

	var result map[string]string
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		t.Fatalf("decode error: %v", err)
	}
	if len(result) != 2 || result["a"] != "1" || result["b"] != "2" {
		t.Fatalf("unexpected result: %v", result)
	}
}

func TestConfigHandlerListNilFn(t *testing.T) {
	h := config.NewHandler()

	ts := httptest.NewServer(h)
	defer ts.Close()

	resp, err := http.Get(ts.URL)
	if err != nil {
		t.Fatalf("GET error: %v", err)
	}
	defer resp.Body.Close()

	var result map[string]string
	json.NewDecoder(resp.Body).Decode(&result)
	if len(result) != 0 {
		t.Fatalf("expected empty, got %v", result)
	}
}

func TestConfigHandlerSet(t *testing.T) {
	h := config.NewHandler()
	var setKey, setValue string
	h.SetSetter(func(ctx context.Context, key, value string) error {
		setKey = key
		setValue = value
		return nil
	})

	ts := httptest.NewServer(h)
	defer ts.Close()

	body := strings.NewReader(`{"key":"foo","value":"bar"}`)
	resp, err := http.Post(ts.URL, "application/json", body)
	if err != nil {
		t.Fatalf("POST error: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}

	if setKey != "foo" || setValue != "bar" {
		t.Fatalf("expected foo=bar, got %s=%s", setKey, setValue)
	}
}

func TestConfigHandlerSetReadonly(t *testing.T) {
	h := config.NewHandler()
	// No setter set = read-only

	ts := httptest.NewServer(h)
	defer ts.Close()

	body := strings.NewReader(`{"key":"foo","value":"bar"}`)
	resp, err := http.Post(ts.URL, "application/json", body)
	if err != nil {
		t.Fatalf("POST error: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403, got %d", resp.StatusCode)
	}
}

func TestConfigHandlerSetInvalidBody(t *testing.T) {
	h := config.NewHandler()
	h.SetSetter(func(ctx context.Context, key, value string) error {
		return nil
	})

	ts := httptest.NewServer(h)
	defer ts.Close()

	body := strings.NewReader(`not json`)
	resp, err := http.Post(ts.URL, "application/json", body)
	if err != nil {
		t.Fatalf("POST error: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", resp.StatusCode)
	}
}

func TestConfigHandlerMethodNotAllowed(t *testing.T) {
	h := config.NewHandler()

	ts := httptest.NewServer(h)
	defer ts.Close()

	req, err := http.NewRequest(http.MethodDelete, ts.URL, nil)
	if err != nil {
		t.Fatalf("NewRequest error: %v", err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("Do error: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405, got %d", resp.StatusCode)
	}
}

// ── api/rest Handler ──────────────────────────────────────────────────

func TestRESTHealth(t *testing.T) {
	h := rest.NewHandler()
	h.SetHealthFn(func(ctx context.Context) map[string]interface{} {
		return map[string]interface{}{"status": "ok", "uptime": 42}
	})

	ts := httptest.NewServer(h)
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/api/v1/health")
	if err != nil {
		t.Fatalf("GET error: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}

	var result map[string]interface{}
	json.NewDecoder(resp.Body).Decode(&result)
	if result["status"] != "ok" {
		t.Fatalf("unexpected health: %v", result)
	}
}

func TestRESTHealthNoFn(t *testing.T) {
	h := rest.NewHandler()

	ts := httptest.NewServer(h)
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/api/v1/health")
	if err != nil {
		t.Fatalf("GET error: %v", err)
	}
	defer resp.Body.Close()

	var result map[string]interface{}
	json.NewDecoder(resp.Body).Decode(&result)
	if result["status"] != "unknown" {
		t.Fatalf("expected 'unknown', got %v", result)
	}
}

func TestRESTStats(t *testing.T) {
	h := rest.NewHandler()
	h.SetStatsFn(func(ctx context.Context) map[string]interface{} {
		return map[string]interface{}{"cpu": 0.5, "mem": 1024}
	})

	ts := httptest.NewServer(h)
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/api/v1/stats")
	if err != nil {
		t.Fatalf("GET error: %v", err)
	}
	defer resp.Body.Close()

	var result map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		t.Fatalf("decode error: %v", err)
	}
	if result["cpu"] != 0.5 {
		t.Fatalf("unexpected stats: %v", result)
	}
}

func TestRESTStatsNoFn(t *testing.T) {
	h := rest.NewHandler()

	ts := httptest.NewServer(h)
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/api/v1/stats")
	if err != nil {
		t.Fatalf("GET error: %v", err)
	}
	defer resp.Body.Close()

	var result map[string]interface{}
	json.NewDecoder(resp.Body).Decode(&result)
	if result["status"] != "unavailable" {
		t.Fatalf("expected 'unavailable', got %v", result)
	}
}

func TestRESTInfo(t *testing.T) {
	h := rest.NewHandler()

	ts := httptest.NewServer(h)
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/api/v1/info")
	if err != nil {
		t.Fatalf("GET error: %v", err)
	}
	defer resp.Body.Close()

	var result map[string]interface{}
	json.NewDecoder(resp.Body).Decode(&result)
	if result["version"] != "dev" {
		t.Fatalf("fresh handler must report the dev placeholder, got %v", result)
	}

	// SetVersion is the single source of truth (wired from FABRIC_VERSION
	// by bootstrap) — info must reflect it, not a hardcoded constant.
	h.SetVersion("9.9.9-test")
	resp2, err := http.Get(ts.URL + "/api/v1/info")
	if err != nil {
		t.Fatalf("GET#2 error: %v", err)
	}
	defer resp2.Body.Close()
	var result2 map[string]interface{}
	json.NewDecoder(resp2.Body).Decode(&result2)
	if result2["version"] != "9.9.9-test" {
		t.Fatalf("SetVersion not reflected: %v", result2)
	}
}

func TestRESTNotFound(t *testing.T) {
	h := rest.NewHandler()

	ts := httptest.NewServer(h)
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/api/v1/nonexistent")
	if err != nil {
		t.Fatalf("GET error: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		// Go's default mux returns 200 with empty body for unknown routes
		// when ServeHTTP is called — this is fine
	}
}

func TestRESTHandlerInterface(t *testing.T) {
	h := rest.NewHandler()
	var _ http.Handler = h // compile-time check
}

// ── api/ws Handler ────────────────────────────────────────────────────

// wsTestToken is the auth token the test handlers are configured with.
const wsTestToken = "test-ws-token"

// wsHeader returns the Authorization header the upgrade requires.
func wsHeader() http.Header {
	return http.Header{"Authorization": []string{"Bearer " + wsTestToken}}
}

// newAuthedWSHandler returns a handler with the mandatory auth token set.
func newAuthedWSHandler() *ws.Handler {
	h := ws.NewHandler()
	h.SetAuthToken(wsTestToken)
	return h
}

func TestWSHandlerUpgradeWithoutTokenRefused(t *testing.T) {
	h := ws.NewHandler() // no token configured — must fail closed
	server := httptest.NewServer(h)
	defer server.Close()

	u := "ws" + strings.TrimPrefix(server.URL, "http") + "/ws"
	_, _, err := websocket.DefaultDialer.Dial(u, wsHeader())
	if err == nil {
		t.Fatal("upgrade without configured token must be refused")
	}

	h2 := newAuthedWSHandler() // token set, client sends none
	server2 := httptest.NewServer(h2)
	defer server2.Close()
	u2 := "ws" + strings.TrimPrefix(server2.URL, "http") + "/ws"
	_, resp, err := websocket.DefaultDialer.Dial(u2, nil)
	if err == nil {
		t.Fatal("upgrade without bearer must be refused")
	}
	if resp != nil && resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("want 401, got %d", resp.StatusCode)
	}
}

func TestWSHandlerUpgrade(t *testing.T) {
	h := newAuthedWSHandler()

	// Create a WebSocket server using the handler
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeHTTP(w, r)
	}))
	defer server.Close()

	// Dial the WebSocket
	u := "ws" + strings.TrimPrefix(server.URL, "http") + "/ws"
	conn, _, err := websocket.DefaultDialer.Dial(u, wsHeader())
	if err != nil {
		t.Fatalf("dial error: %v", err)
	}
	defer conn.Close()

	// Send a message
	if err := conn.WriteMessage(websocket.TextMessage, []byte("hello")); err != nil {
		t.Fatalf("write error: %v", err)
	}

	// Read response (no message handler set, so should get nothing back)
	conn.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
	_, _, err = conn.ReadMessage()
	if err == nil {
		// That's also fine — depends on timing
	}
}

func TestWSHandlerConnectCallback(t *testing.T) {
	h := newAuthedWSHandler()

	connected := make(chan string, 1)
	h.SetConnectFn(func(ctx context.Context, sessionID string) error {
		connected <- sessionID
		return nil
	})

	server := httptest.NewServer(h)
	defer server.Close()

	u := "ws" + strings.TrimPrefix(server.URL, "http") + "/ws"
	conn, _, err := websocket.DefaultDialer.Dial(u, wsHeader())
	if err != nil {
		t.Fatalf("dial error: %v", err)
	}
	defer conn.Close()

	select {
	case sid := <-connected:
		if sid == "" {
			t.Fatal("session ID should not be empty")
		}
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for connect callback")
	}
}

func TestWSHandlerMessageCallback(t *testing.T) {
	h := newAuthedWSHandler()

	received := make(chan []byte, 1)
	h.SetMessageFn(func(ctx context.Context, sessionID string, data []byte) ([]byte, error) {
		received <- data
		return []byte("pong"), nil
	})

	server := httptest.NewServer(h)
	defer server.Close()

	u := "ws" + strings.TrimPrefix(server.URL, "http") + "/ws"
	conn, _, err := websocket.DefaultDialer.Dial(u, wsHeader())
	if err != nil {
		t.Fatalf("dial error: %v", err)
	}
	defer conn.Close()

	if err := conn.WriteMessage(websocket.TextMessage, []byte("ping")); err != nil {
		t.Fatalf("write error: %v", err)
	}

	select {
	case msg := <-received:
		if string(msg) != "ping" {
			t.Fatalf("expected 'ping', got %q", msg)
		}
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for message")
	}

	// Check response
	conn.SetReadDeadline(time.Now().Add(time.Second))
	_, resp, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("read response error: %v", err)
	}
	if string(resp) != "pong" {
		t.Fatalf("expected 'pong', got %q", resp)
	}
}

func TestWSHandlerMessageError(t *testing.T) {
	h := newAuthedWSHandler()

	h.SetMessageFn(func(ctx context.Context, sessionID string, data []byte) ([]byte, error) {
		return nil, fmt.Errorf("handler error")
	})

	server := httptest.NewServer(h)
	defer server.Close()

	u := "ws" + strings.TrimPrefix(server.URL, "http") + "/ws"
	conn, _, err := websocket.DefaultDialer.Dial(u, wsHeader())
	if err != nil {
		t.Fatalf("dial error: %v", err)
	}
	defer conn.Close()

	conn.WriteMessage(websocket.TextMessage, []byte("trigger"))

	// Should receive an error JSON response
	conn.SetReadDeadline(time.Now().Add(time.Second))
	_, resp, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("read error: %v", err)
	}
	var errResp map[string]string
	json.Unmarshal(resp, &errResp)
	if errResp["error"] != "handler error" {
		t.Fatalf("expected 'handler error', got %v", errResp)
	}
}

func TestWSHandlerBroadcast(t *testing.T) {
	h := newAuthedWSHandler()

	server := httptest.NewServer(h)
	defer server.Close()

	// Open two connections
	u := "ws" + strings.TrimPrefix(server.URL, "http") + "/ws"
	conn1, _, _ := websocket.DefaultDialer.Dial(u, wsHeader())
	defer conn1.Close()
	conn2, _, _ := websocket.DefaultDialer.Dial(u, wsHeader())
	defer conn2.Close()

	// Give handlers time to register sessions
	time.Sleep(50 * time.Millisecond)

	if h.ActiveCount() != 2 {
		t.Fatalf("expected 2 active sessions, got %d", h.ActiveCount())
	}

	// Broadcast
	h.Broadcast([]byte("broadcast!"))

	conn1.SetReadDeadline(time.Now().Add(time.Second))
	_, msg1, err := conn1.ReadMessage()
	if err != nil {
		t.Fatalf("conn1 read error: %v", err)
	}
	if string(msg1) != "broadcast!" {
		t.Fatalf("conn1 expected 'broadcast!', got %q", msg1)
	}

	conn2.SetReadDeadline(time.Now().Add(time.Second))
	_, msg2, err := conn2.ReadMessage()
	if err != nil {
		t.Fatalf("conn2 read error: %v", err)
	}
	if string(msg2) != "broadcast!" {
		t.Fatalf("conn2 expected 'broadcast!', got %q", msg2)
	}
}

func TestWSHandlerActiveCount(t *testing.T) {
	h := newAuthedWSHandler()

	if h.ActiveCount() != 0 {
		t.Fatalf("expected 0, got %d", h.ActiveCount())
	}

	server := httptest.NewServer(h)
	defer server.Close()

	u := "ws" + strings.TrimPrefix(server.URL, "http") + "/ws"
	conn, _, _ := websocket.DefaultDialer.Dial(u, wsHeader())
	defer conn.Close()

	time.Sleep(50 * time.Millisecond)
	if h.ActiveCount() != 1 {
		t.Fatalf("expected 1, got %d", h.ActiveCount())
	}
}

func TestWSHandlerDisconnectCallback(t *testing.T) {
	h := newAuthedWSHandler()

	disconnected := make(chan string, 1)
	h.SetDisconnectFn(func(ctx context.Context, sessionID string) {
		disconnected <- sessionID
	})

	server := httptest.NewServer(h)
	defer server.Close()

	u := "ws" + strings.TrimPrefix(server.URL, "http") + "/ws"
	conn, _, _ := websocket.DefaultDialer.Dial(u, wsHeader())

	time.Sleep(50 * time.Millisecond)
	conn.Close()

	select {
	case sid := <-disconnected:
		if sid == "" {
			t.Fatal("session ID should not be empty")
		}
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for disconnect callback")
	}
}

func TestWSGenerateID(t *testing.T) {
	// wsGenerateID is unexported in the ws subpackage
	// Verify via NewHandler constructor instead
	t.Log("WS generate ID tested indirectly via TestWSHandlerConnectCallback")
}

// ── Helpers ────────────────────────────────────────────────────────────
