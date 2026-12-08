package fleet

import (
	"github.com/omega-vps/protocol"
	"math"
	"path/filepath"
	"testing"
	"testing/quick"
	"time"
)

func telemetryFixture(t *testing.T) *Manager {
	t.Helper()
	m, err := NewManager(filepath.Join(t.TempDir(), "fleet.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Stop)
	return m
}

func hostSample(at time.Time) *protocol.HeartbeatSample {
	return &protocol.HeartbeatSample{AtUnixMS: at.UnixMilli(), NetworkWindowMS: 2500, Source: protocol.HeartbeatSourceHostOS, Valid: map[string]bool{"cpu": true, "ram": true, "disk": true, "network": true, "load": true, "uptime": true}}
}

func beatSample(m *Manager, id string, cpu, ram, total float64, sent, recv uint64, sample *protocol.HeartbeatSample) {
	m.UpdateHeartbeat(id, "g", "linux", "test", "amd64", cpu, ram, total, 1, 2, sent, recv, 0, 0, 1, "127.0.0.1", sample)
}

func TestHeartbeatDeltaWindowAndOriginalTime(t *testing.T) {
	m := telemetryFixture(t)
	at := time.Now().Add(-time.Second).Truncate(time.Millisecond)
	beatSample(m, "n", 0, 0, 100, 1000, 2000, hostSample(at))
	sample := hostSample(at.Add(time.Millisecond))
	beatSample(m, "n", 0, 0, 100, 100, 50, sample)
	n := m.GetNode("n")
	sent, recv, ok := n.NetworkRates(time.Now())
	if !ok || sent != 40 || recv != 20 {
		t.Fatalf("delta/window lost: %v %v %v", sent, recv, ok)
	}
	traffic := m.GetTrafficByNode("n")
	if traffic == nil || !traffic.Available || traffic.NetSent != 100 || traffic.NetRecv != 50 || traffic.SentRate != 40 || traffic.RecvRate != 20 || traffic.Timestamp.UnixMilli() != sample.AtUnixMS {
		t.Fatalf("traffic=%+v", traffic)
	}
	if !n.LastSeen.After(time.UnixMilli(n.Sample.AtUnixMS)) || n.Sample.AtUnixMS != sample.AtUnixMS {
		t.Fatal("receipt replaced collection time")
	}
	traffic.NetSent = 999
	if m.GetTrafficByNode("n").NetSent != 100 {
		t.Fatal("traffic read aliases history")
	}
}

func TestHeartbeatUnknownInvalidStaleCannotOverloadOrTrain(t *testing.T) {
	m := telemetryFixture(t)
	now := time.Now()
	tests := []struct {
		name            string
		sample          *protocol.HeartbeatSample
		cpu, ram, total float64
	}{
		{"absent", nil, 99, 99, 100},
		{"stale", hostSample(now.Add(-TelemetryMaxAge - time.Second)), 99, 99, 100},
		{"future", hostSample(now.Add(time.Minute)), 99, 99, 100},
		{"invalid-number", hostSample(now), math.NaN(), 99, 100},
		{"invalid-range", hostSample(now), 101, 99, 100},
		{"invalid-ram", hostSample(now), 99, 101, 100},
		{"missing-keys", &protocol.HeartbeatSample{AtUnixMS: now.UnixMilli(), Source: protocol.HeartbeatSourceHostOS}, 99, 99, 100},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			beatSample(m, tc.name, tc.cpu, tc.ram, tc.total, 0, 0, tc.sample)
			if n := m.GetNode(tc.name); n.Status != StatusAlive {
				t.Fatalf("unknown pressure became overload: %s", n.Status)
			}
		})
	}
	cpu, ram, alive := m.GetGroupMetrics("g")
	if alive != len(tests) || !math.IsNaN(cpu) || !math.IsNaN(ram) {
		t.Fatal("incomplete telemetry became zero/load evidence")
	}
	m.RecordMetrics("g", cpu, ram, alive)
	if len(m.GetRecentMetrics("g", 10)) != 0 {
		t.Fatal("unknown aggregate became a training sample")
	}
	beatSample(m, "known-high", 99, 99, 100, 0, 0, hostSample(now))
	if m.GetNode("known-high").Status != StatusOverloaded {
		t.Fatal("valid pressure not detected")
	}
}

