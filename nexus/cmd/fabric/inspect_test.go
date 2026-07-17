package main

// ═══════════════════════════════════════════════════════════════
// CLI Integration Tests for "fabric inspect" subcommand
//
// Tests cmdInspect() — the runtime state inspection command.
// Covers all 5 sub-targets (reservoir, knowledge, capability,
// genome, health) plus error paths.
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

// startInspectTestServer creates a real httptest server mocking all
// API endpoints used by cmdInspect.
func startInspectTestServer(t *testing.T) *httptest.Server {
	t.Helper()

	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")

		switch {
		case r.URL.Path == "/api/reservoir" && r.Method == "GET":
			json.NewEncoder(w).Encode(map[string]interface{}{
				"reservoir": map[string]interface{}{
					"alive_nodes":     3.0,
					"total_nodes":     5.0,
					"crashed_nodes":   1.0,
					"total_cpu_cores": 64.0,
					"total_ram_gb":    256.0,
					"total_disk_gb":   2000.0,
					"total_gpus":      4.0,
					"total_bw_gb":     1000.0,
					"gpu_models":      []interface{}{"H100", "A100"},
					"full_nodes":      2.0,
					"cpu_nodes":       1.0,
					"gpu_nodes":       2.0,
				},
				"nodes": []interface{}{
					map[string]interface{}{
						"id":            "cell-h100-01",
						"group":         "gpu-pool",
						"status":        "alive",
						"offering_type": "gpu",
						"cpu_usage":     45.0,
						"ram_total":     128.0,
						"disk_total":    500.0,
						"gpus":          2.0,
					},
				},
			})

		case r.URL.Path == "/api/knowledgefabric/stats" && r.Method == "GET":
			json.NewEncoder(w).Encode(map[string]interface{}{
				"peers":     3.0,
				"store_size": 42,
				"recent_knowledge": []interface{}{
					map[string]interface{}{
						"domain": "optimizer",
						"key":    "best_lr",
						"value":  0.001,
					},
				},
			})

		case r.URL.Path == "/api/livingcap/cells" && r.Method == "GET":
			json.NewEncoder(w).Encode([]interface{}{
				map[string]interface{}{
					"id":                  "cell-01",
					"provider":            "hetzner",
					"uptime_pct":          99.9,
					"avg_cpu_pct":         35.0,
					"avg_ram_pct":         60.0,
					"actual_cost_per_hour": 0.42,
				},
			})

		case r.URL.Path == "/api/genomes/stats" && r.Method == "GET":
			json.NewEncoder(w).Encode(map[string]interface{}{
				"total_genomes":    12.0,
				"total_executions": 145.0,
				"genomes": []interface{}{
					map[string]interface{}{
						"workload_id":   "wl-train-01",
						"workload_type": "training",
						"exec_count":    5.0,
						"success_rate":  80.0,
					},
				},
			})

		case r.URL.Path == "/api/health" && r.Method == "GET":
			json.NewEncoder(w).Encode(map[string]interface{}{
				"status":  "healthy",
				"version": "3.0.0",
				"uptime":  "12h34m",
			})

		default:
			http.Error(w, `{"error":"not found"}`, http.StatusNotFound)
		}
	}))
}

// ── Reservoir ──

func TestCmdInspect_Reservoir(t *testing.T) {
	srv := startInspectTestServer(t)
	defer srv.Close()

	cfg := Config{
		CoreAddr: strings.TrimPrefix(srv.URL, "http://"),
		Token:    "test-token",
	}

	output := captureStdout(func() {
		cmdInspect(cfg, []string{"reservoir"})
	})

	checks := []string{
		"Resource Reservoir",
		"Alive Cells:   3",
		"Total Cells:   5",
		"Crashed Cells: 1",
		"CPU Cores:   64",
		"256.0 GB",
		"2000 GB",
		"GPUs:        4",
		"GPU Models:  H100, A100",
		"cell-h100-01",
	}
	for _, want := range checks {
		if !strings.Contains(output, want) {
			t.Errorf("output missing %q\nGot: %s", want, output)
		}
	}
}

// ── Knowledge ──

func TestCmdInspect_Knowledge(t *testing.T) {
	srv := startInspectTestServer(t)
	defer srv.Close()

	cfg := Config{
		CoreAddr: strings.TrimPrefix(srv.URL, "http://"),
		Token:    "test-token",
	}

	output := captureStdout(func() {
		cmdInspect(cfg, []string{"knowledge"})
	})

	checks := []string{
		"Knowledge Fabric Reservoir",
		"Peers:          3",
		"Store entries:  42",
		"optimizer/best_lr",
	}
	for _, want := range checks {
		if !strings.Contains(output, want) {
			t.Errorf("output missing %q\nGot: %s", want, output)
		}
	}
}

// ── Capability ──

func TestCmdInspect_Capability(t *testing.T) {
	srv := startInspectTestServer(t)
	defer srv.Close()

	cfg := Config{
		CoreAddr: strings.TrimPrefix(srv.URL, "http://"),
		Token:    "test-token",
	}

	output := captureStdout(func() {
		cmdInspect(cfg, []string{"capability"})
	})

	checks := []string{
		"Living Capability Graph",
		"cell-01",
		"hetzner",
		"99.9%",
	}
	for _, want := range checks {
		if !strings.Contains(output, want) {
			t.Errorf("output missing %q\nGot: %s", want, output)
		}
	}
}

