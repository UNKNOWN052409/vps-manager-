package main

// ═══════════════════════════════════════════════════════════════
// CLI Integration Tests for "fabric run" subcommand
//
// Tests cmdRun() — the intent-based execution command.
// Pattern: success paths call cmdRun() directly with captureStdout;
// os.Exit paths use re-execution guard; blueprint delegation tested.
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

// startRunTestServer creates a real httptest server mocking /api/intents and /api/blueprints.
func startRunTestServer(t *testing.T) *httptest.Server {
	t.Helper()

	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")

		switch {
		case r.URL.Path == "/api/intents" && r.Method == "POST":
			// Decode the intent body to verify fields in tests
			var body map[string]interface{}
			json.NewDecoder(r.Body).Decode(&body)

			// Return a created intent with a predictable ID
			w.WriteHeader(http.StatusCreated)
			json.NewEncoder(w).Encode(map[string]interface{}{
				"id":      "int-test-001",
				"label":   body["label"],
				"goal":    body["goal"],
				"status":  "created",
				"budget":  body["budget"],
				"gpu":     body["gpu"],
				"cell_id": body["cell_id"],
				"payload": body["payload"],
			})

		case strings.HasPrefix(r.URL.Path, "/api/intents/") && r.Method == "GET":
			// Return completed status so cmdRun's poll loop exits immediately
			json.NewEncoder(w).Encode(map[string]interface{}{
				"id":     strings.TrimPrefix(r.URL.Path, "/api/intents/"),
				"status": "completed",
				"result": "ok",
			})

		case strings.HasPrefix(r.URL.Path, "/api/blueprints/") && strings.HasSuffix(r.URL.Path, "/execute") && r.Method == "POST":
			json.NewEncoder(w).Encode(map[string]interface{}{
				"status":    "submitted",
				"intent_id": "int-bp-exec",
				"blueprint": "bp-test",
			})

		default:
			http.Error(w, `{"error":"not found"}`, http.StatusNotFound)
		}
	}))
}

// ── Basic Execution ──

func TestCmdRun_SimpleCommand(t *testing.T) {
	srv := startRunTestServer(t)
	defer srv.Close()

	cfg := Config{
		CoreAddr: strings.TrimPrefix(srv.URL, "http://"),
		Token:    "test-token",
	}

	output := captureStdout(func() {
		cmdRun(cfg, []string{"echo hello"})
	})

	if !strings.Contains(output, "int-test-001") {
		t.Errorf("output missing intent ID\nGot: %s", output)
	}
	if !strings.Contains(output, "completed") {
		t.Errorf("output missing 'completed' status\nGot: %s", output)
	}
}

func TestCmdRun_MultipleWords(t *testing.T) {
	srv := startRunTestServer(t)
	defer srv.Close()

	cfg := Config{
		CoreAddr: strings.TrimPrefix(srv.URL, "http://"),
		Token:    "test-token",
	}

	output := captureStdout(func() {
		cmdRun(cfg, []string{"python", "train.py", "--epochs", "10"})
	})

	if !strings.Contains(output, "int-test-001") {
		t.Errorf("output missing intent ID\nGot: %s", output)
	}
}

// ── Flag Parsing ──

func TestCmdRun_WithBudget(t *testing.T) {
	srv := startRunTestServer(t)
	defer srv.Close()

	cfg := Config{
		CoreAddr: strings.TrimPrefix(srv.URL, "http://"),
		Token:    "test-token",
	}

	output := captureStdout(func() {
		cmdRun(cfg, []string{"train.py", "--budget", "8"})
	})

	if !strings.Contains(output, "int-test-001") {
		t.Errorf("output missing intent ID\nGot: %s", output)
	}
}

func TestCmdRun_WithDeadline(t *testing.T) {
	srv := startRunTestServer(t)
	defer srv.Close()

	cfg := Config{
		CoreAddr: strings.TrimPrefix(srv.URL, "http://"),
		Token:    "test-token",
	}

	output := captureStdout(func() {
		cmdRun(cfg, []string{"train.py", "--deadline", "8 AM"})
	})

	if !strings.Contains(output, "int-test-001") {
		t.Errorf("output missing intent ID\nGot: %s", output)
	}
}

