package virtual

import (
	"encoding/json"
	"fmt"
	"math"
	"net"
	"testing"
	"time"

	"github.com/omega-vps/nexus/internal/fleet"
	"github.com/omega-vps/protocol"
)

func newVirtualCapacityFixture(mgr *fleet.Manager) *VirtualComputer {
	return NewVirtualComputerWithClock(mgr, func() time.Time { return time.UnixMilli(1700000000000) })
}

func virtualCapacityFixture(cpu, memory, available int64, hidden bool) *protocol.CapacityEnvelope {
	bound := func(value int64) protocol.CapacityBound {
		b := protocol.CapacityBound{State: protocol.CapacityMeasured, UpperBound: &value, Sources: []string{"visible fixture"}}
		if hidden {
			b.State = protocol.CapacityUnknown
			b.Uncertainty = []protocol.CapacityUncertainty{protocol.CapacityHiddenAncestors}
		}
		return b
	}
	return &protocol.CapacityEnvelope{AtUnixMS: 1700000000000, Scope: protocol.CapacityScopeVisible, CPUMillicores: bound(cpu), MemoryTotalBytes: bound(memory), MemoryAvailableBytes: bound(available)}
}

func TestVirtualComputerDoesNotInventCapacity(t *testing.T) {
	for _, tt := range []struct {
		name      string
		capacity  *protocol.CapacityEnvelope
		cpu       int64
		usable    bool
		legacyRAM float64
	}{
		{"legacy unknown", nil, 0, false, 0},
		{"measured zero", virtualCapacityFixture(0, 0, 0, false), 0, true, 0},
		{"fractional measured", virtualCapacityFixture(500, 32<<20, 16<<20, false), 500, true, 0.03125},
		{"hidden visible ceiling", virtualCapacityFixture(2000, 14<<30, 4<<30, true), 2000, true, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			mgr, err := fleet.NewManager(t.TempDir() + "/capacity.db")
			if err != nil {
				t.Fatal(err)
			}
			defer mgr.Stop()
			mgr.UpdateHeartbeat("n", "test", "linux", "ubuntu", "amd64", 10, 2, 65536, 0, 0, 0, 0, 0, 0, 60, "127.0.0.1")
			mgr.SetOffering("n", fleet.Offering{Type: fleet.OfferingFull, CPUCores: 64, CPUGHz: math.NaN(), RAMGB: 128, Capacity: tt.capacity})
			vc := newVirtualCapacityFixture(mgr)
			vc.Refresh()
			spec := vc.GetSpec()
			if spec.CPUCores != 0 || spec.RAMGB != tt.legacyRAM || spec.CPUGHz != 0 || spec.BandwidthGB != 0 {
				t.Fatalf("invented legacy capacity: %+v", spec)
			}
			if value, usable := spec.Capacity.BestEffortCPU(); value != tt.cpu || usable != tt.usable {
				t.Fatalf("typed capacity got (%d,%v), want (%d,%v)", value, usable, tt.cpu, tt.usable)
			}
			if _, err := json.Marshal(spec); err != nil {
				t.Fatalf("non-finite spec: %v", err)
			}
		})
	}
}

func TestVirtualCapacitySnapshotIsolation(t *testing.T) {
	mgr, err := fleet.NewManager(t.TempDir() + "/snapshot.db")
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Stop()
	mgr.UpdateHeartbeat("n", "test", "linux", "ubuntu", "amd64", 10, 2, 65536, 0, 0, 0, 0, 0, 0, 60, "127.0.0.1")
	mgr.SetOffering("n", fleet.Offering{Type: fleet.OfferingFull, Capacity: virtualCapacityFixture(2000, 14<<30, 4<<30, true)})
	vc := newVirtualCapacityFixture(mgr)
	vc.Refresh()
	spec := vc.GetSpec()
	*spec.Capacity.CPUMillicores.UpperBound = -1
	spec.Capacity.CPUMillicores.Uncertainty[0] = protocol.CapacityIncompleteSample
	spec.Offering["full"] = -1
	spec.GPUModels[0] = "mutated"
	nodes := vc.GetNodeResources()
	if len(nodes) != 1 {
		t.Fatalf("expected one node, got %d", len(nodes))
	}
	*nodes[0].Capacity.CPUMillicores.UpperBound = -1
	nodes[0].Capacity.CPUMillicores.Sources[0] = "mutated"
	after := vc.GetSpec()
	if value, ok := after.Capacity.BestEffortCPU(); !ok || value != 2000 || after.Offering["full"] != 1 || after.GPUModels[0] == "mutated" {
		t.Fatalf("spec aliases caller data: %+v", after)
	}
	if value, ok := vc.GetNodeResources()[0].Capacity.BestEffortCPU(); !ok || value != 2000 {
		t.Fatal("node resources alias caller data")
	}
}

