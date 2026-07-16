package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// startReservoirTestServer starts an httptest.Server that mocks /api/reservoir.
func startReservoirTestServer(t *testing.T) *httptest.Server {
	t.Helper()

	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")

		switch r.URL.Path {
		case "/api/reservoir":
			json.NewEncoder(w).Encode(map[string]interface{}{
				"reservoir": map[string]interface{}{
					"total_cpu_cores": 16.0,
					"total_ram_gb":    64.0,
					"total_disk_gb":   float64(2000),
					"total_gpus":      2.0,
					"total_bw_gb":     float64(1000),
					"gpu_models":      []string{"RTX 4090", "A100"},
					"full_nodes":      2.0,
					"cpu_nodes":       1.0,
					"gpu_nodes":       1.0,
					"bw_nodes":        0.0,
					"storage_nodes":   0.0,
					"total_nodes":     3.0,
					"alive_nodes":     2.0,
					"crashed_nodes":   1.0,
				},
				"nodes": []map[string]interface{}{
					{
						"id":            "cell-vps-01",
						"group":         "prod",
						"status":        "ALIVE",
						"offering_type": "full",
						"platform":      "linux",
						"alive":         true,
						"arch":          "amd64",
						"cpu_usage":     45.0,
						"ram_usage":     16384.0,
						"ram_total":     32768.0,
						"disk_free":     float64(500 * 1024 * 1024 * 1024),
						"disk_total":    float64(1024 * 1024 * 1024 * 1024),
						"gpu_model":     "RTX 4090",
						"gpus":          1,
						"cpu_cores":     8,
						"ram_gb":        32.0,
						"disk_gb":       float64(1000),
						"bw_gb":         float64(500),
					},
					{
						"id":            "cell-gpu-01",
						"group":         "gpu-cluster",
						"status":        "ALIVE",
						"offering_type": "gpu",
						"platform":      "linux",
						"alive":         true,
						"arch":          "amd64",
						"cpu_usage":     12.0,
						"ram_usage":     8192.0,
						"ram_total":     32768.0,
						"disk_free":     float64(200 * 1024 * 1024 * 1024),
						"disk_total":    float64(500 * 1024 * 1024 * 1024),
						"gpu_model":     "A100",
						"gpus":          1,
						"cpu_cores":     8,
						"ram_gb":        32.0,
						"disk_gb":       float64(500),
						"bw_gb":         float64(500),
					},
					{
						"id":            "cell-old-01",
						"group":         "prod",
						"status":        "CRASHED",
						"offering_type": "cpu",
						"platform":      "linux",
						"alive":         false,
						"arch":          "amd64",
						"cpu_usage":     0.0,
						"ram_usage":     0.0,
						"ram_total":     16384.0,
						"disk_free":     float64(100 * 1024 * 1024 * 1024),
						"disk_total":    float64(500 * 1024 * 1024 * 1024),
						"gpu_model":     "",
						"gpus":          0,
						"cpu_cores":     4,
						"ram_gb":        16.0,
						"disk_gb":       float64(500),
						"bw_gb":         float64(0),
					},
				},
			})

		default:
			http.Error(w, `{"error":"not found"}`, http.StatusNotFound)
		}
	}))
}

func TestCmdInspectReservoir_AggregateSummary(t *testing.T) {
	srv := startReservoirTestServer(t)
	defer srv.Close()

	cfg := Config{
		CoreAddr: strings.TrimPrefix(srv.URL, "http://"),
		Token:    "test-token",
	}

	output := captureStdout(func() {
		cmdInspect(cfg, []string{"reservoir"})
	})

	// Verify aggregate summary
	if !strings.Contains(output, "Resource Reservoir") {
		t.Errorf("output missing title: %s", output)
	}
	if !strings.Contains(output, "Alive Cells:   2") {
		t.Errorf("output missing alive count: %s", output)
	}
	if !strings.Contains(output, "Total Cells:   3") {
		t.Errorf("output missing total count: %s", output)
	}
	if !strings.Contains(output, "Crashed Cells: 1") {
		t.Errorf("output missing crashed count: %s", output)
	}
	if !strings.Contains(output, "16.0") {
		t.Errorf("output missing CPU cores: %s", output)
	}
	if !strings.Contains(output, "64.0 GB") {
		t.Errorf("output missing RAM: %s", output)
	}
	if !strings.Contains(output, "2000 GB") {
		t.Errorf("output missing disk: %s", output)
	}
	if !strings.Contains(output, "RTX 4090, A100") {
		t.Errorf("output missing GPU models: %s", output)
	}
}

