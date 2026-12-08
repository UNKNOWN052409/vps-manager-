// Package executor — Process Runtime Extension (Phase 2, Module 1).
//
// This file extends the Phase 1 executor with process groups, restart
// policies, zombie detection, auto-cleanup, ownership, metadata, and
// state-transition FSM. It does NOT modify the existing ManagerImpl
// or interfaces — it adds new types and attaches them via the same
// ManagerImpl struct (adds optional fields).
package executor

import (
	"context"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ─────────────────────────────────────────────────────────────────────
// RestartPolicy — when and how to restart a process
// ─────────────────────────────────────────────────────────────────────

// RestartPolicy defines the restart strategy for a process or group.
type RestartPolicy int

const (
	RestartPolicyNever              RestartPolicy = iota // Never restart (default)
	RestartPolicyOnFailure                               // Restart only on non-zero exit
	RestartPolicyAlways                                  // Always restart regardless of exit
	RestartPolicyExponentialBackoff                      // Restart with exponential backoff, capped
)

// RestartStrategy configures how to restart.
type RestartStrategy struct {
	Policy      RestartPolicy `json:"policy"`
	MaxRetries  int           `json:"max_retries"`  // 0 = unlimited
	Delay       time.Duration `json:"delay"`        // initial delay (default 1s)
	MaxDelay    time.Duration `json:"max_delay"`    // max backoff (default 5min)
	BackoffMult float64       `json:"backoff_mult"` // multiplier per retry (default 2.0)
}

// DefaultRestartStrategy returns a sensible default.
func DefaultRestartStrategy() RestartStrategy {
	return RestartStrategy{
		Policy:      RestartPolicyNever,
		MaxRetries:  3,
		Delay:       1 * time.Second,
		MaxDelay:    5 * time.Minute,
		BackoffMult: 2.0,
	}
}

// NextDelay computes the next backoff delay given the retry count.
func (rs RestartStrategy) NextDelay(retryCount int) time.Duration {
	if rs.Policy != RestartPolicyExponentialBackoff {
		return rs.Delay
	}
	d := float64(rs.Delay)
	for i := 0; i < retryCount; i++ {
		d *= rs.BackoffMult
		if d >= float64(rs.MaxDelay) {
			return rs.MaxDelay
		}
	}
	return time.Duration(d)
}

// ShouldRestart returns true if a restart is permitted given exit code and retry count.
func (rs RestartStrategy) ShouldRestart(exitCode int, retryCount int) bool {
	switch rs.Policy {
	case RestartPolicyNever:
		return false
	case RestartPolicyAlways:
		return rs.MaxRetries <= 0 || retryCount < rs.MaxRetries
	case RestartPolicyOnFailure:
		return exitCode != 0 && (rs.MaxRetries <= 0 || retryCount < rs.MaxRetries)
	case RestartPolicyExponentialBackoff:
		return rs.MaxRetries <= 0 || retryCount < rs.MaxRetries
	default:
		return false
	}
}

// RestartPolicyFromString parses a policy name.
func RestartPolicyFromString(s string) (RestartPolicy, error) {
	switch strings.ToLower(s) {
	case "never":
		return RestartPolicyNever, nil
	case "onfailure":
		return RestartPolicyOnFailure, nil
	case "always":
		return RestartPolicyAlways, nil
	case "exponentialbackoff", "expbackoff":
		return RestartPolicyExponentialBackoff, nil
	default:
		return RestartPolicyNever, fmt.Errorf("executor: unknown restart policy: %s", s)
	}
}

// ─────────────────────────────────────────────────────────────────────
// ProcessMeta — extended metadata for a managed process
// ─────────────────────────────────────────────────────────────────────

// ProcessMeta holds extended process metadata beyond the base Process struct.
type ProcessMeta struct {
	ID           int               `json:"id"`
	Command      string            `json:"command,omitempty"` // required for real restarts
	Args         []string          `json:"args,omitempty"`
	Env          map[string]string `json:"env,omitempty"`
	WorkDir      string            `json:"work_dir,omitempty"`
	Owner        string            `json:"owner,omitempty"` // user name
	Group        string            `json:"group,omitempty"` // group name
	Labels       map[string]string `json:"labels,omitempty"`
	Restart      RestartStrategy   `json:"restart,omitempty"`
	RetryCount   int               `json:"retry_count"`
	Deadline     time.Time         `json:"deadline,omitempty"`
	ProcessGroup int               `json:"process_group,omitempty"` // group ID
	CreatedBy    string            `json:"created_by,omitempty"`    // e.g., "task_engine", "cli"
	ExitHistory  []ExitRecord      `json:"exit_history,omitempty"`
}

// snapshotProcessMeta copies every mutable field. Callers must own meta or hold pr.mu.
func snapshotProcessMeta(meta *ProcessMeta) *ProcessMeta {
	if meta == nil {
		return nil
	}
	snapshot := *meta
	if meta.Args != nil {
		snapshot.Args = make([]string, len(meta.Args))
		copy(snapshot.Args, meta.Args)
	}
	if meta.Env != nil {
		snapshot.Env = make(map[string]string, len(meta.Env))
		for key, value := range meta.Env {
			snapshot.Env[key] = value
		}
	}
	if meta.Labels != nil {
		snapshot.Labels = make(map[string]string, len(meta.Labels))
		for key, value := range meta.Labels {
			snapshot.Labels[key] = value
		}
	}
	if meta.ExitHistory != nil {
		snapshot.ExitHistory = make([]ExitRecord, len(meta.ExitHistory))
		copy(snapshot.ExitHistory, meta.ExitHistory)
	}
	return &snapshot
}

// ExitRecord captures a single exit event.
type ExitRecord struct {
	ExitedAt time.Time `json:"exited_at"`
	ExitCode int       `json:"exit_code"`
	Reason   string    `json:"reason,omitempty"`
}

// ─────────────────────────────────────────────────────────────────────
// ProcessGroup — a named group of managed processes
// ─────────────────────────────────────────────────────────────────────

// ProcessGroup represents a group of related processes with shared lifecycle.
type ProcessGroup struct {
	ID        int             `json:"id"`
	Name      string          `json:"name"`
	Processes map[int]int     `json:"-"` // managed PID -> process ID
	CreatedAt time.Time       `json:"created_at"`
	Strategy  RestartStrategy `json:"restart_strategy"`
	mu        sync.RWMutex
}

// NewProcessGroup creates a new process group.
func NewProcessGroup(id int, name string) *ProcessGroup {
	return &ProcessGroup{
		ID:        id,
		Name:      name,
		Processes: make(map[int]int),
		CreatedAt: time.Now(),
	}
}

// Add registers a process in the group.
func (g *ProcessGroup) Add(managedPID int) {
	g.mu.Lock()
	g.Processes[managedPID] = managedPID
	g.mu.Unlock()
}

// Remove unregisters a process from the group.
func (g *ProcessGroup) Remove(managedPID int) {
	g.mu.Lock()
	delete(g.Processes, managedPID)
	g.mu.Unlock()
}

// Size returns the number of processes currently in the group.
func (g *ProcessGroup) Size() int {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return len(g.Processes)
}

// PIDs returns a snapshot of all managed PIDs in the group.
func (g *ProcessGroup) PIDs() []int {
	g.mu.RLock()
	defer g.mu.RUnlock()
	pids := make([]int, 0, len(g.Processes))
	for pid := range g.Processes {
		pids = append(pids, pid)
	}
	return pids
}

// ─────────────────────────────────────────────────────────────────────
// Extended ManagerImpl (optional fields — zero values = no-op)
// ─────────────────────────────────────────────────────────────────────

// The following fields can be set on ManagerImpl to enable extended features.
// They are exported as pointer fields on a new wrapper or set directly.
// To preserve backward compatibility, we add them as a separate struct
// that ManagerImpl embeds, and provide a constructor extension.

// ProcessRuntime extends ManagerImpl with Phase 2 process runtime features.
// It aggregates the base Manager and adds group/restart/meta management.
type ProcessRuntime struct {
	base        *ManagerImpl
	mu          sync.RWMutex
	groups      map[int]*ProcessGroup
	meta        map[int]*ProcessMeta // managed PID -> meta
	nextGroupID atomic.Int64
	stopCh      chan struct{}
	stopped     atomic.Bool
	wg          sync.WaitGroup
}

// NewProcessRuntime wraps an existing ManagerImpl with process runtime features.
// If mgr is nil, it creates a new default ManagerImpl.
func NewProcessRuntime(mgr *ManagerImpl) *ProcessRuntime {
	if mgr == nil {
		mgr = NewManager(nil)
	}
	pr := &ProcessRuntime{
		base:   mgr,
		groups: make(map[int]*ProcessGroup),
		meta:   make(map[int]*ProcessMeta),
		stopCh: make(chan struct{}),
	}
	return pr
}

// ─────────────────────────────────────────────────────────────────────
// Process group management
// ─────────────────────────────────────────────────────────────────────

// CreateGroup creates a new process group with the given name.
func (pr *ProcessRuntime) CreateGroup(name string) *ProcessGroup {
	id := int(pr.nextGroupID.Add(1))
	g := NewProcessGroup(id, name)
	pr.mu.Lock()
	pr.groups[id] = g
	pr.mu.Unlock()
	return g
}

// GetGroup returns a process group by ID.
func (pr *ProcessRuntime) GetGroup(id int) (*ProcessGroup, bool) {
	pr.mu.RLock()
	defer pr.mu.RUnlock()
	g, ok := pr.groups[id]
	return g, ok
}

// DeleteGroup removes a process group (does NOT kill its processes).
func (pr *ProcessRuntime) DeleteGroup(id int) {
	pr.mu.Lock()
	delete(pr.groups, id)
	pr.mu.Unlock()
}

// ListGroups returns all process groups.
func (pr *ProcessRuntime) ListGroups() []*ProcessGroup {
	pr.mu.RLock()
	defer pr.mu.RUnlock()
	out := make([]*ProcessGroup, 0, len(pr.groups))
	for _, g := range pr.groups {
		out = append(out, g)
	}
	return out
}

// ─────────────────────────────────────────────────────────────────────
// Extended process execution with metadata
// ─────────────────────────────────────────────────────────────────────

// ExecuteWithMeta starts a process with extended metadata and optional restart.
// Returns the managed PID (our internal ID) and the actual OS PID.
// The process is started exactly once (async); callers wanting a synchronous
// result should use the base manager's Execute.
func (pr *ProcessRuntime) ExecuteWithMeta(ctx context.Context, command string, args []string, meta *ProcessMeta) (int, int, error) {
	if meta == nil {
		meta = &ProcessMeta{}
	}

	// Resolve working directory once; the base manager applies it.
	workDir := meta.WorkDir
	if workDir != "" {
		abs, err := filepath.Abs(workDir)
		if err != nil {
			return 0, 0, fmt.Errorf("executor: invalid workdir %q: %w", workDir, err)
		}
		meta.WorkDir = abs
	}

	// Persist the launch spec so restart policies can relaunch it verbatim.
	meta.Command = command
	meta.Args = append([]string(nil), args...)

	return pr.ExecuteAsyncWithMeta(ctx, command, args, meta)
}

// ExecuteAsyncWithMeta starts a process in the background with extended metadata.
// Launch fields are written back to meta synchronously; runtime updates use a private copy.
func (pr *ProcessRuntime) ExecuteAsyncWithMeta(ctx context.Context, command string, args []string, meta *ProcessMeta) (int, int, error) {
	return pr.executeAsyncWithMeta(ctx, command, args, meta, nil)
}

// executeAsyncWithMeta owns the launch spec in meta. A non-nil restartMeta is
// runtime-owned and only accessed under pr.mu to preserve shared retry history.
func (pr *ProcessRuntime) executeAsyncWithMeta(ctx context.Context, command string, args []string, meta, restartMeta *ProcessMeta) (int, int, error) {
	if meta == nil {
		meta = &ProcessMeta{}
	}

	// Apply working directory
	if meta.WorkDir != "" {
		abs, err := filepath.Abs(meta.WorkDir)
		if err != nil {
			return 0, 0, fmt.Errorf("executor: invalid workdir %q: %w", meta.WorkDir, err)
		}
		meta.WorkDir = abs
	}

	// Apply deadline
	if !meta.Deadline.IsZero() {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, meta.Deadline)
		defer cancel()
	}

	// Remember the launch spec for restarts before anything can fail midway.
	meta.Command = command
	meta.Args = append([]string(nil), args...)

	// Execute async
	proc, err := pr.base.ExecuteAsync(ctx, command, args)
	if err != nil {
		return 0, 0, err
	}

	managedPID := proc.ID
	meta.ID = managedPID
	meta.ExitHistory = []ExitRecord{}

	ownedMeta := snapshotProcessMeta(meta)
	pr.mu.Lock()
	if restartMeta != nil {
		// Keep the existing lineage's counters and configuration. Only the launch
		// fields changed by this execution are replaced, while holding the lock.
		restartMeta.ID = managedPID
		restartMeta.Command = ownedMeta.Command
		restartMeta.Args = ownedMeta.Args
		restartMeta.WorkDir = ownedMeta.WorkDir
		restartMeta.ExitHistory = ownedMeta.ExitHistory
		ownedMeta = restartMeta
	}
	pr.meta[managedPID] = ownedMeta
	if ownedMeta.ProcessGroup > 0 {
		if g, ok := pr.groups[ownedMeta.ProcessGroup]; ok {
			g.Add(managedPID)
		}
	}
	pr.mu.Unlock()

	// Watch for exit and record history
	pr.wg.Add(1)
	go pr.watchExit(managedPID)

	return managedPID, proc.PID, nil
}

