package main

// ═══════════════════════════════════════════════════════════════
// CLI Integration Tests for "fabric blueprint" subcommands
//
// Gap 5 coverage: fabric blueprint list, get, execute, delete
//
// Pattern: success paths call cmdBlueprint() directly with
// captureStdout; os.Exit paths use re-execution guard.
// ═══════════════════════════════════════════════════════════════

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// startBPTestServer creates a real httptest server mocking /api/blueprints endpoints.
func startBPTestServer(t *testing.T) *httptest.Server {
	t.Helper()

	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")

		switch r.URL.Path {
		case "/api/blueprints":
			switch r.Method {
			case http.MethodGet:
				json.NewEncoder(w).Encode([]map[string]interface{}{
					{
						"id":          "bp-1",
						"name":        "test-blueprint",
						"status":      "active",
						"executions":  5.0,
						"entry":       "echo hello",
						"description": "A test blueprint",
					},
					{
						"id":          "bp-2",
						"name":        "gpu-train",
						"status":      "active",
						"executions":  12.0,
						"entry":       "python train.py",
						"description": "GPU training pipeline",
					},
				})
			case http.MethodPost:
				json.NewEncoder(w).Encode(map[string]interface{}{
					"id":     "bp-new",
					"name":   "my-blueprint",
					"status": "created",
				})
			default:
				http.Error(w, `{"error":"method not allowed"}`, http.StatusMethodNotAllowed)
			}

		case "/api/blueprints/bp-1":
			json.NewEncoder(w).Encode(map[string]interface{}{
				"id":          "bp-1",
				"name":        "test-blueprint",
				"status":      "active",
				"executions":  5.0,
				"entry":       "echo hello",
				"description": "A test blueprint",
			})

		case "/api/blueprints/bp-1/execute":
			json.NewEncoder(w).Encode(map[string]interface{}{
				"status":    "submitted",
				"intent_id": "intent-abc-123",
				"blueprint": "bp-1",
			})

		case "/api/blueprints/bp-2/execute":
			json.NewEncoder(w).Encode(map[string]interface{}{
				"status":    "submitted",
				"intent_id": "intent-gpu-456",
				"blueprint": "bp-2",
			})

		case "/api/blueprints/nonexistent":
			http.Error(w, `{"error":"blueprint not found"}`, http.StatusNotFound)

		case "/api/blueprints/nonexistent/execute":
			http.Error(w, `{"error":"blueprint not found"}`, http.StatusNotFound)

		default:
			if r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/api/blueprints/") {
				json.NewEncoder(w).Encode(map[string]interface{}{"status": "deleted"})
				return
			}
			http.Error(w, `{"error":"not found"}`, http.StatusNotFound)
		}
	}))
}

// ── Blueprint List ──

func TestBP_List(t *testing.T) {
	srv := startBPTestServer(t)
	defer srv.Close()

	cfg := Config{
		CoreAddr: strings.TrimPrefix(srv.URL, "http://"),
		Token:    "test-token",
	}

	output := captureStdout(func() {
		cmdBlueprint(cfg, []string{"list"})
	})

	if !strings.Contains(output, "bp-1") {
		t.Errorf("output missing blueprint ID 'bp-1'\nGot: %s", output)
	}
	if !strings.Contains(output, "bp-2") {
		t.Errorf("output missing blueprint ID 'bp-2'\nGot: %s", output)
	}
	if !strings.Contains(output, "test-blueprint") {
		t.Errorf("output missing 'test-blueprint'\nGot: %s", output)
	}
	if !strings.Contains(output, "gpu-train") {
		t.Errorf("output missing 'gpu-train'\nGot: %s", output)
	}
	if !strings.Contains(output, "echo hello") {
		t.Errorf("output missing entry point\nGot: %s", output)
	}
}

func TestBP_List_Empty(t *testing.T) {
	emptySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte("[]"))
	}))
	defer emptySrv.Close()

	cfg := Config{
		CoreAddr: strings.TrimPrefix(emptySrv.URL, "http://"),
		Token:    "test-token",
	}

	output := captureStdout(func() {
		cmdBlueprint(cfg, []string{"list"})
	})

	if !strings.Contains(output, "No blueprints found") {
		t.Errorf("empty list should show 'No blueprints found'\nGot: %s", output)
	}
}

// ── Blueprint Get ──

func TestBP_Get(t *testing.T) {
	srv := startBPTestServer(t)
	defer srv.Close()

	cfg := Config{
		CoreAddr: strings.TrimPrefix(srv.URL, "http://"),
		Token:    "test-token",
	}

	output := captureStdout(func() {
		cmdBlueprint(cfg, []string{"get", "bp-1"})
	})

	if !strings.Contains(output, `"name":"test-blueprint"`) && !strings.Contains(output, `"name": "test-blueprint"`) {
		t.Errorf("output missing blueprint name\nGot: %s", output)
	}
	if !strings.Contains(output, `"id":"bp-1"`) && !strings.Contains(output, `"id": "bp-1"`) {
		t.Errorf("output missing blueprint ID\nGot: %s", output)
	}
}

func TestBP_Get_NotFound(t *testing.T) {
	srv := startBPTestServer(t)
	defer srv.Close()

	cfg := Config{
		CoreAddr: strings.TrimPrefix(srv.URL, "http://"),
		Token:    "test-token",
	}

	if os.Getenv("TEST_BP_GET_NOT_FOUND") == "1" {
		cmdBlueprint(cfg, []string{"get", "nonexistent"})
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=TestBP_Get_NotFound")
	cmd.Env = append(os.Environ(), "TEST_BP_GET_NOT_FOUND=1")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatal("expected os.Exit(1) for not found")
	}
	if exitErr, ok := err.(*exec.ExitError); ok {
		if exitErr.ExitCode() != 1 {
			t.Fatalf("expected exit code 1, got %d", exitErr.ExitCode())
		}
	} else {
		t.Fatalf("expected ExitError, got %v", err)
	}
	output := string(out)
	if !strings.Contains(output, "Error: API error 404") {
		t.Errorf("output missing API error: %s", output)
	}
}

