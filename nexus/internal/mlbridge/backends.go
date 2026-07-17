// Package mlbridge provides Go clients for Python ML microservices and
// bridges them to the inference.Backend interface.
package mlbridge

import (
	"context"
	"fmt"
	"time"

	"github.com/omega-vps/nexus/internal/inference"
)

// AnomalyBackend wraps AnomalyClient as an inference Backend for TaskFailureRisk.
type AnomalyBackend struct {
	client *AnomalyClient
	name   string
}

func NewAnomalyBackend(client *AnomalyClient) *AnomalyBackend {
	if client == nil {
		client = NewAnomalyClient("http://127.0.0.1:9011")
	}
	return &AnomalyBackend{client: client, name: "ml-anomaly"}
}

func (b *AnomalyBackend) Name() string                    { return b.name }
func (b *AnomalyBackend) Kind() string                    { return "ml_service" }
func (b *AnomalyBackend) Available(context.Context) bool  { return b.client != nil }
func (b *AnomalyBackend) Supports(t inference.Task) bool  { return t == inference.TaskFailureRisk }

func (b *AnomalyBackend) Predict(ctx context.Context, t inference.Task, input inference.Input) (inference.Prediction, error) {
	features := inputToFeatures(input)
	result, err := b.client.Predict(features)
	if err != nil {
		return inference.Prediction{}, fmt.Errorf("anomaly backend: %w", err)
	}
	return inference.Prediction{
		Task:       t,
		Backend:    b.name,
		Score:      1 - result.AnomalyScore,
		Confidence: 1 - result.AnomalyScore,
		Reason:     fmt.Sprintf("anomaly_score=%.4f threshold=%.4f is_anomaly=%v", result.AnomalyScore, result.Threshold, result.IsAnomaly),
		CreatedAt:  time.Now(),
	}, nil
}

// TrafficBackend wraps TrafficClient for TaskLatencyForecast.
type TrafficBackend struct {
	client *TrafficClient
	name   string
}

func NewTrafficBackend(client *TrafficClient) *TrafficBackend {
	if client == nil {
		client = NewTrafficClient("http://127.0.0.1:9010")
	}
	return &TrafficBackend{client: client, name: "ml-traffic"}
}

func (b *TrafficBackend) Name() string                     { return b.name }
func (b *TrafficBackend) Kind() string                     { return "ml_service" }
func (b *TrafficBackend) Available(context.Context) bool   { return b.client != nil }
func (b *TrafficBackend) Supports(t inference.Task) bool   { return t == inference.TaskLatencyForecast }

func (b *TrafficBackend) Predict(ctx context.Context, t inference.Task, input inference.Input) (inference.Prediction, error) {
	history := make([]float64, 48)
	for i := range history {
		key := fmt.Sprintf("history_%d", i)
		if v, ok := input[key]; ok {
			history[i] = v
		} else {
			history[i] = input["ewma_latency_ms"]
		}
	}
	result, err := b.client.PredictTraffic(history, 12)
	if err != nil {
		return inference.Prediction{}, fmt.Errorf("traffic backend: %w", err)
	}
	score := 1 - result.PredictedRate
	if score < 0 {
		score = 0
	}
	return inference.Prediction{
		Task:       t,
		Backend:    b.name,
		Score:      score,
		Confidence: result.Confidence,
		Reason:     fmt.Sprintf("predicted_rate=%.2f bounds=[%.2f,%.2f]", result.PredictedRate, result.LowerBound, result.UpperBound),
		CreatedAt:  time.Now(),
	}, nil
}

// WAFBackend wraps WAFClient for TaskTransportScore.
type WAFBackend struct {
	client *WAFClient
	name   string
}

func NewWAFBackend(client *WAFClient) *WAFBackend {
	if client == nil {
		client = NewWAFClient("http://127.0.0.1:9012")
	}
	return &WAFBackend{client: client, name: "ml-waf"}
}

func (b *WAFBackend) Name() string                     { return b.name }
func (b *WAFBackend) Kind() string                     { return "ml_service" }
func (b *WAFBackend) Available(context.Context) bool    { return b.client != nil }
func (b *WAFBackend) Supports(t inference.Task) bool    { return t == inference.TaskTransportScore }

func (b *WAFBackend) Predict(ctx context.Context, t inference.Task, input inference.Input) (inference.Prediction, error) {
	features := inputToFeatures(input)
	result, err := b.client.PredictWAF(features)
	if err != nil {
		return inference.Prediction{}, fmt.Errorf("waf backend: %w", err)
	}
	var score float64
	if result.Prediction == 0 {
		score = result.Confidence
	}
	return inference.Prediction{
		Task:       t,
		Backend:    b.name,
		Score:      score,
		Confidence: result.Confidence,
		Reason:     fmt.Sprintf("waf_prediction=%d label=%s", result.Prediction, result.Label),
		CreatedAt:  time.Now(),
	}, nil
}

