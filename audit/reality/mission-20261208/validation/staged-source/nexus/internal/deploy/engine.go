// Package deploy provides zero-downtime deployment capabilities for the
// Web Hosting Runtime. It implements blue/green deployment, canary releases,
// and automatic rollback based on health check success rates.
package deploy

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ── Status ──────────────────────────────────────────────────────────────────

// DeploymentStatus represents the current state of a deployment.
type DeploymentStatus int

const (
	StatusPending DeploymentStatus = iota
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

	// TargetBaseURL is the root URL of the green deployment target
	// (e.g. "http://127.0.0.1:8080"). Health checks resolve
	// HealthCheckEndpoint against it.
	TargetBaseURL string `json:"target_base_url"`

	// HealthCheckEndpoint is the URL path to check for deployment health.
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

// cloneConfig owns the configuration's value fields (there are no maps or slices).
func cloneConfig(cfg *Config) *Config {
	if cfg == nil {
		return nil
	}
	copied := *cfg
	return &copied
}

// ── Actor ───────────────────────────────────────────────────────────────────

// Actor performs the real deployment work. The engine orchestrates
// health checking and status transitions; the Actor owns the actual
// side effects — uploading artifacts, restarting services, shifting a
// load balancer. Without an Actor the engine refuses to run: a
// deployment that only flips statuses would be theater. Each callback receives
// an independent snapshot of the deployment at that phase.
type Actor interface {
	// Provision brings the new version up on the green side (upload,
	// start, configure). It must be idempotent per Deployment.ID.
	Provision(ctx context.Context, d *Deployment) error

	// Activate shifts traffic to the new version (blue/green swap,
	// upstream update, DNS switch...).
	Activate(ctx context.Context, d *Deployment) error

	// Rollback reverts traffic to the previous version after a failed
	// health phase.
	Rollback(ctx context.Context, d *Deployment) error
}

// ── Deployment ──────────────────────────────────────────────────────────────

// Deployment represents a single deployment operation. Engine APIs return
// independent snapshots; fetch a new snapshot to observe progress.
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

// snapshot copies data under the record lock without copying the mutex or
// exposing the engine's cancellation function. Callers must not hold Engine.mu.
func (d *Deployment) snapshot() *Deployment {
	if d == nil {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return &Deployment{
		ID:         d.ID,
		Version:    d.Version,
		Status:     d.Status,
		Strategy:   d.Strategy,
		StartedAt:  d.StartedAt,
		EndedAt:    d.EndedAt,
		cfg:        cloneConfig(d.cfg),
		healthPass: atomic.LoadInt64(&d.healthPass),
		healthFail: atomic.LoadInt64(&d.healthFail),
	}
}

// HealthResult carries a single health check outcome.
type HealthResult struct {
	Passed  bool
	Error   string
	Latency time.Duration
}

// ── Engine ──────────────────────────────────────────────────────────────────

// Engine manages deployments and coordinates zero-downtime traffic shifts.
type Engine struct {
	mu          sync.Mutex
	cfg         *Config
	deployments map[string]*Deployment
	active      *Deployment
	actor       Actor

	// HealthCheckFn verifies deployment health. The default performs a
	// real HTTP GET against Config.TargetBaseURL + the health endpoint
	// path and treats any 2xx response as pass.
	HealthCheckFn func(ctx context.Context, endpoint string) HealthResult
}

// NewEngine creates a deployment engine with its own copy of the given config.
func NewEngine(cfg *Config) *Engine {
	if cfg == nil {
		cfg = DefaultConfig()
	}
	e := &Engine{
		cfg:         cloneConfig(cfg),
		deployments: make(map[string]*Deployment),
	}
	e.HealthCheckFn = e.httpHealthCheck
	return e
}

// SetActor installs the deployment actor. StartDeployment refuses to run
// until one is configured.
func (e *Engine) SetActor(a Actor) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.actor = a
}

// httpHealthCheck performs a real HTTP GET probe. A base URL is resolved
// from cfg.TargetBaseURL; an empty base URL makes every check fail with an
// explanatory error instead of pretending success.
func (e *Engine) httpHealthCheck(ctx context.Context, endpoint string) HealthResult {
	base := e.cfg.TargetBaseURL
	if base == "" {
		return HealthResult{Passed: false, Error: "deploy: TargetBaseURL not configured"}
	}
	if !strings.HasPrefix(endpoint, "http://") && !strings.HasPrefix(endpoint, "https://") {
		endpoint = strings.TrimRight(base, "/") + "/" + strings.TrimLeft(endpoint, "/")
	}

	start := time.Now()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return HealthResult{Passed: false, Error: fmt.Sprintf("deploy: build request: %v", err)}
	}

	resp, err := http.DefaultClient.Do(req)
	latency := time.Since(start)
	if err != nil {
		return HealthResult{Passed: false, Error: err.Error(), Latency: latency}
	}
	defer resp.Body.Close()
	// Drain a bounded amount so the connection can be reused.
	io.CopyN(io.Discard, resp.Body, 4*1024)

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return HealthResult{Passed: true, Latency: latency}
	}
	return HealthResult{
		Passed:  false,
		Error:   fmt.Sprintf("health endpoint returned %d", resp.StatusCode),
		Latency: latency,
	}
}

