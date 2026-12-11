// Package supervisor provides process supervision for the Web Hosting Runtime.
//
// Detects crashed web server processes and automatically restarts them.
// This is the "crash management" layer — without it, a crashed nginx/apache
// would leave the website down until manual intervention.
package supervisor

import (
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"sync"
	"time"
)

// ── Status ──────────────────────────────────────────────────────────────────

// ProcessStatus represents the current state of a supervised process.
type ProcessStatus int

const (
	StatusStopped  ProcessStatus = iota
	StatusRunning
	StatusCrashing // repeated crashes within window
	StatusRestarting
)

func (s ProcessStatus) String() string {
	switch s {
	case StatusStopped:
		return "stopped"
	case StatusRunning:
		return "running"
	case StatusCrashing:
		return "crashing"
	case StatusRestarting:
		return "restarting"
	default:
		return "unknown"
	}
}

// ── Config ──────────────────────────────────────────────────────────────────

// Config for the process supervisor.
type Config struct {
	// MaxRestarts is the maximum number of restarts within the window before
	// the process is considered "crashing" and supervision is suspended.
	MaxRestarts int `json:"max_restarts"`

	// RestartWindow is the sliding time window for restart counting.
	RestartWindow time.Duration `json:"restart_window"`

	// RestartDelay is the delay between detecting a crash and restarting.
	RestartDelay time.Duration `json:"restart_delay"`

	// HealthCheckInterval is how often to verify the process is alive.
	HealthCheckInterval time.Duration `json:"health_check_interval"`

	// GracefulShutdownTimeout is how long to wait for graceful shutdown.
	GracefulShutdownTimeout time.Duration `json:"graceful_shutdown_timeout"`
}

// DefaultConfig returns sensible defaults for web server supervision.
func DefaultConfig() *Config {
	return &Config{
		MaxRestarts:             3,
		RestartWindow:           60 * time.Second,
		RestartDelay:            2 * time.Second,
		HealthCheckInterval:     5 * time.Second,
		GracefulShutdownTimeout: 10 * time.Second,
	}
}

// ── ProcessInfo ─────────────────────────────────────────────────────────────

// ProcessInfo describes a supervised process.
type ProcessInfo struct {
	Name            string        `json:"name"`
	Command         string        `json:"command"`
	Args            []string      `json:"args"`
	PID             int           `json:"pid"`
	Status          ProcessStatus `json:"status"`
	Uptime          time.Duration `json:"uptime"`
	RestartCount    int           `json:"restart_count"`
	LastRestart     time.Time     `json:"last_restart"`
	HealthEndpoint  string        `json:"health_endpoint,omitempty"` // HTTP health check URL
}

// HealthCheckFn is a function that checks if a process is healthy.
type HealthCheckFn func(info *ProcessInfo) bool

// ── Supervisor ──────────────────────────────────────────────────────────────

// Supervisor monitors and manages processes.
type Supervisor struct {
	mu    sync.Mutex
	cfg   *Config
	procs map[string]*ProcessInfo

	// restart timestamps for sliding window crash detection
	restartHistory []time.Time

	// For testing — overrides exec.Command
	StartProcessFn func(cmd string, args ...string) (int, error)
	StopProcessFn  func(pid int) error
	IsAliveFn      func(pid int) bool
	HealthCheckFn  HealthCheckFn

	// alerts
	onCrash   func(name string)
	onRestart func(name string)
}

// NewSupervisor creates a process supervisor.
func NewSupervisor(cfg *Config) *Supervisor {
	if cfg == nil {
		cfg = DefaultConfig()
	}
	s := &Supervisor{
		cfg:            cfg,
		procs:          make(map[string]*ProcessInfo),
		restartHistory: make([]time.Time, 0, 100),
	}
	// Production defaults
	s.StartProcessFn = func(cmd string, args ...string) (int, error) {
		c := exec.Command(cmd, args...)
		if err := c.Start(); err != nil {
			return 0, err
		}
		return c.Process.Pid, nil
	}
	s.StopProcessFn = func(pid int) error {
		p, err := os.FindProcess(pid)
		if err != nil {
			return err
		}
		return p.Signal(os.Interrupt)
	}
	s.IsAliveFn = func(pid int) bool {
		// FindProcess returns nil on Windows even if process exists.
		// On Unix, we'd send signal 0. For cross-platform compatibility,
		// we assume the process is alive until a crash is detected.
		// Callers should override this for production use.
		return true
	}
	return s
}

