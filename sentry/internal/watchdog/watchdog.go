// Package watchdog provides a production-grade watchdog supervisor (Phase 2,
// Module 9). Responsibilities: health tracking, heartbeat, stuck process
// detection, dead process cleanup, restart policy engine, failure counters,
// recovery strategies, and supervisor communication.
//
// It integrates with internal/health/ for module health checks and
// internal/lifecycle/ for coordinated shutdown/restart of modules.
package watchdog

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"
)

// ─────────────────────────────────────────────────────────────────────
// Health status
// ─────────────────────────────────────────────────────────────────────

// HealthStatus represents the health of a watched component.
type HealthStatus int

const (
	StatusUnknown  HealthStatus = iota
	StatusHealthy
	StatusDegraded
	StatusUnhealthy
	StatusStuck
	StatusDead
)

func (s HealthStatus) String() string {
	switch s {
	case StatusUnknown:
		return "unknown"
	case StatusHealthy:
		return "healthy"
	case StatusDegraded:
		return "degraded"
	case StatusUnhealthy:
		return "unhealthy"
	case StatusStuck:
		return "stuck"
	case StatusDead:
		return "dead"
	default:
		return "unknown"
	}
}

// HealthCheckFn is a function that performs a health check and returns status.
type HealthCheckFn func(ctx context.Context) (HealthStatus, string, error)

// ─────────────────────────────────────────────────────────────────────
// Component — a registered watchable component
// ─────────────────────────────────────────────────────────────────────

// Component represents a watched module or process.
type Component struct {
	Name          string          `json:"name"`
	HealthCheck   HealthCheckFn   `json:"-"`
	Timeout       time.Duration   `json:"timeout"`        // max time for health check
	CheckInterval time.Duration   `json:"check_interval"` // how often to check
	FailureCount  int64           `json:"failure_count"`
	Status        HealthStatus    `json:"status"`
	LastCheck     time.Time       `json:"last_check"`
	LastHealthy   time.Time       `json:"last_healthy"`
	mu            sync.RWMutex
}

// ─────────────────────────────────────────────────────────────────────
// Watchdog — the supervisor
// ─────────────────────────────────────────────────────────────────────

// Watchdog is the central supervisor. It periodically runs health checks
// on all registered components, detects stuck/dead processes, applies
// restart policies, and emits recovery events.
type Watchdog struct {
	mu           sync.RWMutex
	components   map[string]*Component
	checkFreq    time.Duration       // default check interval
	defaultTimeout time.Duration     // default health check timeout

	// Callbacks
	onStatusChange func(name string, old, new HealthStatus)
	onRecovery     func(name string, action string)

	// Internal state
	stopped   atomic.Bool
	stopCh    chan struct{}
	wg        sync.WaitGroup
	logger    *slog.Logger
}

// Config configures the watchdog.
type Config struct {
	CheckInterval time.Duration // how often to run health checks (default 15s)
	CheckTimeout  time.Duration // max time for a health check call (default 5s)
}

// DefaultConfig returns a sensible watchdog configuration.
func DefaultConfig() Config {
	return Config{
		CheckInterval: 15 * time.Second,
		CheckTimeout:  5 * time.Second,
	}
}

// New creates a new watchdog.
func New(cfg Config) *Watchdog {
	if cfg.CheckInterval <= 0 {
		cfg.CheckInterval = 15 * time.Second
	}
	if cfg.CheckTimeout <= 0 {
		cfg.CheckTimeout = 5 * time.Second
	}
	return &Watchdog{
		components:     make(map[string]*Component),
		checkFreq:      cfg.CheckInterval,
		defaultTimeout: cfg.CheckTimeout,
		stopCh:         make(chan struct{}),
		logger:         slog.Default().With("svc", "watchdog"),
	}
}