func TestCmdInspectReservoir_NodeTable(t *testing.T) {
	srv := startReservoirTestServer(t)
	defer srv.Close()

	cfg := Config{
		CoreAddr: strings.TrimPrefix(srv.URL, "http://"),
		Token:    "test-token",
	}

	output := captureStdout(func() {
		cmdInspect(cfg, []string{"reservoir"})
	})

	// Verify per-node table
	if !strings.Contains(output, "NODE ID") {
		t.Errorf("output missing NODE ID header: %s", output)
	}
	if !strings.Contains(output, "GROUP") {
		t.Errorf("output missing GROUP header: %s", output)
	}
	if !strings.Contains(output, "STATUS") {
		t.Errorf("output missing STATUS header: %s", output)
	}
	if !strings.Contains(output, "OFFERING") {
		t.Errorf("output missing OFFERING header: %s", output)
	}
	if !strings.Contains(output, "cell-vps-01") {
		t.Errorf("output missing cell-vps-01: %s", output)
	}
	if !strings.Contains(output, "cell-gpu-01") {
		t.Errorf("output missing cell-gpu-01: %s", output)
	}
	if !strings.Contains(output, "cell-old-01") {
		t.Errorf("output missing cell-old-01: %s", output)
	}
	if !strings.Contains(output, "prod") {
		t.Errorf("output missing prod group: %s", output)
	}
	if !strings.Contains(output, "gpu-cluster") {
		t.Errorf("output missing gpu-cluster group: %s", output)
	}
	if !strings.Contains(output, "CRASHED") {
		t.Errorf("output missing CRASHED status: %s", output)
	}
}

func TestCmdInspectReservoir_Empty(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]interface{}{
			"reservoir": map[string]interface{}{
				"total_cpu_cores": 0.0,
				"total_ram_gb":    0.0,
				"total_disk_gb":   float64(0),
				"total_gpus":      0.0,
				"total_bw_gb":     float64(0),
				"gpu_models":      []string{},
				"full_nodes":      0.0,
				"cpu_nodes":       0.0,
				"gpu_nodes":       0.0,
				"bw_nodes":        0.0,
				"storage_nodes":   0.0,
				"total_nodes":     0.0,
				"alive_nodes":     0.0,
				"crashed_nodes":   0.0,
			},
			"nodes": []interface{}{},
		})
	}))
	defer srv.Close()

	cfg := Config{
		CoreAddr: strings.TrimPrefix(srv.URL, "http://"),
		Token:    "test-token",
	}

	output := captureStdout(func() {
		cmdInspect(cfg, []string{"reservoir"})
	})

	if !strings.Contains(output, "No Cells connected") {
		t.Errorf("output missing empty message: %s", output)
	}
}

func TestCmdInspect_UnknownTarget(t *testing.T) {
	if os.Getenv("TEST_CMD_INSPECT_UNKNOWN") == "1" {
		cmdInspect(Config{}, []string{"nonexistent"})
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=TestCmdInspect_UnknownTarget")
	cmd.Env = append(os.Environ(), "TEST_CMD_INSPECT_UNKNOWN=1")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatal("expected os.Exit(1) for unknown target")
	}
	if exitErr, ok := err.(*exec.ExitError); ok {
		if exitErr.ExitCode() != 1 {
			t.Fatalf("expected exit code 1, got %d", exitErr.ExitCode())
		}
	} else {
		t.Fatalf("expected ExitError, got %v", err)
	}
	output := string(out)
	if !strings.Contains(output, "Unknown inspect target") {
		t.Errorf("output missing unknown target message: %s", output)
	}
}
