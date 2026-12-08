// Package metrics — Monitoring extension (Phase 2, Module 10).
//
// Extends the Phase 1 metrics registry with CPU, memory, disk, network,
// runtime, task, scheduler metrics, plus Prometheus export and profiling hooks.
package metrics

import (
	"os"
	"runtime"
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
	MetricMemoryUsedBytes    = "agent_memory_used_bytes"
	MetricMemoryAvailBytes   = "agent_memory_avail_bytes"
	MetricMemoryTotalBytes   = "agent_memory_total_bytes"
	MetricMemoryUsedPercent  = "agent_memory_used_percent"
	MetricSwapUsedBytes      = "agent_swap_used_bytes"

	// Disk
	MetricDiskReadBytes     = "agent_disk_read_bytes_total"
	MetricDiskWriteBytes    = "agent_disk_write_bytes_total"
	MetricDiskReadIOPS      = "agent_disk_read_iops"
	MetricDiskWriteIOPS     = "agent_disk_write_iops"
	MetricDiskUsedPercent   = "agent_disk_used_percent"

	// Network
	MetricNetBytesSent      = "agent_net_bytes_sent_total"
	MetricNetBytesRecv      = "agent_net_bytes_recv_total"
	MetricNetPacketsSent    = "agent_net_packets_sent_total"
	MetricNetPacketsRecv    = "agent_net_packets_recv_total"
	MetricNetErrorsIn       = "agent_net_errors_in_total"
	MetricNetErrorsOut      = "agent_net_errors_out_total"
	MetricNetDropsIn        = "agent_net_drops_in_total"
	MetricNetDropsOut       = "agent_net_drops_out_total"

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
	MetricFDCount    = "agent_fd_count"
	MetricThreads    = "agent_thread_count"
	MetricProcesses  = "agent_process_count"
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
		registry: registry,
		interval: interval,
		stopCh:   make(chan struct{}),
	}
}

// Start begins periodic metric collection.
func (sm *SystemMonitor) Start() {
	sm.mu.Lock()
	if sm.running {
		sm.mu.Unlock()
		return
	}
	sm.running = true
	sm.mu.Unlock()

	sm.wg.Add(1)
	go sm.collectLoop()
}

// Stop terminates metric collection.
func (sm *SystemMonitor) Stop() {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	if !sm.running {
		return
	}
	sm.running = false
	close(sm.stopCh)
	sm.wg.Wait()
}

func (sm *SystemMonitor) collectLoop() {
	defer sm.wg.Done()

	// Initial snapshot
	sm.collectAll()

	ticker := time.NewTicker(sm.interval)
	defer ticker.Stop()

	for {
		select {
		case <-sm.stopCh:
			return
		case <-ticker.C:
			sm.collectAll()
		}
	}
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

	for _, c := range counters {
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
				Add(float64(c.Errin - last.ErrorsIn))
			rg.Counter(MetricNetErrorsOut, "Network transmit errors", labels).
				Add(float64(c.Errout - last.ErrorsOut))
			rg.Counter(MetricNetDropsIn, "Network receive drops", labels).
				Add(float64(c.Dropin - last.DropsIn))
			rg.Counter(MetricNetDropsOut, "Network transmit drops", labels).
				Add(float64(c.Dropout - last.DropsOut))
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
		Set(float64(numFD()))
	rg.Gauge(MetricThreads, "Thread count", nil).
		Set(float64(runtime.NumCPU()))
}

// numFD returns the approximate number of open file descriptors.
// On Linux it reads /proc/self/fd; on other platforms returns 0.
func numFD() int {
	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		return 0
	}
	return len(entries)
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


