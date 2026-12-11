// Package mlbridge provides a Go client for the Python ML Engine inference services.
//
// It communicates with the FastAPI server running on localhost:9010 via HTTP.
// All models run on CPU via ONNX Runtime — no GPU, no billing, <200MB RAM total.
//
// Architecture:
//
//	Go (this package)  ──HTTP──>  Python FastAPI  ──ONNX Runtime──>  CPU inference
//	   │                                  │
//	   │  POST /predict/traffic           │  tft_traffic.onnx (PyTorch → ONNX)
//	   │  POST /predict/anomaly           │  traffic_autoencoder.onnx
//	   │  POST /predict/waf               │  waf_classifier.joblib
//	   │  POST /predict/resource          │  resource_cpu.cbm / resource_ram.cbm
//	   │  GET  /health                    │
//
// Each model loads lazily on first use. All timeouts are 5 seconds.
// If Python service is not running, calls return ErrServiceUnavailable.
package mlbridge

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// ── Configuration ───────────────────────────────────────────────────────────

// Config for the ML Engine client.
type Config struct {
	// BaseURL of the Python ML Engine service (e.g., "http://127.0.0.1:9010").
	BaseURL string

	// HTTPTimeout for each prediction request.
	HTTPTimeout time.Duration
}

// DefaultConfig returns sensible defaults.
func DefaultConfig() *Config {
	return &Config{
		BaseURL:     "http://127.0.0.1:9010",
		HTTPTimeout: 5 * time.Second,
	}
}

// ── Errors ──────────────────────────────────────────────────────────────────

var (
	// ErrServiceUnavailable is returned when the ML Engine is not reachable.
	ErrServiceUnavailable = fmt.Errorf("ml-engine: service unavailable (is Python server running on port 9010?)")

	// ErrModelNotLoaded is returned when a model has not been trained yet.
	ErrModelNotLoaded = fmt.Errorf("ml-engine: model not loaded (run training first)")
)

// ── Client ──────────────────────────────────────────────────────────────────

// Client communicates with the Python ML Engine inference service.
type Client struct {
	mu      sync.RWMutex
	cfg     *Config
	httpCli *http.Client
}

// NewClient creates a new ML Engine client.
func NewClient(cfg *Config) *Client {
	if cfg == nil {
		cfg = DefaultConfig()
	}
	if cfg.HTTPTimeout <= 0 {
		cfg.HTTPTimeout = 5 * time.Second
	}
	return &Client{
		cfg: cfg,
		httpCli: &http.Client{
			Timeout: cfg.HTTPTimeout,
		},
	}
}

// ── Traffic Prediction ──────────────────────────────────────────────────────

// TrafficRequest holds lookback data and horizon for TFT prediction.
type TrafficRequest struct {
	Lookback []float64 `json:"lookback"`
	Horizon  int       `json:"horizon"`
}

// TrafficResponse holds TFT forecast results.
type TrafficResponse struct {
	Predictions []float64 `json:"predictions"`
	P10         []float64 `json:"p10"`
	P90         []float64 `json:"p90"`
	Model       string    `json:"model"`
}

// PredictTraffic returns a TFT traffic forecast.
func (c *Client) PredictTraffic(req TrafficRequest) (*TrafficResponse, error) {
	resp := &TrafficResponse{}
	err := c.do("POST", "/predict/traffic", req, resp)
	return resp, err
}

// ── Anomaly Detection ───────────────────────────────────────────────────────

// AnomalyRequest holds a window of recent traffic for autoencoder inference.
type AnomalyRequest struct {
	Window []float64 `json:"window"`
}

// AnomalyResponse holds the anomaly score and reconstruction.
type AnomalyResponse struct {
	AnomalyScore   float64   `json:"anomaly_score"`
	Reconstruction []float64 `json:"reconstruction"`
	IsAnomaly      bool      `json:"is_anomaly"`
	Threshold      float64   `json:"threshold"`
}

// PredictAnomaly returns an anomaly score for the given traffic window.
func (c *Client) PredictAnomaly(req AnomalyRequest) (*AnomalyResponse, error) {
	resp := &AnomalyResponse{}
	err := c.do("POST", "/predict/anomaly", req, resp)
	return resp, err
}

// ── WAF Classification ──────────────────────────────────────────────────────

// WAFRequest holds an HTTP request string for attack classification.
type WAFRequest struct {
	Request string `json:"request"`
}

// WAFResponse holds attack classification results.
type WAFResponse struct {
	IsAttack    bool    `json:"is_attack"`
	Probability float64 `json:"probability"`
	Confidence  float64 `json:"confidence"`
}

// PredictWAF classifies an HTTP request as attack or benign.
func (c *Client) PredictWAF(req WAFRequest) (*WAFResponse, error) {
	resp := &WAFResponse{}
	err := c.do("POST", "/predict/waf", req, resp)
	return resp, err
}

// ── Resource Prediction ─────────────────────────────────────────────────────

// ResourceRequest holds feature vector for CatBoost prediction.
type ResourceRequest struct {
	Features []float64 `json:"features"`
}

// ResourceResponse holds predicted CPU and RAM usage.
type ResourceResponse struct {
	CPUPredicted float64 `json:"cpu_predicted"`
	RAMPredicted float64 `json:"ram_predicted"`
}