// ── Blueprint Execute ──

func TestBP_Execute(t *testing.T) {
	srv := startBPTestServer(t)
	defer srv.Close()

	cfg := Config{
		CoreAddr: strings.TrimPrefix(srv.URL, "http://"),
		Token:    "test-token",
	}

	output := captureStdout(func() {
		cmdBlueprint(cfg, []string{"execute", "bp-1"})
	})

	if !strings.Contains(output, "✅ Blueprint bp-1 submitted for execution") {
		t.Errorf("output missing success message\nGot: %s", output)
	}
	if !strings.Contains(output, "intent-abc-123") {
		t.Errorf("output missing intent ID\nGot: %s", output)
	}
}

func TestBP_Execute_Another(t *testing.T) {
	srv := startBPTestServer(t)
	defer srv.Close()

	cfg := Config{
		CoreAddr: strings.TrimPrefix(srv.URL, "http://"),
		Token:    "test-token",
	}

	output := captureStdout(func() {
		cmdBlueprint(cfg, []string{"execute", "bp-2"})
	})

	if !strings.Contains(output, "✅ Blueprint bp-2 submitted for execution") {
		t.Errorf("output missing success message\nGot: %s", output)
	}
	if !strings.Contains(output, "intent-gpu-456") {
		t.Errorf("output missing intent ID\nGot: %s", output)
	}
}

func TestBP_Execute_MissingId(t *testing.T) {
	if os.Getenv("TEST_BP_EXEC_MISSING_ID") == "1" {
		cmdBlueprint(Config{}, []string{"execute"})
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=TestBP_Execute_MissingId")
	cmd.Env = append(os.Environ(), "TEST_BP_EXEC_MISSING_ID=1")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatal("expected os.Exit(1) for missing id")
	}
	if exitErr, ok := err.(*exec.ExitError); ok {
		if exitErr.ExitCode() != 1 {
			t.Fatalf("expected exit code 1, got %d", exitErr.ExitCode())
		}
	} else {
		t.Fatalf("expected ExitError, got %v", err)
	}
	output := string(out)
	if !strings.Contains(output, "Usage: fabric blueprint execute") {
		t.Errorf("output missing usage: %s", output)
	}
}

func TestBP_Execute_NotFound(t *testing.T) {
	srv := startBPTestServer(t)
	defer srv.Close()

	cfg := Config{
		CoreAddr: strings.TrimPrefix(srv.URL, "http://"),
		Token:    "test-token",
	}

	if os.Getenv("TEST_BP_EXEC_NOT_FOUND") == "1" {
		cmdBlueprint(cfg, []string{"execute", "nonexistent"})
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=TestBP_Execute_NotFound")
	cmd.Env = append(os.Environ(), "TEST_BP_EXEC_NOT_FOUND=1")
	cmd.Env = append(cmd.Env, "FABRIC_CORE="+strings.TrimPrefix(srv.URL, "http://"))
	cmd.Env = append(cmd.Env, "FABRIC_TOKEN=test-token")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatal("expected os.Exit(1) for not found")
	}
	output := string(out)
	if !strings.Contains(output, "Error") {
		t.Errorf("output missing Error: %s", output)
	}
}

// ── Blueprint Delete ──

func TestBP_Delete(t *testing.T) {
	srv := startBPTestServer(t)
	defer srv.Close()

	cfg := Config{
		CoreAddr: strings.TrimPrefix(srv.URL, "http://"),
		Token:    "test-token",
	}

	output := captureStdout(func() {
		cmdBlueprint(cfg, []string{"delete", "bp-1"})
	})

	if !strings.Contains(output, "✅ Blueprint bp-1 deleted") {
		t.Errorf("output missing success deletion message\nGot: %s", output)
	}
}

// ── Blueprint Usage / Error paths ──

func TestBP_NoSubcommand(t *testing.T) {
	if os.Getenv("TEST_BP_NO_SUBCMD") == "1" {
		cmdBlueprint(Config{}, nil)
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=TestBP_NoSubcommand")
	cmd.Env = append(os.Environ(), "TEST_BP_NO_SUBCMD=1")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatal("expected os.Exit(1) for no subcommand")
	}
	if exitErr, ok := err.(*exec.ExitError); ok {
		if exitErr.ExitCode() != 1 {
			t.Fatalf("expected exit code 1, got %d", exitErr.ExitCode())
		}
	} else {
		t.Fatalf("expected ExitError, got %v", err)
	}
	output := string(out)
	if !strings.Contains(output, "Usage: fabric blueprint") {
		t.Errorf("output missing usage: %s", output)
	}
}

func TestBP_UnknownSubcommand(t *testing.T) {
	if os.Getenv("TEST_BP_UNKNOWN") == "1" {
		cmdBlueprint(Config{}, []string{"invalid"})
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=TestBP_UnknownSubcommand")
	cmd.Env = append(os.Environ(), "TEST_BP_UNKNOWN=1")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatal("expected os.Exit(1) for unknown subcommand")
	}
	if exitErr, ok := err.(*exec.ExitError); ok {
		if exitErr.ExitCode() != 1 {
			t.Fatalf("expected exit code 1, got %d", exitErr.ExitCode())
		}
	} else {
		t.Fatalf("expected ExitError, got %v", err)
	}
	output := string(out)
	if !strings.Contains(output, "Unknown blueprint command") {
		t.Errorf("output missing error: %s", output)
	}
}
