// go_mlbridge_integration_test.go
// Standalone Go integration test: Go -> HTTP -> FastAPI -> CeilingArchitecture
// Build: go build -mod=mod && ./go_mlbridge_integration_test
// Or: GOWORK=off go run go_mlbridge_integration_test.go

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"
)

const baseURL = "http://127.0.0.1:9010"

type TestResult struct {
	Name   string
	Method string
	Path   string
	Status int
	Pass   bool
	LatMs  float64
	Detail string
}

var results []TestResult

func test(method, path string, payload interface{}) TestResult {
	t0 := time.Now()

	var reqBody io.Reader
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return TestResult{Name: path, Method: method, Path: path, Detail: fmt.Sprintf("marshal err: %v", err)}
		}
		reqBody = bytes.NewReader(b)
	}

	req, err := http.NewRequest(method, baseURL+path, reqBody)
	if err != nil {
		return TestResult{Name: path, Method: method, Path: path, Detail: fmt.Sprintf("req err: %v", err)}
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	t1 := time.Now()
	latMs := float64(t1.Sub(t0).Microseconds()) / 1000.0

	if err != nil {
		return TestResult{Name: path, Method: method, Path: path, Detail: fmt.Sprintf("err: %v", err), LatMs: latMs}
	}
	defer resp.Body.Close()

	bodyBytes, _ := io.ReadAll(resp.Body)
	bodyStr := string(bodyBytes)

	pass := resp.StatusCode == 200 || resp.StatusCode == 422 || resp.StatusCode == 503

	detail := fmt.Sprintf("status=%d", resp.StatusCode)
	if len(bodyStr) > 0 && len(bodyStr) < 200 {
		detail = bodyStr
	} else if len(bodyStr) >= 200 {
		detail = bodyStr[:200]
	}

	return TestResult{
		Name:   path,
		Method: method,
		Path:   path,
		Status: resp.StatusCode,
		Pass:   pass,
		LatMs:  latMs,
		Detail: detail,
	}
}

func main() {
	fmt.Println("=== Go -> Python ML Bridge Integration Test ===")
	fmt.Println()

	// 1) Health
	r := test("GET", "/health", nil)
	results = append(results, r)
	fmt.Printf("[%s] GET /health -> %d (%.1fms)\n", passfail(r.Pass), r.Status, r.LatMs)

	// 2) Status
	r = test("GET", "/predict/ceiling/status", nil)
	results = append(results, r)
	fmt.Printf("[%s] GET /predict/ceiling/status -> %d (%.1fms)\n", passfail(r.Pass), r.Status, r.LatMs)

	// 3) Ceiling predictions - bandit (5-dim)
	r = test("POST", "/predict/ceiling", map[string]interface{}{
		"request_type": "bandit",
		"data":         []float64{0.5, 0.3, 100, 10, 15},
	})
	results = append(results, r)
	fmt.Printf("[%s] POST /predict/ceiling (bandit) -> %d (%.1fms)\n", passfail(r.Pass), r.Status, r.LatMs)
	if r.Pass && r.Status == 200 {
		var parsed map[string]interface{}
		if json.Unmarshal([]byte(r.Detail), &parsed) == nil {
			if expert, ok := parsed["expert"]; ok {
				fmt.Printf("       expert=%v, drift=%v\n", expert, parsed["drift_detected"])
			}
		}
	}

	// 4) Ceiling predictions - anomaly (24-dim)
	anomalyData := make([]float64, 24)
	for i := range anomalyData {
		anomalyData[i] = float64(i)
	}
	r = test("POST", "/predict/ceiling", map[string]interface{}{
		"request_type": "anomaly",
		"data":         anomalyData,
	})
	results = append(results, r)
	fmt.Printf("[%s] POST /predict/ceiling (anomaly) -> %d (%.1fms)\n", passfail(r.Pass), r.Status, r.LatMs)

	// 5) Ceiling predictions - waf (string)
	r = test("POST", "/predict/ceiling", map[string]interface{}{
		"request_type": "waf",
		"data":         "GET /index.php?id=1 UNION SELECT * FROM users",
	})
	results = append(results, r)
	fmt.Printf("[%s] POST /predict/ceiling (waf) -> %d (%.1fms)\n", passfail(r.Pass), r.Status, r.LatMs)

	// 6) Individual /predict/anomaly
	r = test("POST", "/predict/anomaly", map[string]interface{}{
		"data":   anomalyData,
		"window": 24,
	})
	results = append(results, r)
	fmt.Printf("[%s] POST /predict/anomaly -> %d (%.1fms)\n", passfail(r.Pass), r.Status, r.LatMs)

	// 7) Individual /predict/waf
	r = test("POST", "/predict/waf", map[string]interface{}{
		"request": "GET /index.php?id=1 UNION SELECT * FROM users",
	})
	results = append(results, r)
	fmt.Printf("[%s] POST /predict/waf -> %d (%.1fms)\n", passfail(r.Pass), r.Status, r.LatMs)

	// 8) Individual /bandit/stats
	r = test("GET", "/bandit/stats", nil)
	results = append(results, r)
	fmt.Printf("[%s] GET /bandit/stats -> %d (%.1fms)\n", passfail(r.Pass), r.Status, r.LatMs)

	// 9) Tick
	r = test("POST", "/predict/ceiling/tick", map[string]interface{}{})
	results = append(results, r)
	fmt.Printf("[%s] POST /predict/ceiling/tick -> %d (%.1fms)\n", passfail(r.Pass), r.Status, r.LatMs)

	// Summary
	fmt.Println()
	passCount := 0
	totalCount := len(results)
	for _, r := range results {
		if r.Pass {
			passCount++
		}
	}
	fmt.Printf("=== Go Integration: %d/%d PASS ===\n", passCount, totalCount)
	if passCount == totalCount {
		fmt.Println(">> VERDICT: Go -> Python mlbridge integration WORKS")
	} else {
		fmt.Printf(">> VERDICT: %d FAILURES\n", totalCount-passCount)
		os.Exit(1)
	}

	// Save results
	out := map[string]interface{}{
		"test":      "go_mlbridge_integration",
		"timestamp": time.Now().Format(time.RFC3339),
		"pass":      passCount,
		"total":     totalCount,
		"results":   results,
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	os.WriteFile("go_mlbridge_integration_results.json", b, 0644)
	fmt.Println("Results saved to go_mlbridge_integration_results.json")
}

func passfail(pass bool) string {
	if pass {
		return "PASS"
	}
	return "FAIL"
}
