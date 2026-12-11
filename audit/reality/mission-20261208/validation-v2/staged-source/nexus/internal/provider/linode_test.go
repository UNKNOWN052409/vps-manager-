package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func setupLinodeTestServer(t *testing.T, handler http.HandlerFunc) (*linode, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(handler)
	ln := &linode{token: "test-token", baseURL: srv.URL}
	return ln, srv
}

func TestLinodeName(t *testing.T) {
	ln := &linode{token: "test"}
	if got := ln.Name(); got != "linode" {
		t.Errorf("Name() = %q, want %q", got, "linode")
	}
}

func TestLinodeReviveByName(t *testing.T) {
	ln, srv := setupLinodeTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/linode/instances":
			json.NewEncoder(w).Encode(linodeListResp{
				Data: []linodeInstance{
					{ID: 12345, Label: "test-node"},
				},
			})
		case "/linode/instances/12345/reboot":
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

	err := ln.Revive(context.Background(), "test-node")
	if err != nil {
		t.Fatalf("Revive failed: %v", err)
	}
}

func TestLinodeReviveNotFound(t *testing.T) {
	ln, srv := setupLinodeTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(linodeListResp{Data: []linodeInstance{}})
	}))
	defer srv.Close()

	err := ln.Revive(context.Background(), "nonexistent")
	if err == nil {
		t.Fatal("expected error for nonexistent node")
	}
}

func TestLinodeCreate(t *testing.T) {
	ln, srv := setupLinodeTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/linode/instances" || r.Method != "POST" {
			t.Errorf("expected POST /linode/instances, got %s %s", r.Method, r.URL.Path)
		}
		var body map[string]interface{}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("decode body: %v", err)
		}
		if body["label"] != "new-instance" {
			t.Errorf("label = %v, want new-instance", body["label"])
		}
		w.WriteHeader(http.StatusOK)
		json.NewEncoder(w).Encode(map[string]interface{}{"id": 12345})
	}))
	defer srv.Close()

	err := ln.Create(context.Background(), "new-instance", "test-group")
	if err != nil {
		t.Fatalf("Create failed: %v", err)
	}
}

func TestLinodeCreateAPIError(t *testing.T) {
	ln, srv := setupLinodeTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()

	err := ln.Create(context.Background(), "fail", "group")
	if err == nil {
		t.Fatal("expected error for API failure")
	}
}

func TestLinodeRequestAuth(t *testing.T) {
	var authHeader string
	ln, srv := setupLinodeTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authHeader = r.Header.Get("Authorization")
		json.NewEncoder(w).Encode(linodeListResp{Data: []linodeInstance{}})
	}))
	defer srv.Close()

	ln.doReq(context.Background(), "GET", "/linode/instances", nil)
	if authHeader != "Bearer test-token" {
		t.Errorf("Authorization = %q, want Bearer test-token", authHeader)
	}
}
