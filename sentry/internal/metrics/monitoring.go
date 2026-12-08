// Package metrics — Monitoring extension (Phase 2, Module 10).
//
// Extends the Phase 1 metrics registry with CPU, memory, disk, network,
// runtime, task, scheduler metrics, plus Prometheus export and profiling hooks.
package metrics

import (
	"math"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/shirou/gopsutil/v3/cpu"
	"github.com/shirou/gopsutil/v3/disk"
	"github.com/shirou/gopsutil/v3/load"
	"github.com/shirou/gopsutil/v3/mem"
	"github.com/shirou/gopsutil/v3/net"
)

// ─────────────────────────────────────────────────────────────────────
// Extended metric names (Phase 2)
// ─────────────────────────────────────────────────────────────────────

const (
	// CPU
	MetricCPUUsagePercent  = "agent_cpu_usage_percent"
	MetricCPUSystemPercent = "agent_cpu_system_percent"
	MetricCPUUserPercent   = "agent_cpu_user_percent"
	MetricCPULoad1         = "agent_cpu_load_1"
	MetricCPULoad5         = "agent_cpu_load_5"
	MetricCPULoad15        = "agent_cpu_load_15"

	// Memory
	MetricMemoryUsedBytes   = "agent_memory_used_bytes"
	MetricMemoryAvailBytes  = "agent_memory_avail_bytes"
	MetricMemoryTotalBytes  = "agent_memory_total_bytes"
	MetricMemoryUsedPercent = "agent_memory_used_percent"
	MetricSwapUsedBytes     = "agent_swap_used_bytes"

	// Disk
	MetricDiskReadBytes   = "agent_disk_read_bytes_total"
	MetricDiskWriteBytes  = "agent_disk_write_bytes_total"
	MetricDiskReadIOPS    = "agent_disk_read_iops"
	MetricDiskWriteIOPS   = "agent_disk_write_iops"
	MetricDiskUsedPercent = "agent_disk_used_percent"

	// Network
	MetricNetBytesSent   = "agent_net_bytes_sent_total"
	MetricNetBytesRecv   = "agent_net_bytes_recv_total"
	MetricNetPacketsSent = "agent_net_packets_sent_total"
	MetricNetPacketsRecv = "agent_net_packets_recv_total"
	MetricNetErrorsIn    = "agent_net_errors_in_total"
	MetricNetErrorsOut   = "agent_net_errors_out_total"
	MetricNetDropsIn     = "agent_net_drops_in_total"
	MetricNetDropsOut    = "agent_net_drops_out_total"

	// Runtime
	MetricRuntimeGoroutines = "agent_runtime_goroutines"
	MetricRuntimeGCCycles   = "agent_runtime_gc_cycles_total"
	MetricRuntimeMemStats   = "agent_runtime_mem_stats_bytes"
	MetricRuntimeHeapInUse  = "agent_runtime_heap_inuse_bytes"
	MetricRuntimeStackInUse = "agent_runtime_stack_inuse_bytes"

	// Task / Scheduler
	MetricTasksSubmitted   = "agent_tasks_submitted_total"
	MetricTasksQueued      = "agent_tasks_queued"
	MetricTasksRunning     = "agent_tasks_running"
	MetricTasksCompleted   = "agent_tasks_completed_total"
	MetricTasksFailed      = "agent_tasks_failed_total"
	MetricTasksTimedOut    = "agent_tasks_timed_out_total"
	MetricTaskLatencySec   = "agent_task_latency_seconds"
	MetricSchedulerDepth   = "agent_scheduler_queue_depth"
	MetricSchedulerWorkers = "agent_scheduler_workers"

	// File descriptors / threads / processes
	MetricFDCount   = "agent_fd_count"
	MetricThreads   = "agent_thread_count"
	MetricProcesses = "agent_process_count"
)

// ─────────────────────────────────────────────────────────────────────
// SystemMonitor — periodic system metric collection
// ─────────────────────────────────────────────────────────────────────

// SystemMonitor collects system-level metrics at regular intervals.
type SystemMonitor struct {
	registry Registry
	interval time.Duration
	stopCh   chan struct{}
	wg       sync.WaitGroup
	mu       sync.Mutex
	running  bool

	// Network counters for delta computation
	lastNetCounters map[string]netCounters
}

type netCounters struct {
	BytesSent   uint64
	BytesRecv   uint64
	PacketsSent uint64
	PacketsRecv uint64
	ErrorsIn    uint64
	ErrorsOut   uint64
	DropsIn     uint64
	DropsOut    uint64
}

