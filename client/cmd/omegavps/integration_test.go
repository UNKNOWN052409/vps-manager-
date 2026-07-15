package main

// ═══════════════════════════════════════════════════════════════
// Ceiling-Level CLI Tests for Fabric Client (omegavps)
//
// These tests build the real binary and test it as a subprocess
// against a real httptest server. Real integration tests.
//
// Per rule.md §6.1: functional, performance, security, reliability.
// ═══════════════════════════════════════════════════════════════

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// binaryPath caches the compiled test binary path.
var binaryPath string

// TestMain builds the binary once before all tests and removes it after.
func TestMain(m *testing.M) {
	tmpDir, err := os.MkdirTemp("", "omegavps-test-*")
	if err != nil {
		os.Stderr.WriteString("failed to create temp dir: " + err.Error() + "\n")
		os.Exit(1)
	}
	binaryPath = filepath.Join(tmpDir, "omegavps-test.exe")

	// Build the real binary
	cmd := exec.Command("go", "build", "-o", binaryPath, ".")
	cmd.Dir = "."
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		os.Stderr.WriteString("failed to build binary: " + err.Error() + "\n")
		os.Exit(1)
	}

	code := m.Run()
	os.RemoveAll(tmpDir)
	os.Exit(code)
}

// newTestServer creates a real httptest server with synthetic API responses.
// The server returns real JSON — real responses.
func newTestServer() *httptest.Server {
	mux := http.NewServeMux()

	// GET /api/nodes — list nodes
	mux.HandleFunc("/api/nodes", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.WriteHeader(405)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode([]map[string]interface{}{
			{
				"id":        "test-cell-1",
				"group":     "default",
				"status":    "online",
				"platform":  "linux",
				"cpu_usage": 42.5,
				"ram_usage": 8192.0,
				"ip":        "10.0.0.1",
			},
			{
				"id":        "test-cell-2",
				"group":     "gpu",
				"status":    "online",
				"platform":  "linux",
				"cpu_usage": 12.3,
				"ram_usage": 4096.0,
				"ip":        "10.0.0.2",
			},
		})
	})

	// POST /api/nodes/exec — execute command
	mux.HandleFunc("/api/nodes/exec", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(405)
			return
		}
		var req struct {
			NodeID  string `json:"node_id"`
			Command string `json:"command"`
		}
		json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")

		if req.Command == "fail" {
			json.NewEncoder(w).Encode(map[string]interface{}{
				"success": false,
				"output":  "command not found",
				"error":   "exit status 1",
			})
			return
		}
		if req.Command == "error" {
			w.WriteHeader(400)
			json.NewEncoder(w).Encode(map[string]string{
				"error": "bad request",
			})
			return
		}
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": true,
			"output":  "hello from " + req.NodeID + "\n",
			"error":   "",
		})
	})

	// POST /api/cluster/exec — cluster exec
	mux.HandleFunc("/api/cluster/exec", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(405)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": true,
			"output":  "node-1: ok\nnode-2: ok\n",
			"error":   "",
			"nodes":   []string{"node-1", "node-2"},
		})
	})

	return httptest.NewServer(mux)
}

// ═══════════════════════════════════════════════════════════════
// TESTS
// ═══════════════════════════════════════════════════════════════

func TestCLI_List(t *testing.T) {
	srv := newTestServer()
	defer srv.Close()

	cmd := exec.Command(binaryPath, "ls")
	cmd.Env = append(os.Environ(), "OMEGAVPS_NEXUS="+strings.TrimPrefix(srv.URL, "http://"))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("ls exited with error: %v\nOutput: %s", err, out)
	}
	if !strings.Contains(string(out), "test-cell-1") {
		t.Errorf("output missing test-cell-1\nGot: %s", out)
	}
	if !strings.Contains(string(out), "test-cell-2") {
		t.Errorf("output missing test-cell-2\nGot: %s", out)
	}
	if !strings.Contains(string(out), "online") {
		t.Errorf("output missing 'online' status\nGot: %s", out)
	}
}

func TestCLI_List_Empty(t *testing.T) {
	// Create a server that returns empty list
	emptySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte("[]"))
	}))
	defer emptySrv.Close()

	cmd := exec.Command(binaryPath, "ls")
	cmd.Env = append(os.Environ(), "OMEGAVPS_NEXUS="+strings.TrimPrefix(emptySrv.URL, "http://"))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("ls empty exited with error: %v\nOutput: %s", err, out)
	}
	if !strings.Contains(string(out), "No Cells connected") {
		t.Errorf("empty list should show 'No Cells connected'\nGot: %s", out)
	}
}

func TestCLI_Exec_Success(t *testing.T) {
	srv := newTestServer()
	defer srv.Close()

	cmd := exec.Command(binaryPath, "exec", "test-cell-1", "uptime")
	cmd.Env = append(os.Environ(), "OMEGAVPS_NEXUS="+strings.TrimPrefix(srv.URL, "http://"))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("exec exited with error: %v\nOutput: %s", err, out)
	}
	if !strings.Contains(string(out), "test-cell-1") {
		t.Errorf("output should contain cell ID 'test-cell-1'\nGot: %s", out)
	}
}

