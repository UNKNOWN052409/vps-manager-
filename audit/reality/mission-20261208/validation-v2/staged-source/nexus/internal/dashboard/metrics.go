package dashboard

import (
	"github.com/omega-vps/nexus/internal/fleet"
	"github.com/omega-vps/protocol"
	"math"
	"time"
)

// Metric age is a dashboard observation bound, not a replacement for fleet health.
const metricMaxAge = fleet.TelemetryMaxAge

type statsJSON struct {
	Total                 int      `json:"total"`
	Alive                 int      `json:"alive"`
	Recovering            int      `json:"recovering"`
	Crashed               int      `json:"crashed"`
	UserShutdown          int      `json:"user_shutdown"`
	Overloaded            int      `json:"overloaded"`
	Unknown               int      `json:"unknown"`
	Quarantined           int      `json:"quarantined"`
	CPUAvg                *float64 `json:"cpu_avg"`
	RAMAvg                *float64 `json:"ram_avg"`
	CPUSamples            int      `json:"cpu_samples"`
	RAMSamples            int      `json:"ram_samples"`
	CPUUnknown            int      `json:"cpu_unknown"`
	RAMUnknown            int      `json:"ram_unknown"`
	TrafficTotal          *uint64  `json:"traffic_total"`
	TrafficSamples        int      `json:"traffic_samples"`
	TrafficUnknown        int      `json:"traffic_unknown"`
	TrafficOverflow       bool     `json:"traffic_overflow"`
	TrafficKind           string   `json:"traffic_kind"`
	RAMUnit               string   `json:"ram_unit"`
	DiskUnit              string   `json:"disk_unit"`
	TrafficScope          string   `json:"traffic_scope"`
	MetricScope           string   `json:"metric_scope"`
	MetricMaxAgeSeconds   int      `json:"metric_max_age_seconds"`
	Peers                 int      `json:"peers"`
	IsPrimary             bool     `json:"is_primary"`
	NexusID               string   `json:"nexus_id"`
	StatusScope           string   `json:"status_scope"`
	HeartbeatFresh        int      `json:"heartbeat_fresh"`
	HeartbeatStale        int      `json:"heartbeat_stale"`
	HeartbeatUnknown      int      `json:"heartbeat_unknown"`
	Disconnected          int      `json:"disconnected"`
	DuplicateObservations int      `json:"duplicate_observations"`
	ConflictingNodes      int      `json:"conflicting_nodes"`
}

func finiteNonnegative(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0
}

// Availability follows the original sample, independently of heartbeat receipt.
func annotateNode(n *nodeJSON, now time.Time) {
	n.RAMUnit, n.DiskUnit, n.TrafficKind = "MiB", "MiB", "reported_bytes"
	n.Sample = protocol.CloneHeartbeatSample(n.Sample)
	annotateProvenance(n, now)
	sample := fleet.Node{Sample: n.Sample, CPUUsage: n.CPUUsage, RAMUsage: n.RAMUsage, RAMTotal: n.RAMTotal, DiskFree: n.DiskFree, DiskTotal: n.DiskTotal, NetSent: n.NetSent, NetRecv: n.NetRecv, Load1: n.Load1, Load5: n.Load5}
	n.CPUAvailable = sample.MetricAvailable("cpu", now)
	n.RAMAvailable = sample.MetricAvailable("ram", now)
	n.DiskAvailable = sample.MetricAvailable("disk", now)
	n.TrafficAvailable = sample.MetricAvailable("network", now)
	n.LoadAvailable = sample.MetricAvailable("load", now)
	n.UptimeAvailable = sample.MetricAvailable("uptime", now)
	if !n.CPUAvailable {
		n.CPUUsage = 0
	}
	if !n.RAMAvailable {
		n.RAMUsage, n.RAMTotal = 0, 0
	}
	if !n.DiskAvailable {
		n.DiskFree, n.DiskTotal = 0, 0
	}
	if !n.TrafficAvailable {
		n.NetSent, n.NetRecv = 0, 0
	}
	if !n.LoadAvailable {
		n.Load1, n.Load5 = 0, 0
	}
	if !n.UptimeAvailable {
		n.Uptime = 0
	}
}