// GetMeta returns an independent metadata snapshot for a managed PID.
func (pr *ProcessRuntime) GetMeta(managedPID int) (*ProcessMeta, bool) {
	pr.mu.RLock()
	defer pr.mu.RUnlock()
	m, ok := pr.meta[managedPID]
	return snapshotProcessMeta(m), ok
}

// SetMeta stores a private copy of process metadata.
func (pr *ProcessRuntime) SetMeta(managedPID int, meta *ProcessMeta) {
	pr.mu.Lock()
	pr.meta[managedPID] = snapshotProcessMeta(meta)
	pr.mu.Unlock()
}

// ─────────────────────────────────────────────────────────────────────
// Zombie detection & auto-cleanup
// ─────────────────────────────────────────────────────────────────────

// StartZombieReaper starts a background goroutine that periodically
// scans all tracked processes and reaps any that have exited.
// Call Stop to terminate.
func (pr *ProcessRuntime) StartZombieReaper(interval time.Duration) {
	pr.wg.Add(1)
	go func() {
		defer pr.wg.Done()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()

		for {
			select {
			case <-pr.stopCh:
				return
			case <-ticker.C:
				pr.reapZombies()
			}
		}
	}()
}

func (pr *ProcessRuntime) reapZombies() {
	// Get all known processes from base manager
	procs := pr.base.List()

	pr.mu.Lock()
	defer pr.mu.Unlock()

	for _, p := range procs {
		if p.State != ProcessExited && p.State != ProcessKilled {
			continue
		}
		// Check if we have meta for this process
		meta, ok := pr.meta[p.ID]
		if !ok {
			continue
		}

		// Record exit
		meta.ExitHistory = append(meta.ExitHistory, ExitRecord{
			ExitedAt: time.Now(),
			ExitCode: p.ExitCode,
		})

		// Handle restart policy with a REAL relaunch of the recorded spec.
		if meta.Restart.ShouldRestart(p.ExitCode, meta.RetryCount) {
			if meta.Command == "" {
				slog.Error("[ProcessRuntime] restart requested but command not recorded",
					"pid", p.ID)
				continue
			}
			meta.RetryCount++
			delay := meta.Restart.NextDelay(meta.RetryCount - 1)
			slog.Debug("[ProcessRuntime] scheduling restart",
				"pid", p.ID, "retry", meta.RetryCount, "delay", delay)

			// Read the launch spec under the lock. The delayed goroutine owns
			// its copy; shared retry history is updated only under pr.mu.
			pr.wg.Add(1)
			go func(m, lineage *ProcessMeta, oldPID int, d time.Duration) {
				defer pr.wg.Done()
				select {
				case <-pr.stopCh:
					return
				case <-time.After(d):
				}
				if pr.stopped.Load() {
					return
				}
				restartCtx := context.Background()
				if !m.Deadline.IsZero() {
					// Re-apply a fresh relative deadline on each restart.
					rest := time.Until(m.Deadline)
					if rest > 0 {
						var cancel context.CancelFunc
						restartCtx, cancel = context.WithTimeout(context.Background(), rest)
						defer cancel()
					}
				}
				osPID, realPID, err := pr.executeAsyncWithMeta(restartCtx, m.Command, m.Args, m, lineage)
				if err != nil {
					slog.Error("[ProcessRuntime] restart failed",
						"command", m.Command, "error", err)
					return
				}
				slog.Info("[ProcessRuntime] process restarted",
					"old_pid", oldPID, "new_pid", osPID, "os_pid", realPID,
					"retry", m.RetryCount)
			}(snapshotProcessMeta(meta), meta, p.ID, delay)
		}
	}
}

