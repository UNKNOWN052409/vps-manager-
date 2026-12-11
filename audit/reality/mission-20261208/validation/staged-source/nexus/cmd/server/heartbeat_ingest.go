package main

import (
	"math"
	"time"

	"github.com/omega-vps/nexus/internal/digitaltwin"
	"github.com/omega-vps/nexus/internal/fleet"
	"github.com/omega-vps/protocol"
)

// ingestHeartbeatMetrics is shared by the authenticated WebSocket path and its
// regression tests. Observation times belong to the producer, not this receipt.
func ingestHeartbeatMetrics(manager *fleet.Manager, twin *digitaltwin.Twin, msg protocol.Heartbeat, clientIP string) {
	manager.UpdateHeartbeat(msg.NodeID, msg.NodeGroup, msg.Platform, msg.Distro, msg.Arch,
		msg.CPU, msg.RAM, msg.RAMTotal, msg.Disk, msg.DiskTotal, msg.NetSent, msg.NetRecv,
		msg.Load1, msg.Load5, msg.Uptime, clientIP, msg.Sample)
	offering := fleet.Offering{}
	if msg.Offering != nil {
		offering = fleet.Offering{
			Type: fleet.OfferingType(msg.Offering.Type), CPUCores: msg.Offering.CPUCores,
			CPUGHz: msg.Offering.CPUGHz, RAMGB: msg.Offering.RAMGB, GPUs: msg.Offering.GPUs,
			GPUModel: msg.Offering.GPUModel, VRAMGB: msg.Offering.VRAMGB,
			DiskGB: msg.Offering.DiskGB, BWGB: msg.Offering.BWGB,
			Capacity: protocol.CloneCapacityEnvelope(msg.Offering.Capacity),
		}
	}
	// An omitted offering withdraws the old snapshot instead of retaining it.
	manager.SetOffering(msg.NodeID, offering)
	if twin != nil {
		twin.UpdateNodeFromReal(heartbeatTwinNode(msg, time.Now()))
	}
}

func heartbeatTwinNode(msg protocol.Heartbeat, now time.Time) digitaltwin.TwinNode {
	// Negative load is an explicit unavailable sentinel rejected by the twin's
	// finite [0,1] checks. Zero CPU/RAM capacity means unknown without an envelope.
	n := digitaltwin.TwinNode{ID: msg.NodeID, CPULoad: -1, RAMUsed: -1, DiskUsed: -1}
	if msg.Sample != nil {
		n.SampleAtUnixMS = msg.Sample.AtUnixMS
	}
	if msg.Offering != nil && msg.Offering.Capacity != nil {
		at := msg.Offering.Capacity.AtUnixMS
		age := now.Sub(time.UnixMilli(at))
		if at > 0 && age >= -fleet.TelemetryFutureSkew && age <= fleet.TelemetryMaxAge {
			n.Capacity = protocol.CloneCapacityEnvelope(msg.Offering.Capacity)
		}
	}
	if fleet.SampleMetricAvailable(msg.Sample, "cpu", now) && finiteHeartbeatMetric(msg.CPU) && msg.CPU <= 100 {
		n.CPULoad = msg.CPU / 100
	}
	if fleet.SampleMetricAvailable(msg.Sample, "ram", now) && finiteHeartbeatMetric(msg.RAM) &&
		finiteHeartbeatMetric(msg.RAMTotal) && msg.RAMTotal > 0 && msg.RAM <= msg.RAMTotal {
		n.RAMUsed = msg.RAM / msg.RAMTotal
	}
	if fleet.SampleMetricAvailable(msg.Sample, "disk", now) && msg.DiskTotal > 0 && msg.Disk <= msg.DiskTotal &&
		msg.DiskTotal <= uint64(^uint(0)>>1) {
		n.DiskMB = int(msg.DiskTotal)
		n.DiskUsed = 1 - float64(msg.Disk)/float64(msg.DiskTotal)
	}
	return n
}

func finiteHeartbeatMetric(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0) && value >= 0
}

// heartbeatBackendMetrics excludes unavailable samples from live routing.
func heartbeatBackendMetrics(msg protocol.Heartbeat, now time.Time) (cpu, ram, load float64, ok bool) {
	if !fleet.SampleMetricAvailable(msg.Sample, "cpu", now) || !fleet.SampleMetricAvailable(msg.Sample, "ram", now) || !fleet.SampleMetricAvailable(msg.Sample, "load", now) {
		return 0, 0, 0, false
	}
	if !finiteHeartbeatMetric(msg.CPU) || msg.CPU > 100 || !finiteHeartbeatMetric(msg.RAM) || !finiteHeartbeatMetric(msg.RAMTotal) || msg.RAMTotal <= 0 || msg.RAM > msg.RAMTotal || !finiteHeartbeatMetric(msg.Load1) {
		return 0, 0, 0, false
	}
	return msg.CPU, msg.RAM / msg.RAMTotal * 100, msg.Load1, true
}
