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
	sm := NewServiceManager("http://localhost:9011", "http://localhost:9010", "", "", "")
	if sm.Anomaly == nil {
		t.Error("expected anomaly client")
	}
	if sm.Traffic == nil {
		t.Error("expected traffic client")
	}
}

func TestServiceManagerPartial(t *testing.T) {
	sm := NewServiceManager("http://localhost:9011", "", "", "", "")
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

	sm := NewServiceManager(srv.URL, srv.URL, srv.URL, srv.URL, srv.URL)
	if !sm.AllHealthy() {
		t.Error("expected all healthy")
	}
}



func TestNewWAFClient(t *testing.T) {
	c := NewWAFClient("http://localhost:9012")
	if c == nil { t.Fatal("expected non-nil client") }
}

func TestWAFPredictValidation(t *testing.T) {
	c := NewWAFClient("http://localhost:9012")
	_, err := c.PredictWAF([]float64{1, 2})
	if err == nil { t.Error("expected error for wrong feature count") }
}

func TestWAFPredictSuccess(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(WAFResult{Prediction: 0, Confidence: 0.95, Label: "benign", InferenceMS: 0.5})
	}))
	defer srv.Close()
	c := NewWAFClient(srv.URL)
	result, err := c.PredictWAF(make([]float64, 16))
	if err != nil { t.Fatalf("PredictWAF: %v", err) }
	if result.Prediction != 0 { t.Errorf("pred = %d", result.Prediction) }
}

func TestWAFPredictServerError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	c := NewWAFClient(srv.URL)
	_, err := c.PredictWAF(make([]float64, 16))
	if err == nil { t.Error("expected error on 500") }
}

func TestWAFHealth(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"status":"ok","model_loaded":true}`))
	}))
	defer srv.Close()
	c := NewWAFClient(srv.URL)
	if err := c.Health(); err != nil { t.Fatalf("Health: %v", err) }
}

func TestNewResourceClient(t *testing.T) {
	c := NewResourceClient("http://localhost:9013")
	if c == nil { t.Fatal("expected non-nil client") }
}

func TestResourcePredictValidation(t *testing.T) {
	c := NewResourceClient("http://localhost:9013")
	_, err := c.PredictResource([]float64{1, 2})
	if err == nil { t.Error("expected error for wrong feature count") }
}

func TestResourcePredictSuccess(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(ResourceResult{PredictedCPU: 45.0, PredictedRAM: 60.0, PredictedDisk: 30.0, InferenceMS: 0.8})
	}))
	defer srv.Close()
	c := NewResourceClient(srv.URL)
	result, err := c.PredictResource(make([]float64, 16))
	if err != nil { t.Fatalf("PredictResource: %v", err) }
	if result.PredictedCPU != 45.0 { t.Errorf("cpu = %f", result.PredictedCPU) }
}

func TestResourceHealth(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"status":"ok","model_loaded":true}`))
	}))
	defer srv.Close()
	c := NewResourceClient(srv.URL)
	if err := c.Health(); err != nil { t.Fatalf("Health: %v", err) }
}

func TestServiceManagerFull(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"status":"ok"}`))
	}))
	defer srv.Close()
	sm := NewServiceManager(srv.URL, srv.URL, srv.URL, srv.URL, srv.URL)
	if sm.Anomaly == nil { t.Error("expected anomaly client") }
	if sm.Traffic == nil { t.Error("expected traffic client") }
	if sm.WAF == nil { t.Error("expected waf client") }
	if sm.Resource == nil { t.Error("expected resource client") }
	if !sm.AllHealthy() { t.Error("expected all healthy") }
}



func TestNewBanditClient(t *testing.T) {
	c := NewBanditClient("http://localhost:9014")
	if c == nil { t.Fatal("expected non-nil client") }
}

func TestBanditSelectActionValidation(t *testing.T) {
	c := NewBanditClient("http://localhost:9014")
	_, err := c.SelectAction([]float64{1, 2})
	if err == nil { t.Error("expected error for wrong feature count") }
}

func TestBanditSelectActionSuccess(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(BanditAction{Action: 3, InferenceMS: 0.2})
	}))
	defer srv.Close()
	c := NewBanditClient(srv.URL)
	result, err := c.SelectAction(make([]float64, 16))
	if err != nil { t.Fatalf("SelectAction: %v", err) }
	if result.Action != 3 { t.Errorf("action = %d", result.Action) }
}

func TestBanditProvideFeedback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]string{"status": "updated"})
	}))
	defer srv.Close()
	c := NewBanditClient(srv.URL)
	err := c.ProvideFeedback(make([]float64, 16), 3, -0.05)
	if err != nil { t.Fatalf("ProvideFeedback: %v", err) }
}

func TestBanditProvideFeedbackValidation(t *testing.T) {
	c := NewBanditClient("http://localhost:9014")
	err := c.ProvideFeedback([]float64{1, 2}, 0, 0)
	if err == nil { t.Error("expected error for wrong feature count") }
}

func TestBanditHealth(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"status":"ok"}`))
	}))
	defer srv.Close()
	c := NewBanditClient(srv.URL)
	if err := c.Health(); err != nil { t.Fatalf("Health: %v", err) }
}

func TestServiceManagerWithBandit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"status":"ok"}`))
	}))
	defer srv.Close()
	sm := NewServiceManager(srv.URL, srv.URL, srv.URL, srv.URL, srv.URL)
	if sm.Bandit == nil { t.Error("expected bandit client") }
	if !sm.AllHealthy() { t.Error("expected all healthy") }
}

func TestServiceManagerUnhealthy(t *testing.T) {
	sm := NewServiceManager("http://127.0.0.1:1", "", "", "", "")
	if sm.AllHealthy() {
		t.Error("expected unhealthy")
	}
}
