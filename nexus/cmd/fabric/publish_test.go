package main

// ═══════════════════════════════════════════════════════════════
// CLI Integration Tests for "fabric publish" subcommand
//
// Tests cmdPublish() — exposing workloads as API endpoints.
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

// startPublishTestServer creates a real httptest server mocking /api/endpoints.
func startPublishTestServer(t *testing.T) *httptest.Server {
	t.Helper()

	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")

		if r.URL.Path == "/api/endpoints" && r.Method == "POST" {
			var body map[string]interface{}
			json.NewDecoder(r.Body).Decode(&body)

			name, _ := body["name"].(string)

			w.WriteHeader(http.StatusCreated)
			json.NewEncoder(w).Encode(map[string]interface{}{
				"name": name,
				"url":  "http://proxy.fabric.dev/api/" + name,
				"port": body["port"],
			})
		} else {
			http.Error(w, `{"error":"not found"}`, http.StatusNotFound)
		}
	}))
}

// ── Success ──

func TestCmdPublish_Success(t *testing.T) {
	srv := startPublishTestServer(t)
	defer srv.Close()

	cfg := Config{
		CoreAddr: strings.TrimPrefix(srv.URL, "http://"),
		Token:    "test-token",
	}

	output := captureStdout(func() {
		cmdPublish(cfg, []string{"my-api"})
	})

	if !strings.Contains(output, "Published API") {
		t.Errorf("output missing published heading\nGot: %s", output)
	}
	if !strings.Contains(output, "my-api") {
		t.Errorf("output missing API name\nGot: %s", output)
	}
	if !strings.Contains(output, "proxy.fabric.dev") {
		t.Errorf("output missing URL\nGot: %s", output)
	}
}

func TestCmdPublish_WithPort(t *testing.T) {
	srv := startPublishTestServer(t)
	defer srv.Close()

	cfg := Config{
		CoreAddr: strings.TrimPrefix(srv.URL, "http://"),
		Token:    "test-token",
	}

	output := captureStdout(func() {
		cmdPublish(cfg, []string{"inference", "--port", "9090"})
	})

	if !strings.Contains(output, "inference") {
		t.Errorf("output missing API name\nGot: %s", output)
	}
}

func TestCmdPublish_WithTarget(t *testing.T) {
	srv := startPublishTestServer(t)
	defer srv.Close()

	cfg := Config{
		CoreAddr: strings.TrimPrefix(srv.URL, "http://"),
		Token:    "test-token",
	}

	output := captureStdout(func() {
		cmdPublish(cfg, []string{"worker", "--target", "wl-deploy-01"})
	})

	if !strings.Contains(output, "worker") {
		t.Errorf("output missing API name\nGot: %s", output)
	}
}

// ── Error: missing args ──

func TestCmdPublish_MissingArgs(t *testing.T) {
	if os.Getenv("TEST_PUBLISH_MISSING_ARGS") == "1" {
		cmdPublish(Config{}, nil)
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=TestCmdPublish_MissingArgs")
	cmd.Env = append(os.Environ(), "TEST_PUBLISH_MISSING_ARGS=1")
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
	if !strings.Contains(output, "Usage: fabric publish") {
		t.Errorf("output missing usage: %s", output)
	}
}

// ── Error: API returns error response ──

func TestCmdPublish_APIError(t *testing.T) {
	if os.Getenv("TEST_PUBLISH_API_ERROR") == "1" {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(map[string]interface{}{
				"error": "endpoint name already exists",
			})
		}))
		defer srv.Close()
		cfg := Config{
			CoreAddr: strings.TrimPrefix(srv.URL, "http://"),
			Token:    "test-token",
		}
		cmdPublish(cfg, []string{"my-api"})
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=TestCmdPublish_APIError")
	cmd.Env = append(os.Environ(), "TEST_PUBLISH_API_ERROR=1")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatal("expected os.Exit(1) for API error")
	}
	output := string(out)
	if !strings.Contains(output, "endpoint name already exists") {
		t.Errorf("output missing API error: %s", output)
	}
}

// ── Error: network failure ──

func TestCmdPublish_NetworkError(t *testing.T) {
	if os.Getenv("TEST_PUBLISH_NETWORK_ERROR") == "1" {
		cfg := Config{
			CoreAddr: "127.0.0.1:1",
			Token:    "test-token",
		}
		cmdPublish(cfg, []string{"my-api"})
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=TestCmdPublish_NetworkError")
	cmd.Env = append(os.Environ(), "TEST_PUBLISH_NETWORK_ERROR=1")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatal("expected os.Exit(1) for network error")
	}
	output := string(out)
	if !strings.Contains(output, "Error") {
		t.Errorf("output missing error: %s", output)
	}
}
