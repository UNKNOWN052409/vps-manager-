// Package metrics provides Prometheus instrumentation for the OmegaVPS mesh.
//
// Exposes real-time metrics at /metrics for Prometheus scraping, including:
//   - Node status counts (alive, crashed, overloaded, quarantined)
//   - Reservoir resource totals (CPU, RAM, disk, GPU, bandwidth)
//   - Controller operation counts (reconciliations, revives, shutdowns)
//   - WebSocket connection and command pending counts
//   - Peer aggregation stats
//
// All metrics are registered once and updated atomically via the Exporter type.
package metrics

import (
	"sync"

	"github.com/omega-vps/nexus/internal/fleet"
	"github.com/prometheus/client_golang/prometheus"
)

// Exporter holds all Prometheus metric collectors and provides an atomic
// Update method that sets all gauge values from a single snapshot.
type Exporter struct {
	mu sync.Mutex

	// Node status gauges
	NodesTotal       prometheus.Gauge
	NodesAlive       prometheus.Gauge
	NodesCrashed     prometheus.Gauge
	NodesOverloaded  prometheus.Gauge
	NodesShutdown    prometheus.Gauge
	NodesUnknown     prometheus.Gauge
	NodesQuarantined prometheus.Gauge

	// Reservoir resource gauges
	ReservoirCPUCores prometheus.Gauge
	ReservoirRAMGB    prometheus.Gauge
	ReservoirDiskGB   prometheus.Gauge
	ReservoirGPUs     prometheus.Gauge
	ReservoirBWGB     prometheus.Gauge

	// Connection gauges
	ActiveConnections prometheus.Gauge
	ConnectionLimit   prometheus.Gauge
	PendingCommands   prometheus.Gauge

	// Controller counters (reset each scrape — use rate() in PromQL)
	TotalReconciliations prometheus.Gauge
	TotalRevives         prometheus.Gauge
	TotalShutdowns       prometheus.Gauge

	// Group gauges (label: group)
	GroupDesiredReplicas *prometheus.GaugeVec
	GroupAliveReplicas   *prometheus.GaugeVec
	GroupAvgCPU          *prometheus.GaugeVec
	GroupAvgRAM          *prometheus.GaugeVec

	// Peer tracking
	PeerCount prometheus.Gauge
}