// Register adds a process for supervision.
func (s *Supervisor) Register(info *ProcessInfo) {
	s.mu.Lock()
	defer s.mu.Unlock()
	info.Status = StatusStopped
	s.procs[info.Name] = info
	slog.Info("Supervisor registered", "name", info.Name, "command", info.Command)
}

// Start begins a supervised process.
func (s *Supervisor) Start(name string) error {
	s.mu.Lock()
	info, ok := s.procs[name]
	s.mu.Unlock()

	if !ok {
		return fmt.Errorf("unknown process: %s", name)
	}

	pid, err := s.StartProcessFn(info.Command, info.Args...)
	if err != nil {
		return fmt.Errorf("failed to start %s: %w", name, err)
	}

	s.mu.Lock()
	info.PID = pid
	info.Status = StatusRunning
	info.LastRestart = time.Now()
	info.RestartCount++
	s.restartHistory = append(s.restartHistory, time.Now())
	s.mu.Unlock()

	slog.Info("Supervisor started", "name", name, "pid", pid)
	return nil
}

// Stop gracefully stops a supervised process.
func (s *Supervisor) Stop(name string) error {
	s.mu.Lock()
	info, ok := s.procs[name]
	s.mu.Unlock()

	if !ok {
		return fmt.Errorf("unknown process: %s", name)
	}

	if info.PID <= 0 {
		return nil // already stopped
	}

	pid := info.PID
	if err := s.StopProcessFn(pid); err != nil {
		slog.Error("Supervisor failed to stop", "name", name, "pid", pid, "err", err)
		return err
	}

	s.mu.Lock()
	info.PID = 0
	info.Status = StatusStopped
	s.mu.Unlock()

	slog.Info("Supervisor stopped", "name", name)
	return nil
}

// Status returns the status of a supervised process.
func (s *Supervisor) Status(name string) *ProcessInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.procs[name]
}

// List returns all registered processes.
func (s *Supervisor) List() []*ProcessInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	result := make([]*ProcessInfo, 0, len(s.procs))
	for _, p := range s.procs {
		result = append(result, p)
	}
	return result
}

// CheckAlive checks all processes and restarts any that have crashed.
// Returns the number of restarts performed.
func (s *Supervisor) CheckAlive() int {
	s.mu.Lock()
	infos := make([]*ProcessInfo, 0, len(s.procs))
	for _, p := range s.procs {
		infos = append(infos, p)
	}
	s.mu.Unlock()

	restarts := 0
	for _, info := range infos {
		if info.Status != StatusRunning || info.PID <= 0 {
			continue
		}

		alive := s.IsAliveFn(info.PID)

		// Optionally run HTTP health check
		if alive && s.HealthCheckFn != nil && info.HealthEndpoint != "" {
			alive = s.HealthCheckFn(info)
		}

		if !alive {
			slog.Error("Supervisor detected crash", "name", info.Name, "pid", info.PID)

			if s.onCrash != nil {
				s.onCrash(info.Name)
			}

			// Check if we're in a crash loop
			if s.isCrashLoop() {
				s.mu.Lock()
				info.Status = StatusCrashing
				s.mu.Unlock()
				slog.Error("Supervisor crash loop detected, suspending", "name", info.Name)
				continue
			}

			// Auto-restart
			time.Sleep(s.cfg.RestartDelay)
			if err := s.Start(info.Name); err != nil {
				slog.Error("Supervisor restart failed", "name", info.Name, "err", err)
				continue
			}
			restarts++

			if s.onRestart != nil {
				s.onRestart(info.Name)
			}
		}
	}

	return restarts
}

// OnCrash registers a callback for crash events.
func (s *Supervisor) OnCrash(fn func(name string)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onCrash = fn
}

// OnRestart registers a callback for restart events.
func (s *Supervisor) OnRestart(fn func(name string)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onRestart = fn
}

// Run starts the supervision loop. This is a blocking call.
func (s *Supervisor) Run(stop chan struct{}) {
	ticker := time.NewTicker(s.cfg.HealthCheckInterval)
	defer ticker.Stop()

	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			s.CheckAlive()
		}
	}
}

func (s *Supervisor) isCrashLoop() bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now()
	cutoff := now.Add(-s.cfg.RestartWindow)

	// Prune old history
	filtered := s.restartHistory[:0]
	for _, t := range s.restartHistory {
		if t.After(cutoff) {
			filtered = append(filtered, t)
		}
	}
	s.restartHistory = filtered

	return len(filtered) >= s.cfg.MaxRestarts
}