// StopZombieReaper stops the zombie reaper goroutine.
func (pr *ProcessRuntime) StopZombieReaper() {
	pr.stopped.Store(true)
	close(pr.stopCh)
}

// ─────────────────────────────────────────────────────────────────────
// Group lifecycle operations
// ─────────────────────────────────────────────────────────────────────

// KillGroup sends SIGKILL to all processes in a group.
func (pr *ProcessRuntime) KillGroup(groupID int) error {
	pr.mu.RLock()
	g, ok := pr.groups[groupID]
	pr.mu.RUnlock()
	if !ok {
		return fmt.Errorf("executor: group %d not found", groupID)
	}

	var errs []string
	for _, managedPID := range g.PIDs() {
		// Find the OS PID for this managed PID
		proc, ok := pr.base.GetProcess(managedPID)
		if !ok {
			continue
		}
		if err := pr.base.Kill(proc.PID); err != nil {
			errs = append(errs, fmt.Sprintf("pid %d: %v", proc.PID, err))
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("executor: kill group %d: %s", groupID, strings.Join(errs, "; "))
	}
	return nil
}

// SignalGroup sends a signal to all processes in a group.
func (pr *ProcessRuntime) SignalGroup(groupID int, signal string) error {
	pr.mu.RLock()
	g, ok := pr.groups[groupID]
	pr.mu.RUnlock()
	if !ok {
		return fmt.Errorf("executor: group %d not found", groupID)
	}

	var errs []string
	for _, managedPID := range g.PIDs() {
		proc, ok := pr.base.GetProcess(managedPID)
		if !ok {
			continue
		}
		if err := pr.base.Signal(proc.PID, signal); err != nil {
			errs = append(errs, fmt.Sprintf("pid %d: %v", proc.PID, err))
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("executor: signal group %d: %s", groupID, strings.Join(errs, "; "))
	}
	return nil
}

// ─────────────────────────────────────────────────────────────────────
// Internal helpers
// ─────────────────────────────────────────────────────────────────────

func (pr *ProcessRuntime) watchExit(managedPID int) {
	defer pr.wg.Done()
	// Wait for the process to exit by polling
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-pr.stopCh:
			return
		case <-ticker.C:
			proc, ok := pr.base.GetProcess(managedPID)
			if !ok {
				return
			}
			if proc.State == ProcessExited || proc.State == ProcessKilled || proc.State == ProcessFailed {
				pr.mu.Lock()
				if m, exists := pr.meta[managedPID]; exists {
					m.ExitHistory = append(m.ExitHistory, ExitRecord{
						ExitedAt: time.Now(),
						ExitCode: proc.ExitCode,
					})
					// Remove from group
					if m.ProcessGroup > 0 {
						if g, gok := pr.groups[m.ProcessGroup]; gok {
							g.Remove(managedPID)
						}
					}
				}
				pr.mu.Unlock()
				return
			}
		}
	}
}

