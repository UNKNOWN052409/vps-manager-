package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// ── Test helper ──

// startBandwidthTestServer starts an httptest.Server that mocks the /api/bandwidth/* endpoints.
func startBandwidthTestServer(t *testing.T) *httptest.Server {
	t.Helper()

	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")

		switch r.URL.Path {
		case "/api/bandwidth/stats":
			json.NewEncoder(w).Encode(map[string]interface{}{
				"total_nodes": 2,
				"total_bw_gb": 1500,
				"proxy_port":  8080,
				"proxy_url":   "http://localhost:8080",
				"scheduler":   true,
				"routes": map[string]interface{}{
					"node-a": map[string]interface{}{
						"address": "10.0.0.1:3128",
						"weight":  1000,
					},
					"node-b": map[string]interface{}{
						"address": "10.0.0.2:3128",
						"weight":  500,
					},
				},
			})

		case "/api/bandwidth/routes":
			json.NewEncoder(w).Encode([]map[string]interface{}{
				{
					"node_id": "node-a",
					"address": "10.0.0.1:3128",
					"weight":  1000,
					"bw_gb":   1000,
				},
				{
					"node_id": "node-b",
					"address": "10.0.0.2:3128",
					"weight":  500,
					"bw_gb":   500,
				},
			})

		case "/api/bandwidth/proxy/start":
			if r.Method != "POST" {
				http.Error(w, `{"error":"use POST"}`, http.StatusMethodNotAllowed)
				return
			}
			json.NewEncoder(w).Encode(map[string]interface{}{
				"status": "started",
				"port":   9090,
				"url":    "http://localhost:9090",
			})

		case "/api/bandwidth/proxy/stop":
			if r.Method != "POST" {
				http.Error(w, `{"error":"use POST"}`, http.StatusMethodNotAllowed)
				return
			}
			json.NewEncoder(w).Encode(map[string]string{"status": "stopped"})

		case "/api/bandwidth/proxy/status":
			json.NewEncoder(w).Encode(map[string]interface{}{
				"running": true,
				"port":    9090,
				"url":     "http://localhost:9090",
			})

		default:
			http.Error(w, `{"error":"not found"}`, http.StatusNotFound)
		}
	}))
}

// captureStdout runs fn and returns captured stdout as a string.
func captureStdout(fn func()) string {
	old := os.Stdout
	r, w, _ := os.Pipe()
	os.Stdout = w

	fn()

	w.Close()
	os.Stdout = old

	var buf strings.Builder
	chunk := make([]byte, 4096)
	for {
		n, err := r.Read(chunk)
		if n > 0 {
			buf.Write(chunk[:n])
		}
		if err != nil {
			break
		}
	}
	return buf.String()
}

// ── Tests ──

func TestCmdBandwidthMgrStatusOutput(t *testing.T) {
	srv := startBandwidthTestServer(t)
	defer srv.Close()

	cfg := Config{
		CoreAddr: strings.TrimPrefix(srv.URL, "http://"),
		Token:    "test-token",
	}

	output := captureStdout(func() {
		cmdBandwidthMgr(cfg, []string{"status"})
	})

	if !strings.Contains(output, "Bandwidth Pool Status") {
		t.Errorf("output missing title: %s", output)
	}
	if !strings.Contains(output, "Total pooled bandwidth") {
		t.Errorf("output missing bandwidth: %s", output)
	}
	if !strings.Contains(output, "Active proxy nodes") {
		t.Errorf("output missing node count: %s", output)
	}
	if !strings.Contains(output, "node-a") && !strings.Contains(output, "node") {
		t.Errorf("output missing node references: %s", output)
	}
}

func TestCmdBandwidthMgrRoutesOutput(t *testing.T) {
	srv := startBandwidthTestServer(t)
	defer srv.Close()

	cfg := Config{
		CoreAddr: strings.TrimPrefix(srv.URL, "http://"),
		Token:    "test-token",
	}

	output := captureStdout(func() {
		cmdBandwidthMgr(cfg, []string{"routes"})
	})

	if !strings.Contains(output, "NODE") {
		t.Errorf("output missing table header: %s", output)
	}
	if !strings.Contains(output, "ADDRESS") {
		t.Errorf("output missing ADDRESS column: %s", output)
	}
}

func TestCmdBandwidthMgrProxyStartOutput(t *testing.T) {
	srv := startBandwidthTestServer(t)
	defer srv.Close()

	cfg := Config{
		CoreAddr: strings.TrimPrefix(srv.URL, "http://"),
		Token:    "test-token",
	}

	output := captureStdout(func() {
		cmdBandwidthMgr(cfg, []string{"proxy", "start"})
	})

	if !strings.Contains(output, "started") {
		t.Errorf("output missing 'started': %s", output)
	}
}

func TestCmdBandwidthMgrProxyStopOutput(t *testing.T) {
	srv := startBandwidthTestServer(t)
	defer srv.Close()

	cfg := Config{
		CoreAddr: strings.TrimPrefix(srv.URL, "http://"),
		Token:    "test-token",
	}

	output := captureStdout(func() {
		cmdBandwidthMgr(cfg, []string{"proxy", "stop"})
	})

	if !strings.Contains(output, "stopped") {
		t.Errorf("output missing 'stopped': %s", output)
	}
}

func TestCmdBandwidthMgrProxyStatusOutput(t *testing.T) {
	srv := startBandwidthTestServer(t)
	defer srv.Close()

	cfg := Config{
		CoreAddr: strings.TrimPrefix(srv.URL, "http://"),
		Token:    "test-token",
	}

	output := captureStdout(func() {
		cmdBandwidthMgr(cfg, []string{"proxy", "status"})
	})

	if !strings.Contains(output, "running") {
		t.Errorf("output missing status: %s", output)
	}
}

func TestCmdBandwidthMgrUsageMessage(t *testing.T) {
	cfg := Config{CoreAddr: "localhost:9999"}

	output := captureStdout(func() {
		cmdBandwidthMgr(cfg, []string{})
	})
	if !strings.Contains(output, "Usage:") {
		t.Errorf("output missing usage: %s", output)
	}
}

func TestCmdBandwidthMgrRoutesEmptyResponse(t *testing.T) {
	// Server returning empty routes list (no os.Exit in this path)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`[]`))
	}))
	defer srv.Close()

	cfg := Config{
		CoreAddr: strings.TrimPrefix(srv.URL, "http://"),
		Token:    "test-token",
	}

	output := captureStdout(func() {
		cmdBandwidthMgr(cfg, []string{"routes"})
	})

	if !strings.Contains(output, "No routes configured") {
		t.Errorf("expected 'No routes configured' in output: %s", output)
	}
}
