package autoscaler

import (
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/omega-vps/nexus/internal/mlbridge"
)

// LoadSample is a single measurement of resource usage.
type LoadSample struct {
	Timestamp    time.Time
	CPUPercent   float64
	RAMPercent   float64
	Connections  int
	RequestRate  float64
	LatencyP99Ms float64
}

// ScalingPolicy defines how the autoscaler makes decisions.
type ScalingPolicy struct {
	MinNodes         int
	MaxNodes         int
	ScaleUpThr       float64
	ScaleDownThr     float64
	Cooldown         time.Duration
	Lookback         time.Duration
	PredictionWindow time.Duration
	StepSize         int
}

func DefaultPolicy() ScalingPolicy {
	return ScalingPolicy{
		MinNodes: 2, MaxNodes: 20,
		ScaleUpThr: 70.0, ScaleDownThr: 30.0,
		Cooldown: 2 * time.Minute, PredictionWindow: 15 * time.Minute,
		StepSize: 1,
	}
}

// Decision represents a scaling action.
type Decision struct {
	Action       string
	CurrentNodes int
	TargetNodes  int
	Reason       string
	PredictedCPU float64
	Confidence   float64
	Timestamp    time.Time
}

// Autoscaler drives ML-powered predictive scaling decisions.
type Autoscaler struct {
	mu           sync.Mutex
	mlClient     *mlbridge.Client
	samples      []LoadSample
	policy       ScalingPolicy
	currentNodes int
	lastAction   time.Time
	decisions    []Decision
}

func (a *Autoscaler) SetMLClient(client *mlbridge.Client) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.mlClient = client
}

func NewAutoscaler(policy ScalingPolicy, initialNodes int) *Autoscaler {
	return &Autoscaler{
		policy:       policy,
		currentNodes: initialNodes,
		lastAction:   time.Now().Add(-policy.Cooldown),
		decisions:    make([]Decision, 0, 100),
	}
}

func (a *Autoscaler) mlPredict() (predictedRate, confidence float64, err error) {
	if a.mlClient == nil {
		return 0, 0, fmt.Errorf("no ml client")
	}
	history := make([]float64, 48)
	for i := range history {
		idx := len(a.samples) - 48 + i
		if idx >= 0 && idx < len(a.samples) {
			history[i] = a.samples[idx].RequestRate
		}
	}
	if len(a.samples) > 0 {
		last := a.samples[len(a.samples)-1].RequestRate
		for i := range history {
			if history[i] == 0 {
				history[i] = last
			}
		}
	}
	resp, err := a.mlClient.PredictTraffic(mlbridge.TrafficRequest{
		Lookback: history,
		Horizon:  12,
	})
	if err != nil {
		return 0, 0, fmt.Errorf("ml predict: %w", err)
	}
	if len(resp.Predictions) == 0 {
		return 0, 0, fmt.Errorf("ml predict: empty predictions")
	}
	rate := resp.Predictions[0]
	conf := 0.85
	if len(resp.P90) > 0 && len(resp.P10) > 0 && rate != 0 {
		interval := resp.P90[0] - resp.P10[0]
		conf = 1 - interval/(2*rate)
		if conf < 0 {
			conf = 0
		}
		if conf > 1 {
			conf = 1
		}
	}
	return rate, conf, nil
}

func (a *Autoscaler) RecordLoad(s LoadSample) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.samples = append(a.samples, s)
	if len(a.samples) > 1000 {
		a.samples = a.samples[1:]
	}
}

func (a *Autoscaler) Evaluate() *Decision {
	a.mu.Lock()
	defer a.mu.Unlock()

	var predictedCPU, confidence float64

	if a.mlClient != nil {
		rate, conf, err := a.mlPredict()
		if err == nil {
			predictedCPU = rate
			confidence = conf
		} else {
			slog.Warn("[Autoscaler] ML prediction failed, using fallback", "err", err)
		}
	}

	if a.mlClient == nil || confidence == 0 {
		if len(a.samples) > 0 {
			last := a.samples[len(a.samples)-1]
			predictedCPU = last.CPUPercent
			confidence = 0.5
		} else {
			return &Decision{
				Action: "none", CurrentNodes: a.currentNodes,
				TargetNodes: a.currentNodes, Reason: "no data and no ML service",
				Timestamp: time.Now(),
			}
		}
	}

	if time.Since(a.lastAction) < a.policy.Cooldown {
		return &Decision{
			Action: "none", CurrentNodes: a.currentNodes,
			TargetNodes: a.currentNodes, Reason: "cooldown active",
			PredictedCPU: predictedCPU, Confidence: confidence,
			Timestamp: time.Now(),
		}
	}

	if a.currentNodes >= a.policy.MaxNodes && predictedCPU > a.policy.ScaleUpThr {
		return &Decision{
			Action: "none", CurrentNodes: a.currentNodes,
			TargetNodes: a.currentNodes, Reason: "at max capacity",
			PredictedCPU: predictedCPU, Confidence: confidence,
			Timestamp: time.Now(),
		}
	}

	if a.currentNodes <= a.policy.MinNodes && predictedCPU < a.policy.ScaleDownThr {
		return &Decision{
			Action: "none", CurrentNodes: a.currentNodes,
			TargetNodes: a.currentNodes, Reason: "at min capacity",
			PredictedCPU: predictedCPU, Confidence: confidence,
			Timestamp: time.Now(),
		}
	}

	decision := &Decision{
		CurrentNodes: a.currentNodes,
		PredictedCPU: predictedCPU,
		Confidence:   confidence,
		Timestamp:    time.Now(),
	}

	if predictedCPU > a.policy.ScaleUpThr {
		target := a.currentNodes + a.policy.StepSize
		if target > a.policy.MaxNodes {
			target = a.policy.MaxNodes
		}
		decision.Action = "scale_up"
		decision.TargetNodes = target
		decision.Reason = fmt.Sprintf("predicted CPU %.1f%% > threshold %.0f%%", predictedCPU, a.policy.ScaleUpThr)
		a.currentNodes = target
		a.lastAction = time.Now()
	} else if predictedCPU < a.policy.ScaleDownThr {
		target := a.currentNodes - a.policy.StepSize
		if target < a.policy.MinNodes {
			target = a.policy.MinNodes
		}
		decision.Action = "scale_down"
		decision.TargetNodes = target
		decision.Reason = fmt.Sprintf("predicted CPU %.1f%% < threshold %.0f%%", predictedCPU, a.policy.ScaleDownThr)
		a.currentNodes = target
		a.lastAction = time.Now()
	} else {
		decision.Action = "none"
		decision.TargetNodes = a.currentNodes
		decision.Reason = "within normal range"
	}

	a.decisions = append(a.decisions, *decision)
	if len(a.decisions) > 1000 {
		a.decisions = a.decisions[1:]
	}

	slog.Info("[Autoscaler] scaling decision",
		"action", decision.Action,
		"from", decision.CurrentNodes,
		"to", decision.TargetNodes,
		"cpu", predictedCPU,
		"confidence", confidence)

	return decision
}

func (a *Autoscaler) SetPolicy(p ScalingPolicy) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.policy = p
}

func (a *Autoscaler) CurrentNodes() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.currentNodes
}

func (a *Autoscaler) RecentDecisions(n int) []Decision {
	a.mu.Lock()
	defer a.mu.Unlock()
	if n > len(a.decisions) {
		n = len(a.decisions)
	}
	return a.decisions[len(a.decisions)-n:]
}
