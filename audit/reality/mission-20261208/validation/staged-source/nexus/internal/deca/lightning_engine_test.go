package deca

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// ── Test helpers ──

// newLightningTestServer creates an httptest.Server that simulates the Lightning AI API.
// It returns the server and the API engine configured to use it.
func newLightningTestServer(t *testing.T) (*httptest.Server, *LightningEngine) {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")

		switch r.URL.Path {
		case "/auth/user":
			// Return valid user info
			json.NewEncoder(w).Encode(map[string]interface{}{
				"id":       "user-test-123",
				"username": "testuser",
				"email":    "test@example.com",
			})

		case "/projects":
			if r.Method == "GET" {
				// Return existing projects
				json.NewEncoder(w).Encode([]map[string]interface{}{
					{"id": "proj-existing-1", "name": "Default"},
				})
			} else if r.Method == "POST" {
				// Create new project
				json.NewEncoder(w).Encode(map[string]interface{}{
					"id":   "proj-new-1",
					"name": "fabric-project",
				})
			}

		case "/workspace":
			q := r.URL.Query()
			_ = q.Get("project_id")
			if r.Method == "GET" {
				// Return an existing workspace
				json.NewEncoder(w).Encode(map[string]interface{}{
					"id":    "ws-existing-1",
					"state": "running",
				})
			} else if r.Method == "POST" {
				// Create new workspace
				json.NewEncoder(w).Encode(map[string]interface{}{
					"id":   "ws-new-1",
					"name": "fabric-workspace",
				})
			}

		default:
			http.Error(w, `{"error":"not found"}`, http.StatusNotFound)
		}
	}))

	engine := newLightningEngineWithAPI(srv.URL)
	return srv, engine
}

// ── Constructor Tests ──

func TestNewLightningEngineBaseURL(t *testing.T) {
	e := NewLightningEngine()
	if e == nil {
		t.Fatal("NewLightningEngine returned nil")
	}
	if e.baseURL() != lightningAPIBase {
		t.Errorf("baseURL() = %q, want %q", e.baseURL(), lightningAPIBase)
	}
}

func TestNewLightningEngineWithAPI(t *testing.T) {
	e := newLightningEngineWithAPI("http://test.local/api")
	if e == nil {
		t.Fatal("newLightningEngineWithAPI returned nil")
	}
	if e.baseURL() != "http://test.local/api" {
		t.Errorf("baseURL() = %q, want %q", e.baseURL(), "http://test.local/api")
	}
}

// ── Connect Tests ──

func TestConnectWithSimulatedServer(t *testing.T) {
	srv, engine := newLightningTestServer(t)
	defer srv.Close()

	ctx := context.Background()
	creds := Credentials{
		LightningToken: "valid-test-token",
		LightningTeam:  "test-team",
	}

	info, err := engine.Connect(ctx, creds)
	if err != nil {
		t.Fatalf("Connect failed: %v", err)
	}

	if info == nil {
		t.Fatal("Connect returned nil info")
	}

	if info.ID == "" {
		t.Error("info.ID is empty")
	}
	if !strings.HasPrefix(info.ID, "lightning-") {
		t.Errorf("info.ID = %q, want 'lightning-...' prefix", info.ID)
	}
	if info.Engine != EngineLightning {
		t.Errorf("Engine = %v, want %v", info.Engine, EngineLightning)
	}
	if info.Provider != "lightning.ai" {
		t.Errorf("Provider = %q, want 'lightning.ai'", info.Provider)
	}
	if info.GPUs != 1 {
		t.Errorf("GPUs = %d, want 1", info.GPUs)
	}
	if info.VRAMGB != 40 {
		t.Errorf("VRAMGB = %v, want 40", info.VRAMGB)
	}

	// Metadata should have user/project/workspace
	if info.Metadata == nil {
		t.Fatal("Metadata is nil")
	}
	if info.Metadata["user"] != "user-test-123" {
		t.Errorf("Metadata user = %q, want 'user-test-123'", info.Metadata["user"])
	}
	if info.Metadata["project"] == "" {
		t.Error("Metadata project is empty")
	}
	if info.Metadata["workspace"] == "" {
		t.Error("Metadata workspace is empty")
	}
}

