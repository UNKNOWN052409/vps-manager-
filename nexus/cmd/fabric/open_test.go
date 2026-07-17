package main

// ═══════════════════════════════════════════════════════════════
// CLI Integration Tests for "fabric open" subcommand
//
// Tests cmdOpen() — opening interactive notebook sessions.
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

// startOpenTestServer creates a real httptest server mocking /api/notebooks.
func startOpenTestServer(t *testing.T) *httptest.Server {
	t.Helper()

	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")

		if r.URL.Path == "/api/notebooks" && r.Method == "POST" {
			var body map[string]interface{}
			json.NewDecoder(r.Body).Decode(&body)

			name, _ := body["name"].(string)

			w.WriteHeader(http.StatusCreated)
			json.NewEncoder(w).Encode(map[string]interface{}{
				"name":  name,
				"url":   "https://notebook.fabric.dev/" + name,
				"token": "nb-secret-abc123",
			})
		} else {
			http.Error(w, `{"error":"not found"}`, http.StatusNotFound)
		}
	}))
}

// ── Success ──

func TestCmdOpen_Notebook(t *testing.T) {
	srv := startOpenTestServer(t)
	defer srv.Close()

	cfg := Config{
		CoreAddr: strings.TrimPrefix(srv.URL, "http://"),
		Token:    "test-token",
	}

	output := captureStdout(func() {
		cmdOpen(cfg, []string{"training-v1"})
	})

	checks := []string{
		"training-v1",
		"notebook.fabric.dev",
		"nb-secret-abc123",
	}
	for _, want := range checks {
		if !strings.Contains(output, want) {
			t.Errorf("output missing %q\nGot: %s", want, output)
		}
	}
}

func TestCmdOpen_WithProvider(t *testing.T) {
	srv := startOpenTestServer(t)
	defer srv.Close()

	cfg := Config{
		CoreAddr: strings.TrimPrefix(srv.URL, "http://"),
		Token:    "test-token",
	}

	output := captureStdout(func() {
		cmdOpen(cfg, []string{"notebook", "--provider", "aws"})
	})

	if !strings.Contains(output, "notebook") {
		t.Errorf("output missing notebook name\nGot: %s", output)
	}
}

func TestCmdOpen_WithGPU(t *testing.T) {
	srv := startOpenTestServer(t)
	defer srv.Close()

	cfg := Config{
		CoreAddr: strings.TrimPrefix(srv.URL, "http://"),
		Token:    "test-token",
	}

	output := captureStdout(func() {
		cmdOpen(cfg, []string{"gpu-session", "--gpu"})
	})

	if !strings.Contains(output, "gpu-session") {
		t.Errorf("output missing notebook name\nGot: %s", output)
	}
}

func TestCmdOpen_WithProviderAndGPU(t *testing.T) {
	srv := startOpenTestServer(t)
	defer srv.Close()

	cfg := Config{
		CoreAddr: strings.TrimPrefix(srv.URL, "http://"),
		Token:    "test-token",
	}

	output := captureStdout(func() {
		cmdOpen(cfg, []string{"big-model", "--provider", "gcp", "--gpu"})
	})

	if !strings.Contains(output, "big-model") {
		t.Errorf("output missing notebook name\nGot: %s", output)
	}
}

// ── Error: missing args ──

func TestCmdOpen_MissingArgs(t *testing.T) {
	if os.Getenv("TEST_OPEN_MISSING_ARGS") == "1" {
		cmdOpen(Config{}, nil)
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=TestCmdOpen_MissingArgs")
	cmd.Env = append(os.Environ(), "TEST_OPEN_MISSING_ARGS=1")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatal("expected os.Exit(1) for missing args")
	}
	if exitErr, ok := err.(*exec.ExitError); ok {
		if exitErr.ExitCode() != 1 {
			t.Fatalf("expected exit code 1, got %d", exitErr.ExitCode())
		}
	} else {
		t.Fatalf("expected ExitError, got %v", err)
	}
	output := string(out)
	if !strings.Contains(output, "Usage: fabric open") {
		t.Errorf("output missing usage: %s", output)
	}
}

// ── Error: API returns error response ──

func TestCmdOpen_APIError(t *testing.T) {
	if os.Getenv("TEST_OPEN_API_ERROR") == "1" {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(map[string]interface{}{
				"error": "no capacity available for notebook",
			})
		}))
		defer srv.Close()
		cfg := Config{
			CoreAddr: strings.TrimPrefix(srv.URL, "http://"),
			Token:    "test-token",
		}
		cmdOpen(cfg, []string{"my-notebook"})
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=TestCmdOpen_APIError")
	cmd.Env = append(os.Environ(), "TEST_OPEN_API_ERROR=1")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatal("expected os.Exit(1) for API error")
	}
	output := string(out)
	if !strings.Contains(output, "no capacity") {
		t.Errorf("output missing API error: %s", output)
	}
}

// ── Error: HTTP request failure (network) ──

func TestCmdOpen_NetworkError(t *testing.T) {
	if os.Getenv("TEST_OPEN_NETWORK_ERROR") == "1" {
		cfg := Config{
			CoreAddr: "127.0.0.1:1",
			Token:    "test-token",
		}
		cmdOpen(cfg, []string{"my-notebook"})
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=TestCmdOpen_NetworkError")
	cmd.Env = append(os.Environ(), "TEST_OPEN_NETWORK_ERROR=1")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatal("expected os.Exit(1) for network error")
	}
	output := string(out)
	if !strings.Contains(output, "Error") {
		t.Errorf("output missing error: %s", output)
	}
}
