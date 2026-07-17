// Package mlbridge provides Go clients for Python ML microservices.
//
// Each ML model runs as a standalone Python/FastAPI/ONNX process.
// mlbridge handles HTTP communication, retry, and data marshalling.
package mlbridge

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"
)

const defaultTimeout = 5 * time.Second

// ── Anomaly Detection Client ──

// AnomalyClient communicates with the Python anomaly detection service.
type AnomalyClient struct {
	baseURL string
	client  *http.Client
	timeout time.Duration
}

// NewAnomalyClient creates a client for the anomaly detection service.
func NewAnomalyClient(baseURL string) *AnomalyClient {
	return &AnomalyClient{
		baseURL: baseURL,
		client:  &http.Client{Timeout: defaultTimeout},
		timeout: defaultTimeout,
	}
}

// AnomalyResult is the response from the anomaly detection service.
type AnomalyResult struct {
	AnomalyScore float64 `json:"anomaly_score"`
	IsAnomaly    bool    `json:"is_anomaly"`
	Threshold    float64 `json:"threshold"`
	InferenceMS  float64 `json:"inference_ms"`
}

// Predict sends a 16-dim feature vector for anomaly scoring.
func (c *AnomalyClient) Predict(features []float64) (*AnomalyResult, error) {
	if len(features) != 16 {
		return nil, fmt.Errorf("mlbridge: expected 16 features, got %d", len(features))
	}

	body := map[string]any{"features": features}
	data, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("mlbridge: marshal: %w", err)
	}

	req, err := http.NewRequest("POST", c.baseURL+"/predict", bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("mlbridge: new request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("mlbridge: predict call: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("mlbridge: predict status %d: %s", resp.StatusCode, string(respBody))
	}

	var result AnomalyResult
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("mlbridge: decode response: %w", err)
	}
	return &result, nil
}

// Health checks if the anomaly service is reachable.
func (c *AnomalyClient) Health() error {
	req, err := http.NewRequest("GET", c.baseURL+"/health", nil)
	if err != nil {
		return fmt.Errorf("mlbridge: health req: %w", err)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return fmt.Errorf("mlbridge: health call: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("mlbridge: health status %d", resp.StatusCode)
	}
	return nil
}

// ── Traffic Predictor Client ──

// TrafficClient communicates with the Python traffic prediction service.
type TrafficClient struct {
	baseURL string
	client  *http.Client
}

// NewTrafficClient creates a client for the traffic prediction service.
func NewTrafficClient(baseURL string) *TrafficClient {
	return &TrafficClient{
		baseURL: baseURL,
		client:  &http.Client{Timeout: defaultTimeout},
	}
}

// TrafficPrediction is the response from the traffic predictor.
type TrafficPrediction struct {
	PredictedRate  float64 `json:"predicted_rate"`
	LowerBound     float64 `json:"lower_bound"`
	UpperBound     float64 `json:"upper_bound"`
	Confidence     float64 `json:"confidence"`
	PredictionTime string  `json:"prediction_time"`
}

// Health checks if the traffic service is reachable.
func (c *TrafficClient) Health() error {
	req, err := http.NewRequest("GET", c.baseURL+"/health", nil)
	if err != nil {
		return fmt.Errorf("mlbridge: health req: %w", err)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return fmt.Errorf("mlbridge: health call: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("mlbridge: health status %d", resp.StatusCode)
	}
	return nil
}

// PredictTraffic sends historical request rates and gets a forecast.
func (c *TrafficClient) PredictTraffic(history []float64, horizon int) (*TrafficPrediction, error) {
	if len(history) == 0 {
		return nil, fmt.Errorf("mlbridge: history is empty")
	}

	body := map[string]any{
		"history": history,
		"horizon": horizon,
	}
	data, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("mlbridge: marshal: %w", err)
	}

	req, err := http.NewRequest("POST", c.baseURL+"/predict", bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("mlbridge: new request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("mlbridge: traffic call: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("mlbridge: traffic status %d: %s", resp.StatusCode, string(respBody))
	}

	var result TrafficPrediction
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("mlbridge: decode: %w", err)
	}
	return &result, nil
}


// ── WAF ML Client ──

// WAFClient communicates with the Python WAF ML classification service.
type WAFClient struct {
	baseURL string
	client  *http.Client
}

// NewWAFClient creates a client for the WAF ML service.
func NewWAFClient(baseURL string) *WAFClient {
	return &WAFClient{
		baseURL: baseURL,
		client:  &http.Client{Timeout: defaultTimeout},
	}
}

// WAFResult is the response from the WAF ML service.
type WAFResult struct {
	Prediction  int     `json:"prediction"`
	Confidence  float64 `json:"confidence"`
	Label       string  `json:"label"`
	InferenceMS float64 `json:"inference_ms"`
}

// PredictWAF sends a 16-dim feature vector for attack classification.
func (c *WAFClient) PredictWAF(features []float64) (*WAFResult, error) {
	if len(features) != 16 {
		return nil, fmt.Errorf("mlbridge: expected 16 features, got %d", len(features))
	}
	body := map[string]any{"features": features}
	data, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("mlbridge: marshal: %w", err)
	}
	req, err := http.NewRequest("POST", c.baseURL+"/predict", bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("mlbridge: new request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("mlbridge: waf call: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("mlbridge: waf status %d: %s", resp.StatusCode, string(respBody))
	}
	var result WAFResult
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("mlbridge: decode: %w", err)
	}
	return &result, nil
}