func TestCmdRun_WithGPU(t *testing.T) {
	srv := startRunTestServer(t)
	defer srv.Close()

	cfg := Config{
		CoreAddr: strings.TrimPrefix(srv.URL, "http://"),
		Token:    "test-token",
	}

	output := captureStdout(func() {
		cmdRun(cfg, []string{"train.py", "--gpu"})
	})

	if !strings.Contains(output, "int-test-001") {
		t.Errorf("output missing intent ID\nGot: %s", output)
	}
}

func TestCmdRun_WithCores(t *testing.T) {
	srv := startRunTestServer(t)
	defer srv.Close()

	cfg := Config{
		CoreAddr: strings.TrimPrefix(srv.URL, "http://"),
		Token:    "test-token",
	}

	output := captureStdout(func() {
		cmdRun(cfg, []string{"build.sh", "--cores", "8"})
	})

	if !strings.Contains(output, "int-test-001") {
		t.Errorf("output missing intent ID\nGot: %s", output)
	}
}

func TestCmdRun_WithRAM(t *testing.T) {
	srv := startRunTestServer(t)
	defer srv.Close()

	cfg := Config{
		CoreAddr: strings.TrimPrefix(srv.URL, "http://"),
		Token:    "test-token",
	}

	output := captureStdout(func() {
		cmdRun(cfg, []string{"app", "--ram", "16"})
	})

	if !strings.Contains(output, "int-test-001") {
		t.Errorf("output missing intent ID\nGot: %s", output)
	}
}

func TestCmdRun_WithCell(t *testing.T) {
	srv := startRunTestServer(t)
	defer srv.Close()

	cfg := Config{
		CoreAddr: strings.TrimPrefix(srv.URL, "http://"),
		Token:    "test-token",
	}

	output := captureStdout(func() {
		cmdRun(cfg, []string{"deploy.sh", "--cell", "gpu-node-1"})
	})

	if !strings.Contains(output, "int-test-001") {
		t.Errorf("output missing intent ID\nGot: %s", output)
	}
}

func TestCmdRun_WithNotebook(t *testing.T) {
	srv := startRunTestServer(t)
	defer srv.Close()

	cfg := Config{
		CoreAddr: strings.TrimPrefix(srv.URL, "http://"),
		Token:    "test-token",
	}

	output := captureStdout(func() {
		cmdRun(cfg, []string{"notebook.ipynb", "--notebook"})
	})

	if !strings.Contains(output, "int-test-001") {
		t.Errorf("output missing intent ID\nGot: %s", output)
	}
}

func TestCmdRun_WithServeGoal(t *testing.T) {
	srv := startRunTestServer(t)
	defer srv.Close()

	cfg := Config{
		CoreAddr: strings.TrimPrefix(srv.URL, "http://"),
		Token:    "test-token",
	}

	output := captureStdout(func() {
		cmdRun(cfg, []string{"server", "--serve"})
	})

	if !strings.Contains(output, "int-test-001") {
		t.Errorf("output missing intent ID\nGot: %s", output)
	}
}

func TestCmdRun_WithTrainGoal(t *testing.T) {
	srv := startRunTestServer(t)
	defer srv.Close()

	cfg := Config{
		CoreAddr: strings.TrimPrefix(srv.URL, "http://"),
		Token:    "test-token",
	}

	output := captureStdout(func() {
		cmdRun(cfg, []string{"model.py", "--train"})
	})

	if !strings.Contains(output, "int-test-001") {
		t.Errorf("output missing intent ID\nGot: %s", output)
	}
}

