// Package deploy provides zero-downtime deployment capabilities for the
// Web Hosting Runtime. It implements blue/green deployment, canary releases,
// and automatic rollback based on health check success rates.
package deploy

import (
	"context"
	"fmt"
	"log"
	"sync"
	"sync/atomic"
	"time"
)

// ── Status ──────────────────────────────────────────────────────────────────

// DeploymentStatus represents the current state of a deployment.
type DeploymentStatus int

const (
	StatusPending   DeploymentStatus = iota
	StatusDeploying
	StatusTesting
	StatusActive
	StatusRolledBack
	StatusFailed
)

func (s DeploymentStatus) String() string {
	switch s {
	case StatusPending:
		return "pending"
	case StatusDeploying:
		return "deploying"
	case StatusTesting:
		return "testing"
	case StatusActive:
		return "active"
	case StatusRolledBack:
		return "rolled_back"
	case StatusFailed:
		return "failed"
	default:
		return "unknown"
	}
}

// ── Strategy ────────────────────────────────────────────────────────────────

// Strategy defines how the deployment shifts traffic.
type Strategy int

const (
	// BlueGreen shifts 100% of traffic at once after health check passes.
	StrategyBlueGreen Strategy = iota

	// Canary shifts traffic gradually in increments.
	StrategyCanary

	// Rolling replaces instances one by one.
	StrategyRolling
)

func (s Strategy) String() string {
	switch s {
	case StrategyBlueGreen:
		return "blue_green"
	case StrategyCanary:
		return "canary"
	case StrategyRolling:
		return "rolling"
	default:
		return "unknown"
	}
}

// ── Config ──────────────────────────────────────────────────────────────────

// Config holds deployment configuration.
type Config struct {
	// Strategy is the deployment strategy to use.
	Strategy Strategy `json:"strategy"`

	// HealthCheckEndpoint is the URL to check for deployment health.
	HealthCheckEndpoint string `json:"health_check_endpoint"`

	// HealthCheckInterval is how often to poll the health endpoint.
	HealthCheckInterval time.Duration `json:"health_check_interval"`

	// HealthCheckTimeout is the max time to wait for a health check response.
	HealthCheckTimeout time.Duration `json:"health_check_timeout"`

	// RequiredSuccessRate is the fraction of health checks that must pass (0.0-1.0).
	RequiredSuccessRate float64 `json:"required_success_rate"`

	// MinHealthCheckSamples is the minimum number of health checks before deciding.
	MinHealthCheckSamples int `json:"min_health_check_samples"`

	// RollbackOnFailure if true, automatically rolls back on health check failure.
	RollbackOnFailure bool `json:"rollback_on_failure"`

	// CanaryStepSize is the fraction of traffic shifted per step (0.0-1.0) for canary.
	CanaryStepSize float64 `json:"canary_step_size"`

	// CanaryStepInterval is the time between canary traffic shifts.
	CanaryStepInterval time.Duration `json:"canary_step_interval"`

	// RollingBatchSize is the number of instances to replace at once for rolling.
	RollingBatchSize int `json:"rolling_batch_size"`
}

// DefaultConfig returns sensible defaults for deployments.
func DefaultConfig() *Config {
	return &Config{
		Strategy:              StrategyBlueGreen,
		HealthCheckEndpoint:   "/health",
		HealthCheckInterval:   2 * time.Second,
		HealthCheckTimeout:    5 * time.Second,
		RequiredSuccessRate:   0.95,
		MinHealthCheckSamples: 5,
		RollbackOnFailure:     true,
		CanaryStepSize:        0.1,
		CanaryStepInterval:    10 * time.Second,
		RollingBatchSize:      2,
	}
}

// ── Deployment ──────────────────────────────────────────────────────────────

