package main

// ═══════════════════════════════════════════════════════════════
// Tests for heartbeatToCapabilitySet — Pulse → Capability Graph bridge
//
// Verifies that raw protocol.Heartbeat data is correctly converted
// into capability.CapabilitySet entries with well-known capability names.
// ═══════════════════════════════════════════════════════════════

import (
	"testing"
	"time"

	"github.com/omega-vps/nexus/internal/capability"
	"github.com/omega-vps/protocol"
)

func TestHeartbeatToCapabilitySetTypedEnvelopeOverridesAdvertisedTotals(t *testing.T) {
	msg := testIngestHeartbeat(time.Now())
	cs := heartbeatToCapabilitySet(msg, "")
	for _, tc := range []struct {
		name  string
		value float64
	}{
		{capability.CapCPUCores, .5}, {capability.CapRAMGB, 1},
	} {
		got, ok := cs.Get(tc.name)
		if !ok || got.Value != tc.value || got.Source != "visible_best_effort" || got.Updated.UnixMilli() != msg.Offering.Capacity.AtUnixMS {
			t.Fatalf("typed observation lost or advertised total substituted: %s %+v %v", tc.name, got, ok)
		}
	}
	*msg.Offering.Capacity.CPUMillicores.UpperBound = 9000
	if got, _ := cs.Get(capability.CapCPUCores); got.Value != .5 {
		t.Fatal("producer mutation changed stored CPU")
	}
}

func TestHeartbeatToCapabilitySetTypedUnknownZeroAndAgeDoNotFallback(t *testing.T) {
	for _, condition := range []string{"unknown", "zero", "stale", "future"} {
		t.Run(condition, func(t *testing.T) {
			msg := testIngestHeartbeat(time.Now())
			switch condition {
			case "unknown":
				msg.Offering.Capacity.CPUMillicores = protocol.CapacityBound{State: protocol.CapacityUnknown}
				msg.Offering.Capacity.MemoryTotalBytes = protocol.CapacityBound{State: protocol.CapacityUnknown}
			case "zero":
				*msg.Offering.Capacity.CPUMillicores.UpperBound = 0
				*msg.Offering.Capacity.MemoryTotalBytes.UpperBound = 0
			case "stale":
				msg.Offering.Capacity.AtUnixMS = time.Now().Add(-10 * time.Minute).UnixMilli()
			case "future":
				msg.Offering.Capacity.AtUnixMS = time.Now().Add(10 * time.Minute).UnixMilli()
			}
			cs := heartbeatToCapabilitySet(msg, "")
			for _, name := range []string{capability.CapCPUCores, capability.CapRAMGB} {
				got, ok := cs.Get(name)
				if ok && got.Value != 0 {
					t.Fatalf("%s became positive capacity: %+v", condition, got)
				}
				if condition == "zero" && !ok {
					t.Fatal("known zero disappeared")
				}
			}
		})
	}
}

func TestHeartbeatToCapabilitySet_FullOffering(t *testing.T) {
	msg := protocol.Heartbeat{
		NodeID:    "test-cell-1",
		Platform:  "linux",
		Arch:      "amd64",
		Distro:    "ubuntu 22.04",
		NodeGroup: "us-east",
		Offering: &protocol.Offering{
			CPUCores: 8,
			CPUGHz:   3.5,
			RAMGB:    32,
			GPUs:     1,
			GPUModel: "RTX 4090",
			VRAMGB:   24,
			DiskGB:   500,
			BWGB:     1000,
		},
	}

	cs := heartbeatToCapabilitySet(msg, "10.0.0.1")

	if cs.NodeID != "test-cell-1" {
		t.Fatalf("NodeID = %q, want %q", cs.NodeID, "test-cell-1")
	}

	tests := []struct {
		name     string
		wantVal  float64
		wantUnit string
	}{
		{capability.CapCPUCores, 8, "cores"},
		{capability.CapCPUGHz, 3.5, "GHz"},
		{capability.CapRAMGB, 32, "GB"},
		{capability.CapGPUCount, 1, "count"},
		{capability.CapVRAMGB, 24, "GB"},
		{capability.CapDiskGB, 500, "GB"},
		{capability.CapNetBandwidth, 1000, "GB/month"},
	}

	for _, tc := range tests {
		c, ok := cs.Get(tc.name)
		if !ok {
			t.Errorf("missing capability %q", tc.name)
			continue
		}
		if c.Value != tc.wantVal {
			t.Errorf("cap %q value = %v, want %v", tc.name, c.Value, tc.wantVal)
		}
		if c.Unit != tc.wantUnit {
			t.Errorf("cap %q unit = %q, want %q", tc.name, c.Unit, tc.wantUnit)
		}
	}

	// GPU model should be set as a marker capability
	if _, ok := cs.Get(capability.CapGPUModel); !ok {
		t.Errorf("missing capability %q", capability.CapGPUModel)
	}

	// Platform/arch/locality
	if _, ok := cs.Get("platform"); !ok {
		t.Errorf("missing platform capability")
	}
	if _, ok := cs.Get("arch"); !ok {
		t.Errorf("missing arch capability")
	}
	if _, ok := cs.Get("distro"); !ok {
		t.Errorf("missing distro capability")
	}
	if c, ok := cs.Get(capability.CapRegion); !ok || c.Source != "us-east" {
		t.Errorf("missing or wrong region capability")
	}
}