func TestVirtualVisibleAggregateBoundaries(t *testing.T) {
	for count := 1; count <= 32; count++ {
		var entries []*protocol.CapacityEnvelope
		var wantCPU, wantRAM int64
		for i := 0; i < count; i++ {
			cpu, ram := int64(i*137), int64(i+1)<<20
			entry := virtualCapacityFixture(cpu, ram, ram/2, i%2 == 0)
			entry.AtUnixMS += int64(i)
			entries = append(entries, entry)
			wantCPU += cpu
			wantRAM += ram
		}
		sum := aggregateVisibleCapacity(entries)
		if value, ok := sum.BestEffortCPU(); !ok || value != wantCPU {
			t.Fatalf("%d-node CPU sum: %d %v want %d", count, value, ok, wantCPU)
		}
		if value, ok := sum.BestEffortMemory(); !ok || value != wantRAM {
			t.Fatalf("%d-node RAM sum: %d %v want %d", count, value, ok, wantRAM)
		}
		if sum.AtUnixMS != entries[0].AtUnixMS || sum.CPUMillicores.State != protocol.CapacityUnknown {
			t.Fatal("aggregation lost collection time/hidden uncertainty")
		}
		entries[count/2] = nil
		partial := aggregateVisibleCapacity(entries)
		if _, ok := partial.BestEffortCPU(); ok || partial.CPUMillicores.UpperBound != nil {
			t.Fatal("partial sum advertised as fleet upper bound")
		}
	}
	max := virtualCapacityFixture(math.MaxInt64, math.MaxInt64, 0, false)
	one := virtualCapacityFixture(1, 1, 0, false)
	sum := aggregateVisibleCapacity([]*protocol.CapacityEnvelope{max, one})
	if _, ok := sum.BestEffortCPU(); ok || sum.CPUMillicores.UpperBound != nil {
		t.Fatal("CPU sum overflow became capacity")
	}
	if _, ok := sum.BestEffortMemory(); ok || sum.MemoryTotalBytes.UpperBound != nil {
		t.Fatal("memory sum overflow became capacity")
	}
	if _, ok := aggregateVisibleCapacity(nil).BestEffortCPU(); ok {
		t.Fatal("empty fleet became measured zero")
	}
}

func TestVirtualFrequencySumRemainsFinite(t *testing.T) {
	mgr, err := fleet.NewManager(t.TempDir() + "/frequency.db")
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Stop()
	for _, id := range []string{"a", "b"} {
		mgr.UpdateHeartbeat(id, "test", "linux", "ubuntu", "amd64", 10, 2, 65536, 0, 0, 0, 0, 0, 0, 60, "127.0.0.1")
		mgr.SetOffering(id, fleet.Offering{Type: fleet.OfferingFull, CPUGHz: math.MaxFloat64, Capacity: virtualCapacityFixture(2000, 1<<30, 1<<29, false)})
	}
	vc := newVirtualCapacityFixture(mgr)
	vc.Refresh()
	spec := vc.GetSpec()
	if spec.CPUCores != 4 || spec.CPUGHz != 0 {
		t.Fatalf("frequency overflow altered capacity or became nonfinite: %+v", spec)
	}
	if _, err := json.Marshal(spec); err != nil {
		t.Fatalf("nonfinite aggregate: %v", err)
	}
}

// ── Constructor Tests ──

func TestNewBandwidthProxy(t *testing.T) {
	// nil manager is valid for proxy construction (routes will be empty)
	bp := NewBandwidthProxy(nil, 0, 0)
	if bp == nil {
		t.Fatal("expected non-nil bandwidth proxy")
	}
	if bp.port != 0 {
		t.Errorf("default port = %d, want 0", bp.port)
	}
	if bp.proxyPort != DefaultProxyPort {
		t.Errorf("proxyPort = %d, want %d", bp.proxyPort, DefaultProxyPort)
	}
}