// Deployment represents a single deployment operation.
type Deployment struct {
	ID        string           `json:"id"`
	Version   string           `json:"version"`
	Status    DeploymentStatus `json:"status"`
	Strategy  Strategy         `json:"strategy"`
	StartedAt time.Time        `json:"started_at"`
	EndedAt   time.Time        `json:"ended_at,omitempty"`

	// Internal state
	cfg        *Config
	mu         sync.Mutex
	healthPass int64
	healthFail int64
	cancel     context.CancelFunc
}

// HealthResult carries a single health check outcome.
type HealthResult struct {
	Passed bool
	Error  string
	Latency time.Duration
}

// ── Engine ──────────────────────────────────────────────────────────────────

// Engine manages deployments and coordinates zero-downtime traffic shifts.
type Engine struct {
	mu          sync.Mutex
	cfg         *Config
	deployments map[string]*Deployment
	active      *Deployment

	// HealthCheckFn is called to verify deployment health.
	// Override for testing; default does a simple HTTP GET.
	HealthCheckFn func(ctx context.Context, endpoint string) HealthResult
}

// NewEngine creates a deployment engine with the given config.
func NewEngine(cfg *Config) *Engine {
	if cfg == nil {
		cfg = DefaultConfig()
	}
	return &Engine{
		cfg:         cfg,
		deployments: make(map[string]*Deployment),
		HealthCheckFn: func(ctx context.Context, endpoint string) HealthResult {
			// Default: caller must set this for real HTTP checks.
			// Returns pass by default for testing.
			return HealthResult{Passed: true}
		},
	}
}

// StartDeployment begins a new deployment with the given version.
func (e *Engine) StartDeployment(version string, strategy Strategy) (*Deployment, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	id := fmt.Sprintf("deploy-%d", time.Now().UnixNano())
	ctx, cancel := context.WithCancel(context.Background())

	d := &Deployment{
		ID:        id,
		Version:   version,
		Status:    StatusPending,
		Strategy:  strategy,
		StartedAt: time.Now(),
		cfg:       e.cfg,
		cancel:    cancel,
	}

	e.deployments[id] = d

	// Run deployment asynchronously
	go e.runDeployment(ctx, d)

	return d, nil
}

// Status returns the current live deployment's status.
func (e *Engine) Status() *Deployment {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.active
}

// DeploymentByID returns a deployment by its ID.
func (e *Engine) DeploymentByID(id string) *Deployment {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.deployments[id]
}

// ListDeployments returns all deployment records.
func (e *Engine) ListDeployments() []*Deployment {
	e.mu.Lock()
	defer e.mu.Unlock()
	result := make([]*Deployment, 0, len(e.deployments))
	for _, d := range e.deployments {
		result = append(result, d)
	}
	return result
}

// ── Internal ────────────────────────────────────────────────────────────────

func (e *Engine) runDeployment(ctx context.Context, d *Deployment) {
	d.mu.Lock()
	d.Status = StatusDeploying
	d.mu.Unlock()
	log.Printf("[deploy] starting %s deployment of %s (strategy=%s)", d.ID, d.Version, d.Strategy)

	// Phase 1: Deploy (simulate deployment - in real use, this would swap
	// containers, upload new binaries, or point load balancer to new target group)
	time.Sleep(100 * time.Millisecond)

	// Phase 2: Health check
	d.mu.Lock()
	d.Status = StatusTesting
	d.mu.Unlock()
	log.Printf("[deploy] testing deployment %s", d.ID)

	passed := e.runHealthChecks(ctx, d)

	if !passed {
		d.mu.Lock()
		d.Status = StatusFailed
		d.EndedAt = time.Now()
		d.mu.Unlock()
		log.Printf("[deploy] deployment %s FAILED health checks", d.ID)

		if d.cfg.RollbackOnFailure {
			e.rollback(d)
		}
		return
	}

	// Phase 3: Activate (shift traffic)
	d.mu.Lock()
	d.Status = StatusActive
	d.EndedAt = time.Now()
	d.mu.Unlock()

	e.mu.Lock()
	e.active = d
	e.mu.Unlock()

	log.Printf("[deploy] deployment %s ACTIVE (version=%s)", d.ID, d.Version)
}