func TestHeartbeatToCapabilitySet_NoOffering(t *testing.T) {
	// Host usage totals do not establish allocatable execution capacity.
	msg := protocol.Heartbeat{
		NodeID:    "test-cell-2",
		Platform:  "windows",
		Arch:      "arm64",
		RAMTotal:  16384,  // MB → 16 GB
		DiskTotal: 512000, // MB → 500 GB
	}

	cs := heartbeatToCapabilitySet(msg, "")

	for _, name := range []string{capability.CapCPUCores, capability.CapRAMGB, capability.CapDiskGB} {
		if c, ok := cs.Get(name); ok {
			t.Errorf("usage totals invented capacity %q: %+v", name, c)
		}
	}
	for _, name := range []string{"platform", "arch"} {
		if _, ok := cs.Get(name); !ok {
			t.Errorf("missing non-capacity marker %q", name)
		}
	}

	// No GPU capabilities should exist
	if _, ok := cs.Get(capability.CapGPUCount); ok {
		t.Errorf("unexpected GPU count without offering")
	}
	if _, ok := cs.Get(capability.CapVRAMGB); ok {
		t.Errorf("unexpected VRAM without offering")
	}
}

func TestHeartbeatToCapabilitySet_PartialOffering(t *testing.T) {
	// Only CPU cores and RAM — no GPU, no disk
	msg := protocol.Heartbeat{
		NodeID: "cpu-only-cell",
		Offering: &protocol.Offering{
			CPUCores: 4,
			RAMGB:    8,
		},
	}

	cs := heartbeatToCapabilitySet(msg, "192.168.1.1")

	if c, ok := cs.Get(capability.CapCPUCores); !ok || c.Value != 4 {
		t.Errorf("CPUCores = %v, want 4", c.Value)
	}
	if c, ok := cs.Get(capability.CapRAMGB); !ok || c.Value != 8 {
		t.Errorf("RAMGB = %v, want 8", c.Value)
	}
	// GPU should not be set
	if _, ok := cs.Get(capability.CapGPUCount); ok {
		t.Errorf("unexpected GPU count with partial offering")
	}
	// Disk should not be set
	if _, ok := cs.Get(capability.CapDiskGB); ok {
		t.Errorf("unexpected Disk with partial offering")
	}
	// IP should be set
	if _, ok := cs.Get("ip_address"); !ok {
		t.Errorf("missing ip_address capability")
	}
}

func TestHeartbeatToCapabilitySet_ZeroValues(t *testing.T) {
	// All fields zero or empty — should produce an empty CapabilitySet
	msg := protocol.Heartbeat{
		NodeID: "empty-cell",
	}

	cs := heartbeatToCapabilitySet(msg, "")

	if cs.NodeID != "empty-cell" {
		t.Fatalf("NodeID = %q", cs.NodeID)
	}
	all := cs.All()
	if len(all) != 0 {
		t.Errorf("expected empty CapabilitySet, got %d entries", len(all))
	}
}

func TestHeartbeatToCapabilitySet_GPUModelString(t *testing.T) {
	// CapGPUModel is stored as a marker (Value=1.0, Source=model name)
	msg := protocol.Heartbeat{
		NodeID: "gpu-cell",
		Offering: &protocol.Offering{
			GPUModel: "A100-SXM-80GB",
		},
	}

	cs := heartbeatToCapabilitySet(msg, "")

	c, ok := cs.Get(capability.CapGPUModel)
	if !ok {
		t.Fatalf("missing %q", capability.CapGPUModel)
	}
	if c.Value != 1.0 {
		t.Errorf("GPU model marker value = %v, want 1.0", c.Value)
	}
	if c.Source != "declared" {
		t.Errorf("source = %q, want %q", c.Source, "declared")
	}
}
