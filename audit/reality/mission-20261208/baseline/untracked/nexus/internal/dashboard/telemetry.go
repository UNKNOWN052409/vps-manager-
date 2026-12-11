package dashboard

import (
	"time"

	"github.com/omega-vps/nexus/internal/fleet"
	"github.com/omega-vps/protocol"
)

func disconnectTime(at time.Time) *time.Time {
	if at.IsZero() {
		return nil
	}
	return &at
}

func disconnectTimePtr(at *time.Time) *time.Time {
	if at == nil {
		return nil
	}
	return disconnectTime(*at)
}

// A fresh reported measurement is not proof of an open transport connection.
// Retain the original disconnect time and sample even for recent historical data.
func annotateProvenance(n *nodeJSON, now time.Time) {
	n.ConnectionState = "unknown"
	if n.ConfirmedDisconnectAt != nil && !n.ConfirmedDisconnectAt.IsZero() && !n.ConfirmedDisconnectAt.After(now.Add(fleet.TelemetryFutureSkew)) {
		n.ConnectionState = "disconnected"
	}
	n.HeartbeatState = "missing"
	if n.IdentityConflict {
		n.HeartbeatState = "identity_conflict"
		return
	}
	if n.Sample == nil {
		return
	}
	n.HeartbeatState = "unknown"
	if n.Sample.Source != protocol.HeartbeatSourceHostOS || n.Sample.AtUnixMS <= 0 {
		return
	}
	age := now.Sub(time.UnixMilli(n.Sample.AtUnixMS))
	switch {
	case age < -fleet.TelemetryFutureSkew:
		n.HeartbeatState = "future"
	case age > metricMaxAge:
		n.HeartbeatState = "stale"
	default:
		n.HeartbeatState = "fresh"
	}
}

func reportedOffering(o fleet.Offering) *offeringJSON {
	if o.Type == "" && o.Capacity == nil && o.CPUCores == 0 && o.CPUGHz == 0 && o.RAMGB == 0 && o.GPUs == 0 && o.GPUModel == "" && o.VRAMGB == 0 && o.DiskGB == 0 && o.BWGB == 0 {
		return nil
	}
	// Legacy scalars and visible ceiling envelopes are node reports, never
	// verified free capacity or entitlement. Keep envelope age and uncertainty.
	out := &offeringJSON{
		Type: string(o.Type), CPUCores: o.CPUCores, CPUGHz: o.CPUGHz, RAMGB: o.RAMGB,
		GPUs: o.GPUs, GPUModel: o.GPUModel, VRAMGB: o.VRAMGB, DiskGB: o.DiskGB, BWGB: o.BWGB,
		CapacityState: "reported_unverified", ReportedCapacity: protocol.CloneCapacityEnvelope(o.Capacity),
	}
	if o.CPUCores < 0 {
		out.CPUCores = 0
		out.CapacityState = "invalid_report"
	}
	if o.GPUs < 0 {
		out.GPUs = 0
		out.CapacityState = "invalid_report"
	}
	if !finiteNonnegative(o.CPUGHz) {
		out.CPUGHz = 0
		out.CapacityState = "invalid_report"
	}
	if !finiteNonnegative(o.RAMGB) {
		out.RAMGB = 0
		out.CapacityState = "invalid_report"
	}
	if !finiteNonnegative(o.VRAMGB) {
		out.VRAMGB = 0
		out.CapacityState = "invalid_report"
	}
	return out
}

// reportedReservoir is inventory, including inactive nodes, not available
// capacity. Missing offerings and invalid/overflowing sums stay unknown.
func (h *Handler) reportedReservoir() (*fleet.Reservoir, string) {
	if h.Manager == nil {
		return nil, "unknown"
	}
	var r fleet.Reservoir
	reports := 0
	for _, n := range h.Manager.ListNodes() {
		r.TotalNodes++
		if n.Status == fleet.StatusAlive {
			r.AliveNodes++
		}
		if n.Status == fleet.StatusCrashed {
			r.CrashedNodes++
		}
		o := n.Offering
		if reportedOffering(o) == nil {
			continue
		}
		reports++
		if o.CPUCores < 0 || o.GPUs < 0 || !finiteNonnegative(o.CPUGHz) || !finiteNonnegative(o.RAMGB) || !finiteNonnegative(o.VRAMGB) ||
			o.GPUs > int(^uint(0)>>1)-r.TotalGPUs || ^uint64(0)-r.TotalDiskGB < o.DiskGB || ^uint64(0)-r.TotalBWGB < o.BWGB {
			return nil, "invalid_or_overflow"
		}
		r.TotalCPUCores += float64(o.CPUCores)
		r.TotalRAMGB += o.RAMGB
		r.TotalDiskGB += o.DiskGB
		r.TotalGPUs += o.GPUs
		r.TotalBWGB += o.BWGB
		if !finiteNonnegative(r.TotalCPUCores) || !finiteNonnegative(r.TotalRAMGB) {
			return nil, "invalid_or_overflow"
		}
		if o.GPUModel != "" {
			r.GPUModels = append(r.GPUModels, o.GPUModel)
		}
		switch o.Type {
		case fleet.OfferingFull:
			r.FullNodes++
		case fleet.OfferingCPU:
			r.CPUNodes++
		case fleet.OfferingGPU:
			r.GPUNodes++
		case fleet.OfferingBandwidth:
			r.BWNodes++
		case fleet.OfferingStorage:
			r.StorageNodes++
		}
	}
	if reports == 0 {
		return nil, "unknown"
	}
	return &r, "reported_unverified"
}