// nodeSnapshot gives local and peer observations exactly the same interpretation.
func (h *Handler) nodeSnapshot(now time.Time) []nodeJSON {
	items := make([]nodeJSON, 0)
	indices := make(map[string]int)
	localIDs := make(map[string]bool)
	if h.Manager != nil {
		for _, n := range h.Manager.ListNodes() {
			nj := nodeJSON{
				ID: n.ID, Group: n.Group, Status: string(n.Status),
				Platform: n.Platform, Distro: n.Distro, Arch: n.Arch,
				CPUUsage: n.CPUUsage, RAMUsage: n.RAMUsage, RAMTotal: n.RAMTotal,
				DiskFree: n.DiskFree, DiskTotal: n.DiskTotal,
				NetSent: n.NetSent, NetRecv: n.NetRecv,
				Load1: n.Load1, Load5: n.Load5, Uptime: n.Uptime,
				LastSeen: n.LastSeen.Format(time.RFC3339), PeerID: h.NexusID,
				Sample:                protocol.CloneHeartbeatSample(n.Sample),
				ConfirmedDisconnectAt: disconnectTime(n.ConfirmedDisconnectAt),
				ObservationCount:      1,
			}
			nj.Offering = reportedOffering(n.Offering)
			annotateNode(&nj, now)
			indices[n.ID], localIDs[n.ID] = len(items), true
			items = append(items, nj)
		}
	}
	if h.IsPrimary && h.PeerNodesPtr != nil {
		if h.PeerNodesMu != nil {
			h.PeerNodesMu.RLock()
			defer h.PeerNodesMu.RUnlock()
		}
		for _, p := range *h.PeerNodesPtr {
			if index, exists := indices[p.ID]; p.ID != "" && exists {
				count := items[index].ObservationCount + 1
				if !localIDs[p.ID] {
					// Multiple remote claims cannot establish an authoritative owner.
					// Keep one unknown identity rather than choosing by arrival order.
					items[index] = nodeJSON{ID: p.ID, Status: "UNKNOWN", IdentityConflict: true}
					annotateNode(&items[index], now)
				}
				items[index].ObservationCount = count
				continue
			}
			nj := nodeJSON{
				ID: p.ID, Group: p.Group, Status: p.Status,
				Platform: p.Platform, Distro: p.Distro, Arch: p.Arch,
				CPUUsage: p.CPUUsage, RAMUsage: p.RAMUsage, RAMTotal: p.RAMTotal,
				DiskFree: p.DiskFree, DiskTotal: p.DiskTotal,
				NetSent: p.NetSent, NetRecv: p.NetRecv, Uptime: p.Uptime,
				Load1: p.Load1, Load5: p.Load5,
				LastSeen: p.LastSeen, PeerID: p.PeerID,
				Sample:                protocol.CloneHeartbeatSample(p.Sample),
				ConfirmedDisconnectAt: disconnectTimePtr(p.ConfirmedDisconnectAt),
				ObservationCount:      1,
			}
			annotateNode(&nj, now)
			if p.LoadAvailable != nil && !*p.LoadAvailable {
				nj.LoadAvailable = false
				nj.Load1, nj.Load5 = 0, 0
			}
			if p.UptimeAvailable != nil && !*p.UptimeAvailable {
				nj.UptimeAvailable = false
				nj.Uptime = 0
			}
			// Peer flags can only further restrict original sample validity.
			// A true flag never overrides the local freshness/validity checks.
			if p.CPUAvailable != nil && !*p.CPUAvailable {
				nj.CPUAvailable, nj.CPUUsage = false, 0
			}
			if (p.RAMAvailable != nil && !*p.RAMAvailable) || (p.RAMUnit != "" && p.RAMUnit != "MiB") {
				nj.RAMAvailable, nj.RAMUsage, nj.RAMTotal = false, 0, 0
			}
			if (p.DiskAvailable != nil && !*p.DiskAvailable) || (p.DiskUnit != "" && p.DiskUnit != "MiB") {
				nj.DiskAvailable, nj.DiskFree, nj.DiskTotal = false, 0, 0
			}
			if (p.TrafficAvailable != nil && !*p.TrafficAvailable) || (p.TrafficKind != "" && p.TrafficKind != "reported_bytes") {
				nj.TrafficAvailable, nj.NetSent, nj.NetRecv = false, 0, 0
			}
			if p.ID != "" {
				indices[p.ID] = len(items)
			}
			items = append(items, nj)
		}
	}
	return items
}