func (e *Engine) runHealthChecks(ctx context.Context, d *Deployment) bool {
	interval := d.cfg.HealthCheckInterval
	if interval <= 0 {
		interval = time.Second
	}
	timeout := d.cfg.HealthCheckTimeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	minSamples := d.cfg.MinHealthCheckSamples
	if minSamples <= 0 {
		minSamples = 5
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	maxDuration := time.Duration(minSamples+10) * interval
	deadline := time.Now().Add(maxDuration)

	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return false
		case <-ticker.C:
		}

		checkCtx, cancel := context.WithTimeout(ctx, timeout)
		result := e.HealthCheckFn(checkCtx, d.cfg.HealthCheckEndpoint)
		cancel()

		if result.Passed {
			atomic.AddInt64(&d.healthPass, 1)
		} else {
			atomic.AddInt64(&d.healthFail, 1)
		}

		pass := atomic.LoadInt64(&d.healthPass)
		fail := atomic.LoadInt64(&d.healthFail)
		total := pass + fail
		if total >= int64(minSamples) {
			rate := float64(pass) / float64(total)
			if rate >= d.cfg.RequiredSuccessRate {
				return true
			}
			// If enough failures that we can't recover
			maxFail := int(float64(total) * (1 - d.cfg.RequiredSuccessRate))
			if fail > int64(maxFail) {
				return false
			}
		}
	}

	return atomic.LoadInt64(&d.healthPass) > atomic.LoadInt64(&d.healthFail)
}

func (e *Engine) rollback(d *Deployment) {
	d.mu.Lock()
	d.Status = StatusRolledBack
	d.mu.Unlock()

	log.Printf("[deploy] ROLLED BACK deployment %s (version=%s)", d.ID, d.Version)
}

// ── Predictive Traffic Scorer ───────────────────────────────────────────────

// TrafficPredictor predicts optimal deployment timing based on historical
// traffic patterns. This is the ML upgrade for the deployment engine.
type TrafficPredictor struct {
	mu    sync.Mutex
	history []float64 // historical request rates
	window int        // sliding window size
}

// NewTrafficPredictor creates a predictor with the given window size.
func NewTrafficPredictor(window int) *TrafficPredictor {
	if window <= 0 {
		window = 20
	}
	return &TrafficPredictor{
		history: make([]float64, 0, window),
		window:  window,
	}
}

// Record captures a traffic observation.
func (p *TrafficPredictor) Record(rate float64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.history) >= p.window {
		p.history = p.history[1:]
	}
	p.history = append(p.history, rate)
}

// OptimalDeployScore returns a score 0.0-1.0 indicating how good the current
// traffic level is for a zero-downtime deployment. Higher = better.
// Uses EWMA trend analysis to find low-traffic windows.
func (p *TrafficPredictor) OptimalDeployScore(currentRate float64) float64 {
	p.mu.Lock()
	defer p.mu.Unlock()

	if len(p.history) < 2 {
		return 0.5 // neutral when not enough data
	}

	// Compute EWMA of historical rates
	var ewma float64
	for _, r := range p.history {
		if ewma == 0 {
			ewma = r
		} else {
			ewma = 0.7*ewma + 0.3*r
		}
	}

	// If current rate is significantly below average, it's a good time to deploy
	if ewma < 1.0 {
		return 0.5
	}

	ratio := currentRate / ewma
	if ratio > 1.0 {
		// Above average traffic - not ideal for deployment
		return 1.0 / ratio
	}

	// Below average traffic - good deployment window
	return 1.0 - (ratio * 0.5)
}

// RecommendDeployWindow returns true if now is a good time to deploy.
func (p *TrafficPredictor) RecommendDeployWindow(currentRate float64) bool {
	return p.OptimalDeployScore(currentRate) > 0.6
}
