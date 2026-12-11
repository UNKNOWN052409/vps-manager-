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

// startStageTestServer starts an httptest.Server that mocks /api/stage and /api/datalocality/record endpoints.
func startStageTestServer(t *testing.T) *httptest.Server {
	t.Helper()

	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")

		switch r.URL.Path {
		case "/api/stage":
			if r.Method != "POST" {
				http.Error(w, `{"error":"use POST"}`, http.StatusMethodNotAllowed)
				return
			}
			var req struct {
				Source string `json:"source"`
				Target string `json:"target"`
				CellID string `json:"cell_id"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, `{"error":"invalid JSON"}`, http.StatusBadRequest)
				return
			}
			if req.CellID == "" {
				json.NewEncoder(w).Encode(map[string]interface{}{
					"id":     "",
					"status": "failed",
					"error":  "cell_id is required",
				})
				return
			}
			json.NewEncoder(w).Encode(map[string]interface{}{
				"id":          "stage-123",
				"source":      req.Source,
				"target":      req.Target,
				"cell_id":     req.CellID,
				"size_bytes":  4096,
				"status":      "staged",
				"started_at":  "2026-07-16T00:00:00Z",
				"completed_at": "2026-07-16T00:00:01Z",
			})

		case "/api/datalocality/record":
			if r.Method != "POST" {
				http.Error(w, `{"error":"use POST"}`, http.StatusMethodNotAllowed)
				return
			}
			var req struct {
				DatasetID string  `json:"dataset_id"`
				CellID    string  `json:"cell_id"`
				SizeGB    float64 `json:"size_gb"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
				return
			}
			if req.DatasetID == "" || req.CellID == "" {
				json.NewEncoder(w).Encode(map[string]string{"error": "dataset_id and cell_id are required"})
				return
			}
			json.NewEncoder(w).Encode(map[string]interface{}{
				"status":     "recorded",
				"dataset_id": req.DatasetID,
				"cell_id":    req.CellID,
				"size_gb":    req.SizeGB,
			})

		default:
			http.Error(w, `{"error":"not found"}`, http.StatusNotFound)
		}
	}))
}

func TestCmdStage_Success(t *testing.T) {
	srv := startStageTestServer(t)
	defer srv.Close()

	cfg := Config{
		CoreAddr: strings.TrimPrefix(srv.URL, "http://"),
		Token:    "test-token",
	}

	output := captureStdout(func() {
		cmdStage(cfg, []string{"/source/file.txt", "/target/file.txt", "--cell", "cell-1"})
	})

	if !strings.Contains(output, "✅ Staged") {
		t.Errorf("output missing success marker: %s", output)
	}
	if !strings.Contains(output, "4096 bytes") {
		t.Errorf("output missing size: %s", output)
	}
	if !strings.Contains(output, "Transfer ID: stage-123") {
		t.Errorf("output missing transfer ID: %s", output)
	}
}

func TestCmdStage_Location_Success(t *testing.T) {
	srv := startStageTestServer(t)
	defer srv.Close()

	cfg := Config{
		CoreAddr: strings.TrimPrefix(srv.URL, "http://"),
		Token:    "test-token",
	}

	output := captureStdout(func() {
		cmdStage(cfg, []string{"location", "ds-1", "--cell", "cell-a", "--size-gb", "4.5"})
	})

	if !strings.Contains(output, "✅ Data location recorded") {
		t.Errorf("output missing success marker: %s", output)
	}
	if !strings.Contains(output, "ds-1") {
		t.Errorf("output missing dataset ID: %s", output)
	}
	if !strings.Contains(output, "cell-a") {
		t.Errorf("output missing cell ID: %s", output)
	}
	if !strings.Contains(output, "4.5") {
		t.Errorf("output missing size: %s", output)
	}
}

func TestCmdStage_Usage(t *testing.T) {
	// cmdStage with no args prints usage and calls os.Exit(1).
	// We test this in a subprocess to avoid terminating the test.
	if os.Getenv("TEST_CMD_STAGE_NO_ARGS") == "1" {
		cmdStage(Config{}, nil)
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=TestCmdStage_Usage")
	cmd.Env = append(os.Environ(), "TEST_CMD_STAGE_NO_ARGS=1")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatal("expected os.Exit(1) for no args")
	}
	if exitErr, ok := err.(*exec.ExitError); ok {
		if exitErr.ExitCode() != 1 {
			t.Fatalf("expected exit code 1, got %d", exitErr.ExitCode())
		}
	} else {
		t.Fatalf("expected ExitError, got %v", err)
	}
	output := string(out)
	if !strings.Contains(output, "Usage: fabric stage") {
		t.Errorf("output missing usage: %s", output)
	}
}

func TestCmdStage_MissingCellFlag(t *testing.T) {
	if os.Getenv("TEST_CMD_STAGE_MISSING_CELL") == "1" {
		cmdStage(Config{}, []string{"source.txt", "/target"})
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=TestCmdStage_MissingCellFlag")
	cmd.Env = append(os.Environ(), "TEST_CMD_STAGE_MISSING_CELL=1")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatal("expected os.Exit(1) for missing --cell")
	}
	if exitErr, ok := err.(*exec.ExitError); ok {
		if exitErr.ExitCode() != 1 {
			t.Fatalf("expected exit code 1, got %d", exitErr.ExitCode())
		}
	} else {
		t.Fatalf("expected ExitError, got %v", err)
	}
	output := string(out)
	if !strings.Contains(output, "--cell") {
		t.Errorf("output missing --cell hint: %s", output)
	}
}

func TestCmdStage_LocationMissingCell(t *testing.T) {
	if os.Getenv("TEST_CMD_STAGE_LOC_MISSING_CELL") == "1" {
		cmdStage(Config{}, []string{"location", "ds-1"})
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=TestCmdStage_LocationMissingCell")
	cmd.Env = append(os.Environ(), "TEST_CMD_STAGE_LOC_MISSING_CELL=1")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatal("expected os.Exit(1) for location without --cell")
	}
	if exitErr, ok := err.(*exec.ExitError); ok {
		if exitErr.ExitCode() != 1 {
			t.Fatalf("expected exit code 1, got %d", exitErr.ExitCode())
		}
	} else {
		t.Fatalf("expected ExitError, got %v", err)
	}
	output := string(out)
	if !strings.Contains(output, "--cell") {
		t.Errorf("output missing --cell hint: %s", output)
	}
}

func TestCmdStage_ApiError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]interface{}{
			"id":     "stage-fail",
			"status": "failed",
			"error":  "source file not found",
		})
	}))
	defer srv.Close()

	cfg := Config{
		CoreAddr: strings.TrimPrefix(srv.URL, "http://"),
		Token:    "test-token",
	}

	if os.Getenv("TEST_CMD_STAGE_API_ERR") == "1" {
		cmdStage(cfg, []string{"nonexistent.tar.gz", "/tmp/out", "--cell", "cell-1"})
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=TestCmdStage_ApiError")
	cmd.Env = append(os.Environ(), "TEST_CMD_STAGE_API_ERR=1")
	cmd.Env = append(cmd.Env, "FABRIC_CORE="+strings.TrimPrefix(srv.URL, "http://"))
	cmd.Env = append(cmd.Env, "FABRIC_TOKEN=test-token")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatal("expected os.Exit(1) for API error")
	}
	output := string(out)
	// cmdStage first checks result["error"] and prints "Error: ..." to stderr
	if !strings.Contains(output, "Error: source file not found") {
		t.Errorf("output missing failure message: %s", output)
	}
}