func TestCmdRun_MultipleFlags(t *testing.T) {
	srv := startRunTestServer(t)
	defer srv.Close()

	cfg := Config{
		CoreAddr: strings.TrimPrefix(srv.URL, "http://"),
		Token:    "test-token",
	}

	output := captureStdout(func() {
		cmdRun(cfg, []string{"train.py", "--budget", "8", "--gpu", "--cores", "4", "--ram", "32", "--deadline", "8 AM", "extra_arg"})
	})

	if !strings.Contains(output, "int-test-001") {
		t.Errorf("output missing intent ID\nGot: %s", output)
	}
}

// ── Blueprint Execution ──

func TestCmdRun_BlueprintExecution(t *testing.T) {
	srv := startRunTestServer(t)
	defer srv.Close()

	cfg := Config{
		CoreAddr: strings.TrimPrefix(srv.URL, "http://"),
		Token:    "test-token",
	}

	output := captureStdout(func() {
		cmdRun(cfg, []string{"bp-test-1"})
	})

	if !strings.Contains(output, "submitted") {
		t.Errorf("output missing 'submitted' status\nGot: %s", output)
	}
	if !strings.Contains(output, "bp-test") {
		t.Errorf("output missing blueprint ID\nGot: %s", output)
	}
	if !strings.Contains(output, "int-bp-exec") {
		t.Errorf("output missing intent ID\nGot: %s", output)
	}
}

// ── Error Paths ──

func TestCmdRun_MissingArgs(t *testing.T) {
	if os.Getenv("TEST_RUN_MISSING_ARGS") == "1" {
		cmdRun(Config{}, nil)
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=TestCmdRun_MissingArgs")
	cmd.Env = append(os.Environ(), "TEST_RUN_MISSING_ARGS=1")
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
	if !strings.Contains(output, "Usage: fabric run") {
		t.Errorf("output missing usage: %s", output)
	}
}

func TestCmdRun_InvalidBudget(t *testing.T) {
	if os.Getenv("TEST_RUN_INVALID_BUDGET") == "1" {
		cmdRun(Config{}, []string{"train.py", "--budget", "abc"})
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=TestCmdRun_InvalidBudget")
	cmd.Env = append(os.Environ(), "TEST_RUN_INVALID_BUDGET=1")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatal("expected os.Exit(1) for invalid budget")
	}
	output := string(out)
	if !strings.Contains(output, "invalid --budget") {
		t.Errorf("output missing budget error: %s", output)
	}
}

func TestCmdRun_InvalidCores(t *testing.T) {
	if os.Getenv("TEST_RUN_INVALID_CORES") == "1" {
		cmdRun(Config{}, []string{"build.sh", "--cores", "zero"})
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=TestCmdRun_InvalidCores")
	cmd.Env = append(os.Environ(), "TEST_RUN_INVALID_CORES=1")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatal("expected os.Exit(1) for invalid cores")
	}
	output := string(out)
	if !strings.Contains(output, "invalid --cores") {
		t.Errorf("output missing cores error: %s", output)
	}
}

func TestCmdRun_MissingCellValue(t *testing.T) {
	if os.Getenv("TEST_RUN_MISSING_CELL") == "1" {
		cmdRun(Config{}, []string{"deploy.sh", "--cell"})
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=TestCmdRun_MissingCellValue")
	cmd.Env = append(os.Environ(), "TEST_RUN_MISSING_CELL=1")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatal("expected os.Exit(1) for missing --cell value")
	}
	output := string(out)
	if !strings.Contains(output, "missing --cell") {
		t.Errorf("output missing --cell error: %s", output)
	}
}

func TestCmdRun_MissingCoresValue(t *testing.T) {
	if os.Getenv("TEST_RUN_MISSING_CORES") == "1" {
		cmdRun(Config{}, []string{"build.sh", "--cores"})
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=TestCmdRun_MissingCoresValue")
	cmd.Env = append(os.Environ(), "TEST_RUN_MISSING_CORES=1")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatal("expected os.Exit(1) for missing --cores value")
	}
	output := string(out)
	if !strings.Contains(output, "missing --cores") {
		t.Errorf("output missing --cores error: %s", output)
	}
}