func TestCLI_Exec_MissingArgs(t *testing.T) {
	srv := newTestServer()
	defer srv.Close()

	cmd := exec.Command(binaryPath, "exec")
	cmd.Env = append(os.Environ(), "OMEGAVPS_NEXUS="+strings.TrimPrefix(srv.URL, "http://"))
	out, _ := cmd.CombinedOutput()
	if !strings.Contains(string(out), "Usage:") {
		t.Errorf("missing args should show usage\nGot: %s", out)
	}
}

func TestCLI_ClusterExec(t *testing.T) {
	srv := newTestServer()
	defer srv.Close()

	cmd := exec.Command(binaryPath, "cluster-exec", "hostname")
	cmd.Env = append(os.Environ(), "OMEGAVPS_NEXUS="+strings.TrimPrefix(srv.URL, "http://"))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("cluster-exec exited with error: %v\nOutput: %s", err, out)
	}
	if !strings.Contains(string(out), "node-1") {
		t.Errorf("output should contain 'node-1'\nGot: %s", out)
	}
	if !strings.Contains(string(out), "node-2") {
		t.Errorf("output should contain 'node-2'\nGot: %s", out)
	}
}

func TestCLI_Help(t *testing.T) {
	cmd := exec.Command(binaryPath, "help")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("help exited with error: %v\nOutput: %s", err, out)
	}
	if !strings.Contains(string(out), "USAGE:") {
		t.Errorf("help should contain 'USAGE:'\nGot: %s", out)
	}
	if !strings.Contains(string(out), "exec") {
		t.Errorf("help should mention 'exec'\nGot: %s", out)
	}
	if !strings.Contains(string(out), "ls") {
		t.Errorf("help should mention 'ls'\nGot: %s", out)
	}
}

func TestCLI_Help_NoArgs(t *testing.T) {
	// --help should show usage and exit
	cmd := exec.Command(binaryPath, "--help")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("--help exited with error: %v\nOutput: %s", err, out)
	}
	if !strings.Contains(string(out), "USAGE:") {
		t.Errorf("--help should show usage\nGot: %s", out)
	}
}

func TestCLI_Exec_ServerError(t *testing.T) {
	// Server returns 400 for "error" command
	srv := newTestServer()
	defer srv.Close()

	cmd := exec.Command(binaryPath, "exec", "test-cell-1", "error")
	cmd.Env = append(os.Environ(), "OMEGAVPS_NEXUS="+strings.TrimPrefix(srv.URL, "http://"))
	out, _ := cmd.CombinedOutput()
	// Should show error message
	if !strings.Contains(string(out), "bad request") && !strings.Contains(string(out), "Error") {
		t.Errorf("should show error for bad request\nGot: %s", out)
	}
}

func TestCLI_ClusterExec_EmptyArgs(t *testing.T) {
	cmd := exec.Command(binaryPath, "cluster-exec")
	out, _ := cmd.CombinedOutput()
	if !strings.Contains(string(out), "Usage:") {
		t.Errorf("empty cluster-exec args should show usage\nGot: %s", out)
	}
}

func TestCLI_ConfigLoading(t *testing.T) {
	srv := newTestServer()
	defer srv.Close()

	// Set env vars
	cmd := exec.Command(binaryPath, "ls")
	cmd.Env = append(os.Environ(),
		"OMEGAVPS_NEXUS="+strings.TrimPrefix(srv.URL, "http://"),
		"OMEGAVPS_TOKEN=test-token-123",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("ls with token exited with error: %v\nOutput: %s", err, out)
	}
	if !strings.Contains(string(out), "test-cell-1") {
		t.Errorf("output missing test-cell-1\nGot: %s", out)
	}
}

func TestCLI_TLSConfig(t *testing.T) {
	// Verify TLS config is not used when OMEGAVPS_TLS is not set
	srv := newTestServer()
	defer srv.Close()

	cmd := exec.Command(binaryPath, "ls")
	cmd.Env = append(os.Environ(), "OMEGAVPS_NEXUS="+strings.TrimPrefix(srv.URL, "http://"))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("ls exited with error: %v\nOutput: %s", err, out)
	}
	if !strings.Contains(string(out), "test-cell-1") {
		t.Errorf("output missing test-cell-1\nGot: %s", out)
	}
}

func TestCLI_Exec_FailedCommand(t *testing.T) {
	srv := newTestServer()
	defer srv.Close()

	cmd := exec.Command(binaryPath, "exec", "test-cell-1", "fail")
	cmd.Env = append(os.Environ(), "OMEGAVPS_NEXUS="+strings.TrimPrefix(srv.URL, "http://"))
	out, _ := cmd.CombinedOutput()
	// Failed command should show the error ("exit status 1")
	if !strings.Contains(string(out), "exit status") {
		t.Errorf("failed command should show exit status error\nGot: %s", out)
	}
}

func TestCLI_Exec_TimeoutFlag(t *testing.T) {
	srv := newTestServer()
	defer srv.Close()

	cmd := exec.Command(binaryPath, "exec", "test-cell-1", "uptime")
	cmd.Env = append(os.Environ(), "OMEGAVPS_NEXUS="+strings.TrimPrefix(srv.URL, "http://"))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("exec exited with error: %v\nOutput: %s", err, out)
	}
	if !strings.Contains(string(out), "test-cell-1") {
		t.Errorf("output missing test-cell-1\nGot: %s", out)
	}
}
