package mlbridge

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/omega-vps/nexus/internal/inference"
)

// ── Anomaly Backend Tests ──

func TestAnomalyBackendPredictReturnsHighScoreForLowAnomaly(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(AnomalyResult{AnomalyScore: 0.05, IsAnomaly: false, Threshold: 0.8, InferenceMS: 0.3})
	}))
	defer srv.Close()

	b := NewAnomalyBackend(&AnomalyClient{baseURL: srv.URL, client: srv.Client()})
	p, err := b.Predict(context.Background(), inference.TaskFailureRisk, inference.Input{"cpu_percent": 30})
	if err != nil {
		t.Fatalf("Predict: %v", err)
	}
	if p.Score < 0.9 {
		t.Errorf("expected high score (low anomaly), got %.4f", p.Score)
	}
	if p.Backend != "ml-anomaly" {
		t.Errorf("backend = %q", p.Backend)
	}
	if p.Reason == "" {
		t.Error("empty reason")
	}
}

func TestAnomalyBackendPredictReturnsLowScoreForHighAnomaly(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(AnomalyResult{AnomalyScore: 0.95, IsAnomaly: true, Threshold: 0.8, InferenceMS: 0.3})
	}))
	defer srv.Close()

	b := NewAnomalyBackend(&AnomalyClient{baseURL: srv.URL, client: srv.Client()})
	p, err := b.Predict(context.Background(), inference.TaskFailureRisk, inference.Input{"cpu_percent": 95})
	if err != nil {
		t.Fatalf("Predict: %v", err)
	}
	if p.Score > 0.1 {
		t.Errorf("expected low score (high anomaly), got %.4f", p.Score)
	}
}

func TestAnomalyBackendHandlesNilClient(t *testing.T) {
	b := NewAnomalyBackend(nil)
	if b.client == nil {
		t.Error("expected fallback client, got nil")
	}
	if !b.Available(context.Background()) {
		t.Error("expected available")
	}
}

// ── Traffic Backend Tests ──

func TestTrafficBackendPredictReturnsScore(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(TrafficPrediction{PredictedRate: 200, LowerBound: 150, UpperBound: 250, Confidence: 0.85})
	}))
	defer srv.Close()

	b := NewTrafficBackend(&TrafficClient{baseURL: srv.URL, client: srv.Client()})
	p, err := b.Predict(context.Background(), inference.TaskLatencyForecast, inference.Input{"ewma_latency_ms": 100})
	if err != nil {
		t.Fatalf("Predict: %v", err)
	}
	if p.Score < 0 || p.Score > 1 {
		t.Errorf("score out of range [0,1]: %.4f", p.Score)
	}
	if p.Confidence != 0.85 {
		t.Errorf("confidence = %.4f", p.Confidence)
	}
}

func TestTrafficBackendHandlesHighRate(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(TrafficPrediction{PredictedRate: 5000, LowerBound: 4000, UpperBound: 6000, Confidence: 0.90})
	}))
	defer srv.Close()

	b := NewTrafficBackend(&TrafficClient{baseURL: srv.URL, client: srv.Client()})
	p, err := b.Predict(context.Background(), inference.TaskLatencyForecast, inference.Input{"ewma_latency_ms": 100})
	if err != nil {
		t.Fatalf("Predict: %v", err)
	}
	// Score should be 0 (clamped) since predicted_rate > 1
	if p.Score != 0 {
		t.Errorf("expected 0 score for very high rate, got %.4f", p.Score)
	}
}

func TestTrafficBackendHandlesNilClient(t *testing.T) {
	b := NewTrafficBackend(nil)
	if b.client == nil {
		t.Error("expected fallback client")
	}
}

func TestTrafficBackendSupportsLatencyForecast(t *testing.T) {
	b := NewTrafficBackend(nil)
	if !b.Supports(inference.TaskLatencyForecast) {
		t.Error("expected to support latency forecast")
	}
	if b.Supports(inference.TaskFailureRisk) {
		t.Error("should not support failure risk")
	}
}

// ── WAF Backend Tests ──

func TestWAFBackendPredictLegitReturnsHighScore(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(WAFResult{Prediction: 0, Confidence: 0.97, Label: "legitimate"})
	}))
	defer srv.Close()

	b := NewWAFBackend(&WAFClient{baseURL: srv.URL, client: srv.Client()})
	p, err := b.Predict(context.Background(), inference.TaskTransportScore, inference.Input{"request_size_kb": 2})
	if err != nil {
		t.Fatalf("Predict: %v", err)
	}
	if p.Score != 0.97 {
		t.Errorf("expected score 0.97 for legitimate traffic, got %.4f", p.Score)
	}
}

func TestWAFBackendPredictAttackReturnsLowScore(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(WAFResult{Prediction: 1, Confidence: 0.99, Label: "sql_injection"})
	}))
	defer srv.Close()

	b := NewWAFBackend(&WAFClient{baseURL: srv.URL, client: srv.Client()})
	p, err := b.Predict(context.Background(), inference.TaskTransportScore, inference.Input{})
	if err != nil {
		t.Fatalf("Predict: %v", err)
	}
	if p.Score != 0 {
		t.Errorf("expected 0 for attack, got %.4f", p.Score)
	}
	if p.Reason != "waf_prediction=1 label=sql_injection" {
		t.Errorf("reason = %q", p.Reason)
	}
}

func TestWAFBackendHandlesNilClient(t *testing.T) {
	b := NewWAFBackend(nil)
	if b.client == nil {
		t.Error("expected fallback client")
	}
}