// NewExporter creates and registers all Prometheus metrics.
func NewExporter() *Exporter {
	e := &Exporter{}

	e.NodesTotal = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "omegavps_nodes_total",
		Help: "Total number of nodes in the mesh.",
	})
	e.NodesAlive = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "omegavps_nodes_alive",
		Help: "Number of nodes currently alive.",
	})
	e.NodesCrashed = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "omegavps_nodes_crashed",
		Help: "Number of nodes in crashed state.",
	})
	e.NodesOverloaded = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "omegavps_nodes_overloaded",
		Help: "Number of nodes in overloaded state.",
	})
	e.NodesShutdown = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "omegavps_nodes_shutdown",
		Help: "Number of nodes gracefully shut down.",
	})
	e.NodesUnknown = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "omegavps_nodes_unknown",
		Help: "Number of nodes in unknown state.",
	})
	e.NodesQuarantined = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "omegavps_nodes_quarantined",
		Help: "Number of quarantined nodes.",
	})

	e.ReservoirCPUCores = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "omegavps_reservoir_cpu_cores",
		Help: "Total CPU cores across all alive nodes.",
	})
	e.ReservoirRAMGB = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "omegavps_reservoir_ram_gb",
		Help: "Total RAM in GB across all alive nodes.",
	})
	e.ReservoirDiskGB = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "omegavps_reservoir_disk_gb",
		Help: "Total disk in GB across all alive nodes.",
	})
	e.ReservoirGPUs = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "omegavps_reservoir_gpus",
		Help: "Total GPU count across all alive nodes.",
	})
	e.ReservoirBWGB = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "omegavps_reservoir_bw_gb",
		Help: "Total bandwidth in GB/mo across all alive nodes.",
	})

	e.ActiveConnections = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "omegavps_active_connections",
		Help: "Number of active WebSocket connections.",
	})
	e.ConnectionLimit = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "omegavps_connection_limit",
		Help: "Maximum configured WebSocket connections.",
	})
	e.PendingCommands = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "omegavps_pending_commands",
		Help: "Number of commands awaiting execution results.",
	})

	e.TotalReconciliations = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "omegavps_controller_reconciliations",
		Help: "Total number of reconciliation cycles.",
	})
	e.TotalRevives = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "omegavps_controller_revives",
		Help: "Total number of node revive attempts.",
	})
	e.TotalShutdowns = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "omegavps_controller_shutdowns",
		Help: "Total number of node shutdown commands sent.",
	})

	e.GroupDesiredReplicas = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "omegavps_group_desired_replicas",
		Help: "Desired replica count per group.",
	}, []string{"group"})
	e.GroupAliveReplicas = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "omegavps_group_alive_replicas",
		Help: "Actual alive replica count per group.",
	}, []string{"group"})
	e.GroupAvgCPU = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "omegavps_group_avg_cpu",
		Help: "Average CPU usage percentage per group.",
	}, []string{"group"})
	e.GroupAvgRAM = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "omegavps_group_avg_ram",
		Help: "Average RAM usage percentage per group.",
	}, []string{"group"})

	e.PeerCount = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "omegavps_peers_total",
		Help: "Number of peer Nexus instances being polled.",
	})

	// Register all collectors
	collectors := []prometheus.Collector{
		e.NodesTotal, e.NodesAlive, e.NodesCrashed, e.NodesOverloaded,
		e.NodesShutdown, e.NodesUnknown, e.NodesQuarantined,
		e.ReservoirCPUCores, e.ReservoirRAMGB, e.ReservoirDiskGB,
		e.ReservoirGPUs, e.ReservoirBWGB,
		e.ActiveConnections, e.ConnectionLimit, e.PendingCommands,
		e.TotalReconciliations, e.TotalRevives, e.TotalShutdowns,
		e.GroupDesiredReplicas, e.GroupAliveReplicas, e.GroupAvgCPU, e.GroupAvgRAM,
		e.PeerCount,
	}
	for _, c := range collectors {
		prometheus.MustRegister(c)
	}

	return e
}

// UpdateSnapshot contains all values needed to update the metrics once.
type UpdateSnapshot struct {
	// Node counts
	NodesTotal       int
	NodesAlive       int
	NodesCrashed     int
	NodesOverloaded  int
	NodesShutdown    int
	NodesUnknown     int
	NodesQuarantined int

	// Reservoir
	ReservoirCPUCores float64
	ReservoirRAMGB    float64
	ReservoirDiskGB   float64
	ReservoirGPUs     int
	ReservoirBWGB     float64

	// Connections
	ActiveConns     int64
	ConnectionLimit int64
	PendingCmds     int

	// Controller counts (cumulative)
	TotalReconciliations int64
	TotalRevives         int64
	TotalShutdowns       int64

	// Per-group metrics
	Groups []GroupSnapshot

	// Peer count
	PeerCount int
}

// GroupSnapshot holds metrics for one group.
type GroupSnapshot struct {
	Name            string
	DesiredReplicas int
	AliveCount      int
	AvgCPU          float64
	AvgRAM          float64
}