func aggregateNodes(nodes []nodeJSON) statsJSON {
	s := statsJSON{TrafficKind: "reported_bytes", RAMUnit: "MiB", DiskUnit: "MiB", TrafficScope: "recent_reported_samples", MetricScope: "recent_alive_samples_excluding_confirmed_disconnects", MetricMaxAgeSeconds: int(metricMaxAge.Seconds())}
	s.StatusScope = "reported_fleet_state_not_connection_availability"
	var cpuSum, ramSum float64
	var traffic uint64
	addBytes := func(v uint64) {
		if ^uint64(0)-traffic < v {
			s.TrafficOverflow = true
			return
		}
		traffic += v
	}
	for _, n := range nodes {
		s.Total++
		if n.ObservationCount > 1 {
			s.DuplicateObservations += n.ObservationCount - 1
		}
		if n.IdentityConflict {
			s.ConflictingNodes++
		}
		switch n.HeartbeatState {
		case "fresh":
			s.HeartbeatFresh++
		case "stale":
			s.HeartbeatStale++
		default:
			s.HeartbeatUnknown++
		}
		if n.ConnectionState == "disconnected" {
			s.Disconnected++
		}
		switch n.Status {
		case "ALIVE":
			s.Alive++
			if n.CPUAvailable && n.ConnectionState != "disconnected" {
				cpuSum += n.CPUUsage
				s.CPUSamples++
			}
			if n.RAMAvailable && n.ConnectionState != "disconnected" {
				ramSum += n.RAMUsage
				s.RAMSamples++
			}
		case "RECOVERING":
			s.Recovering++
		case "CRASHED":
			s.Crashed++
		case "USER_SHUTDOWN":
			s.UserShutdown++
		case "OVERLOADED":
			s.Overloaded++
		case "QUARANTINED":
			s.Quarantined++
		default:
			s.Unknown++
		}
		if n.TrafficAvailable {
			addBytes(n.NetSent)
			addBytes(n.NetRecv)
			s.TrafficSamples++
		}
	}
	s.CPUUnknown = s.Alive - s.CPUSamples
	s.RAMUnknown = s.Alive - s.RAMSamples
	s.TrafficUnknown = s.Total - s.TrafficSamples
	if s.CPUSamples > 0 {
		v := cpuSum / float64(s.CPUSamples)
		s.CPUAvg = &v
	}
	if s.RAMSamples > 0 && finiteNonnegative(ramSum) {
		v := ramSum / float64(s.RAMSamples)
		s.RAMAvg = &v
	}
	if s.TrafficSamples > 0 && !s.TrafficOverflow {
		s.TrafficTotal = &traffic
	}
	return s
}

func (h *Handler) currentStats(now time.Time) statsJSON {
	nodes := h.nodeSnapshot(now)
	s := aggregateNodes(nodes)
	s.NexusID, s.IsPrimary = h.NexusID, h.IsPrimary
	for _, n := range nodes {
		if n.PeerID != h.NexusID {
			s.Peers++
		}
	}
	return s
}

// LocalNodesSnapshot is the local peer-export adapter. It deliberately excludes
// already-aggregated peers, preventing a peer-of-peer from being counted twice.
func (h *Handler) LocalNodesSnapshot(now time.Time) []nodeJSON {
	local := *h
	local.IsPrimary = false
	return local.nodeSnapshot(now)
}

// LocalStatsSnapshot applies the same units, sample population and unknown-value
// contract as /api/stats, while exporting only this Nexus's local observations.
func (h *Handler) LocalStatsSnapshot(now time.Time) statsJSON {
	local := *h
	local.IsPrimary = false
	return local.currentStats(now)
}