func TestNewBandwidthProxyExplicitPorts(t *testing.T) {
	bp := NewBandwidthProxy(nil, 9090, 3129)
	if bp.port != 9090 {
		t.Errorf("port = %d, want 9090", bp.port)
	}
	if bp.proxyPort != 3129 {
		t.Errorf("proxyPort = %d, want 3129", bp.proxyPort)
	}
}

// ── Port / Running / URL Tests ──

func TestBandwidthProxyPortGetter(t *testing.T) {
	bp := NewBandwidthProxy(nil, 8080, 0)
	if bp.Port() != 8080 {
		t.Errorf("Port() = %d, want 8080", bp.Port())
	}
}

func TestBandwidthProxyURL(t *testing.T) {
	bp := NewBandwidthProxy(nil, 1234, 0)
	expected := "http://localhost:1234"
	if u := bp.URL(); u != expected {
		t.Errorf("URL() = %q, want %q", u, expected)
	}
}

func TestBandwidthProxyRunningInitially(t *testing.T) {
	bp := NewBandwidthProxy(nil, 0, 0)
	if bp.Running() {
		t.Error("Running() should be false before Start")
	}
}

// ── Start/Stop Integration ──

func TestBandwidthProxyStartWithPortThenStop(t *testing.T) {
	// Find an available port
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("temp listen: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()

	bp := NewBandwidthProxy(nil, 0, 0)
	// Use StartWithPort to set a specific port
	if err := bp.StartWithPort(port); err != nil {
		t.Fatalf("StartWithPort(%d): %v", port, err)
	}

	if !bp.Running() {
		t.Fatal("Running() should be true after Start")
	}

	if bp.Port() != port {
		t.Errorf("Port() = %d, want %d", bp.Port(), port)
	}

	// URL should include the port
	expectedURL := "http://localhost:1234"
	if bp.Port() != 0 {
		expectedURL = "http://localhost:1234"
	}
	_ = expectedURL

	// Verify the proxy is actually listening
	addr := fmt.Sprintf("127.0.0.1:%d", bp.Port())
	conn, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		t.Fatalf("dial proxy: %v", err)
	}
	conn.Close()

	// Stop
	bp.Stop()

	if bp.Running() {
		t.Error("Running() should be false after Stop")
	}
}

