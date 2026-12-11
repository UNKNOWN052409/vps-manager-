package dashboard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/omega-vps/nexus/internal/deca"
)

// Handler tests use in-process HTTP recorders, never a provider or public listener.
type realityDecaEngine struct {
	deca.Engine
	kind  deca.EngineType
	nodes []*deca.NodeInfo
	err   error
}

func (e *realityDecaEngine) Type() deca.EngineType { return e.kind }
func (e *realityDecaEngine) ListNodes(context.Context) ([]*deca.NodeInfo, error) {
	return e.nodes, e.err
}

func realityDecaHandler() (*DecaHandler, *http.ServeMux) {
	exec := deca.NewExecutor(deca.NewSlotManager(), nil)
	h := NewDecaHandler(exec)
	mux := http.NewServeMux()
	h.RegisterDecaAPI(mux)
	return h, mux
}
func realityDecaRequest(t *testing.T, mux http.Handler, method, target, body string) (int, map[string]interface{}) {
	t.Helper()
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(method, target, strings.NewReader(body)))
	var response map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatalf("%s: invalid JSON: %s (%v)", target, w.Body.String(), err)
	}
	return w.Code, response
}
func realityStartCapture(t *testing.T, mux http.Handler) string {
	t.Helper()
	code, response := realityDecaRequest(t, mux, http.MethodPost, "/api/nexus/start", "")
	if code != http.StatusAccepted || response["status"] != "pending" || response["launched"] != false {
		t.Fatalf("start = %d, %v", code, response)
	}
	id, ok := response["session_id"].(string)
	if !ok || id == "" {
		t.Fatalf("missing session ID: %v", response)
	}
	return id
}
func realityCaptureBody(id string) string {
	return fmt.Sprintf(`{"session_id":%q,"domain_hint":"colab.research.google.com","cookies":{"colab.research.google.com":{"__session":{"value":"test-cookie","domain":"colab.research.google.com","path":"/"}}}}`, id)
}

func TestRealityDecaSessionStartIsPendingWithoutLaunch(t *testing.T) {
	h, mux := realityDecaHandler()
	id := realityStartCapture(t, mux)
	h.sessionMu.RLock()
	session := *h.sessions[id]
	h.sessionMu.RUnlock()
	if session.Status != CapturePending || session.CapturedAt != 0 || session.CreatedAt == 0 || session.Connected {
		t.Fatalf("start invented effect: %+v", session)
	}
	code, response := realityDecaRequest(t, mux, http.MethodGet, "/api/nexus/start", "")
	if code != http.StatusMethodNotAllowed || response["success"] != false {
		t.Fatalf("GET start = %d, %v", code, response)
	}
}

func TestRealityDecaCompletionRejectsMalformedOrUnknown(t *testing.T) {
	cases := []struct {
		name, body string
		code       int
	}{
		{"empty", "", 400}, {"truncated", "{", 400}, {"null", "null", 400},
		{"array", "[]", 400}, {"missing-id", "{}", 400},
		{"wrong-type", `{"session_id":42}`, 400},
		{"blank-id", `{"session_id":" "}`, 400},
		{"unknown-id", `{"session_id":"unknown"}`, 404},
		{"unknown-field", `{"session_id":"unknown","done":true}`, 400},
		{"trailing-object", `{"session_id":"unknown"} {}`, 400},
		{"trailing-junk", `{"session_id":"unknown"} junk`, 400},
		{"over-limit", `{"session_id":"` + strings.Repeat("x", 1024*1024) + `"}`, 400},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, mux := realityDecaHandler()
			code, response := realityDecaRequest(t, mux, http.MethodPost, "/api/nexus/done", tc.body)
			if code != tc.code || response["success"] != false || len(h.sessions) != 0 {
				t.Fatalf("completion accepted: %d, %v", code, response)
			}
		})
	}
}