// Health checks if the WAF service is reachable.
func (c *WAFClient) Health() error {
	req, err := http.NewRequest("GET", c.baseURL+"/health", nil)
	if err != nil {
		return fmt.Errorf("mlbridge: health req: %w", err)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return fmt.Errorf("mlbridge: health call: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("mlbridge: health status %d", resp.StatusCode)
	}
	return nil
}

// ── Resource Prediction Client ──

// ResourceClient communicates with the Python resource prediction service.
type ResourceClient struct {
	baseURL string
	client  *http.Client
}

// NewResourceClient creates a client for the resource prediction service.
func NewResourceClient(baseURL string) *ResourceClient {
	return &ResourceClient{
		baseURL: baseURL,
		client:  &http.Client{Timeout: defaultTimeout},
	}
}

// ResourceResult is the response from the resource prediction service.
type ResourceResult struct {
	PredictedCPU  float64 `json:"predicted_cpu"`
	PredictedRAM  float64 `json:"predicted_ram"`
	PredictedDisk float64 `json:"predicted_disk"`
	InferenceMS   float64 `json:"inference_ms"`
}

// PredictResource sends a 16-dim feature vector for resource forecasting.
func (c *ResourceClient) PredictResource(features []float64) (*ResourceResult, error) {
	if len(features) != 16 {
		return nil, fmt.Errorf("mlbridge: expected 16 features, got %d", len(features))
	}
	body := map[string]any{"features": features}
	data, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("mlbridge: marshal: %w", err)
	}
	req, err := http.NewRequest("POST", c.baseURL+"/predict", bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("mlbridge: new request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("mlbridge: resource call: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("mlbridge: resource status %d: %s", resp.StatusCode, string(respBody))
	}
	var result ResourceResult
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("mlbridge: decode: %w", err)
	}
	return &result, nil
}

// Health checks if the resource service is reachable.
func (c *ResourceClient) Health() error {
	req, err := http.NewRequest("GET", c.baseURL+"/health", nil)
	if err != nil {
		return fmt.Errorf("mlbridge: health req: %w", err)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return fmt.Errorf("mlbridge: health call: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("mlbridge: health status %d", resp.StatusCode)
	}
	return nil
}


// ── Load Balancer Bandit Client ──

// BanditClient communicates with the load balancer optimizer service.
type BanditClient struct {
	baseURL string
	client  *http.Client
}

// NewBanditClient creates a client for the load balancer optimizer.
func NewBanditClient(baseURL string) *BanditClient {
	return &BanditClient{
		baseURL: baseURL,
		client:  &http.Client{Timeout: defaultTimeout},
	}
}

// BanditAction is the response from select action endpoint.
type BanditAction struct {
	Action      int     `json:"action"`
	InferenceMS float64 `json:"inference_ms"`
}

// SelectAction sends a 16-dim context vector and gets a routing decision.
func (c *BanditClient) SelectAction(context []float64) (*BanditAction, error) {
	if len(context) != 16 {
		return nil, fmt.Errorf("mlbridge: expected 16 context features, got %d", len(context))
	}
	body := map[string]any{"context": context}
	data, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("mlbridge: marshal: %w", err)
	}
	req, err := http.NewRequest("POST", c.baseURL+"/select", bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("mlbridge: new request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("mlbridge: bandit call: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("mlbridge: bandit status %d: %s", resp.StatusCode, string(respBody))
	}
	var result BanditAction
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("mlbridge: decode: %w", err)
	}
	return &result, nil
}