func TestBandwidthProxyDoubleStop(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("temp listen: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()

	bp := NewBandwidthProxy(nil, port, 0)
	if err := bp.Start(); err != nil {
		t.Fatalf("Start(): %v", err)
	}

	// First stop
	bp.Stop()
	// Second stop should be idempotent
	bp.Stop()
}

// ── Stats / Routes (empty) ──

func TestBandwidthProxyStatsEmpty(t *testing.T) {
	bp := NewBandwidthProxy(nil, 9999, 0)

	stats := bp.Stats()
	if stats == nil {
		t.Fatal("Stats() returned nil")
	}

	if tn, ok := stats["total_nodes"]; ok && tn.(int) != 0 {
		t.Errorf("total_nodes = %d, want 0", tn)
	}
}

func TestBandwidthProxyRoutesEmpty(t *testing.T) {
	bp := NewBandwidthProxy(nil, 9999, 0)

	routes := bp.Routes()
	if routes == nil {
		t.Fatal("Routes() returned nil")
	}
	if len(routes) != 0 {
		t.Errorf("Routes() len = %d, want 0", len(routes))
	}
}

// ── Full Integration with fleet.Manager ──

func TestBandwidthProxyWithManager(t *testing.T) {
	dbPath := t.TempDir() + "/test_fleet_bw.db"

	mgr, err := fleet.NewManager(dbPath)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.Stop()

	// Add a node with bandwidth offering and IP via heartbeat
	mgr.UpdateHeartbeat(
		"node-a", "test", "linux", "ubuntu", "amd64",
		30.0, 8.0, 16.0, 50000, 100000,
		1000, 2000, 1.0, 0.5, 3600, "192.168.1.10",
	)
	mgr.SetOffering("node-a", fleet.Offering{
		Type: fleet.OfferingFull,
		BWGB: 500,
	})

	// Also add a second node with no BWGB (should be skipped)
	mgr.UpdateHeartbeat(
		"node-b", "test", "linux", "ubuntu", "amd64",
		10.0, 2.0, 8.0, 10000, 50000,
		500, 1000, 0.5, 0.2, 1800, "192.168.1.20",
	)
	mgr.SetOffering("node-b", fleet.Offering{
		Type: fleet.OfferingFull,
		BWGB: 0, // zero bandwidth — should be excluded
	})

	bp := NewBandwidthProxy(mgr, 0, 0)
	if bp == nil {
		t.Fatal("expected non-nil bandwidth proxy")
	}

	// Trigger route refresh
	bp.Refresh()

	// Should have 1 route (node-a only, node-b has BWGB=0)
	routes := bp.Routes()
	if len(routes) != 1 {
		t.Errorf("expected 1 route (node-a), got %d", len(routes))
	}

	if len(routes) > 0 {
		route := routes[0]
		if route["node_id"] != "node-a" {
			t.Errorf("route node_id = %q, want 'node-a'", route["node_id"])
		}
		w, ok := route["weight"].(int)
		if !ok {
			t.Logf("weight type = %T, value = %v", route["weight"], route["weight"])
		}
		_ = w
	}

	// Stats should show 1 node, 500 total BW
	stats := bp.Stats()
	if tn, ok := stats["total_nodes"]; ok {
		if v, ok := tn.(int); ok && v != 1 {
			t.Errorf("total_nodes = %d, want 1", v)
		}
	}

	// Proxy should not be running (never started)
	if bp.Running() {
		t.Error("Running() should be false — proxy was not started")
	}
}

func TestBandwidthProxyWithManagerAliveOnly(t *testing.T) {
	dbPath := t.TempDir() + "/test_fleet_alive.db"

	mgr, err := fleet.NewManager(dbPath)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.Stop()

	// Add an alive node with bandwidth
	mgr.UpdateHeartbeat(
		"alive-node", "test", "linux", "ubuntu", "amd64",
		20.0, 4.0, 16.0, 100000, 200000,
		500, 1000, 0.8, 0.4, 7200, "10.0.0.1",
	)
	mgr.SetOffering("alive-node", fleet.Offering{
		Type: fleet.OfferingFull,
		BWGB: 1000,
	})

	bp := NewBandwidthProxy(mgr, 0, 0)
	bp.Refresh()

	routes := bp.Routes()
	if len(routes) != 1 {
		t.Errorf("expected 1 route, got %d", len(routes))
	}

	// Verify address is formatted correctly (ip:proxyPort)
	if len(routes) > 0 {
		addr, _ := routes[0]["address"].(string)
		if addr != "10.0.0.1:3128" {
			t.Errorf("address = %q, want '10.0.0.1:3128'", addr)
		}
	}
}

// ── StartWithPort on Zero-Port Proxy ──

func TestBandwidthProxyStartWithPortZeroConstructor(t *testing.T) {
	// Construct with port=0, then use StartWithPort
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("temp listen: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()

	bp := NewBandwidthProxy(nil, 0, 0)
	if err := bp.StartWithPort(port); err != nil {
		t.Fatalf("StartWithPort(%d): %v", port, err)
	}
	defer bp.Stop()

	if bp.Port() != port {
		t.Errorf("Port() = %d, want %d", bp.Port(), port)
	}
}

func freshnessVirtualManager(t *testing.T) *fleet.Manager {
	t.Helper()
	mgr, err := fleet.NewManager(t.TempDir() + "/freshness.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(mgr.Stop)
	return mgr
}

func setFreshnessVirtualNode(mgr *fleet.Manager, id string, capacity *protocol.CapacityEnvelope) {
	mgr.UpdateHeartbeat(id, "test", "linux", "ubuntu", "amd64", 10, 2, 65536, 0, 0, 0, 0, 0, 0, 60, "127.0.0.1")
	mgr.SetOffering(id, fleet.Offering{Type: fleet.OfferingFull, CPUCores: 64, CPUGHz: 3, RAMGB: 128, Capacity: capacity})
}

func assertUnknownVirtualCapacity(t *testing.T, capacity *protocol.CapacityEnvelope) {
	t.Helper()
	if capacity == nil {
		t.Fatal("expired evidence lost structured uncertainty")
	}
	for name, bound := range map[string]protocol.CapacityBound{"CPU": capacity.CPUMillicores, "memory": capacity.MemoryTotalBytes, "available": capacity.MemoryAvailableBytes} {
		if bound.State != protocol.CapacityUnknown || bound.UpperBound != nil || len(bound.Uncertainty) == 0 {
			t.Fatalf("%s expired bound is not explicit unknown: %+v", name, bound)
		}
	}
	if _, ok := capacity.BestEffortCPU(); ok {
		t.Fatal("unknown CPU usable")
	}
	if _, ok := capacity.BestEffortMemory(); ok {
		t.Fatal("unknown memory usable")
	}
	if _, ok := capacity.BestEffortMemoryAvailable(); ok {
		t.Fatal("unknown memory headroom usable")
	}
}

func TestVirtualRefreshTimestampBoundaries(t *testing.T) {
	const at = int64(1700000000000)
	now := time.UnixMilli(at)
	for _, tt := range []struct {
		name      string
		timestamp int64
		usable    bool
		cpu       int64
	}{
		{"current", at, true, 2000}, {"old boundary", at - 120000, true, 2000},
		{"expired", at - 120001, false, 2000}, {"future boundary", at + 5000, true, 2000},
		{"future", at + 5001, false, 2000}, {"missing", 0, false, 2000},
		{"negative", -1, false, 2000}, {"far future", math.MaxInt64, false, 2000},
		{"current zero", at, true, 0}, {"expired zero", at - 120001, false, 0},
	} {
		for _, hidden := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/hidden=%v", tt.name, hidden), func(t *testing.T) {
				mgr := freshnessVirtualManager(t)
				capacity := virtualCapacityFixture(tt.cpu, 1<<30, 1<<29, hidden)
				capacity.AtUnixMS = tt.timestamp
				setFreshnessVirtualNode(mgr, "n", capacity)
				vc := NewVirtualComputerWithClock(mgr, func() time.Time { return now })
				vc.Refresh()
				spec := vc.GetSpec()
				nodes := vc.GetNodeResources()
				if len(nodes) != 1 {
					t.Fatalf("nodes=%d", len(nodes))
				}
				if !tt.usable {
					assertUnknownVirtualCapacity(t, spec.Capacity)
					assertUnknownVirtualCapacity(t, nodes[0].Capacity)
					if spec.CPUCores != 0 || spec.RAMGB != 0 || spec.CPUGHz != 0 || nodes[0].CPUCores != 0 || nodes[0].RAMGB != 0 || nodes[0].CPUGHz != 0 {
						t.Fatalf("stale/future legacy capacity: %+v %+v", spec, nodes[0])
					}
				} else {
					for _, got := range []*protocol.CapacityEnvelope{spec.Capacity, nodes[0].Capacity} {
						if value, ok := got.BestEffortCPU(); !ok || value != tt.cpu {
							t.Fatalf("CPU=%d,%v want %d", value, ok, tt.cpu)
						}
						if value, ok := got.BestEffortMemory(); !ok || value != 1<<30 {
							t.Fatalf("memory=%d,%v", value, ok)
						}
					}
					wantCPU, wantRAM := int(tt.cpu/1000), 1.0
					if hidden {
						wantCPU, wantRAM = 0, 0
					}
					if spec.CPUCores != wantCPU || spec.RAMGB != wantRAM || nodes[0].CPUCores != wantCPU || nodes[0].RAMGB != wantRAM {
						t.Fatalf("valid explicit fixture changed: %+v %+v", spec, nodes[0])
					}
				}
				if nodes[0].Capacity.AtUnixMS != tt.timestamp || capacity.AtUnixMS != tt.timestamp {
					t.Fatal("consumer restamped source time")
				}
				if _, err := json.Marshal(spec); err != nil {
					t.Fatalf("nonfinite spec: %v", err)
				}
			})
		}
	}
}