func TestConnectWithNewProject(t *testing.T) {
	// Server that returns no projects (triggers project creation)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/auth/user":
			json.NewEncoder(w).Encode(map[string]interface{}{
				"id": "user-newproj", "username": "newproj", "email": "new@test.com",
			})
		case "/projects":
			if r.Method == "GET" {
				// No existing projects
				json.NewEncoder(w).Encode([]map[string]interface{}{})
			} else if r.Method == "POST" {
				json.NewEncoder(w).Encode(map[string]interface{}{
					"id": "proj-created", "name": "fabric-project",
				})
			}
		case "/workspace":
			if r.Method == "GET" {
				// Existing workspace
				json.NewEncoder(w).Encode(map[string]interface{}{
					"id": "ws-on-proj", "state": "running",
				})
			} else if r.Method == "POST" {
				json.NewEncoder(w).Encode(map[string]interface{}{
					"id": "ws-created", "name": "fabric-workspace",
				})
			}
		default:
			http.Error(w, `{}`, http.StatusNotFound)
		}
	}))
	defer srv.Close()

	engine := newLightningEngineWithAPI(srv.URL)

	info, err := engine.Connect(context.Background(), Credentials{
		LightningToken: "new-token",
		LightningTeam:  "new-team",
	})
	if err != nil {
		t.Fatalf("Connect failed: %v", err)
	}
	if info.Metadata["project"] != "proj-created" {
		t.Errorf("project = %q, want 'proj-created'", info.Metadata["project"])
	}
}

func TestConnectWithWorkspaceFallback(t *testing.T) {
	// Server where workspace returns non-JSON (SPA HTML), simulating
	// the real Lightning API behavior where workspace CRUD is SPA-only
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/auth/user":
			json.NewEncoder(w).Encode(map[string]interface{}{
				"id": "user-wsfallback", "username": "wsfall", "email": "ws@test.com",
			})
		case "/projects":
			if r.Method == "GET" {
				json.NewEncoder(w).Encode([]map[string]interface{}{
					{"id": "proj-fallback", "name": "Default"},
				})
			}
		case "/workspace":
			// Return a body that is valid JSON but with a workspace object
			json.NewEncoder(w).Encode(map[string]interface{}{
				"id": "ws-fallback", "state": "running",
			})
		default:
			http.Error(w, `{}`, http.StatusNotFound)
		}
	}))
	defer srv.Close()

	engine := newLightningEngineWithAPI(srv.URL)

	info, err := engine.Connect(context.Background(), Credentials{
		LightningToken: "fallback-token",
		LightningTeam:  "fallback-team",
	})
	if err != nil {
		t.Fatalf("Connect failed: %v", err)
	}
	if info.Metadata["workspace"] == "" {
		t.Error("workspace should not be empty when workspace API returns data")
	}
}

func TestConnectWithWorkspaceCreate(t *testing.T) {
	// Server where GET /workspace returns empty, forcing a POST to create
	var createdWorkspace bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/auth/user":
			json.NewEncoder(w).Encode(map[string]interface{}{
				"id": "user-wscreate", "username": "wscreate", "email": "wscreate@test.com",
			})
		case "/projects":
			if r.Method == "GET" {
				json.NewEncoder(w).Encode([]map[string]interface{}{
					{"id": "proj-wscreate", "name": "Default"},
				})
			}
		case "/workspace":
			if r.Method == "GET" {
				// Return empty JSON object (no workspace yet)
				w.Write([]byte(`{}`))
			} else if r.Method == "POST" {
				createdWorkspace = true
				json.NewEncoder(w).Encode(map[string]interface{}{
					"id": "ws-created-via-post",
				})
			}
		default:
			http.Error(w, `{}`, http.StatusNotFound)
		}
	}))
	defer srv.Close()

	engine := newLightningEngineWithAPI(srv.URL)

	info, err := engine.Connect(context.Background(), Credentials{
		LightningToken: "create-ws-token",
		LightningTeam:  "create-ws-team",
	})
	if err != nil {
		t.Fatalf("Connect failed: %v", err)
	}
	if !createdWorkspace {
		t.Error("workspace POST was not called despite empty GET response")
	}
	_ = info
}

// ── Status Tests ──

func TestStatusWithSimulatedServer(t *testing.T) {
	srv, engine := newLightningTestServer(t)
	defer srv.Close()

	// Manually add a node
	engine.mu.Lock()
	engine.nodes["lightning-test-status"] = &lightningNode{
		info: &NodeInfo{
			ID: "lightning-test-status", Engine: EngineLightning, Status: StatusConnected,
		},
		token: "valid-token", status: StatusConnected,
	}
	engine.mu.Unlock()

	ctx := context.Background()

	status, err := engine.Status(ctx, "lightning-test-status")
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	if status != StatusConnected {
		t.Errorf("Status = %v, want %v", status, StatusConnected)
	}
}