// ResourceBackend wraps ResourceClient for TaskPlacementScore.
type ResourceBackend struct {
	client *ResourceClient
	name   string
}

func NewResourceBackend(client *ResourceClient) *ResourceBackend {
	if client == nil {
		client = NewResourceClient("http://127.0.0.1:9013")
	}
	return &ResourceBackend{client: client, name: "ml-resource"}
}

func (b *ResourceBackend) Name() string                      { return b.name }
func (b *ResourceBackend) Kind() string                      { return "ml_service" }
func (b *ResourceBackend) Available(context.Context) bool     { return b.client != nil }
func (b *ResourceBackend) Supports(t inference.Task) bool     { return t == inference.TaskPlacementScore }

func (b *ResourceBackend) Predict(ctx context.Context, t inference.Task, input inference.Input) (inference.Prediction, error) {
	features := inputToFeatures(input)
	result, err := b.client.PredictResource(features)
	if err != nil {
		return inference.Prediction{}, fmt.Errorf("resource backend: %w", err)
	}
	avgLoad := (result.PredictedCPU + result.PredictedRAM + result.PredictedDisk) / 300.0
	score := 1 - avgLoad
	if score < 0 {
		score = 0
	}
	return inference.Prediction{
		Task:       t,
		Backend:    b.name,
		Score:      score,
		Confidence: 0.85 - avgLoad*0.3,
		Reason:     fmt.Sprintf("predicted_cpu=%.1f%% ram=%.1f%% disk=%.1f%%", result.PredictedCPU, result.PredictedRAM, result.PredictedDisk),
		CreatedAt:  time.Now(),
	}, nil
}

// BanditBackend wraps BanditClient for placement/transport.
type BanditBackend struct {
	client *BanditClient
	name   string
}

func NewBanditBackend(client *BanditClient) *BanditBackend {
	if client == nil {
		client = NewBanditClient("http://127.0.0.1:9014")
	}
	return &BanditBackend{client: client, name: "ml-bandit"}
}

func (b *BanditBackend) Name() string                       { return b.name }
func (b *BanditBackend) Kind() string                       { return "ml_service" }
func (b *BanditBackend) Available(context.Context) bool     { return b.client != nil }
func (b *BanditBackend) Supports(t inference.Task) bool     { return t == inference.TaskPlacementScore || t == inference.TaskTransportScore }

func (b *BanditBackend) Predict(ctx context.Context, t inference.Task, input inference.Input) (inference.Prediction, error) {
	contextVec := inputToFeatures(input)
	action, err := b.client.SelectAction(contextVec)
	if err != nil {
		return inference.Prediction{}, fmt.Errorf("bandit backend: %w", err)
	}
	score := float64(action.Action) / 9.0
	return inference.Prediction{
		Task:       t,
		Backend:    b.name,
		Score:      score,
		Confidence: 0.75,
		Reason:     fmt.Sprintf("bandit_selected_backend=%d", action.Action),
		CreatedAt:  time.Now(),
	}, nil
}

// inputToFeatures converts inference.Input to a 16-dim feature slice.
func inputToFeatures(in inference.Input) []float64 {
	const n = 16
	features := make([]float64, n)
	keys := []string{
		"backend_id", "cpu_percent", "ram_percent", "active_connections",
		"ewma_latency_ms", "recent_failures", "request_rate", "hour_of_day",
		"request_size_kb", "path_complexity", "backend_health_score", "last_latency_ms",
		"concurrent_requests", "disk_iowait", "network_rtt_ms", "cache_hit_rate",
	}
	defaults := []float64{0, 50, 50, 0, 100, 0, 0, 12, 4, 0.5, 1.0, 100, 0, 0, 10, 0.5}
	for i, k := range keys {
		if v, ok := in[k]; ok {
			features[i] = v
		} else {
			features[i] = defaults[i]
		}
	}
	return features
}

// RegisterMLBackends adds all available ML backends to the inference manager.
func RegisterMLBackends(m *inference.Manager, sm *ServiceManager) {
	if sm == nil { return }
	if sm.Anomaly != nil {
		m.Register(NewAnomalyBackend(sm.Anomaly), false)
	}
	if sm.Traffic != nil {
		m.Register(NewTrafficBackend(sm.Traffic), false)
	}
	if sm.WAF != nil {
		m.Register(NewWAFBackend(sm.WAF), false)
	}
	if sm.Resource != nil {
		m.Register(NewResourceBackend(sm.Resource), false)
	}
	if sm.Bandit != nil {
		m.Register(NewBanditBackend(sm.Bandit), false)
	}
}