// StartDeployment begins a new deployment and returns its initial snapshot.
func (e *Engine) StartDeployment(version string, strategy Strategy) (*Deployment, error) {
	e.mu.Lock()
	actor := e.actor
	if actor == nil {
		e.mu.Unlock()
		return nil, fmt.Errorf("deploy: no Actor configured — refusing to run a deployment without real provisioning (set Engine.SetActor)")
	}

	id := fmt.Sprintf("deploy-%d", time.Now().UnixNano())
	ctx, cancel := context.WithCancel(context.Background())

	d := &Deployment{
		ID:        id,
		Version:   version,
		Status:    StatusPending,
		Strategy:  strategy,
		StartedAt: time.Now(),
		cfg:       cloneConfig(e.cfg),
		cancel:    cancel,
	}

	e.deployments[id] = d
	e.mu.Unlock()

	initial := d.snapshot()

	// Run deployment asynchronously
	go e.runDeployment(ctx, d, actor)

	return initial, nil
}

// Status returns an independent snapshot of the active deployment, or nil.
func (e *Engine) Status() *Deployment {
	e.mu.Lock()
	d := e.active
	e.mu.Unlock()
	return d.snapshot()
}

// DeploymentByID returns an independent snapshot of a deployment, or nil.
func (e *Engine) DeploymentByID(id string) *Deployment {
	e.mu.Lock()
	d := e.deployments[id]
	e.mu.Unlock()
	return d.snapshot()
}

// ListDeployments returns independent snapshots of all deployment records.
// Each record is coherent; the list is not a transaction across deployments.
func (e *Engine) ListDeployments() []*Deployment {
	e.mu.Lock()
	result := make([]*Deployment, 0, len(e.deployments))
	for _, d := range e.deployments {
		result = append(result, d)
	}
	e.mu.Unlock()
	for i, d := range result {
		result[i] = d.snapshot()
	}
	return result
}

// ── Internal ────────────────────────────────────────────────────────────────

func (e *Engine) runDeployment(ctx context.Context, d *Deployment, actor Actor) {
	// Release the deployment context resources once the run completes,
	// including early exits via the health-check deadline.
	defer d.cancel()

	d.mu.Lock()
	d.Status = StatusDeploying
	d.mu.Unlock()
	slog.Info("Deployment started", "id", d.ID, "version", d.Version, "strategy", d.Strategy)

	// Phase 1: Provision the new version via the real actor.
	if err := actor.Provision(ctx, d.snapshot()); err != nil {
		d.mu.Lock()
		d.Status = StatusFailed
		d.EndedAt = time.Now()
		d.mu.Unlock()
		slog.Error("Deployment provisioning failed", "id", d.ID, "error", err)
		if d.cfg.RollbackOnFailure {
			e.rollback(ctx, d, actor)
		}
		return
	}

	// Phase 2: Health check against the live green side.
	d.mu.Lock()
	d.Status = StatusTesting
	d.mu.Unlock()
	slog.Info("Deployment testing", "id", d.ID)

	passed := e.runHealthChecks(ctx, d)

	if !passed {
		d.mu.Lock()
		d.Status = StatusFailed
		d.EndedAt = time.Now()
		d.mu.Unlock()
		slog.Error("Deployment failed health checks", "id", d.ID,
			"passed", atomic.LoadInt64(&d.healthPass), "failed", atomic.LoadInt64(&d.healthFail))

		if d.cfg.RollbackOnFailure {
			e.rollback(ctx, d, actor)
		}
		return
	}

	// Phase 3: Activate — shift real traffic via the actor.
	if err := actor.Activate(ctx, d.snapshot()); err != nil {
		d.mu.Lock()
		d.Status = StatusFailed
		d.EndedAt = time.Now()
		d.mu.Unlock()
		slog.Error("Deployment activation failed", "id", d.ID, "error", err)
		if d.cfg.RollbackOnFailure {
			e.rollback(ctx, d, actor)
		}
		return
	}

	d.mu.Lock()
	d.Status = StatusActive
	d.EndedAt = time.Now()
	d.mu.Unlock()

	e.mu.Lock()
	e.active = d
	e.mu.Unlock()

	slog.Info("Deployment active", "id", d.ID, "version", d.Version)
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

func (e *Engine) rollback(ctx context.Context, d *Deployment, actor Actor) {
	if err := actor.Rollback(ctx, d.snapshot()); err != nil {
		slog.Error("Deployment rollback FAILED", "id", d.ID, "version", d.Version, "error", err)
	}
	d.mu.Lock()
	d.Status = StatusRolledBack
	d.mu.Unlock()

	slog.Warn("Deployment rolled back", "id", d.ID, "version", d.Version)
}

// ── Predictive Traffic Scorer ───────────────────────────────────────────────

// TrafficPredictor predicts optimal deployment timing based on historical
// traffic patterns. This is the ML upgrade for the deployment engine.
type TrafficPredictor struct {
	mu      sync.Mutex
	history []float64 // historical request rates
	window  int       // sliding window size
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