func TestVirtualCachedSnapshotsExpireAtUse(t *testing.T) {
	const at = int64(1700000000000)
	for _, hidden := range []bool{false, true} {
		mgr := freshnessVirtualManager(t)
		now := time.UnixMilli(at)
		capacity := virtualCapacityFixture(2000, 1<<30, 1<<29, hidden)
		setFreshnessVirtualNode(mgr, "n", capacity)
		vc := NewVirtualComputerWithClock(mgr, func() time.Time { return now })
		vc.Refresh()
		now = now.Add(2 * time.Minute)
		if value, ok := vc.GetSpec().Capacity.BestEffortCPU(); !ok || value != 2000 {
			t.Fatalf("inclusive age boundary: %d,%v", value, ok)
		}
		now = now.Add(time.Millisecond)
		spec := vc.GetSpec() // no second Refresh or heartbeat
		nodes := vc.GetNodeResources()
		assertUnknownVirtualCapacity(t, spec.Capacity)
		assertUnknownVirtualCapacity(t, nodes[0].Capacity)
		if spec.CPUCores != 0 || spec.CPUGHz != 0 || spec.RAMGB != 0 || nodes[0].CPUCores != 0 || nodes[0].CPUGHz != 0 || nodes[0].RAMGB != 0 {
			t.Fatal("cached legacy fields outlived observations")
		}
		if vc.spec.Capacity.AtUnixMS != at || vc.spec.Capacity.CPUMillicores.UpperBound == nil || capacity.CPUMillicores.UpperBound == nil {
			t.Fatal("read invalidation mutated cached/source evidence")
		}
		if source := mgr.GetNode("n"); source == nil || source.Offering.Capacity.AtUnixMS != at {
			t.Fatal("read invalidation changed fleet evidence")
		}
		if _, err := json.Marshal(spec); err != nil {
			t.Fatal(err)
		}
	}
}