func TestRealityDecaCompletionRequiresObservedCapture(t *testing.T) {
	h, mux := realityDecaHandler()
	id := realityStartCapture(t, mux)
	body := fmt.Sprintf(`{"session_id":%q}`, id)
	code, response := realityDecaRequest(t, mux, http.MethodPost, "/api/nexus/done", body)
	if code != http.StatusConflict || response["success"] != false || h.sessions[id].Status != CapturePending {
		t.Fatalf("pending completed: %d, %v", code, response)
	}
	code, response = realityDecaRequest(t, mux, http.MethodPost, "/api/nexus/capture", realityCaptureBody(id))
	if code != http.StatusOK || response["status"] != "captured" || response["cookie_count"] != float64(1) {
		t.Fatalf("capture = %d, %v", code, response)
	}
	for attempt := 0; attempt < 2; attempt++ {
		code, response = realityDecaRequest(t, mux, http.MethodPost, "/api/nexus/done", body)
		if code != http.StatusOK || response["status"] != "done" || response["completion_scope"] != "stored_cookie_capture" || response["launched"] != false || h.sessions[id].Connected {
			t.Fatalf("wrong completion effect: %d, %v", code, response)
		}
	}
}

func TestRealityDecaCaptureRejectsUnknownAndEmpty(t *testing.T) {
	h, mux := realityDecaHandler()
	code, response := realityDecaRequest(t, mux, http.MethodPost, "/api/nexus/capture", realityCaptureBody("unknown"))
	if code != http.StatusNotFound || response["success"] != false || len(h.sessions) != 0 {
		t.Fatalf("unknown capture accepted: %d, %v", code, response)
	}
	id := realityStartCapture(t, mux)
	for _, body := range []string{
		fmt.Sprintf(`{"session_id":%q,"cookies":{}}`, id),
		fmt.Sprintf(`{"session_id":%q,"cookies":{"site":{"cookie":{"value":""}}}}`, id),
		realityCaptureBody(id) + " {}",
	} {
		code, response = realityDecaRequest(t, mux, http.MethodPost, "/api/nexus/capture", body)
		if code != http.StatusBadRequest || response["success"] != false || h.sessions[id].Status != CapturePending || h.sessions[id].CapturedAt != 0 {
			t.Fatalf("invalid capture accepted: %d, %v", code, response)
		}
	}
}

func TestRealityDecaColabConnectIsExplicitlyUnavailable(t *testing.T) {
	h, mux := realityDecaHandler()
	h.Executor.RegisterEngine(deca.NewColabEngine())
	code, response := realityDecaRequest(t, mux, http.MethodPost, "/api/deca/connect", `{"engine":"colab","creds":{"colab_runtime_id":"nonexistent"}}`)
	if code != http.StatusServiceUnavailable || response["success"] != false || response["status"] != "unknown" || response["node"] != nil {
		t.Fatalf("unverified runtime accepted: %d, %v", code, response)
	}
	capability, ok := response["capability"].(map[string]interface{})
	if !ok || capability["engine"] != "colab" || capability["operation"] != "connect" {
		t.Fatalf("missing typed blocker: %v", response)
	}
	id := realityStartCapture(t, mux)
	realityDecaRequest(t, mux, http.MethodPost, "/api/nexus/capture", realityCaptureBody(id))
	code, response = realityDecaRequest(t, mux, http.MethodPost, "/api/nexus/connect", fmt.Sprintf(`{"session_id":%q}`, id))
	if code != http.StatusServiceUnavailable || response["success"] != false || h.sessions[id].Connected || h.sessions[id].NodeID != "" {
		t.Fatalf("capture became compute connection: %d, %v", code, response)
	}
}

func TestRealityDecaColabCookieDetectionUsesActualValue(t *testing.T) {
	for _, domain := range []string{"colab.research.google.com", ".colab.research.google.com"} {
		engine, creds := detectEngineFromSession(&CapturedSession{Cookies: map[string]map[string]CookieEntry{domain: {"__session": {Value: "actual-test-cookie"}}}})
		if engine != "colab" || creds.ColabCookie != "actual-test-cookie" {
			t.Fatalf("cookie fabricated: %s, %+v", engine, creds)
		}
	}
	engine, creds := detectEngineFromSession(&CapturedSession{Cookies: map[string]map[string]CookieEntry{"colab.research.google.com": {"other": {Value: "x"}}}})
	if engine != "" || creds.ColabCookie != "" {
		t.Fatalf("missing credential invented: %s, %+v", engine, creds)
	}
}

