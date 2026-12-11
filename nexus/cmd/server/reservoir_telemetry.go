package main

import (
	"math"
	"sort"
	"time"

	"github.com/omega-vps/nexus/internal/fleet"
	"github.com/omega-vps/protocol"
)

const reservoirAvailabilityReason = "authenticated_fresh_eligible_reservation_snapshot_unavailable"

// These fields retain their wire names, but unavailable values are explicit
// nulls. Fleet status, receipt time and advertisements do not attest a current
// authenticated connection or an unreserved resource entitlement.
type reservoirNodeBrief struct {
	ID                    string                     `json:"id"`
	Group                 string                     `json:"group"`
	Status                string                     `json:"status"`
	OfferingType          string                     `json:"offering_type"`
	Platform              string                     `json:"platform"`
	Arch                  string                     `json:"arch"`
	Alive                 *bool                      `json:"alive"`
	AliveReason           string                     `json:"alive_reason"`
	ReportedAlive         bool                       `json:"reported_alive"`
	ConnectionState       string                     `json:"connection_state"`
	ConfirmedDisconnectAt *time.Time                 `json:"confirmed_disconnect_at"`
	LastSeen              *time.Time                 `json:"last_seen"`
	Sample                *protocol.HeartbeatSample  `json:"sample"`
	HeartbeatState        string                     `json:"heartbeat_state"`
	CPUUsage              *float64                   `json:"cpu_usage"`
	RAMUsage              *float64                   `json:"ram_usage"`
	RAMTotal              *float64                   `json:"ram_total"`
	DiskFree              *uint64                    `json:"disk_free"`
	DiskTotal             *uint64                    `json:"disk_total"`
	GPUModel              string                     `json:"gpu_model,omitempty"`
	GPUs                  *int                       `json:"gpus"`
	CPUCores              *int                       `json:"cpu_cores"`
	RAMGB                 *float64                   `json:"ram_gb"`
	DiskGB                *uint64                    `json:"disk_gb"`
	BWGB                  *uint64                    `json:"bw_gb"`
	OfferingState         string                     `json:"offering_state"`
	ReportedCapacity      *protocol.CapacityEnvelope `json:"reported_capacity"`
	ReportedCapacityState string                     `json:"reported_capacity_state"`
	UnknownReasons        map[string]string          `json:"unknown_reasons"`
}

type reservoirReportedTotals struct {
	TotalCPUCores  *int              `json:"total_cpu_cores"`
	TotalRAMGB     *float64          `json:"total_ram_gb"`
	TotalDiskGB    *uint64           `json:"total_disk_gb"`
	TotalGPUs      *int              `json:"total_gpus"`
	TotalBWGB      *uint64           `json:"total_bw_gb"`
	UnknownReasons map[string]string `json:"unknown_reasons"`
}

func reservoirObservationState(at int64, sourceOK bool, now time.Time) string {
	if at <= 0 || !sourceOK {
		return "unknown"
	}
	age := now.Sub(time.UnixMilli(at))
	if age < -fleet.TelemetryFutureSkew {
		return "future"
	}
	if age > fleet.TelemetryMaxAge {
		return "stale"
	}
	return "fresh"
}

// Legacy offering scalars have neither per-field validity nor a measured-zero
// flag. An omitted scalar and a zero report cannot be distinguished. Measured
// zeros remain available in the original capacity envelope, with its scope.
func reservoirReportedValue[T ~int | ~uint64 | ~float64](value T, key string, reasons map[string]string) *T {
	if value < 0 || math.IsNaN(float64(value)) || math.IsInf(float64(value), 0) {
		reasons[key] = "invalid_report"
		return nil
	}
	if value == 0 {
		reasons[key] = "missing_or_zero_report_without_measurement_provenance"
		return nil
	}
	return &value
}

func reservoirReportedTotal[T ~int | ~uint64 | ~float64](nodes []reservoirNodeBrief, field func(reservoirNodeBrief) *T, key string, reasons map[string]string) *T {
	var sum T
	for _, node := range nodes {
		value := field(node)
		if value == nil {
			reasons[key] = "incomplete_reports"
			return nil
		}
		next := sum + *value
		if next < sum || math.IsInf(float64(next), 0) {
			reasons[key] = "report_sum_overflow"
			return nil
		}
		sum = next
	}
	return &sum
}