// NewSystemMonitor creates a system monitor that feeds metrics into the registry.
func NewSystemMonitor(registry Registry, interval time.Duration) *SystemMonitor {
	if interval <= 0 {
		interval = 15 * time.Second
	}
	return &SystemMonitor{
		registry: observedRegistry{Registry: registry, maxAge: 3 * interval},
		interval: interval,
		stopCh:   make(chan struct{}),
	}
}

// Start begins periodic metric collection.
func (sm *SystemMonitor) Start() {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	if sm.running {
		return
	}
	sm.stopCh = make(chan struct{})
	stop := sm.stopCh
	sm.running = true
	sm.wg.Add(1)
	go sm.collectLoop(stop)
}

// Stop waits for the owned collector and is safe before Start or after Stop.
func (sm *SystemMonitor) Stop() {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	if !sm.running {
		return
	}
	close(sm.stopCh)
	sm.wg.Wait()
	sm.running = false
}

func (sm *SystemMonitor) collectLoop(stop <-chan struct{}) {
	defer sm.wg.Done()
	sm.collectAll()
	ticker := time.NewTicker(sm.interval)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			sm.collectAll()
		}
	}
}

// observedRegistry preserves each successful sample's time and finite lifetime.
// Consumers of the concrete registry see stale/unavailable status in Snapshot
// and NaN in Prometheus rather than an indefinitely live last value.
type observedRegistry struct {
	Registry
	maxAge time.Duration
}

type observedGauge struct {
	Gauge
	maxAge              time.Duration
	source, unit, scope string
}

func (r observedRegistry) Gauge(name, help string, labels map[string]string) Gauge {
	unit, source, scope := "count", "Go runtime / procfs", "agent process"
	switch {
	case strings.HasPrefix(name, "agent_cpu_"):
		source, scope = "gopsutil CPU/load", "OS-visible CPU; not dedicated entitlement"
	case strings.HasPrefix(name, "agent_memory_") || strings.HasPrefix(name, "agent_swap_"):
		source, scope = "gopsutil memory", "OS-visible memory; cgroup capacity is reported separately"
	case strings.HasPrefix(name, "agent_disk_"):
		source, scope = "gopsutil disk usage", "OS-visible mount"
	case strings.HasPrefix(name, "agent_net_"):
		source, scope = "gopsutil network counters", "OS-visible network interface; not link goodput"
	}
	switch {
	case strings.Contains(name, "_bytes"):
		unit = "bytes"
	case strings.HasSuffix(name, "_percent"):
		unit = "percent"
	case strings.Contains(name, "_load_"):
		unit = "runnable tasks"
	}
	return observedGauge{Gauge: r.Registry.Gauge(name, help, labels), maxAge: r.maxAge, source: source, unit: unit, scope: scope}
}

func (g observedGauge) Set(value float64) {
	if measured, ok := g.Gauge.(interface {
		SetSample(float64, time.Time, time.Duration, string, string, string)
	}); ok {
		measured.SetSample(value, time.Now(), g.maxAge, g.source, g.unit, g.scope)
		return
	}
	g.Gauge.Set(value)
}

func (sm *SystemMonitor) collectAll() {
	sm.collectCPU()
	sm.collectMemory()
	sm.collectDisk()
	sm.collectNetwork()
	sm.collectRuntime()
}

func (sm *SystemMonitor) collectCPU() {
	percent, err := cpu.Percent(0, false)
	if err == nil && len(percent) > 0 {
		sm.registry.Gauge(MetricCPUUsagePercent, "CPU usage percent (all cores)", nil).
			Set(percent[0])
	}

	loadAvg, err := load.Avg()
	if err == nil {
		sm.registry.Gauge(MetricCPULoad1, "CPU load average 1min", nil).Set(loadAvg.Load1)
		sm.registry.Gauge(MetricCPULoad5, "CPU load average 5min", nil).Set(loadAvg.Load5)
		sm.registry.Gauge(MetricCPULoad15, "CPU load average 15min", nil).Set(loadAvg.Load15)
	}
}