// Update atomically updates all gauge values from a snapshot.
// This is designed to be called from a single goroutine (e.g., a metrics ticker).
func (e *Exporter) Update(snapshot UpdateSnapshot) {
	e.mu.Lock()
	defer e.mu.Unlock()

	e.NodesTotal.Set(float64(snapshot.NodesTotal))
	e.NodesAlive.Set(float64(snapshot.NodesAlive))
	e.NodesCrashed.Set(float64(snapshot.NodesCrashed))
	e.NodesOverloaded.Set(float64(snapshot.NodesOverloaded))
	e.NodesShutdown.Set(float64(snapshot.NodesShutdown))
	e.NodesUnknown.Set(float64(snapshot.NodesUnknown))
	e.NodesQuarantined.Set(float64(snapshot.NodesQuarantined))

	e.ReservoirCPUCores.Set(snapshot.ReservoirCPUCores)
	e.ReservoirRAMGB.Set(snapshot.ReservoirRAMGB)
	e.ReservoirDiskGB.Set(float64(snapshot.ReservoirDiskGB))
	e.ReservoirGPUs.Set(float64(snapshot.ReservoirGPUs))
	e.ReservoirBWGB.Set(snapshot.ReservoirBWGB)

	e.ActiveConnections.Set(float64(snapshot.ActiveConns))
	e.ConnectionLimit.Set(float64(snapshot.ConnectionLimit))
	e.PendingCommands.Set(float64(snapshot.PendingCmds))

	e.TotalReconciliations.Set(float64(snapshot.TotalReconciliations))
	e.TotalRevives.Set(float64(snapshot.TotalRevives))
	e.TotalShutdowns.Set(float64(snapshot.TotalShutdowns))

	// Per-group metrics
	e.GroupDesiredReplicas.Reset()
	e.GroupAliveReplicas.Reset()
	e.GroupAvgCPU.Reset()
	e.GroupAvgRAM.Reset()
	for _, g := range snapshot.Groups {
		e.GroupDesiredReplicas.WithLabelValues(g.Name).Set(float64(g.DesiredReplicas))
		e.GroupAliveReplicas.WithLabelValues(g.Name).Set(float64(g.AliveCount))
		e.GroupAvgCPU.WithLabelValues(g.Name).Set(g.AvgCPU)
		e.GroupAvgRAM.WithLabelValues(g.Name).Set(g.AvgRAM)
	}

	e.PeerCount.Set(float64(snapshot.PeerCount))
}

// BuildSnapshot collects a complete metrics snapshot from the Manager.
// Takes concrete values for connection stats to avoid import cycle with fleet package.
func BuildSnapshot(manager *fleet.Manager, activeConns, connLimit int64, pendingCmds int, controllerStats ControllerStatsProvider, peerCount int) UpdateSnapshot {
	s := UpdateSnapshot{
		ConnectionLimit: connLimit,
		ActiveConns:     activeConns,
		PendingCmds:     pendingCmds,
		PeerCount:       peerCount,
	}

	nodes := manager.ListNodes()
	for _, n := range nodes {
		s.NodesTotal++
		switch n.Status {
		case fleet.StatusAlive:
			s.NodesAlive++
		case fleet.StatusCrashed:
			s.NodesCrashed++
		case fleet.StatusOverloaded:
			s.NodesOverloaded++
		case fleet.StatusUserShutdown:
			s.NodesShutdown++
		case fleet.StatusQuarantined:
			s.NodesQuarantined++
		default:
			s.NodesUnknown++
		}
	}

	reservoir := manager.GetReservoir()
	s.ReservoirCPUCores = reservoir.TotalCPUCores
	s.ReservoirRAMGB = reservoir.TotalRAMGB
	s.ReservoirDiskGB = float64(reservoir.TotalDiskGB)
	s.ReservoirGPUs = reservoir.TotalGPUs
	s.ReservoirBWGB = float64(reservoir.TotalBWGB)

	if controllerStats != nil {
		s.TotalReconciliations = controllerStats.TotalReconciliations()
		s.TotalRevives = controllerStats.TotalRevives()
		s.TotalShutdowns = controllerStats.TotalShutdowns()
	}

	groups := manager.GetGroups()
	for name := range groups {
		gs := manager.GetGroupState(name)
		desired := 0
		if gs != nil {
			desired = gs.DesiredReplicas
		}
		aliveCount := manager.CountAliveInGroup(name)
		avgCPU, avgRAM, _ := manager.GetGroupMetrics(name)
		s.Groups = append(s.Groups, GroupSnapshot{
			Name: name, DesiredReplicas: desired,
			AliveCount: aliveCount, AvgCPU: avgCPU, AvgRAM: avgRAM,
		})
	}

	return s
}

// ControllerStatsProvider allows the metric exporter to query controller state
// without importing the controller package (avoids import cycles).
type ControllerStatsProvider interface {
	TotalReconciliations() int64
	TotalRevives() int64
	TotalShutdowns() int64
}