func reservoirTelemetry(mgr *fleet.Manager, now time.Time) map[string]interface{} {
	var nodes []*fleet.Node
	if mgr != nil {
		nodes = mgr.ListNodes()
	}
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].ID < nodes[j].ID })
	briefs := make([]reservoirNodeBrief, 0, len(nodes))
	reportedAlive, reportedCrashed, reports := 0, 0, 0
	for _, n := range nodes {
		o := n.Offering
		b := reservoirNodeBrief{
			ID: n.ID, Group: n.Group, Status: string(n.Status), OfferingType: string(o.Type),
			Platform: n.Platform, Arch: n.Arch, GPUModel: o.GPUModel,
			AliveReason: "authenticated_connection_state_unavailable", ConnectionState: "unknown",
			ReportedAlive: n.Status == fleet.StatusAlive || n.Status == fleet.StatusOverloaded,
			Sample:        protocol.CloneHeartbeatSample(n.Sample), HeartbeatState: "missing",
			OfferingState: "unknown", ReportedCapacityState: "missing",
			ReportedCapacity: protocol.CloneCapacityEnvelope(o.Capacity), UnknownReasons: make(map[string]string),
		}
		if b.ReportedAlive {
			reportedAlive++
		}
		if n.Status == fleet.StatusCrashed {
			reportedCrashed++
		}
		if !n.LastSeen.IsZero() {
			at := n.LastSeen
			b.LastSeen = &at
		} else {
			b.UnknownReasons["last_seen"] = "server_receipt_unavailable"
		}
		if !n.ConfirmedDisconnectAt.IsZero() {
			at := n.ConfirmedDisconnectAt
			b.ConfirmedDisconnectAt = &at
			closed := false
			b.Alive, b.AliveReason, b.ConnectionState = &closed, "confirmed_disconnect", "disconnected"
		}
		if n.Sample != nil {
			b.HeartbeatState = reservoirObservationState(n.Sample.AtUnixMS, n.Sample.Source == protocol.HeartbeatSourceHostOS, now)
		} else {
			b.UnknownReasons["sample"] = "heartbeat_missing"
		}
		if o.Capacity != nil {
			b.ReportedCapacityState = reservoirObservationState(o.Capacity.AtUnixMS, o.Capacity.Scope == protocol.CapacityScopeVisible, now)
		} else {
			b.UnknownReasons["reported_capacity"] = "capacity_envelope_missing"
		}
		metricReason := "measurement_invalid_or_unavailable"
		if b.HeartbeatState != "fresh" {
			metricReason = "heartbeat_" + b.HeartbeatState
		}
		if b.ConnectionState == "disconnected" {
			metricReason = "confirmed_disconnect"
		}
		for _, key := range []string{"cpu_usage", "ram_usage", "ram_total", "disk_free", "disk_total"} {
			b.UnknownReasons[key] = metricReason
		}
		if b.ConnectionState != "disconnected" {
			if n.MetricAvailable("cpu", now) {
				value := n.CPUUsage
				b.CPUUsage = &value
				delete(b.UnknownReasons, "cpu_usage")
			}
			if n.MetricAvailable("ram", now) {
				used, total := n.RAMUsage, n.RAMTotal
				b.RAMUsage, b.RAMTotal = &used, &total
				delete(b.UnknownReasons, "ram_usage")
				delete(b.UnknownReasons, "ram_total")
			}
			if n.MetricAvailable("disk", now) {
				free, total := n.DiskFree, n.DiskTotal
				b.DiskFree, b.DiskTotal = &free, &total
				delete(b.UnknownReasons, "disk_free")
				delete(b.UnknownReasons, "disk_total")
			}
		}
		b.CPUCores = reservoirReportedValue(o.CPUCores, "cpu_cores", b.UnknownReasons)
		b.RAMGB = reservoirReportedValue(o.RAMGB, "ram_gb", b.UnknownReasons)
		b.GPUs = reservoirReportedValue(o.GPUs, "gpus", b.UnknownReasons)
		b.DiskGB = reservoirReportedValue(o.DiskGB, "disk_gb", b.UnknownReasons)
		b.BWGB = reservoirReportedValue(o.BWGB, "bw_gb", b.UnknownReasons)
		if o.Type != "" || o.CPUCores != 0 || o.CPUGHz != 0 || o.RAMGB != 0 || o.GPUs != 0 || o.GPUModel != "" || o.VRAMGB != 0 || o.DiskGB != 0 || o.BWGB != 0 || o.Capacity != nil {
			b.OfferingState = "reported_unverified"
			reports++
		}
		briefs = append(briefs, b)
	}
	var reported *reservoirReportedTotals
	reportedState, reportedReason := "unknown", "no_reported_offerings"
	if reports > 0 {
		reported = &reservoirReportedTotals{UnknownReasons: make(map[string]string)}
		reported.TotalCPUCores = reservoirReportedTotal(briefs, func(n reservoirNodeBrief) *int { return n.CPUCores }, "total_cpu_cores", reported.UnknownReasons)
		reported.TotalRAMGB = reservoirReportedTotal(briefs, func(n reservoirNodeBrief) *float64 { return n.RAMGB }, "total_ram_gb", reported.UnknownReasons)
		reported.TotalDiskGB = reservoirReportedTotal(briefs, func(n reservoirNodeBrief) *uint64 { return n.DiskGB }, "total_disk_gb", reported.UnknownReasons)
		reported.TotalGPUs = reservoirReportedTotal(briefs, func(n reservoirNodeBrief) *int { return n.GPUs }, "total_gpus", reported.UnknownReasons)
		reported.TotalBWGB = reservoirReportedTotal(briefs, func(n reservoirNodeBrief) *uint64 { return n.BWGB }, "total_bw_gb", reported.UnknownReasons)
		reportedState, reportedReason = "reported_unverified", "node_reports_are_not_reservations_or_independent_resource_proof"
	}
	var inventory interface{}
	inventoryState, inventoryReason := "unknown", "fleet_snapshot_unavailable"
	if mgr != nil {
		inventoryState, inventoryReason = "observed", "local_inventory_not_authenticated_connections"
		inventory = map[string]interface{}{
			"total_nodes": len(nodes), "reported_alive_nodes": reportedAlive,
			"reported_crashed_nodes": reportedCrashed, "reporting_nodes": reports,
		}
	} else {
		reportedReason = "fleet_snapshot_unavailable"
	}
	// The route receives neither the authenticated connection registry nor a
	// reservation ledger. Even a fresh host sample cannot establish availability.
	// Preserve unknown instead of presenting raw fleet offers as a free pool.
	return map[string]interface{}{
		"observed_at": now,
		"reservoir":   nil, "reservoir_state": "unknown", "reservoir_reason": reservoirAvailabilityReason,
		"reservoir_scope":      "available_authenticated_fresh_eligible_reservations",
		"configured_reservoir": nil, "configured_reservoir_state": "unknown",
		"configured_reservoir_reason": "configuration_provenance_unavailable_in_fleet_snapshot",
		"configured_reservoir_scope":  "configured_inventory_with_source_provenance",
		"reported_reservoir":          reported, "reported_reservoir_state": reportedState,
		"reported_reservoir_reason": reportedReason, "reported_reservoir_scope": "local_inventory_including_inactive",
		"independent_resource_proof": nil, "independent_resource_proof_state": "unknown",
		"independent_resource_proof_reason": "independent_resource_attestation_unavailable",
		"independent_resource_proof_scope":  "independent_resource_attestation",
		"inventory":                         inventory, "inventory_state": inventoryState, "inventory_reason": inventoryReason,
		"inventory_scope": "local_fleet_snapshot_including_inactive",
		"metrics_scope":   "fresh_reported_host_samples_excluding_confirmed_disconnects",
		"offering_scope":  "node_reports_not_available_resources",
		"last_seen_scope": "server_receipt_not_sample_time",
		"nodes":           briefs,
	}
}
