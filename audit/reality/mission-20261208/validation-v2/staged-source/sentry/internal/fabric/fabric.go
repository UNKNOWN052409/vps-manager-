// Package fabric is the public-facing API for all Phase 2 capabilities.
// It provides a clean, versioned facade over internal packages.
//
// API Version: 1.0.0 (experimental — subject to change before Phase 3)
//
// Usage:
//
//	fabric := fabric.New(runtime)
//	procs, _ := fabric.Process.List(ctx)
//	stat, _ := fabric.Monitor.CPU(ctx)
package fabric

import (
	"context"

	"github.com/omega-vps/protocol"
	"github.com/omega-vps/sentry/internal/executor"
	"github.com/omega-vps/sentry/internal/filesystem"
	"github.com/omega-vps/sentry/internal/linux"
	"github.com/omega-vps/sentry/internal/metrics"
	"github.com/omega-vps/sentry/internal/resource"
	"github.com/omega-vps/sentry/internal/state"
	"github.com/omega-vps/sentry/internal/task"
	"github.com/omega-vps/sentry/internal/transport"
	"github.com/omega-vps/sentry/internal/watchdog"
)

// ─────────────────────────────────────────────────────────────────────
// Runtime — aggregate of all system capabilities
// ─────────────────────────────────────────────────────────────────────

// Runtime provides access to all fabric subsystem APIs.
type Runtime struct {
	// Process — process lifecycle management
	Process *ProcessAPI

	// Task — task scheduling and execution
	Task *TaskAPI

	// Resource — system resource management
	Resource *ResourceAPI

	// Network — network operations and management
	Network *NetworkAPI

	// Filesystem — filesystem operations
	Filesystem *FilesystemAPI

	// Monitor — system monitoring and metrics
	Monitor *MonitorAPI

	// Scheduler — scheduler inspection and control
	Scheduler *SchedulerAPI

	// Policy — resource policy management
	Policy *PolicyAPI

	// Health — watchdog health status
	Health *HealthAPI

	// Linux — low-level Linux feature access
	Linux *LinuxAPI
}

// ─────────────────────────────────────────────────────────────────────
// New — create a new fabric Runtime from internal components
// ─────────────────────────────────────────────────────────────────────

// New constructs a fabric Runtime from the provided internal subsystems.
// Any nil argument is treated as disabled for that API.
func New(
	processRuntime *executor.ProcessRuntime,
	taskScheduler *task.Scheduler,
	resourceMgr *resource.Manager,
	fsService filesystem.Service,
	transportMgr transport.Manager,
	metricsReg metrics.Registry,
	stateStore state.Store,
	watchdogSvc *watchdog.Watchdog,
	linuxDetector linux.KernelDetector,
) *Runtime {
	r := &Runtime{}

	if processRuntime != nil {
		r.Process = &ProcessAPI{pr: processRuntime}
	}
	if taskScheduler != nil {
		r.Task = &TaskAPI{sch: taskScheduler}
	}
	if resourceMgr != nil {
		r.Resource = &ResourceAPI{rm: resourceMgr}
	}
	if fsService != nil {
		r.Filesystem = &FilesystemAPI{fs: fsService}
	}
	if transportMgr != nil {
		r.Network = &NetworkAPI{tm: transportMgr}
	}
	if metricsReg != nil {
		r.Monitor = &MonitorAPI{reg: metricsReg}
	}
	if resourceMgr != nil {
		r.Policy = &PolicyAPI{pe: resourceMgr.Policy}
	}
	if watchdogSvc != nil {
		r.Health = &HealthAPI{wd: watchdogSvc}
	}
	if linuxDetector != nil {
		r.Linux = &LinuxAPI{detector: linuxDetector}
	}
	if taskScheduler != nil {
		r.Scheduler = &SchedulerAPI{sch: taskScheduler}
	}

	return r
}

// ─────────────────────────────────────────────────────────────────────
// ProcessAPI
// ─────────────────────────────────────────────────────────────────────

// ProcessAPI exposes process management operations.
type ProcessAPI struct {
	pr *executor.ProcessRuntime
}

func (api *ProcessAPI) enabled() bool { return api.pr != nil }

// List returns all tracked processes.
func (api *ProcessAPI) List() []*executor.Process {
	return api.pr.List()
}

// Get returns a process by managed ID.
func (api *ProcessAPI) Get(id int) (*executor.Process, bool) {
	return api.pr.GetProcess(id)
}

// Kill terminates a process by OS PID.
func (api *ProcessAPI) Kill(pid int) error {
	return api.pr.Kill(pid)
}

