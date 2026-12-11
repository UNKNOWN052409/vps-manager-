package dashboard

import (
	"encoding/json"
	"math"
	"net/http/httptest"
	"reflect"
	"sync"
	"testing"
	"testing/quick"
	"time"

	"github.com/omega-vps/protocol"
)

func dashboardSample(at time.Time) *protocol.HeartbeatSample {
	return &protocol.HeartbeatSample{AtUnixMS: at.UnixMilli(), NetworkWindowMS: 2500, Source: protocol.HeartbeatSourceHostOS, Valid: map[string]bool{"cpu": true, "ram": true, "disk": true, "network": true, "load": true, "uptime": true}}
}

func TestMetricUnknownIsNotKnownZero(t *testing.T) {
	now := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
	cases := []struct {
		name              string
		node              nodeJSON
		cpu, ram, traffic bool
	}{
		{"recent-zero", nodeJSON{LastSeen: now.Format(time.RFC3339), RAMTotal: 1, Sample: dashboardSample(now)}, true, true, true},
		{"absent-sample", nodeJSON{LastSeen: now.Format(time.RFC3339), RAMTotal: 1}, false, false, false},
		{"missing-time", nodeJSON{CPUUsage: 1, RAMTotal: 1, Sample: dashboardSample(time.UnixMilli(0))}, false, false, false},
		{"stale-original-fresh-receipt", nodeJSON{LastSeen: now.Format(time.RFC3339), CPUUsage: 1, RAMTotal: 1, Sample: dashboardSample(now.Add(-3 * time.Minute))}, false, false, false},
		{"future", nodeJSON{LastSeen: now.Format(time.RFC3339), RAMTotal: 1, Sample: dashboardSample(now.Add(time.Minute))}, false, false, false},
		{"fresh-original-old-receipt", nodeJSON{LastSeen: now.Add(-3 * time.Minute).Format(time.RFC3339), RAMTotal: 1, Sample: dashboardSample(now)}, true, true, true},
		{"invalid", nodeJSON{LastSeen: now.Format(time.RFC3339), CPUUsage: math.NaN(), RAMUsage: math.Inf(1), RAMTotal: 1, Sample: dashboardSample(now)}, false, false, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			n := tc.node
			n.Status = "ALIVE"
			annotateNode(&n, now)
			if n.CPUAvailable != tc.cpu || n.RAMAvailable != tc.ram || n.TrafficAvailable != tc.traffic {
				t.Fatalf("availability cpu=%v ram=%v traffic=%v", n.CPUAvailable, n.RAMAvailable, n.TrafficAvailable)
			}
			s := aggregateNodes([]nodeJSON{n})
			if (s.CPUAvg != nil) != tc.cpu || (s.RAMAvg != nil) != tc.ram || (s.TrafficTotal != nil) != tc.traffic {
				t.Fatal("unknown values must be null; known zero must remain numeric")
			}
			if tc.name == "recent-zero" && (*s.CPUAvg != 0 || *s.RAMAvg != 0 || *s.TrafficTotal != 0) {
				t.Fatal("known zero lost")
			}
			if _, err := json.Marshal(n); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestLocalPeerAggregationUsesOnePopulationAndUnits(t *testing.T) {
	mgr := newTestManager(t)
	t.Cleanup(mgr.Stop)
	mgr.UpdateHeartbeat("local", "g", "linux", "test", "amd64", 20, 100, 1024, 1, 2, 10, 20, 0, 0, 1, "127.0.0.1", dashboardSample(time.Now()))
	now := time.Now()
	peers := []PeerNodeData{
		{ID: "peer-alive", Status: "ALIVE", CPUUsage: 60, RAMUsage: 300, RAMTotal: 1024, NetSent: 30, NetRecv: 40, LastSeen: now.Format(time.RFC3339), Sample: dashboardSample(now), PeerID: "peer"},
		{ID: "peer-crashed", Status: "CRASHED", CPUUsage: 100, RAMUsage: 999, RAMTotal: 1024, LastSeen: now.Format(time.RFC3339), Sample: dashboardSample(now), PeerID: "peer"},
		{ID: "peer-quarantined", Status: "QUARANTINED", LastSeen: now.Format(time.RFC3339), Sample: dashboardSample(now), PeerID: "peer"},
		{ID: "peer-stale", Status: "ALIVE", CPUUsage: 90, RAMUsage: 400, RAMTotal: 1024, LastSeen: now.Add(-3 * time.Minute).Format(time.RFC3339), Sample: dashboardSample(now.Add(-3 * time.Minute)), PeerID: "peer"},
	}
	h := NewHandler(mgr, "local-nexus", true, &sync.RWMutex{}, &peers)
	s := h.currentStats(now)
	if s.CPUAvg == nil || *s.CPUAvg != 40 || s.RAMAvg == nil || *s.RAMAvg != 200 {
		t.Fatalf("incorrect shared average: cpu=%v ram=%v", s.CPUAvg, s.RAMAvg)
	}
	if s.Total != 5 || s.Alive != 3 || s.Crashed != 1 || s.Quarantined != 1 || s.CPUSamples != 2 || s.CPUUnknown != 1 || s.RAMSamples != 2 || s.RAMUnknown != 1 {
		t.Fatalf("incorrect population: %+v", s)
	}
	if s.TrafficTotal == nil || *s.TrafficTotal != 100 || s.TrafficSamples != 4 || s.TrafficUnknown != 1 || s.TrafficKind != "reported_bytes" || s.RAMUnit != "MiB" || s.DiskUnit != "MiB" {
		t.Fatalf("incorrect byte/unit contract: %+v", s)
	}
	for _, serve := range []func(*httptest.ResponseRecorder){
		func(w *httptest.ResponseRecorder) { h.serveStats(w, httptest.NewRequest("GET", "/api/stats", nil)) },
		func(w *httptest.ResponseRecorder) { h.serveMesh(w, httptest.NewRequest("GET", "/api/mesh", nil)) },
	} {
		w := httptest.NewRecorder()
		serve(w)
		var payload map[string]json.RawMessage
		if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil {
			t.Fatal(err)
		}
		var actual statsJSON
		if raw, mesh := payload["stats"]; mesh {
			if err := json.Unmarshal(raw, &actual); err != nil {
				t.Fatal(err)
			}
			if string(payload["connected_ws"]) != "null" || string(payload["pending_commands"]) != "null" {
				t.Fatal("unmeasured mesh counters became zero")
			}
		} else if err := json.Unmarshal(w.Body.Bytes(), &actual); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(s, actual) {
			t.Fatalf("mesh/stats populations diverged: %+v", actual)
		}
	}
}

func TestAggregationInvariantUnderLocalPeerPartition(t *testing.T) {
	property := func(values []uint8) bool {
		nodes := make([]nodeJSON, 0, len(values))
		var sum float64
		for i, v := range values {
			cpu := float64(v % 101)
			sum += cpu
			nodes = append(nodes, nodeJSON{ID: string(rune(i + 1)), Status: "ALIVE", CPUUsage: cpu, RAMUsage: float64(v), CPUAvailable: true, RAMAvailable: true})
		}
		for split := 0; split <= len(nodes); split++ {
			partition := append([]nodeJSON(nil), nodes...)
			for i := range partition {
				if i < split {
					partition[i].PeerID = "local"
				} else {
					partition[i].PeerID = "peer"
				}
			}
			s := aggregateNodes(partition)
			if s.CPUSamples != len(nodes) || s.RAMSamples != len(nodes) || s.CPUUnknown != 0 {
				return false
			}
			if len(nodes) == 0 {
				if s.CPUAvg != nil {
					return false
				}
			} else if s.CPUAvg == nil || *s.CPUAvg != sum/float64(len(nodes)) {
				return false
			}
		}
		return true
	}
	if err := quick.Check(property, &quick.Config{MaxCount: 200}); err != nil {
		t.Fatal(err)
	}
}

func TestReportedByteOverflowAndUnknownDetailRate(t *testing.T) {
	s := aggregateNodes([]nodeJSON{{TrafficAvailable: true, NetSent: ^uint64(0), NetRecv: 1}})
	if !s.TrafficOverflow || s.TrafficTotal != nil {
		t.Fatal("overflow must produce unknown, not a wrapped success")
	}
	mgr := newTestManager(t)
	t.Cleanup(mgr.Stop)
	mgr.UpdateHeartbeat("n", "g", "linux", "test", "amd64", 0, 0, 1, 1, 2, 100, 200, 0, 0, 1, "127.0.0.1")
	h := NewHandler(mgr, "local", false, nil, nil)
	w := httptest.NewRecorder()
	h.serveNodeDetail(w, httptest.NewRequest("GET", "/api/node/n", nil))
	var payload map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload["traffic_sent_rate"] != nil || payload["traffic_recv_rate"] != nil || payload["traffic_rate_available"] != false || payload["traffic_rate_unit"] != "bytes_per_second" {
		t.Fatal("a fixed-interval legacy rate must remain unknown without measured interval metadata")
	}
}

func TestPeerExplicitUnknownAndLocalExportIsolation(t *testing.T) {
	mgr := newTestManager(t)
	t.Cleanup(mgr.Stop)
	mgr.UpdateHeartbeat("local", "g", "linux", "test", "amd64", 0, 0, 1, 1, 2, 10, 20, 0, 0, 1, "127.0.0.1", dashboardSample(time.Now()))
	now := time.Now()
	unknown := false
	peers := []PeerNodeData{
		{ID: "peer", Status: "ALIVE", CPUUsage: 0, RAMUsage: 0, RAMTotal: 1, LastSeen: now.Format(time.RFC3339), CPUAvailable: &unknown, RAMAvailable: &unknown, TrafficAvailable: &unknown, LoadAvailable: &unknown, UptimeAvailable: &unknown, Sample: dashboardSample(now), PeerID: "peer"},
		{ID: "incompatible-unit", Status: "ALIVE", CPUUsage: 1, RAMUsage: 1, RAMTotal: 2, DiskFree: 1, DiskTotal: 2, LastSeen: now.Format(time.RFC3339), RAMUnit: "bytes", DiskUnit: "bytes", TrafficKind: "unknown", Sample: dashboardSample(now), PeerID: "peer"},
	}
	h := NewHandler(mgr, "local", true, &sync.RWMutex{}, &peers)
	s := h.currentStats(now)
	if s.Total != 3 || s.CPUSamples != 2 || s.RAMSamples != 1 || s.TrafficSamples != 1 {
		t.Fatalf("peer validity/unit contract ignored: %+v", s)
	}
	for _, node := range h.nodeSnapshot(now) {
		if node.ID == "peer" && (node.LoadAvailable || node.UptimeAvailable) {
			t.Fatal("explicit peer unknown load/uptime was ignored")
		}
	}
	localNodes := h.LocalNodesSnapshot(now)
	localStats := h.LocalStatsSnapshot(now)
	if len(localNodes) != 1 || localStats.Total != 1 || localStats.Peers != 0 {
		t.Fatal("peer export recursively included remote peers")
	}
	if !localNodes[0].CPUAvailable || localNodes[0].RAMUnit != "MiB" || localNodes[0].TrafficKind != "reported_bytes" {
		t.Fatal("local export lost known-zero availability or units")
	}
}

func TestNodeDetailUsesMeasuredDeltaWindow(t *testing.T) {
	mgr := newTestManager(t)
	t.Cleanup(mgr.Stop)
	mgr.UpdateHeartbeat("measured", "g", "linux", "test", "amd64", 0, 0, 1, 1, 2, 100, 200, 0, 0, 1, "127.0.0.1", dashboardSample(time.Now()))
	h := NewHandler(mgr, "local", false, nil, nil)
	w := httptest.NewRecorder()
	h.serveNodeDetail(w, httptest.NewRequest("GET", "/api/node/measured", nil))
	var payload map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload["traffic_sent_rate"] != float64(40) || payload["traffic_recv_rate"] != float64(80) || payload["traffic_rate_available"] != true {
		t.Fatalf("delta/window rate contract: %v", payload)
	}
}

func TestPeerTrueFlagsCannotInventSampleProvenance(t *testing.T) {
	now := time.Now()
	known := true
	peers := []PeerNodeData{{ID: "legacy", Status: "ALIVE", RAMTotal: 1, LastSeen: now.Format(time.RFC3339), CPUAvailable: &known, RAMAvailable: &known, TrafficAvailable: &known, PeerID: "peer"}}
	h := NewHandler(nil, "local", true, &sync.RWMutex{}, &peers)
	s := h.currentStats(now)
	if s.Alive != 1 || s.CPUSamples != 0 || s.RAMSamples != 0 || s.TrafficSamples != 0 || s.CPUAvg != nil || s.RAMAvg != nil || s.TrafficTotal != nil {
		t.Fatalf("missing provenance became known zero: %+v", s)
	}
}
