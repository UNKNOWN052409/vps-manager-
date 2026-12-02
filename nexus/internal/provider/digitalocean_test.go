package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func setupDOTestServer(t *testing.T, handler http.HandlerFunc) (*digitalOcean, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(handler)
	do := &digitalOcean{token: "test-token", baseURL: srv.URL}
	return do, srv
}

func TestDOName(t *testing.T) {
	do := &digitalOcean{token: "test"}
	if got := do.Name(); got != "digitalocean" {
		t.Errorf("Name() = %q, want %q", got, "digitalocean")
	}
}

func TestDOReviveByName(t *testing.T) {
	do, srv := setupDOTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/droplets":
			if r.Method != "GET" {
				t.Errorf("expected GET, got %s", r.Method)
			}
			json.NewEncoder(w).Encode(doListResp{
				Droplets: []doDroplet{
					{ID: 12345, Name: "test-node"},
				},
			})
		case "/droplets/12345/actions":
			if r.Method != "POST" {
				t.Errorf("expected POST, got %s", r.Method)
			}
			w.WriteHeader(http.StatusOK)
			w.Write([]byte(`{"action":{"id":1,"status":"in-progress"}}`))
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	err := do.Revive(context.Background(), "test-node")
	if err != nil {
		t.Fatalf("Revive failed: %v", err)
	}
}

func TestDOReviveByTag(t *testing.T) {
	do, srv := setupDOTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/droplets" && r.URL.Query().Get("tag_name") == "test-group":
			json.NewEncoder(w).Encode(doListResp{
				Droplets: []doDroplet{
					{ID: 67890, Name: "other-node", Tags: []string{"test-group"}},
				},
			})
		case r.URL.Path == "/droplets" && r.URL.Query().Get("per_page") == "200" && r.URL.Query().Get("tag_name") == "":
			// First attempt by name — return empty so it falls through to tag
			json.NewEncoder(w).Encode(doListResp{Droplets: []doDroplet{}})
		case r.URL.Path == "/droplets/67890/actions":
			w.WriteHeader(http.StatusOK)
			w.Write([]byte(`{"action":{"id":2,"status":"in-progress"}}`))
		default:
			t.Errorf("unexpected: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	err := do.Revive(context.Background(), "test-group")
	if err != nil {
		t.Fatalf("Revive by tag failed: %v", err)
	}
}

func TestDOReviveNotFound(t *testing.T) {
	do, srv := setupDOTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(doListResp{Droplets: []doDroplet{}})
	}))
	defer srv.Close()

	err := do.Revive(context.Background(), "nonexistent")
	if err == nil {
		t.Fatal("expected error for nonexistent node")
	}
}

func TestDOCreate(t *testing.T) {
	do, srv := setupDOTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/droplets" || r.Method != "POST" {
			t.Errorf("expected POST /droplets, got %s %s", r.Method, r.URL.Path)
		}
		var body map[string]interface{}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("decode body: %v", err)
		}
		if body["name"] != "new-instance" {
			t.Errorf("name = %v, want new-instance", body["name"])
		}
		w.WriteHeader(http.StatusAccepted)
		json.NewEncoder(w).Encode(map[string]interface{}{"droplet": map[string]interface{}{"id": 999}})
	}))
	defer srv.Close()

	err := do.Create(context.Background(), "new-instance", "test-group")
	if err != nil {
		t.Fatalf("Create failed: %v", err)
	}
}

func TestDOCreateAPIError(t *testing.T) {
	do, srv := setupDOTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()

	err := do.Create(context.Background(), "fail", "group")
	if err == nil {
		t.Fatal("expected error for API failure")
	}
}

func TestDORequestAuth(t *testing.T) {
	var authHeader string
	do, srv := setupDOTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authHeader = r.Header.Get("Authorization")
		json.NewEncoder(w).Encode(doListResp{Droplets: []doDroplet{}})
	}))
	defer srv.Close()

	do.doReq(context.Background(), "/droplets")
	if authHeader != "Bearer test-token" {
		t.Errorf("Authorization = %q, want Bearer test-token", authHeader)
	}
}