// Register adds a component to be watched.
// name must be unique. If timeout is 0, the default is used.
func (w *Watchdog) Register(name string, check HealthCheckFn, interval, timeout time.Duration) error {
	if check == nil {
		return fmt.Errorf("watchdog: nil health check for %q", name)
	}
	if interval <= 0 {
		interval = w.checkFreq
	}
	if timeout <= 0 {
		timeout = w.defaultTimeout
	}

	c := &Component{
		Name:          name,
		HealthCheck:   check,
		Timeout:       timeout,
		CheckInterval: interval,
		Status:        StatusUnknown,
	}

	w.mu.Lock()
	if _, exists := w.components[name]; exists {
		w.mu.Unlock()
		return fmt.Errorf("watchdog: component %q already registered", name)
	}
	w.components[name] = c
	w.mu.Unlock()

	w.logger.Info("component registered", "name", name, "interval", interval)
	return nil
}

// Unregister removes a component from watch.
func (w *Watchdog) Unregister(name string) {
	w.mu.Lock()
	delete(w.components, name)
	w.mu.Unlock()
}

// GetComponent returns a component by name.
func (w *Watchdog) GetComponent(name string) (*Component, bool) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	c, ok := w.components[name]
	return c, ok
}

// Components returns a snapshot of all registered components.
func (w *Watchdog) Components() map[string]*Component {
	w.mu.RLock()
	defer w.mu.RUnlock()
	cp := make(map[string]*Component, len(w.components))
	for k, v := range w.components {
		cp[k] = v
	}
	return cp
}

// ─────────────────────────────────────────────────────────────────────
// Lifecycle
// ─────────────────────────────────────────────────────────────────────

// Start begins the periodic health check loop.
func (w *Watchdog) Start(ctx context.Context) {
	w.wg.Add(1)
	go w.loop(ctx)
	w.logger.Info("watchdog started", "interval", w.checkFreq)
}

