package main

import (
	"math"
	"testing"
	"time"

	"github.com/omega-vps/nexus/internal/digitaltwin"
	"github.com/omega-vps/nexus/internal/fleet"
	"github.com/omega-vps/protocol"
)

func testIngestHeartbeat(now time.Time) protocol.Heartbeat {
	cpu, memory, available := int64(500), int64(1<<30), int64(1<<29)
	bound := func(value *int64) protocol.CapacityBound {
		return protocol.CapacityBound{State: protocol.CapacityMeasured, UpperBound: value, Sources: []string{"fixture"}}
	}
	return protocol.Heartbeat{
		NodeID: "ingest-property", CPU: 25, RAM: 512, RAMTotal: 1024, Disk: 512, DiskTotal: 1024,
		NetSent: 3000, NetRecv: 6000,
		Sample: &protocol.HeartbeatSample{AtUnixMS: now.UnixMilli(), Source: protocol.HeartbeatSourceHostOS,
			NetworkWindowMS: 1500, Valid: map[string]bool{"cpu": true, "ram": true, "disk": true, "network": true}},
		Offering: &protocol.Offering{CPUCores: 999, RAMGB: 999,
			Capacity: &protocol.CapacityEnvelope{AtUnixMS: now.UnixMilli(), Scope: protocol.CapacityScopeVisible,
				CPUMillicores: bound(&cpu), MemoryTotalBytes: bound(&memory), MemoryAvailableBytes: bound(&available)}},
	}
}

func TestAuthenticatedHeartbeatIngestPreservesEvidenceOwnership(t *testing.T) {
	m, err := fleet.NewManager(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer m.Stop()
	now := time.Now()
	msg := testIngestHeartbeat(now)
	ingestHeartbeatMetrics(m, digitaltwin.NewTwin(), msg, "127.0.0.1")
	msg.Sample.Valid["cpu"] = false
	*msg.Offering.Capacity.CPUMillicores.UpperBound = 9000
	n := m.GetNode(msg.NodeID)
	if n == nil || n.Sample == nil || n.Sample.AtUnixMS != now.UnixMilli() || !n.MetricAvailable("cpu", now) {
		t.Fatalf("original sample was lost or aliased: %#v", n)
	}
	if got, ok := n.Offering.Capacity.BestEffortCPU(); !ok || got != 500 {
		t.Fatalf("capacity was lost or aliased: %d %v", got, ok)
	}
	sent, recv, ok := n.NetworkRates(now)
	if !ok || sent != 2000 || recv != 4000 {
		t.Fatalf("wrong delta/window rates: %g %g %v", sent, recv, ok)
	}
	msg.Sample, msg.Offering = nil, nil
	ingestHeartbeatMetrics(m, nil, msg, "127.0.0.1")
	n = m.GetNode(msg.NodeID)
	if n.Sample != nil || n.Offering.Capacity != nil || n.Offering.CPUCores != 0 || n.MetricAvailable("cpu", now) {
		t.Fatalf("legacy heartbeat reused stale evidence: %#v", n)
	}
}

func TestHeartbeatTwinBoundaryRejectsUnknownStaleAndInvalidMetrics(t *testing.T) {
	now := time.Now()
	for _, age := range []time.Duration{0, fleet.TelemetryMaxAge + time.Second, -fleet.TelemetryFutureSkew - time.Second} {
		msg := testIngestHeartbeat(now.Add(-age))
		n := heartbeatTwinNode(msg, now)
		if n.SampleAtUnixMS != msg.Sample.AtUnixMS {
			t.Fatal("original observation timestamp was replaced or lost")
		}
		if n.CPUCores != 0 || n.RAMMB != 0 {
			t.Fatal("advertised or host totals became measured capacity")
		}
		if age == 0 {
			if n.Capacity == nil || n.CPULoad != .25 || n.RAMUsed != .5 || n.DiskUsed != .5 {
				t.Fatalf("valid evidence lost: %#v", n)
			}
			*msg.Offering.Capacity.CPUMillicores.UpperBound = 999
			if *n.Capacity.CPUMillicores.UpperBound != 500 {
				t.Fatal("twin envelope aliases producer")
			}
		} else if n.Capacity != nil || n.CPULoad != -1 || n.RAMUsed != -1 || n.DiskUsed != -1 {
			t.Fatalf("stale/future evidence accepted: %#v", n)
		}
	}
	for _, invalid := range []float64{-1, 101, math.NaN(), math.Inf(1)} {
		msg := testIngestHeartbeat(now)
		msg.CPU = invalid
		if got := heartbeatTwinNode(msg, now); got.CPULoad != -1 {
			t.Fatalf("invalid CPU accepted: %g", invalid)
		}
	}
	msg := testIngestHeartbeat(now)
	msg.Sample, msg.Offering = nil, nil
	if got := heartbeatTwinNode(msg, now); got.Capacity != nil || got.CPULoad != -1 || got.RAMUsed != -1 || got.DiskMB != 0 {
		t.Fatalf("missing provenance manufactured resources: %#v", got)
	}
}

func TestHeartbeatRoutingRequiresAllFreshNumericMetrics(t *testing.T) {
	now := time.Now()
	for mask := 0; mask < 8; mask++ {
		msg := testIngestHeartbeat(now)
		msg.Load1 = 0.5
		for bit, key := range []string{"cpu", "ram", "load"} {
			msg.Sample.Valid[key] = mask&(1<<bit) != 0
		}
		cpu, ram, load, ok := heartbeatBackendMetrics(msg, now)
		if ok != (mask == 7) {
			t.Fatalf("mask %d accepted=%v", mask, ok)
		}
		if ok && (cpu != 25 || ram != 50 || load != 0.5) {
			t.Fatal("valid metrics changed units")
		}
	}
	for _, age := range []time.Duration{fleet.TelemetryMaxAge + time.Second, -fleet.TelemetryFutureSkew - time.Second} {
		msg := testIngestHeartbeat(now.Add(-age))
		msg.Sample.Valid["load"] = true
		if _, _, _, ok := heartbeatBackendMetrics(msg, now); ok {
			t.Fatal("stale routing sample accepted")
		}
	}
	for _, value := range []float64{-1, math.NaN(), math.Inf(1)} {
		msg := testIngestHeartbeat(now)
		msg.Sample.Valid["load"] = true
		msg.Load1 = value
		if _, _, _, ok := heartbeatBackendMetrics(msg, now); ok {
			t.Fatal("invalid load accepted")
		}
	}
}