// Signal sends a signal to a process.
func (api *ProcessAPI) Signal(pid int, signal string) error {
	return api.pr.Signal(pid, signal)
}

// Execute starts an async process with metadata.
func (api *ProcessAPI) Execute(ctx context.Context, cmd string, args []string) (int, int, error) {
	return api.pr.ExecuteAsyncWithMeta(ctx, cmd, args, nil)
}

// CreateGroup creates a named process group.
func (api *ProcessAPI) CreateGroup(name string) *executor.ProcessGroup {
	return api.pr.CreateGroup(name)
}

// ListGroups returns all process groups.
func (api *ProcessAPI) ListGroups() []*executor.ProcessGroup {
	return api.pr.ListGroups()
}

// KillGroup kills all processes in a group.
func (api *ProcessAPI) KillGroup(id int) error {
	return api.pr.KillGroup(id)
}

// ─────────────────────────────────────────────────────────────────────
// TaskAPI
// ─────────────────────────────────────────────────────────────────────

// TaskAPI exposes task scheduling and execution.
type TaskAPI struct {
	sch *task.Scheduler
}

// Submit submits a task to the scheduler.
func (api *TaskAPI) Submit(t *task.Task) error {
	return api.sch.Submit(t)
}

// Get returns a task by ID.
func (api *TaskAPI) Get(id string) (*task.Task, bool) {
	return api.sch.Task(id)
}

// List returns all tasks, optionally filtered by state.
func (api *TaskAPI) List(state ...task.TaskState) []*task.Task {
	return api.sch.Tasks(state...)
}

// History returns recent task execution history.
func (api *TaskAPI) History(n int) []*task.Task {
	return api.sch.History(n)
}

// QueueStats returns statistics for all queues.
func (api *TaskAPI) QueueStats() []task.QueueStats {
	return api.sch.QueueStats()
}

// RunningCount returns the number of currently running tasks.
func (api *TaskAPI) RunningCount() int {
	return api.sch.RunningCount()
}

// ─────────────────────────────────────────────────────────────────────
// ResourceAPI
// ─────────────────────────────────────────────────────────────────────

// ResourceAPI exposes system resource information.
type ResourceAPI struct {
	rm *resource.Manager
}

// Inventory returns the current system resource inventory.
func (api *ResourceAPI) Inventory(ctx context.Context) (*resource.Inventory, error) {
	return api.rm.Inventory.Discover(ctx)
}

// Capacity exposes sampled visible ceilings, preserving unknown effective
// capacity and provenance. Best-effort bounds never establish a reservation.
func (api *ResourceAPI) Capacity(ctx context.Context) (*protocol.CapacityEnvelope, error) {
	return api.rm.Inventory.Capacity(ctx)
}

// CPUUsage returns the current CPU usage percent.
func (api *ResourceAPI) CPUUsage(ctx context.Context) ([]float64, error) {
	return api.rm.CPU.UsagePercent(ctx)
}

// MemoryUsage returns the current memory usage percent.
func (api *ResourceAPI) MemoryUsage() (float64, error) {
	return api.rm.Memory.UsagePercent()
}

// Mounts returns information about mounted filesystems.
func (api *ResourceAPI) Mounts() ([]resource.MountInfo, error) {
	return api.rm.Storage.Mounts()
}

// FormatBytes formats bytes to a human-readable string.
func (api *ResourceAPI) FormatBytes(bytes int64) string {
	return resource.FormatBytes(bytes)
}

// ─────────────────────────────────────────────────────────────────────
// NetworkAPI
// ─────────────────────────────────────────────────────────────────────

// NetworkAPI exposes network operation.
type NetworkAPI struct {
	tm transport.Manager
}

// State returns the current connection state.
func (api *NetworkAPI) State() transport.ConnState {
	return api.tm.State()
}

// Connect establishes the primary connection.
func (api *NetworkAPI) Connect(ctx context.Context) (transport.Connection, error) {
	return api.tm.Connect(ctx)
}

// Disconnect closes the primary connection.
func (api *NetworkAPI) Disconnect(ctx context.Context) error {
	return api.tm.Disconnect(ctx)
}

// ─────────────────────────────────────────────────────────────────────
// FilesystemAPI
// ─────────────────────────────────────────────────────────────────────

// FilesystemAPI exposes filesystem operations.
type FilesystemAPI struct {
	fs filesystem.Service
}

// Read reads a file.
func (api *FilesystemAPI) Read(ctx context.Context, path string, opts filesystem.ReadOptions) (*filesystem.File, error) {
	return api.fs.Read(ctx, path, opts)
}

