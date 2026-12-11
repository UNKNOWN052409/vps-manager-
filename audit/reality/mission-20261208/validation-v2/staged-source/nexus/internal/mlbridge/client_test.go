package mlbridge

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestDefaultConfig(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.BaseURL != "http://127.0.0.1:9010" {
		t.Errorf("expected default base URL, got %s", cfg.BaseURL)
	}
	if cfg.HTTPTimeout <= 0 {
		t.Errorf("expected positive timeout, got %v", cfg.HTTPTimeout)
	}
}

func TestNewClient(t *testing.T) {
	c := NewClient(nil)
	if c == nil {
		t.Fatal("NewClient returned nil")
	}
	if c.cfg.BaseURL != "http://127.0.0.1:9010" {
		t.Errorf("expected default base URL, got %s", c.cfg.BaseURL)
	}
}

func TestHealthEndpoint(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			w.WriteHeader(http.StatusOK)
			w.Write([]byte(`{"status":"ok","models":{"tft":"loaded","autoencoder":"loaded","waf":"not_found","resource":"not_found"}}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	c := NewClient(&Config{BaseURL: srv.URL, HTTPTimeout: 2 * time.Second})
	health, err := c.Health()
	if err != nil {
		t.Fatalf("Health: %v", err)
	}
	if health.Status != "ok" {
		t.Errorf("expected status ok, got %s", health.Status)
	}
	if health.Models["tft"] != "loaded" {
		t.Errorf("expected tft loaded, got %s", health.Models["tft"])
	}
}

func TestTrafficPrediction(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/predict/traffic" {
			w.WriteHeader(http.StatusOK)
			w.Write([]byte(`{"predictions":[100,101,102],"p10":[90,91,92],"p90":[110,111,112],"model":"tft"}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	c := NewClient(&Config{BaseURL: srv.URL, HTTPTimeout: 2 * time.Second})
	resp, err := c.PredictTraffic(TrafficRequest{
		Lookback: make([]float64, 240), // 48*5
		Horizon:  3,
	})
	if err != nil {
		t.Fatalf("PredictTraffic: %v", err)
	}
	if len(resp.Predictions) != 3 {
		t.Errorf("expected 3 predictions, got %d", len(resp.Predictions))
	}
}

func TestAnomalyDetection(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/predict/anomaly" {
			w.WriteHeader(http.StatusOK)
			w.Write([]byte(`{"anomaly_score":0.05,"reconstruction":[1,2,3],"is_anomaly":false,"threshold":0.1}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	c := NewClient(&Config{BaseURL: srv.URL, HTTPTimeout: 2 * time.Second})
	resp, err := c.PredictAnomaly(AnomalyRequest{Window: []float64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 24}})
	if err != nil {
		t.Fatalf("PredictAnomaly: %v", err)
	}
	if resp.IsAnomaly {
		t.Error("expected no anomaly for normal window")
	}
}

func TestWAFPrediction(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/predict/waf" {
			w.WriteHeader(http.StatusOK)
			w.Write([]byte(`{"is_attack":true,"probability":0.95,"confidence":0.90}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	c := NewClient(&Config{BaseURL: srv.URL, HTTPTimeout: 2 * time.Second})
	resp, err := c.PredictWAF(WAFRequest{Request: "GET /../../../etc/passwd HTTP/1.1"})
	if err != nil {
		t.Fatalf("PredictWAF: %v", err)
	}
	if !resp.IsAttack {
		t.Error("expected attack classification for path traversal")
	}
}

func TestResourcePrediction(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/predict/resource" {
			w.WriteHeader(http.StatusOK)
			w.Write([]byte(`{"cpu_predicted":65.5,"ram_predicted":72.3}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	c := NewClient(&Config{BaseURL: srv.URL, HTTPTimeout: 2 * time.Second})
	resp, err := c.PredictResource(ResourceRequest{Features: []float64{0.5, 0.3, 0.2, 0.1, 50.0, 60.0}})
	if err != nil {
		t.Fatalf("PredictResource: %v", err)
	}
	if resp.CPUPredicted <= 0 {
		t.Errorf("expected positive CPU prediction, got %.1f", resp.CPUPredicted)
	}
}

func TestServiceUnavailable(t *testing.T) {
	c := NewClient(&Config{
		BaseURL:     "http://127.0.0.1:19999",
		HTTPTimeout: 1,
	})
	_, err := c.Health()
	if err == nil {
		t.Error("expected error for unreachable service")
	}
}

func TestServerError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		w.Write([]byte(`{"detail":"model inference failed"}`))
	}))
	defer srv.Close()

	c := NewClient(&Config{BaseURL: srv.URL, HTTPTimeout: 2 * time.Second})
	_, err := c.PredictTraffic(TrafficRequest{Lookback: []float64{0}, Horizon: 1})
	if err == nil {
		t.Error("expected error for server error response")
	}
}

func TestConcurrentRequests(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"status":"ok","models":{}}`))
	}))
	defer srv.Close()

	c := NewClient(&Config{BaseURL: srv.URL, HTTPTimeout: 2 * time.Second})

	done := make(chan bool, 10)
	for i := 0; i < 10; i++ {
		go func() {
			c.Health()
			done <- true
		}()
	}
	for i := 0; i < 10; i++ {
		<-done
	}
}

func TestBanditPrediction(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/predict/bandit" {
			w.WriteHeader(http.StatusOK)
			w.Write([]byte(`{"action":1,"action_name":"least_connections","stats":{"n_predictions":1,"n_explored":0,"exploration_rate":0,"avg_reward":0,"action_weights":[[0,0,0,0,0],[0,0,0,0,0],[0,0,0,0,0]]}}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	c := NewClient(&Config{BaseURL: srv.URL, HTTPTimeout: 2 * time.Second})
	resp, err := c.PredictBandit(BanditRequest{
		Context: []float64{0.5, 0.3, 0.8, 0.2, 0.4},
	})
	if err != nil {
		t.Fatalf("PredictBandit: %v", err)
	}
	if resp.Action != 1 {
		t.Errorf("expected action 1 (least_connections), got %d (%s)", resp.Action, resp.ActionName)
	}
	if resp.ActionName != "least_connections" {
		t.Errorf("expected least_connections, got %s", resp.ActionName)
	}
	if resp.Stats == nil {
		t.Fatal("expected stats in response")
	}
	if resp.Stats.NPredictions != 1 {
		t.Errorf("expected 1 prediction, got %d", resp.Stats.NPredictions)
	}
}

func TestBanditWithReward(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/predict/bandit" {
			w.WriteHeader(http.StatusOK)
			w.Write([]byte(`{"action":0,"action_name":"round_robin","stats":{"n_predictions":2,"n_explored":1,"exploration_rate":0.5,"avg_reward":0.85,"action_weights":[[0.01,0,0,0,0],[0,0,0,0,0],[0,0,0,0,0]]}}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	reward := 0.85
	action := 0
	c := NewClient(&Config{BaseURL: srv.URL, HTTPTimeout: 2 * time.Second})
	resp, err := c.PredictBandit(BanditRequest{
		Context:     []float64{0.5, 0.3, 0.8, 0.2, 0.4},
		Reward:      &reward,
		ActionTaken: &action,
	})
	if err != nil {
		t.Fatalf("PredictBandit: %v", err)
	}
	if resp.Action != 0 {
		t.Errorf("expected action 0 (round_robin), got %d", resp.Action)
	}
	if resp.Stats.ExplorationRate != 0.5 {
		t.Errorf("expected exploration_rate 0.5, got %.2f", resp.Stats.ExplorationRate)
	}
}

func TestBanditStats(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/bandit/stats" {
			w.WriteHeader(http.StatusOK)
			w.Write([]byte(`{"n_predictions":10,"n_explored":2,"exploration_rate":0.2,"avg_reward":0.75,"action_weights":[[0.1,0,0,0,0],[0,0,0,0,0],[0,0,0,0,0]]}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	c := NewClient(&Config{BaseURL: srv.URL, HTTPTimeout: 2 * time.Second})
	stats, err := c.BanditStats()
	if err != nil {
		t.Fatalf("BanditStats: %v", err)
	}
	if stats.NPredictions != 10 {
		t.Errorf("expected 10 predictions, got %d", stats.NPredictions)
	}
	if stats.NExplored != 2 {
		t.Errorf("expected 2 explorations, got %d", stats.NExplored)
	}
	if stats.AvgReward != 0.75 {
		t.Errorf("expected avg_reward 0.75, got %.2f", stats.AvgReward)
	}
	if len(stats.ActionWeights) != 3 {
		t.Errorf("expected 3 action weight rows, got %d", len(stats.ActionWeights))
	}
}