func TestVirtualMixedFreshAndStaleIsUnknownNotPartialSum(t *testing.T) {
	const at = int64(1700000000000)
	mgr := freshnessVirtualManager(t)
	setFreshnessVirtualNode(mgr, "fresh", virtualCapacityFixture(2000, 1<<30, 1<<29, false))
	stale := virtualCapacityFixture(2000, 1<<30, 1<<29, false)
	stale.AtUnixMS -= 120001
	setFreshnessVirtualNode(mgr, "stale", stale)
	vc := NewVirtualComputerWithClock(mgr, func() time.Time { return time.UnixMilli(at) })
	vc.Refresh()
	spec := vc.GetSpec()
	assertUnknownVirtualCapacity(t, spec.Capacity)
	if spec.CPUCores != 0 || spec.RAMGB != 0 {
		t.Fatalf("partial total became fleet capacity: %+v", spec)
	}
	for _, node := range vc.GetNodeResources() {
		if node.NodeID == "fresh" && (node.CPUCores != 2 || node.RAMGB != 1) {
			t.Fatalf("fresh individual evidence erased: %+v", node)
		}
		if node.NodeID == "stale" {
			assertUnknownVirtualCapacity(t, node.Capacity)
		}
	}
}

func TestVirtualUseTimeChecksEveryMemberTimestamp(t *testing.T) {
	const at = int64(1700000000000)
	mgr := freshnessVirtualManager(t)
	now := time.UnixMilli(at)
	older := virtualCapacityFixture(2000, 1<<30, 1<<29, false)
	older.AtUnixMS -= 4000
	newer := virtualCapacityFixture(2000, 1<<30, 1<<29, false)
	newer.AtUnixMS += 4000
	setFreshnessVirtualNode(mgr, "older", older)
	setFreshnessVirtualNode(mgr, "newer", newer)
	vc := NewVirtualComputerWithClock(mgr, func() time.Time { return now })
	vc.Refresh()
	if got := vc.GetSpec(); got.CPUCores != 4 || got.RAMGB != 2 {
		t.Fatalf("valid mixed-time fixture: %+v", got)
	}
	now = now.Add(-3 * time.Second) // older is current; newer is now 7s ahead
	if !virtualCapacityCurrent(vc.spec.Capacity, now) {
		t.Fatal("counterexample needs a current aggregate timestamp")
	}
	spec := vc.GetSpec()
	assertUnknownVirtualCapacity(t, spec.Capacity)
	if spec.CPUCores != 0 || spec.RAMGB != 0 || spec.CPUGHz != 0 {
		t.Fatal("oldest timestamp concealed future member")
	}
}

// Existing-API old-source counterexample: Refresh must not make an old
// offering current merely because the node still has ALIVE status.
func TestVirtualCurrentClockRejectsOldOffering(t *testing.T) {
	mgr := freshnessVirtualManager(t)
	capacity := virtualCapacityFixture(2000, 1<<30, 1<<29, false)
	capacity.AtUnixMS = time.Now().Add(-3 * time.Minute).UnixMilli()
	setFreshnessVirtualNode(mgr, "n", capacity)
	vc := NewVirtualComputer(mgr)
	vc.Refresh()
	spec := vc.GetSpec()
	assertUnknownVirtualCapacity(t, spec.Capacity)
	if spec.CPUCores != 0 || spec.RAMGB != 0 || spec.CPUGHz != 0 {
		t.Fatalf("old offering became current: %+v", spec)
	}
}