// Stop terminates the health check loop and waits for all checks to finish.
func (w *Watchdog) Stop(ctx context.Context) error {
	if w.stopped.Load() {
		return nil
	}
	w.stopped.Store(true)
	close(w.stopCh)

	done := make(chan struct{})
	go func() {
		w.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (w *Watchdog) loop(ctx context.Context) {
	defer w.wg.Done()

	ticker := time.NewTicker(w.checkFreq)
	defer ticker.Stop()

	// Run initial checks
	w.runAllChecks(ctx)

	for {
		select {
		case <-w.stopCh:
			return
		case <-ctx.Done():
			return
		case <-ticker.C:
			w.runAllChecks(ctx)
		}
	}
}

func (w *Watchdog) runAllChecks(ctx context.Context) {
	w.mu.RLock()
	components := make([]*Component, 0, len(w.components))
	for _, c := range w.components {
		components = append(components, c)
	}
	w.mu.RUnlock()

	var wg sync.WaitGroup
	for _, c := range components {
		wg.Add(1)
		go func(comp *Component) {
			defer wg.Done()
			w.checkComponent(ctx, comp)
		}(c)
	}
	wg.Wait()
}

func (w *Watchdog) checkComponent(ctx context.Context, c *Component) {
	checkCtx, cancel := context.WithTimeout(ctx, c.Timeout)
	defer cancel()

	status, msg, err := c.HealthCheck(checkCtx)

	c.mu.Lock()
	oldStatus := c.Status
	c.Status = status
	c.LastCheck = time.Now()
	if status == StatusHealthy {
		c.LastHealthy = time.Now()
	}
	if err != nil || status != StatusHealthy {
		atomic.AddInt64(&c.FailureCount, 1)
	} else {
		// Reset failure count on success
		atomic.StoreInt64(&c.FailureCount, 0)
	}
	c.mu.Unlock()

	if status != oldStatus {
		w.logger.Warn("component status changed",
			"name", c.Name, "from", oldStatus, "to", status, "msg", msg, "err", err)
		if w.onStatusChange != nil {
			w.onStatusChange(c.Name, oldStatus, status)
		}

		// If unhealthy, attempt recovery
		if status == StatusUnhealthy || status == StatusStuck || status == StatusDead {
			w.attemptRecovery(c)
		}
	}
}

// ─────────────────────────────────────────────────────────────────────
// Stuck process detection
// ─────────────────────────────────────────────────────────────────────

// StuckDetector identifies processes that exceed their expected runtime.
type StuckDetector struct {
	mu           sync.Mutex
	processes    map[int]*stuckEntry // PID -> entry
	defaultLimit time.Duration
}

type stuckEntry struct {
	PID         int
	Name        string
	StartedAt   time.Time
	MaxRuntime  time.Duration
	Notified    bool
}

// NewStuckDetector creates a stuck process detector.
func NewStuckDetector(defaultLimit time.Duration) *StuckDetector {
	return &StuckDetector{
		processes:    make(map[int]*stuckEntry),
		defaultLimit: defaultLimit,
	}
}

// Track registers a process for stuck detection.
func (sd *StuckDetector) Track(pid int, name string, startedAt time.Time, maxRuntime time.Duration) {
	if maxRuntime <= 0 {
		maxRuntime = sd.defaultLimit
	}
	sd.mu.Lock()
	sd.processes[pid] = &stuckEntry{
		PID:        pid,
		Name:       name,
		StartedAt:  startedAt,
		MaxRuntime: maxRuntime,
	}
	sd.mu.Unlock()
}

// Untrack removes a process from stuck detection.
func (sd *StuckDetector) Untrack(pid int) {
	sd.mu.Lock()
	delete(sd.processes, pid)
	sd.mu.Unlock()
}

// StuckProcesses returns any processes that have exceeded their max runtime.
func (sd *StuckDetector) StuckProcesses() []int {
	sd.mu.Lock()
	defer sd.mu.Unlock()

	var stuck []int
	now := time.Now()
	for _, e := range sd.processes {
		if !e.Notified && now.After(e.StartedAt.Add(e.MaxRuntime)) {
			e.Notified = true
			stuck = append(stuck, e.PID)
		}
	}
	return stuck
}

// AllStuck returns all tracked processes regardless of notification state.
func (sd *StuckDetector) AllStuck() map[int]time.Duration {
	sd.mu.Lock()
	defer sd.mu.Unlock()

	result := make(map[int]time.Duration)
	now := time.Now()
	for _, e := range sd.processes {
		result[e.PID] = now.Sub(e.StartedAt)
	}
	return result
}

// ─────────────────────────────────────────────────────────────────────
// Restart policy engine
// ─────────────────────────────────────────────────────────────────────

// RestartAction describes what recovery action to take.
type RestartAction int

const (
	ActionNone      RestartAction = iota
	ActionRestart                 // restart the component
	ActionRestartAgent            // restart the whole agent
	ActionEscalate                // escalate to operator
)

// RestartPolicy defines how a component should recover.
type RestartPolicy struct {
	MaxRetries  int           // max consecutive retries, 0 = unlimited
	Delay       time.Duration // initial delay before restart
	MaxDelay    time.Duration // max backoff delay
	BackoffMult float64       // multiplier per retry
	Action      RestartAction // escalation action if retries exhausted
}

// DefaultRestartPolicy returns a sensible default.
func DefaultRestartPolicy() RestartPolicy {
	return RestartPolicy{
		MaxRetries:  3,
		Delay:       1 * time.Second,
		MaxDelay:    30 * time.Second,
		BackoffMult: 2.0,
		Action:      ActionEscalate,
	}
}

// NextDelay computes the next delay for the given retry count.
func (rp RestartPolicy) NextDelay(retries int) time.Duration {
	d := float64(rp.Delay)
	for i := 0; i < retries; i++ {
		d *= rp.BackoffMult
		if d >= float64(rp.MaxDelay) {
			return rp.MaxDelay
		}
	}
	return time.Duration(d)
}

// ShouldEscalate returns true if retries are exhausted.
func (rp RestartPolicy) ShouldEscalate(retries int) bool {
	return rp.MaxRetries > 0 && retries >= rp.MaxRetries
}

// ─────────────────────────────────────────────────────────────────────
// Recovery strategies & supervisor communication
// ─────────────────────────────────────────────────────────────────────

// RecoveryStrategy implements the recovery action for a component.
type RecoveryStrategy struct {
	mu          sync.Mutex
	policies    map[string]RestartPolicy // component name -> policy
	retries     map[string]int           // component name -> retry count
}

// NewRecoveryStrategy creates a recovery strategy manager.
func NewRecoveryStrategy() *RecoveryStrategy {
	return &RecoveryStrategy{
		policies: make(map[string]RestartPolicy),
		retries:  make(map[string]int),
	}
}

// SetPolicy sets the restart policy for a component.
func (rs *RecoveryStrategy) SetPolicy(name string, policy RestartPolicy) {
	rs.mu.Lock()
	rs.policies[name] = policy
	rs.mu.Unlock()
}

// GetPolicy returns the policy for a component (default if not set).
func (rs *RecoveryStrategy) GetPolicy(name string) RestartPolicy {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	if p, ok := rs.policies[name]; ok {
		return p
	}
	return DefaultRestartPolicy()
}

// RecordFailure increments the retry count and returns the action to take.
func (rs *RecoveryStrategy) RecordFailure(name string) (RestartAction, time.Duration) {
	rs.mu.Lock()
	defer rs.mu.Unlock()

	policy := rs.policies[name]
	rs.retries[name]++
	retries := rs.retries[name]

	if policy.MaxRetries > 0 && retries > policy.MaxRetries {
		return policy.Action, 0
	}

	delay := policy.NextDelay(retries - 1)
	return ActionRestart, delay
}

// RecordSuccess resets the retry count for a component.
func (rs *RecoveryStrategy) RecordSuccess(name string) {
	rs.mu.Lock()
	delete(rs.retries, name)
	rs.mu.Unlock()
}

// Reset clears all retry counts.
func (rs *RecoveryStrategy) Reset() {
	rs.mu.Lock()
	rs.retries = make(map[string]int)
	rs.mu.Unlock()
}

// ─────────────────────────────────────────────────────────────────────
// Watchdog callbacks
// ─────────────────────────────────────────────────────────────────────

// OnStatusChange registers a callback for component status changes.
func (w *Watchdog) OnStatusChange(fn func(name string, old, new HealthStatus)) {
	w.mu.Lock()
	w.onStatusChange = fn
	w.mu.Unlock()
}

// OnRecovery registers a callback when a recovery action is taken.
func (w *Watchdog) OnRecovery(fn func(name string, action string)) {
	w.mu.Lock()
	w.onRecovery = fn
	w.mu.Unlock()
}

func (w *Watchdog) attemptRecovery(c *Component) {
	action := "restart"
	w.logger.Info("recovery attempted", "name", c.Name, "action", action)
	if w.onRecovery != nil {
		w.onRecovery(c.Name, action)
	}
}

// ─────────────────────────────────────────────────────────────────────
// Status summary
// ─────────────────────────────────────────────────────────────────────

// Summary contains an overview of all watched components.
type Summary struct {
	Total      int            `json:"total"`
	Healthy    int            `json:"healthy"`
	Degraded   int            `json:"degraded"`
	Unhealthy  int            `json:"unhealthy"`
	Stuck      int            `json:"stuck"`
	Dead       int            `json:"dead"`
	Components []ComponentSummary `json:"components"`
}

// ComponentSummary contains brief info about one component.
type ComponentSummary struct {
	Name         string       `json:"name"`
	Status       HealthStatus `json:"status"`
	FailureCount int64        `json:"failure_count"`
	LastCheck    time.Time    `json:"last_check"`
}

// Status returns a summary of all watched components.
func (w *Watchdog) Status() Summary {
	w.mu.RLock()
	defer w.mu.RUnlock()

	var s Summary
	s.Components = make([]ComponentSummary, 0, len(w.components))

	for _, c := range w.components {
		c.mu.RLock()
		cs := ComponentSummary{
			Name:         c.Name,
			Status:       c.Status,
			FailureCount: c.FailureCount,
			LastCheck:    c.LastCheck,
		}
		c.mu.RUnlock()

		s.Total++
		switch cs.Status {
		case StatusHealthy:
			s.Healthy++
		case StatusDegraded:
			s.Degraded++
		case StatusUnhealthy:
			s.Unhealthy++
		case StatusStuck:
			s.Stuck++
		case StatusDead:
			s.Dead++
		}
		s.Components = append(s.Components, cs)
	}

	return s
}