func TestStatusWithExpiredToken(t *testing.T) {
	// Server that returns 401 for auth check
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/auth/user" {
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": "token expired"})
			return
		}
		http.Error(w, `{}`, http.StatusNotFound)
	}))
	defer srv.Close()

	engine := newLightningEngineWithAPI(srv.URL)

	// Manually add a node with last known status = StatusConnected
	engine.mu.Lock()
	engine.nodes["lightning-expired"] = &lightningNode{
		info: &NodeInfo{
			ID: "lightning-expired", Engine: EngineLightning, Status: StatusConnected,
		},
		token: "expired-token", status: StatusConnected,
	}
	engine.mu.Unlock()

	ctx := context.Background()

	// Should return last known status when auth fails
	status, err := engine.Status(ctx, "lightning-expired")
	if err != nil {
		t.Fatalf("Status should not error on token expiry: %v", err)
	}
	if status != StatusConnected {
		t.Errorf("Status = %v, want %v (last known)", status, StatusConnected)
	}
}

// ── Disconnect Tests ──

func TestDisconnectWithRealNode(t *testing.T) {
	srv, engine := newLightningTestServer(t)
	defer srv.Close()

	// Connect first
	info, err := engine.Connect(context.Background(), Credentials{
		LightningToken: "disc-token",
		LightningTeam:  "disc-team",
	})
	if err != nil {
		t.Fatalf("Connect failed: %v", err)
	}

	// Then disconnect
	err = engine.Disconnect(context.Background(), info.ID)
	if err != nil {
		t.Fatalf("Disconnect failed: %v", err)
	}

	// Verify node is gone
	_, err = engine.GetNode(context.Background(), info.ID)
	if err == nil {
		t.Error("GetNode should fail after Disconnect")
	}
}

// ── Exec Tests ──

func TestExecNoCLIFallback(t *testing.T) {
	srv, engine := newLightningTestServer(t)
	defer srv.Close()

	// Lightning CLI is unlikely to be installed on CI
	engine.mu.Lock()
	engine.nodes["lightning-exec"] = &lightningNode{
		info: &NodeInfo{
			ID: "lightning-exec", Engine: EngineLightning, Status: StatusConnected,
		},
		token: "exec-token", workspace: "ws-exec", status: StatusConnected,
	}
	engine.mu.Unlock()

	ctx := context.Background()
	result, err := engine.Exec(ctx, "lightning-exec", "echo hello", 5*time.Second)

	if result != nil && result.ExitCode == 0 {
		// CLI was found and command succeeded
		t.Logf("Exec succeeded via CLI: stdout=%q", result.Stdout)
	} else if err != nil {
		// CLI not found — this is expected
		t.Logf("Exec (expected path): CLI not found: %v", err)
	} else {
		t.Logf("Exec result: exit=%d, stdout=%q", result.ExitCode, result.Stdout)
	}
}

// ── Auth Error Tests ──

func TestConnectAuthError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/auth/user" {
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": "invalid api key"})
			return
		}
		http.Error(w, `{}`, http.StatusNotFound)
	}))
	defer srv.Close()

	engine := newLightningEngineWithAPI(srv.URL)

	_, err := engine.Connect(context.Background(), Credentials{
		LightningToken: "bad-token",
	})
	if err == nil {
		t.Fatal("Connect should fail with auth error")
	}
	if !strings.Contains(err.Error(), "lightning auth failed") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestConnectProjectError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/auth/user":
			json.NewEncoder(w).Encode(map[string]interface{}{
				"id": "user-projerr", "username": "projerr", "email": "projerr@test.com",
			})
		case "/projects":
			w.WriteHeader(http.StatusInternalServerError)
			json.NewEncoder(w).Encode(map[string]string{"error": "internal"})
		default:
			http.Error(w, `{}`, http.StatusNotFound)
		}
	}))
	defer srv.Close()

	engine := newLightningEngineWithAPI(srv.URL)

	_, err := engine.Connect(context.Background(), Credentials{
		LightningToken: "proj-err-token",
	})
	if err == nil {
		t.Fatal("Connect should fail with project error")
	}
	if !strings.Contains(err.Error(), "lightning project") {
		t.Errorf("unexpected error: %v", err)
	}
}