// ProvideFeedback sends reward feedback to update the bandit model.
func (c *BanditClient) ProvideFeedback(context []float64, action int, reward float64) error {
	if len(context) != 16 {
		return fmt.Errorf("mlbridge: expected 16 context features, got %d", len(context))
	}
	body := map[string]any{"context": context, "action": action, "reward": reward}
	data, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("mlbridge: marshal: %w", err)
	}
	req, err := http.NewRequest("POST", c.baseURL+"/feedback", bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("mlbridge: new request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.client.Do(req)
	if err != nil {
		return fmt.Errorf("mlbridge: feedback call: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("mlbridge: feedback status %d: %s", resp.StatusCode, string(respBody))
	}
	return nil
}

// Health checks if the bandit service is reachable.
func (c *BanditClient) Health() error {
	req, err := http.NewRequest("GET", c.baseURL+"/health", nil)
	if err != nil {
		return fmt.Errorf("mlbridge: health req: %w", err)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return fmt.Errorf("mlbridge: health call: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("mlbridge: health status %d", resp.StatusCode)
	}
	return nil
}

// ── Service Manager ──

// ServiceManager tracks ML service health and provides unified access.
type ServiceManager struct {
	Anomaly  *AnomalyClient
	Traffic  *TrafficClient
	WAF      *WAFClient
	Resource *ResourceClient
	Bandit   *BanditClient
}

// NewServiceManager creates a service manager with all ML clients.
// Pass empty strings for services that are not deployed yet.
func NewServiceManager(anomalyURL, trafficURL, wafURL, resourceURL, banditURL string) *ServiceManager {
	sm := &ServiceManager{}
	if anomalyURL != "" {
		sm.Anomaly = NewAnomalyClient(anomalyURL)
	}
	if trafficURL != "" {
		sm.Traffic = NewTrafficClient(trafficURL)
	}
	if wafURL != "" {
		sm.WAF = NewWAFClient(wafURL)
	}
	if resourceURL != "" {
		sm.Resource = NewResourceClient(resourceURL)
	}
	if banditURL != "" {
		sm.Bandit = NewBanditClient(banditURL)
	}
	return sm
}

// AllHealthy checks all configured services are reachable.
func (sm *ServiceManager) AllHealthy() bool {
	ok := true
	if sm.Anomaly != nil {
		if err := sm.Anomaly.Health(); err != nil {
			slog.Warn("[MLBridge] Anomaly service unhealthy", "err", err)
			ok = false
		}
	}
	if sm.Traffic != nil {
		if err := sm.Traffic.Health(); err != nil {
			slog.Warn("[MLBridge] Traffic service unhealthy", "err", err)
			ok = false
		}
	}
	if sm.WAF != nil {
		if err := sm.WAF.Health(); err != nil {
			slog.Warn("[MLBridge] WAF service unhealthy", "err", err)
			ok = false
		}
	}
	if sm.Resource != nil {
		if err := sm.Resource.Health(); err != nil {
			slog.Warn("[MLBridge] Resource service unhealthy", "err", err)
			ok = false
		}
	}
	if sm.Bandit != nil {
		if err := sm.Bandit.Health(); err != nil {
			slog.Warn("[MLBridge] Bandit service unhealthy", "err", err)
			ok = false
		}
	}
	return ok
}