func TestRealityDecaPartialEnumerationIsVisibleEverywhere(t *testing.T) {
	h, mux := realityDecaHandler()
	h.Executor.RegisterEngine(&realityDecaEngine{kind: deca.EngineSSH, nodes: []*deca.NodeInfo{{ID: "good", Engine: deca.EngineSSH, Status: deca.StatusConnected, GPUs: 2, BWGB: 7}}})
	h.Executor.RegisterEngine(&realityDecaEngine{kind: deca.EngineColab, nodes: []*deca.NodeInfo{{ID: "stale", Engine: deca.EngineColab, Status: deca.StatusConnected, GPUs: 99}}, err: errors.New("provider enumeration failed")})
	for _, target := range []string{"/api/deca/status", "/api/deca/nodes", "/api/deca/nodes?engine=ssh", "/deca"} {
		code, response := realityDecaRequest(t, mux, http.MethodGet, target, "")
		if code != http.StatusOK || response["status"] != "partial" || response["enumeration_complete"] != false || response["registered_engines"] != float64(2) || response["observed_engines"] != float64(1) || response["unknown_engines"] != float64(1) {
			t.Fatalf("%s hid partial coverage: %d, %v", target, code, response)
		}
		failures, ok := response["engine_errors"].([]interface{})
		if !ok || len(failures) != 1 {
			t.Fatalf("missing engine errors: %v", response)
		}
		if target == "/api/deca/status" && (response["connected"] != float64(1) || response["connected_engines"] != float64(1) || response["total_gpu"] != float64(2) || response["total_bw_gb"] != float64(7) || response["unknown_nodes"] != float64(1) || response["totals_complete"] != false) {
			t.Fatalf("stale inventory counted: %v", response)
		}
		if strings.Contains(target, "?engine=ssh") && len(response["nodes"].([]interface{})) != 1 {
			t.Fatalf("filter failed: %v", response)
		}
	}
}

func TestRealityDecaCoverageDistinguishesNoEnginesFromEmptyRegistry(t *testing.T) {
	h, mux := realityDecaHandler()
	_, response := realityDecaRequest(t, mux, http.MethodGet, "/api/deca/status", "")
	if response["status"] != "unknown" || response["totals_complete"] != false || response["engines"] != float64(0) || response["catalog_engines"] != float64(len(deca.AllEngines)) {
		t.Fatalf("empty system reported healthy: %v", response)
	}
	h.Executor.RegisterEngine(&realityDecaEngine{kind: deca.EngineSSH})
	_, response = realityDecaRequest(t, mux, http.MethodGet, "/api/deca/status", "")
	if response["status"] != "ok" || response["connected_engines"] != float64(0) || response["engines"] != float64(1) || response["observed_engines"] != float64(1) {
		t.Fatalf("catalog counted as connected: %v", response)
	}
}

func TestRealityDecaUnknownNodesPreventCompleteTotals(t *testing.T) {
	h, mux := realityDecaHandler()
	h.Executor.RegisterEngine(&realityDecaEngine{kind: deca.EngineSSH, nodes: []*deca.NodeInfo{{ID: "unknown", Engine: deca.EngineSSH, Status: deca.StatusUnknown, GPUs: 99}}})
	_, response := realityDecaRequest(t, mux, http.MethodGet, "/api/deca/status", "")
	if response["status"] != "partial" || response["total_gpu"] != float64(0) || response["unknown_nodes"] != float64(1) || response["totals_complete"] != false {
		t.Fatalf("unknown resources counted: %v", response)
	}
}

func TestRealityDecaConcurrentCaptureLifecycle(t *testing.T) {
	_, mux := realityDecaHandler()
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			id := realityStartCapture(t, mux)
			realityDecaRequest(t, mux, http.MethodPost, "/api/nexus/capture", realityCaptureBody(id))
			realityDecaRequest(t, mux, http.MethodPost, "/api/nexus/done", fmt.Sprintf(`{"session_id":%q}`, id))
			realityDecaRequest(t, mux, http.MethodGet, "/api/nexus/status?session_id="+id, "")
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/nexus/sessions", nil))
			if w.Code != http.StatusOK {
				t.Errorf("sessions status = %d", w.Code)
			}
		}()
	}
	wg.Wait()
}
