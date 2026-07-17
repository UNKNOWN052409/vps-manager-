package mlbridge

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestNewAnomalyClient(t *testing.T) {
	c := NewAnomalyClient("http://localhost:9011")
	if c == nil {
		t.Fatal("expected non-nil client")
	}
	if c.baseURL != "http://localhost:9011" {
		t.Errorf("baseURL = %q", c.baseURL)
	}
}

func TestNewTrafficClient(t *testing.T) {
	c := NewTrafficClient("http://localhost:9010")
	if c == nil {
		t.Fatal("expected non-nil client")
	}
}

func TestAnomalyPredictValidation(t *testing.T) {
	c := NewAnomalyClient("http://localhost:9011")
	_, err := c.Predict([]float64{1, 2, 3})
	if err == nil {
		t.Error("expected error for wrong feature count")
	}
}

func TestAnomalyPredictSuccess(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/predict" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		resp := AnomalyResult{AnomalyScore: 0.01, IsAnomaly: false, Threshold: 0.05, InferenceMS: 1.2}
		json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	c := NewAnomalyClient(srv.URL)
	result, err := c.Predict(make([]float64, 16))
	if err != nil {
		t.Fatalf("Predict: %v", err)
	}
	if result.AnomalyScore != 0.01 {
		t.Errorf("score = %f", result.AnomalyScore)
	}
	if result.IsAnomaly {
		t.Error("expected no anomaly")
	}
}

func TestAnomalyPredictServerError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		w.Write([]byte(`{"detail":"model not loaded"}`))
	}))
	defer srv.Close()

	c := NewAnomalyClient(srv.URL)
	_, err := c.Predict(make([]float64, 16))
	if err == nil {
		t.Error("expected error on 500")
	}
}

func TestAnomalyHealth(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"status":"ok","model_loaded":true}`))
	}))
	defer srv.Close()

	c := NewAnomalyClient(srv.URL)
	if err := c.Health(); err != nil {
		t.Fatalf("Health: %v", err)
	}
}

func TestAnomalyHealthUnreachable(t *testing.T) {
	c := NewAnomalyClient("http://127.0.0.1:1")
	err := c.Health()
	if err == nil {
		t.Error("expected error on unreachable server")
	}
}

func TestTrafficPredictValidation(t *testing.T) {
	c := NewTrafficClient("http://localhost:9010")
	_, err := c.PredictTraffic(nil, 10)
	if err == nil {
		t.Error("expected error for empty history")
	}
}

func TestTrafficPredictSuccess(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resp := TrafficPrediction{
			PredictedRate: 150.0,
			LowerBound:    120.0,
			UpperBound:    180.0,
			Confidence:    0.85,
		}
		json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	c := NewTrafficClient(srv.URL)
	result, err := c.PredictTraffic([]float64{100, 110, 120, 130}, 1)
	if err != nil {
		t.Fatalf("PredictTraffic: %v", err)
	}
	if result.PredictedRate != 150.0 {
		t.Errorf("rate = %f", result.PredictedRate)
	}
}

func TestServiceManager(t *testing.T) {
	sm := NewServiceManager("http://localhost:9011", "http://localhost:9010")
	if sm.Anomaly == nil {
		t.Error("expected anomaly client")
	}
	if sm.Traffic == nil {
		t.Error("expected traffic client")
	}
}

func TestServiceManagerPartial(t *testing.T) {
	sm := NewServiceManager("http://localhost:9011", "")
	if sm.Anomaly == nil {
		t.Error("expected anomaly client")
	}
	if sm.Traffic != nil {
		t.Error("expected nil traffic client when URL empty")
	}
}

func TestServiceManagerAllHealthy(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"status":"ok"}`))
	}))
	defer srv.Close()

	sm := NewServiceManager(srv.URL, srv.URL)
	if !sm.AllHealthy() {
		t.Error("expected all healthy")
	}
}

func TestServiceManagerUnhealthy(t *testing.T) {
	sm := NewServiceManager("http://127.0.0.1:1", "")
	if sm.AllHealthy() {
		t.Error("expected unhealthy")
	}
}