func TestHeartbeatAndCapacitySnapshotsAreIndependent(t *testing.T) {
	m := telemetryFixture(t)
	sample := hostSample(time.Now())
	sample.Valid["load"] = false
	sample.Errors = map[string]string{"load": "unsupported"}
	beatSample(m, "n", 0, 0, 100, 0, 0, sample)
	upper := int64(500)
	capacity := &protocol.CapacityEnvelope{AtUnixMS: sample.AtUnixMS, Scope: protocol.CapacityScopeVisible, CPUMillicores: protocol.CapacityBound{State: protocol.CapacityMeasured, UpperBound: &upper, Sources: []string{"affinity"}}, Limitations: []string{"visible"}}
	m.SetOffering("n", Offering{Type: OfferingFull, Capacity: capacity})
	sample.Valid["cpu"] = false
	sample.Errors["load"] = "probe_failed"
	*capacity.CPUMillicores.UpperBound = 999
	capacity.CPUMillicores.Sources[0] = "mutated"
	capacity.Limitations[0] = "mutated"
	checks := []*Node{m.GetNode("n"), m.ListNodes()[0], m.ListNodesInGroup("g")[0]}
	for _, n := range checks {
		if !n.Sample.Valid["cpu"] || n.Sample.Errors["load"] != "unsupported" || *n.Offering.Capacity.CPUMillicores.UpperBound != 500 || n.Offering.Capacity.CPUMillicores.Sources[0] != "affinity" {
			t.Fatal("ingress clone missing")
		}
		n.Sample.Valid["cpu"] = false
		n.Sample.Errors["load"] = "probe_failed"
		*n.Offering.Capacity.CPUMillicores.UpperBound = 888
	}
	offering := m.GetOffering("n")
	*offering.Capacity.CPUMillicores.UpperBound = 777
	current := m.GetNode("n")
	if !current.Sample.Valid["cpu"] || current.Sample.Errors["load"] != "unsupported" || *current.Offering.Capacity.CPUMillicores.UpperBound != 500 {
		t.Fatal("snapshot mutation reached manager")
	}
}

func TestKnownZeroAndLegacyUnknownKeepSeparateDenominators(t *testing.T) {
	m := telemetryFixture(t)
	now := time.Now()
	beatSample(m, "zero", 0, 0, 100, 0, 0, hostSample(now))
	beatSample(m, "legacy", 0, 0, 100, 0, 0, nil)
	s := m.GroupMetricsSnapshot("g", now)
	if s.AliveCount != 2 || s.CPUSamples != 1 || s.RAMSamples != 1 || s.CPUAvg == nil || *s.CPUAvg != 0 || s.RAMAvg == nil || *s.RAMAvg != 0 {
		t.Fatalf("denominators=%+v", s)
	}
	if m.GetNode("legacy").MetricAvailable("cpu", now) || !m.GetNode("zero").MetricAvailable("cpu", now) {
		t.Fatal("legacy zero inferred as measured")
	}
}

func TestNetworkRatesPropertyUsesDeltaOnce(t *testing.T) {
	at := time.Now().Truncate(time.Millisecond)
	property := func(sent, recv uint32, window uint16) bool {
		sample := hostSample(at)
		sample.NetworkWindowMS = int64(window) + 1
		n := &Node{Sample: sample, NetSent: uint64(sent), NetRecv: uint64(recv)}
		gotSent, gotRecv, ok := n.NetworkRates(at)
		seconds := float64(sample.NetworkWindowMS) / 1000
		return ok && gotSent == float64(sent)/seconds && gotRecv == float64(recv)/seconds
	}
	if err := quick.Check(property, &quick.Config{MaxCount: 300}); err != nil {
		t.Fatal(err)
	}
}

func TestInvalidMetadataPropertyNeverBecomesMetric(t *testing.T) {
	now := time.Now().Truncate(time.Millisecond)
	property := func(age uint32, window int64) bool {
		sample := hostSample(now.Add(-TelemetryMaxAge - time.Duration(int64(age)+1)*time.Millisecond))
		sample.NetworkWindowMS = window
		n := &Node{Sample: sample, RAMTotal: 100, DiskTotal: 100}
		for _, key := range []string{"cpu", "ram", "disk", "network", "load", "uptime"} {
			if n.MetricAvailable(key, now) {
				return false
			}
		}
		// The recent transport receipt cannot enter the metric validity calculation.
		n.LastSeen = now
		_, _, ok := n.NetworkRates(now)
		return !ok
	}
	if err := quick.Check(property, &quick.Config{MaxCount: 300}); err != nil {
		t.Fatal(err)
	}
}

func TestPruneHistoricalCrashedKeepsActiveNodes(t *testing.T) {
	m := telemetryFixture(t)
	beatSample(m, "alive", 0, 0, 100, 0, 0, nil)
	beatSample(m, "stale", 0, 0, 100, 0, 0, nil)
	m.MarkCrashed("stale")
	m.nodesMu.RLock()
	node := m.nodes["stale"]
	node.mu.Lock()
	node.LastSeen = time.Now().Add(-48 * time.Hour)
	node.mu.Unlock()
	m.nodesMu.RUnlock()
	if got := m.PruneHistoricalCrashed(24*time.Hour, 10); got != 1 {
		t.Fatalf("pruned=%d", got)
	}
	if m.GetNode("alive") == nil || m.GetNode("stale") != nil {
		t.Fatal("retention boundary failed")
	}
}