func (sm *SystemMonitor) collectMemory() {
	memStat, err := mem.VirtualMemory()
	if err == nil {
		sm.registry.Gauge(MetricMemoryTotalBytes, "Total memory bytes", nil).
			Set(float64(memStat.Total))
		sm.registry.Gauge(MetricMemoryUsedBytes, "Used memory bytes", nil).
			Set(float64(memStat.Used))
		sm.registry.Gauge(MetricMemoryAvailBytes, "Available memory bytes", nil).
			Set(float64(memStat.Available))
		sm.registry.Gauge(MetricMemoryUsedPercent, "Memory used percent", nil).
			Set(memStat.UsedPercent)
	}

	swapStat, err := mem.SwapMemory()
	if err == nil {
		sm.registry.Gauge(MetricSwapUsedBytes, "Swap used bytes", nil).
			Set(float64(swapStat.Used))
	}
}

func (sm *SystemMonitor) collectDisk() {
	parts, err := disk.Partitions(false)
	if err != nil {
		return
	}
	for _, p := range parts {
		usage, err := disk.Usage(p.Mountpoint)
		if err != nil {
			continue
		}
		labels := map[string]string{"mount": p.Mountpoint, "fstype": p.Fstype}
		sm.registry.Gauge(MetricDiskUsedPercent, "Disk used percent", labels).
			Set(usage.UsedPercent)
	}
}

func (sm *SystemMonitor) collectNetwork() {
	counters, err := net.IOCounters(true)
	if err != nil {
		return
	}

	currentInterfaces := make(map[string]bool, len(counters))
	for _, c := range counters {
		currentInterfaces[c.Name] = true
		if sm.lastNetCounters == nil {
			sm.lastNetCounters = make(map[string]netCounters)
		}

		last, had := sm.lastNetCounters[c.Name]
		labels := map[string]string{"interface": c.Name}
		rg := sm.registry

		// Set cumulative counters
		rg.Gauge(MetricNetBytesSent, "Network bytes sent", labels).
			Set(float64(c.BytesSent))
		rg.Gauge(MetricNetBytesRecv, "Network bytes received", labels).
			Set(float64(c.BytesRecv))
		rg.Gauge(MetricNetPacketsSent, "Network packets sent", labels).
			Set(float64(c.PacketsSent))
		rg.Gauge(MetricNetPacketsRecv, "Network packets received", labels).
			Set(float64(c.PacketsRecv))

		if had {
			rg.Counter(MetricNetErrorsIn, "Network receive errors", labels).
				Add(float64(counterDelta(c.Errin, last.ErrorsIn)))
			rg.Counter(MetricNetErrorsOut, "Network transmit errors", labels).
				Add(float64(counterDelta(c.Errout, last.ErrorsOut)))
			rg.Counter(MetricNetDropsIn, "Network receive drops", labels).
				Add(float64(counterDelta(c.Dropin, last.DropsIn)))
			rg.Counter(MetricNetDropsOut, "Network transmit drops", labels).
				Add(float64(counterDelta(c.Dropout, last.DropsOut)))
		}

		sm.lastNetCounters[c.Name] = netCounters{
			BytesSent:   c.BytesSent,
			BytesRecv:   c.BytesRecv,
			PacketsSent: c.PacketsSent,
			PacketsRecv: c.PacketsRecv,
			ErrorsIn:    c.Errin,
			ErrorsOut:   c.Errout,
			DropsIn:     c.Dropin,
			DropsOut:    c.Dropout,
		}
	}
	for name := range sm.lastNetCounters {
		if !currentInterfaces[name] {
			delete(sm.lastNetCounters, name)
		}
	}
}

// A reset starts a new cumulative observation; unsigned subtraction must not
// turn interface replacement into approximately 2^64 errors or dropped packets.
func counterDelta(current, previous uint64) uint64 {
	if current < previous {
		return current
	}
	return current - previous
}

func (sm *SystemMonitor) collectRuntime() {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)

	rg := sm.registry

	rg.Gauge(MetricRuntimeGoroutines, "Number of goroutines", nil).
		Set(float64(runtime.NumGoroutine()))
	rg.Gauge(MetricRuntimeGCCycles, "Number of GC cycles", nil).
		Set(float64(m.NumGC))
	rg.Gauge(MetricRuntimeHeapInUse, "Heap memory in use", nil).
		Set(float64(m.HeapInuse))
	rg.Gauge(MetricRuntimeStackInUse, "Stack memory in use", nil).
		Set(float64(m.StackInuse))
	rg.Gauge(MetricRuntimeMemStats, "Total allocated bytes", nil).
		Set(float64(m.TotalAlloc))

	rg.Gauge(MetricFDCount, "File descriptor count", nil).
		Set(procCount("/proc/self/fd"))
	rg.Gauge(MetricThreads, "Thread count", nil).
		Set(procCount("/proc/self/task"))
}