func TestCmdInspect_GraphAlias(t *testing.T) {
	srv := startInspectTestServer(t)
	defer srv.Close()

	cfg := Config{
		CoreAddr: strings.TrimPrefix(srv.URL, "http://"),
		Token:    "test-token",
	}

	output := captureStdout(func() {
		cmdInspect(cfg, []string{"graph"})
	})

	if !strings.Contains(output, "Living Capability Graph") {
		t.Errorf("output missing capability graph heading\nGot: %s", output)
	}
}

func TestCmdInspect_CellsAlias(t *testing.T) {
	srv := startInspectTestServer(t)
	defer srv.Close()

	cfg := Config{
		CoreAddr: strings.TrimPrefix(srv.URL, "http://"),
		Token:    "test-token",
	}

	output := captureStdout(func() {
		cmdInspect(cfg, []string{"cells"})
	})

	if !strings.Contains(output, "Living Capability Graph") {
		t.Errorf("output missing capability graph heading for 'cells' alias\nGot: %s", output)
	}
}

// ── Genome ──

func TestCmdInspect_Genome(t *testing.T) {
	srv := startInspectTestServer(t)
	defer srv.Close()

	cfg := Config{
		CoreAddr: strings.TrimPrefix(srv.URL, "http://"),
		Token:    "test-token",
	}

	output := captureStdout(func() {
		cmdInspect(cfg, []string{"genome"})
	})

	checks := []string{
		"Execution Genome Registry",
		"Genomes tracked: 12",
		"Total executions: 145",
		"wl-train-01",
	}
	for _, want := range checks {
		if !strings.Contains(output, want) {
			t.Errorf("output missing %q\nGot: %s", want, output)
		}
	}
}

func TestCmdInspect_GenomesAlias(t *testing.T) {
	srv := startInspectTestServer(t)
	defer srv.Close()

	cfg := Config{
		CoreAddr: strings.TrimPrefix(srv.URL, "http://"),
		Token:    "test-token",
	}

	output := captureStdout(func() {
		cmdInspect(cfg, []string{"genomes"})
	})

	if !strings.Contains(output, "Execution Genome Registry") {
		t.Errorf("output missing genome registry heading for 'genomes' alias\nGot: %s", output)
	}
}

// ── Health ──

func TestCmdInspect_Health(t *testing.T) {
	srv := startInspectTestServer(t)
	defer srv.Close()

	cfg := Config{
		CoreAddr: strings.TrimPrefix(srv.URL, "http://"),
		Token:    "test-token",
	}

	output := captureStdout(func() {
		cmdInspect(cfg, []string{"health"})
	})

	checks := []string{
		"System Health",
		"healthy",
	}
	for _, want := range checks {
		if !strings.Contains(output, want) {
			t.Errorf("output missing %q\nGot: %s", want, output)
		}
	}
}

func TestCmdInspect_StatusAlias(t *testing.T) {
	srv := startInspectTestServer(t)
	defer srv.Close()

	cfg := Config{
		CoreAddr: strings.TrimPrefix(srv.URL, "http://"),
		Token:    "test-token",
	}

	output := captureStdout(func() {
		cmdInspect(cfg, []string{"status"})
	})

	if !strings.Contains(output, "System Health") {
		t.Errorf("output missing health heading for 'status' alias\nGot: %s", output)
	}
}

// ── Default (no args) ──

func TestCmdInspect_DefaultTarget(t *testing.T) {
	srv := startInspectTestServer(t)
	defer srv.Close()

	cfg := Config{
		CoreAddr: strings.TrimPrefix(srv.URL, "http://"),
		Token:    "test-token",
	}

	output := captureStdout(func() {
		cmdInspect(cfg, nil)
	})

	// Default target is "reservoir"
	if !strings.Contains(output, "Resource Reservoir") {
		t.Errorf("output missing reservoir heading for default target\nGot: %s", output)
	}
}

// ── Error: API returns non-200 (reservoir) ──

func TestCmdInspect_ReservoirAPIError(t *testing.T) {
	if os.Getenv("TEST_INSPECT_RESERVOIR_ERROR") == "1" {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, `{"error":"internal error"}`, http.StatusInternalServerError)
		}))
		defer srv.Close()
		cfg := Config{
			CoreAddr: strings.TrimPrefix(srv.URL, "http://"),
			Token:    "test-token",
		}
		cmdInspect(cfg, []string{"reservoir"})
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=TestCmdInspect_ReservoirAPIError")
	cmd.Env = append(os.Environ(), "TEST_INSPECT_RESERVOIR_ERROR=1")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatal("expected os.Exit(1) for API error")
	}
	output := string(out)
	if !strings.Contains(output, "internal error") {
		t.Errorf("output missing API error: %s", output)
	}
}

// ── Error: network failure (unreachable server) ──

func TestCmdInspect_NetworkError(t *testing.T) {
	if os.Getenv("TEST_INSPECT_NETWORK_ERROR") == "1" {
		cfg := Config{
			CoreAddr: "127.0.0.1:1",
			Token:    "test-token",
		}
		cmdInspect(cfg, []string{"reservoir"})
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=TestCmdInspect_NetworkError")
	cmd.Env = append(os.Environ(), "TEST_INSPECT_NETWORK_ERROR=1")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatal("expected os.Exit(1) for network error")
	}
	output := string(out)
	if !strings.Contains(output, "Error") {
		t.Errorf("output missing error: %s", output)
	}
}
