// Package metrics provides performance counters, gauges, and histograms
// for observability. Supports prometheus exposition format for scraping.
package metrics

import (
	"time"
)

// Counter is a monotonically increasing counter.
type Counter interface {
	// Inc increments the counter by 1.
	Inc()

	// Add increments the counter by the given value.
	Add(delta float64)

	// Value returns the current value.
	Value() float64
}

// Gauge is a value that can go up and down.
type Gauge interface {
	// Set sets the gauge to a value.
	Set(value float64)

	// Add adds to the gauge.
	Add(delta float64)

	// Value returns the current value.
	Value() float64
}

// Histogram observes values and counts them in buckets.
type Histogram interface {
	// Observe records a value.
	Observe(value float64)

	// Value returns the current count.
	Count() uint64

	// Sum returns the sum of all observed values.
	Sum() float64
}

// Registry collects and exposes metrics.
type Registry interface {
	// Counter creates or returns a counter.
	Counter(name, help string, labels map[string]string) Counter

	// Gauge creates or returns a gauge.
	Gauge(name, help string, labels map[string]string) Gauge

	// Histogram creates or returns a histogram.
	Histogram(name, help string, buckets []float64, labels map[string]string) Histogram

	// Snapshot returns all current metric values.
	Snapshot() map[string]any

	// ExportPrometheus returns metrics in Prometheus text format.
	ExportPrometheus() ([]byte, error)

	// Reset clears all metrics.
	Reset()
}

// Standard metric names used across the system.
const (
	MetricHeartbeatSent     = "agent_heartbeat_sent_total"
	MetricHeartbeatFailed   = "agent_heartbeat_failed_total"
	MetricCommandsExecuted  = "agent_commands_executed_total"
	MetricCommandsFailed    = "agent_commands_failed_total"
	MetricCommandDuration   = "agent_command_duration_seconds"
	MetricConnectionsOpened = "agent_connections_opened_total"
	MetricConnectionsLost   = "agent_connections_lost_total"
	MetricBytesSent         = "agent_bytes_sent_total"
	MetricBytesReceived     = "agent_bytes_received_total"
	MetricStreamsOpened     = "agent_streams_opened_total"
	MetricStreamsClosed     = "agent_streams_closed_total"
	MetricReconnects        = "agent_reconnects_total"
	MetricStateTransitions  = "agent_state_transitions_total"
	MetricCPUPercent        = "agent_cpu_percent"
	MetricRAMUsedMB         = "agent_ram_used_mb"
	MetricDiskFreeMB        = "agent_disk_free_mb"
	MetricUptimeSeconds     = "agent_uptime_seconds"
	MetricActiveSessions    = "agent_active_sessions"
	MetricActiveStreams     = "agent_active_streams"
	MetricHealthChecks      = "agent_health_checks_total"
	MetricHealthFailures    = "agent_health_failures_total"
)

// DefaultHistogramBuckets are the default bucket boundaries.
var DefaultHistogramBuckets = []float64{
	0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1.0, 2.5, 5.0, 10.0, 30.0,
}

// Reporter periodically emits metrics to a sink.
type Reporter interface {
	// Start begins periodic reporting.
	Start(interval time.Duration)

	// Stop stops reporting.
	Stop()

	// AddMetric adds a dynamic metric to report.
	AddMetric(name string, valueFn func() float64)
}