// procCount returns an actual process observation or unavailable on platforms
// where the procfs interface cannot be read. CPU count is never thread count.
func procCount(path string) float64 {
	entries, err := os.ReadDir(path)
	if err != nil {
		return math.NaN()
	}
	return float64(len(entries))
}

// numFD is retained for callers that need the legacy integer helper. -1 denotes
// unavailable, rather than falsely reporting a successful zero observation.
func numFD() int {
	value := procCount("/proc/self/fd")
	if math.IsNaN(value) {
		return -1
	}
	return int(value)
}

// ─────────────────────────────────────────────────────────────────────
// TaskMetricsReporter — reports task/scheduler metrics
// ─────────────────────────────────────────────────────────────────────

// TaskMetricsReporter hooks into a scheduler to report task metrics.
type TaskMetricsReporter struct {
	registry Registry
}

// NewTaskMetricsReporter creates a task metrics reporter.
func NewTaskMetricsReporter(registry Registry) *TaskMetricsReporter {
	return &TaskMetricsReporter{registry: registry}
}

// ReportQueued updates the queued task count.
func (tmr *TaskMetricsReporter) ReportQueued(n int) {
	tmr.registry.Gauge(MetricTasksQueued, "Tasks currently queued", nil).Set(float64(n))
}

// ReportRunning updates the running task count.
func (tmr *TaskMetricsReporter) ReportRunning(n int) {
	tmr.registry.Gauge(MetricTasksRunning, "Tasks currently running", nil).Set(float64(n))
}

// ReportSubmitted increments the task submitted counter.
func (tmr *TaskMetricsReporter) ReportSubmitted() {
	tmr.registry.Counter(MetricTasksSubmitted, "Tasks submitted total", nil).Inc()
}

// ReportCompleted increments the task completed counter.
func (tmr *TaskMetricsReporter) ReportCompleted() {
	tmr.registry.Counter(MetricTasksCompleted, "Tasks completed total", nil).Inc()
}

// ReportFailed increments the task failed counter.
func (tmr *TaskMetricsReporter) ReportFailed() {
	tmr.registry.Counter(MetricTasksFailed, "Tasks failed total", nil).Inc()
}

// ReportTimedOut increments the task timed out counter.
func (tmr *TaskMetricsReporter) ReportTimedOut() {
	tmr.registry.Counter(MetricTasksTimedOut, "Tasks timed out total", nil).Inc()
}

// ─────────────────────────────────────────────────────────────────────
// Prometheus helper — ensure existing registry is a prometheus-like exporter
// ─────────────────────────────────────────────────────────────────────

// AsPrometheusWriter returns the registry as a prometheus text exporter
// if it supports the interface. The existing Registry already has
// ExportPrometheus().
func AsPrometheusWriter(r Registry) (func() ([]byte, error), bool) {
	if r == nil {
		return nil, false
	}
	return r.ExportPrometheus, true
}

// Phase2MetricNames returns all Phase 2 metric names for documentation.
func Phase2MetricNames() []string {
	return []string{
		MetricCPUUsagePercent, MetricCPULoad1, MetricCPULoad5, MetricCPULoad15,
		MetricMemoryTotalBytes, MetricMemoryUsedBytes, MetricMemoryAvailBytes,
		MetricMemoryUsedPercent, MetricSwapUsedBytes,
		MetricDiskUsedPercent, MetricDiskReadBytes, MetricDiskWriteBytes,
		MetricNetBytesSent, MetricNetBytesRecv,
		MetricNetPacketsSent, MetricNetPacketsRecv,
		MetricNetErrorsIn, MetricNetErrorsOut,
		MetricNetDropsIn, MetricNetDropsOut,
		MetricRuntimeGoroutines, MetricRuntimeGCCycles,
		MetricRuntimeHeapInUse, MetricRuntimeStackInUse,
		MetricTasksSubmitted, MetricTasksQueued, MetricTasksRunning,
		MetricTasksCompleted, MetricTasksFailed, MetricTasksTimedOut,
		MetricFDCount, MetricThreads,
	}
}

// ─────────────────────────────────────────────────────────────────────
// Phase2MetricNames helper end
// ─────────────────────────────────────────────────────────────────────