// ── Resource Backend Tests ──

func TestResourceBackendPredictReturnsPlacementScore(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(ResourceResult{PredictedCPU: 20, PredictedRAM: 30, PredictedDisk: 40, InferenceMS: 0.4})
	}))
	defer srv.Close()

	b := NewResourceBackend(&ResourceClient{baseURL: srv.URL, client: srv.Client()})
	p, err := b.Predict(context.Background(), inference.TaskPlacementScore, inference.Input{"cpu_percent": 20, "ram_percent": 30})
	if err != nil {
		t.Fatalf("Predict: %v", err)
	}
	// (20+30+40)/300 = 0.30, score = 1-0.30 = 0.70
	if p.Score < 0.65 || p.Score > 0.75 {
		t.Errorf("expected ~0.70 score, got %.4f", p.Score)
	}
	// confidence = 0.85 - 0.30*0.3 = 0.76
	if p.Confidence < 0.70 || p.Confidence > 0.80 {
		t.Errorf("expected ~0.76 confidence, got %.4f", p.Confidence)
	}
}

func TestResourceBackendSaturatesScore(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(ResourceResult{PredictedCPU: 200, PredictedRAM: 200, PredictedDisk: 200, InferenceMS: 0.4})
	}))
	defer srv.Close()

	b := NewResourceBackend(&ResourceClient{baseURL: srv.URL, client: srv.Client()})
	p, err := b.Predict(context.Background(), inference.TaskPlacementScore, inference.Input{})
	if err != nil {
		t.Fatalf("Predict: %v", err)
	}
	if p.Score != 0 {
		t.Errorf("expected 0 for saturated backend, got %.4f", p.Score)
	}
}

func TestResourceBackendHandlesNilClient(t *testing.T) {
	b := NewResourceBackend(nil)
	if b.client == nil {
		t.Error("expected fallback client")
	}
}

// ── Bandit Backend Tests ──

func TestBanditBackendPredictReturnsActionScore(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(BanditAction{Action: 7, InferenceMS: 0.1})
	}))
	defer srv.Close()

	b := NewBanditBackend(&BanditClient{baseURL: srv.URL, client: srv.Client()})
	p, err := b.Predict(context.Background(), inference.TaskPlacementScore, inference.Input{})
	if err != nil {
		t.Fatalf("Predict: %v", err)
	}
	// 7/9 = 0.777...
	if p.Score < 0.7 || p.Score > 0.85 {
		t.Errorf("expected ~0.78 score, got %.4f", p.Score)
	}
	if p.Confidence != 0.75 {
		t.Errorf("confidence = %.4f", p.Confidence)
	}
}

func TestBanditBackendSupportsMultipleTasks(t *testing.T) {
	b := NewBanditBackend(nil)
	if !b.Supports(inference.TaskPlacementScore) {
		t.Error("expected placement support")
	}
	if !b.Supports(inference.TaskTransportScore) {
		t.Error("expected transport support")
	}
	if b.Supports(inference.TaskFailureRisk) {
		t.Error("should not support failure risk")
	}
}

func TestBanditBackendHandlesNilClient(t *testing.T) {
	b := NewBanditBackend(nil)
	if b.client == nil {
		t.Error("expected fallback client")
	}
}

// ── inputToFeatures Tests ──

func TestInputToFeaturesReturnsDefaults(t *testing.T) {
	f := inputToFeatures(inference.Input{})
	if len(f) != 16 {
		t.Fatalf("len = %d", len(f))
	}
	if f[1] != 50 {
		t.Errorf("cpu_percent default = %.0f", f[1])
	}
	if f[4] != 100 {
		t.Errorf("latency default = %.0f", f[4])
	}
	if f[15] != 0.5 {
		t.Errorf("cache_hit_rate default = %.2f", f[15])
	}
}

func TestInputToFeaturesPassesExplicitValues(t *testing.T) {
	f := inputToFeatures(inference.Input{"cpu_percent": 75, "ram_percent": 60})
	if f[1] != 75 {
		t.Errorf("cpu = %.0f", f[1])
	}
	if f[2] != 60 {
		t.Errorf("ram = %.0f", f[2])
	}
	if f[0] != 0 {
		t.Errorf("backend_id = %.0f", f[0])
	}
}

func TestRegisterMLBackendsRegistersAll(t *testing.T) {
	m := inference.NewManager()
	sm := NewServiceManager("http://a:9011", "http://t:9010", "http://w:9012", "http://r:9013", "http://b:9014")
	RegisterMLBackends(m, sm)
	status := m.Status(context.Background())
	if len(status) == 0 {
		t.Fatal("no backends registered")
	}
	found := map[string]bool{}
	for _, s := range status {
		found[s.Name] = true
	}
	for _, name := range []string{"ml-anomaly", "ml-traffic", "ml-waf", "ml-resource", "ml-bandit"} {
		if !found[name] {
			t.Errorf("missing backend %q", name)
		}
	}
}

func TestRegisterMLBackendsHandlesNilSM(t *testing.T) {
	m := inference.NewManager()
	RegisterMLBackends(m, nil)
}

func TestRegisterMLBackendsPartial(t *testing.T) {
	m := inference.NewManager()
	sm := NewServiceManager("", "http://t:9010", "", "", "")
	RegisterMLBackends(m, sm)
	status := m.Status(context.Background())
	if len(status) != 1 {
		t.Fatalf("expected 1 backend, got %d", len(status))
	}
	if status[0].Name != "ml-traffic" {
		t.Errorf("name = %q", status[0].Name)
	}
}