// PredictResource returns CPU and RAM usage predictions.
func (c *Client) PredictResource(req ResourceRequest) (*ResourceResponse, error) {
	resp := &ResourceResponse{}
	err := c.do("POST", "/predict/resource", req, resp)
	return resp, err
}

// ── Contextual Bandit ────────────────────────────────────────────────────────

// BanditRequest holds context and optional reward for load balancing decisions.
type BanditRequest struct {
	Context     []float64 `json:"context"`
	Reward      *float64  `json:"reward,omitempty"`
	ActionTaken *int      `json:"action_taken,omitempty"`
}

// BanditResponse holds the chosen action and training stats.
type BanditResponse struct {
	Action     int              `json:"action"`
	ActionName string           `json:"action_name"`
	Stats      *BanditStats     `json:"stats"`
}

// BanditStats holds contextual bandit training statistics.
type BanditStats struct {
	NPredictions    int       `json:"n_predictions"`
	NExplored       int       `json:"n_explored"`
	ExplorationRate float64   `json:"exploration_rate"`
	AvgReward       float64   `json:"avg_reward"`
	ActionWeights   [][]float64 `json:"action_weights"`
}

// PredictBandit returns a load balancing action for the given context.
// If reward and actionTaken are provided, also trains the bandit online.
func (c *Client) PredictBandit(req BanditRequest) (*BanditResponse, error) {
	resp := &BanditResponse{}
	err := c.do("POST", "/predict/bandit", req, resp)
	return resp, err
}

// BanditStats returns contextual bandit training statistics.
func (c *Client) BanditStats() (*BanditStats, error) {
	resp := &BanditStats{}
	err := c.do("GET", "/bandit/stats", nil, resp)
	return resp, err
}

// ── Ceiling Architecture (Neuroplastic + Metalania + Amaranth) ────────

// CeilingRequest routes through the unified ceiling architecture.
type CeilingRequest struct {
	RequestType string         `json:"request_type"`
	Data        interface{}    `json:"data,omitempty"`
	Features    []float64      `json:"features,omitempty"`
	Domain      string         `json:"domain,omitempty"`
}

// CeilingResponse holds the unified inference result.
type CeilingResponse struct {
	RequestType   string      `json:"request_type"`
	Expert        string      `json:"expert"`
	Prediction    interface{} `json:"prediction"`
	LatencyMs     float64     `json:"latency_ms"`
	DriftDetected bool        `json:"drift_detected"`
	BudgetMs      int         `json:"budget_ms"`
}

// PredictCeiling routes a request through the unified ceiling-oriented architecture.
// Uses Neuroplastic Budget + Metalania Meta-Learning + Amaranth Specialization.
// NOTE: Not yet benchmarked against world-class systems.
func (c *Client) PredictCeiling(req CeilingRequest) (*CeilingResponse, error) {
	resp := &CeilingResponse{}
	err := c.do("POST", "/predict/ceiling", req, resp)
	return resp, err
}

// CeilingStatus returns the full ceiling architecture status.
func (c *Client) CeilingStatus() (map[string]interface{}, error) {
	resp := make(map[string]interface{})
	err := c.do("GET", "/predict/ceiling/status", nil, &resp)
	return resp, err
}

// CeilingTick triggers a manual optimization cycle.
func (c *Client) CeilingTick() (map[string]interface{}, error) {
	resp := make(map[string]interface{})
	err := c.do("POST", "/predict/ceiling/tick", nil, &resp)
	return resp, err
}

// ── Health ──────────────────────────────────────────────────────────────────

// HealthResponse holds ML engine status.
type HealthResponse struct {
	Status string                 `json:"status"`
	Models map[string]string      `json:"models"`
}

// Health checks if the ML Engine is reachable.
func (c *Client) Health() (*HealthResponse, error) {
	resp := &HealthResponse{}
	err := c.do("GET", "/health", nil, resp)
	return resp, err
}

// ── Internal ────────────────────────────────────────────────────────────────

func (c *Client) do(method, path string, reqBody, respBody interface{}) error {
	c.mu.RLock()
	baseURL := c.cfg.BaseURL
	c.mu.RUnlock()

	url := strings.TrimRight(baseURL, "/") + path

	var bodyReader io.Reader
	if reqBody != nil {
		data, err := json.Marshal(reqBody)
		if err != nil {
			return fmt.Errorf("mlbridge: marshal request: %w", err)
		}
		bodyReader = bytes.NewReader(data)
	}

	req, err := http.NewRequest(method, url, bodyReader)
	if err != nil {
		return fmt.Errorf("mlbridge: create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.httpCli.Do(req)
	if err != nil {
		return fmt.Errorf("mlbridge: %w (check if ML Engine is running: %s)", ErrServiceUnavailable, url)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("mlbridge: read response: %w", err)
	}

	if resp.StatusCode >= 500 {
		// Try to parse error detail
		errDetail := string(body)
		if len(errDetail) > 200 {
			errDetail = errDetail[:200]
		}
		return fmt.Errorf("mlbridge: server error (%d): %s", resp.StatusCode, errDetail)
	}
	if resp.StatusCode == 503 {
		return ErrModelNotLoaded
	}

	if respBody != nil {
		if err := json.Unmarshal(body, respBody); err != nil {
			return fmt.Errorf("mlbridge: unmarshal response: %w", err)
		}
	}

	return nil
}
