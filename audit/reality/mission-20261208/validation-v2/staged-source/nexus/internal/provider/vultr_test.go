package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func setupVultrTestServer(t *testing.T, handler http.HandlerFunc) (*vultrImpl, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(handler)
	vu := &vultrImpl{token: "test-token", baseURL: srv.URL}
	return vu, srv
}

func TestVultrName(t *testing.T) {
	vu := &vultrImpl{token: "test"}
	if got := vu.Name(); got != "vultr" {
		t.Errorf("Name() = %q, want %q", got, "vultr")
	}
}

func TestVultrReviveByName(t *testing.T) {
	vu, srv := setupVultrTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/instances":
			json.NewEncoder(w).Encode(vultrListResp{
				Instances: []vultrInstance{
					{ID: "abc123", Label: "test-node"},
				},
			})
		case "/instances/abc123/reboot":
			if r.Method != "POST" {
				t.Errorf("expected POST, got %s", r.Method)
			}
			w.WriteHeader(http.StatusOK)
		default:
			t.Errorf("unexpected: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	err := vu.Revive(context.Background(), "test-node")
	if err != nil {
		t.Fatalf("Revive failed: %v", err)
	}
}

func TestVultrReviveNotFound(t *testing.T) {
	vu, srv := setupVultrTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(vultrListResp{Instances: []vultrInstance{}})
	}))
	defer srv.Close()

	err := vu.Revive(context.Background(), "nonexistent")
	if err == nil {
		t.Fatal("expected error for nonexistent node")
	}
}

func TestVultrCreate(t *testing.T) {
	vu, srv := setupVultrTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/instances" || r.Method != "POST" {
			t.Errorf("expected POST /instances, got %s %s", r.Method, r.URL.Path)
		}
		var body map[string]interface{}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("decode body: %v", err)
		}
		if body["label"] != "new-instance" {
			t.Errorf("label = %v, want new-instance", body["label"])
		}
		w.WriteHeader(http.StatusAccepted)
		json.NewEncoder(w).Encode(map[string]string{"id": "xyz789"})
	}))
	defer srv.Close()

	err := vu.Create(context.Background(), "new-instance", "test-group")
	if err != nil {
		t.Fatalf("Create failed: %v", err)
	}
}

func TestVultrCreateAPIError(t *testing.T) {
	vu, srv := setupVultrTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv.Close()

	err := vu.Create(context.Background(), "fail", "group")
	if err == nil {
		t.Fatal("expected error for API failure")
	}
}

func TestVultrRequestAuth(t *testing.T) {
	var authHeader string
	vu, srv := setupVultrTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authHeader = r.Header.Get("Authorization")
		json.NewEncoder(w).Encode(vultrListResp{Instances: []vultrInstance{}})
	}))
	defer srv.Close()

	vu.doReq(context.Background(), "GET", "/instances")
	if authHeader != "Bearer test-token" {
		t.Errorf("Authorization = %q, want Bearer test-token", authHeader)
	}
}