// Stop gracefully shuts down the process runtime, killing all groups.
func (pr *ProcessRuntime) Stop(ctx context.Context) error {
	pr.stopped.Store(true)
	close(pr.stopCh)

	// Snapshot group IDs before KillGroup takes pr.mu itself.
	pr.mu.RLock()
	groupIDs := make([]int, 0, len(pr.groups))
	for id := range pr.groups {
		groupIDs = append(groupIDs, id)
	}
	pr.mu.RUnlock()
	for _, id := range groupIDs {
		if err := pr.KillGroup(id); err != nil {
			slog.Warn("[ProcessRuntime] group kill error", "group_id", id, "error", err)
		}
	}

	// Wait for background goroutines
	done := make(chan struct{})
	go func() {
		pr.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// ─────────────────────────────────────────────────────────────────────
// Delegation methods — forward to base ManagerImpl
// ─────────────────────────────────────────────────────────────────────

// List returns all tracked processes from the base manager.
func (pr *ProcessRuntime) List() []*Process {
	return pr.base.List()
}

// GetProcess returns a process by ID from the base manager.
func (pr *ProcessRuntime) GetProcess(id int) (*Process, bool) {
	return pr.base.GetProcess(id)
}

// Kill terminates a process via the base manager.
func (pr *ProcessRuntime) Kill(pid int) error {
	return pr.base.Kill(pid)
}

// Signal sends a signal to a process via the base manager.
func (pr *ProcessRuntime) Signal(pid int, signal string) error {
	return pr.base.Signal(pid, signal)
}