// Write writes data to a file.
func (api *FilesystemAPI) Write(ctx context.Context, path string, data []byte, opts filesystem.WriteOptions) (*filesystem.WriteResult, error) {
	return api.fs.Write(ctx, path, data, opts)
}

// Delete removes a file.
func (api *FilesystemAPI) Delete(ctx context.Context, path string) error {
	return api.fs.Delete(ctx, path)
}

// List returns directory contents.
func (api *FilesystemAPI) List(ctx context.Context, dir string) ([]filesystem.FileInfo, error) {
	return api.fs.List(ctx, dir)
}

// Exists checks if a path exists.
func (api *FilesystemAPI) Exists(ctx context.Context, path string) (bool, error) {
	return api.fs.Exists(ctx, path)
}

// Mkdir creates a directory.
func (api *FilesystemAPI) Mkdir(ctx context.Context, path string, opts filesystem.MkdirOptions) error {
	return api.fs.Mkdir(ctx, path, opts)
}

// ─────────────────────────────────────────────────────────────────────
// MonitorAPI
// ─────────────────────────────────────────────────────────────────────

// MonitorAPI exposes system and application metrics.
type MonitorAPI struct {
	reg metrics.Registry
}

// Snapshot returns all current metric values.
func (api *MonitorAPI) Snapshot() map[string]any {
	return api.reg.Snapshot()
}

// ExportPrometheus returns metrics in Prometheus text format.
func (api *MonitorAPI) ExportPrometheus() ([]byte, error) {
	return api.reg.ExportPrometheus()
}

// ─────────────────────────────────────────────────────────────────────
// SchedulerAPI
// ─────────────────────────────────────────────────────────────────────

// SchedulerAPI exposes scheduler configuration and status.
type SchedulerAPI struct {
	sch *task.Scheduler
}

// Stats returns queue statistics.
func (api *SchedulerAPI) Stats() []task.QueueStats {
	return api.sch.QueueStats()
}

// Running returns the number of running tasks.
func (api *SchedulerAPI) Running() int {
	return api.sch.RunningCount()
}

// Tasks returns all tasks.
func (api *SchedulerAPI) Tasks(states ...task.TaskState) []*task.Task {
	return api.sch.Tasks(states...)
}

// History returns recent task history.
func (api *SchedulerAPI) History(n int) []*task.Task {
	return api.sch.History(n)
}

// ─────────────────────────────────────────────────────────────────────
// PolicyAPI
// ─────────────────────────────────────────────────────────────────────

// PolicyAPI exposes resource policy management.
type PolicyAPI struct {
	pe *resource.PolicyEngine
}

// List returns all registered policies.
func (api *PolicyAPI) List() []*resource.Policy {
	return api.pe.Policies()
}

// Add registers a new policy.
func (api *PolicyAPI) Add(p *resource.Policy) {
	api.pe.AddPolicy(p)
}

// Remove unregisters a policy by name.
func (api *PolicyAPI) Remove(name string) {
	api.pe.RemovePolicy(name)
}

// Admit checks whether resource requests would be allowed.
func (api *PolicyAPI) Admit(qty []resource.ResourceQuantity) *resource.AdmissionResult {
	return api.pe.Admit(qty)
}

// ─────────────────────────────────────────────────────────────────────
// HealthAPI
// ─────────────────────────────────────────────────────────────────────

// HealthAPI exposes watchdog health status.
type HealthAPI struct {
	wd *watchdog.Watchdog
}

// Status returns the health summary.
func (api *HealthAPI) Status() watchdog.Summary {
	return api.wd.Status()
}

// Components returns all registered components.
func (api *HealthAPI) Components() map[string]*watchdog.Component {
	return api.wd.Components()
}

// ─────────────────────────────────────────────────────────────────────
// LinuxAPI
// ─────────────────────────────────────────────────────────────────────

// LinuxAPI exposes low-level Linux kernel features.
type LinuxAPI struct {
	detector linux.KernelDetector
}

// Version returns the Linux kernel version string.
func (api *LinuxAPI) Version() string {
	return api.detector.Version()
}

// HasFeature checks if a kernel feature is available.
func (api *LinuxAPI) HasFeature(feature linux.KernelFeature) (bool, error) {
	return api.detector.HasFeature(feature)
}

// IsLinux returns true if running on Linux.
func (api *LinuxAPI) IsLinux() bool {
	return api.detector.IsLinux()
}

// ─────────────────────────────────────────────────────────────────────
// Version info
// ─────────────────────────────────────────────────────────────────────

// Version is the fabric API version.
const Version = "1.0.0"

// APIVersion returns the fabric API version string.
func APIVersion() string {
	return Version
}
