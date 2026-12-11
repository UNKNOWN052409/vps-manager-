package dashboard

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/omega-vps/nexus/internal/fleet"
	"github.com/omega-vps/protocol"
)

func telemetryRequest(t *testing.T, h *Handler, path string) []byte {
	t.Helper()
	mux := http.NewServeMux()
	h.RegisterAPI(mux)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET %s: status %d, body %s", path, w.Code, w.Body.String())
	}
	return w.Body.Bytes()
}

func telemetryRead[T any](t *testing.T, data []byte) T {
	t.Helper()
	var result T
	if err := json.Unmarshal(data, &result); err != nil {
		t.Fatalf("decode telemetry response: %v", err)
	}
	return result
}

func TestTelemetryRealityAPIPreservesUnknownAndDisconnectProvenance(t *testing.T) {
	mgr := newTestManager(t)
	t.Cleanup(mgr.Stop)
	now := time.Now()
	mgr.UpdateHeartbeat("zero", "g", "linux", "test", "amd64", 0, 0, 1, 0, 1, 0, 0, 0, 0, 0, "127.0.0.1", dashboardSample(now))
	mgr.UpdateHeartbeat("missing", "g", "linux", "test", "amd64", 77, 300, 500, 10, 20, 90, 100, 1, 2, 40, "127.0.0.2")
	mgr.UpdateHeartbeat("stale", "g", "linux", "test", "amd64", 66, 200, 400, 10, 20, 90, 100, 1, 2, 40, "127.0.0.3", dashboardSample(now.Add(-3*time.Minute)))
	mgr.UpdateHeartbeat("offline", "g", "linux", "test", "amd64", 44, 100, 200, 10, 20, 90, 100, 1, 2, 40, "127.0.0.4", dashboardSample(now))
	mgr.HandleDisconnect("offline")

	// Decode a peer wire report so this case also fails behaviorally against
	// the captured baseline, which did not retain disconnect provenance.
	peerWire, err := json.Marshal([]map[string]any{{
		"id": "peer-offline", "status": "ALIVE", "cpu_usage": 85, "ram_usage": 10, "ram_total": 20,
		"peer_id": "peer-a", "sample": dashboardSample(now), "confirmed_disconnect_at": now,
	}})
	if err != nil {
		t.Fatal(err)
	}
	peers := telemetryRead[[]PeerNodeData](t, peerWire)
	h := NewHandler(mgr, "local", true, &sync.RWMutex{}, &peers)
	nodes := telemetryRead[[]map[string]json.RawMessage](t, telemetryRequest(t, h, "/api/nodes"))
	byID := make(map[string]map[string]json.RawMessage, len(nodes))
	for _, node := range nodes {
		byID[telemetryRead[string](t, node["id"])] = node
	}
	if len(byID) != 5 {
		t.Fatalf("expected five unique nodes, got %d", len(byID))
	}
	if n := byID["zero"]; !telemetryRead[bool](t, n["cpu_available"]) || telemetryRead[float64](t, n["cpu_usage"]) != 0 || !telemetryRead[bool](t, n["ram_available"]) || telemetryRead[float64](t, n["ram_total"]) != 1 || telemetryRead[string](t, n["heartbeat_state"]) != "fresh" {
		t.Fatalf("measured zero lost its evidence: %+v", n)
	}
	if n := byID["missing"]; telemetryRead[bool](t, n["cpu_available"]) || telemetryRead[float64](t, n["cpu_usage"]) != 0 || telemetryRead[string](t, n["heartbeat_state"]) != "missing" || telemetryRead[string](t, n["connection_state"]) != "unknown" {
		t.Fatalf("missing sample was presented as measured: %+v", n)
	}
	if n := byID["stale"]; telemetryRead[bool](t, n["cpu_available"]) || telemetryRead[float64](t, n["cpu_usage"]) != 0 || telemetryRead[string](t, n["heartbeat_state"]) != "stale" {
		t.Fatalf("stale report was presented as current: %+v", n)
	}
	if n := byID["offline"]; telemetryRead[string](t, n["status"]) != string(fleet.StatusRecovering) || telemetryRead[string](t, n["connection_state"]) != "disconnected" || len(n["confirmed_disconnect_at"]) == 0 || !telemetryRead[bool](t, n["cpu_available"]) {
		t.Fatalf("disconnect provenance or recent historical sample was lost: %+v", n)
	}
	if n := byID["peer-offline"]; telemetryRead[string](t, n["status"]) != "ALIVE" || telemetryRead[string](t, n["connection_state"]) != "disconnected" || !telemetryRead[bool](t, n["cpu_available"]) {
		t.Fatalf("peer disconnect was erased or its historical sample discarded: %+v", n)
	}

	stats := telemetryRead[map[string]json.RawMessage](t, telemetryRequest(t, h, "/api/stats"))
	cpuAvg := telemetryRead[*float64](t, stats["cpu_avg"])
	if telemetryRead[int](t, stats["total"]) != 5 || telemetryRead[int](t, stats["cpu_samples"]) != 1 || cpuAvg == nil || *cpuAvg != 0 || telemetryRead[int](t, stats["cpu_unknown"]) != 3 || telemetryRead[int](t, stats["heartbeat_fresh"]) != 3 || telemetryRead[int](t, stats["heartbeat_stale"]) != 1 || telemetryRead[int](t, stats["heartbeat_unknown"]) != 1 || telemetryRead[int](t, stats["disconnected"]) != 2 {
		t.Fatalf("unexpected telemetry provenance aggregates: %+v", stats)
	}
}

func TestTelemetryRealityDeduplicatesAndQuarantinesConflictingPeerIDs(t *testing.T) {
	mgr := newTestManager(t)
	t.Cleanup(mgr.Stop)
	now := time.Now()
	mgr.UpdateHeartbeat("local", "g", "linux", "test", "amd64", 20, 10, 20, 1, 2, 10, 20, 0, 0, 1, "127.0.0.1", dashboardSample(now))
	peers := []PeerNodeData{
		{ID: "local", Status: "ALIVE", CPUUsage: 99, RAMUsage: 99, RAMTotal: 100, PeerID: "peer-a", Sample: dashboardSample(now)},
		{ID: "shared", Status: "ALIVE", CPUUsage: 60, RAMUsage: 60, RAMTotal: 100, PeerID: "peer-a", Sample: dashboardSample(now)},
		{ID: "shared", Status: "ALIVE", CPUUsage: 1, RAMUsage: 1, RAMTotal: 100, PeerID: "peer-b", Sample: dashboardSample(now)},
		{ID: "other", Status: "ALIVE", CPUUsage: 80, RAMUsage: 80, RAMTotal: 100, PeerID: "peer-a", Sample: dashboardSample(now)},
	}
	h := NewHandler(mgr, "local-nexus", true, &sync.RWMutex{}, &peers)
	nodes := telemetryRead[[]map[string]json.RawMessage](t, telemetryRequest(t, h, "/api/nodes"))
	byID := make(map[string]map[string]json.RawMessage, len(nodes))
	for _, node := range nodes {
		byID[telemetryRead[string](t, node["id"])] = node
	}
	if len(nodes) != 3 || telemetryRead[float64](t, byID["local"]["cpu_usage"]) != 20 || telemetryRead[int](t, byID["local"]["observation_count"]) != 2 {
		t.Fatalf("local snapshot was double-counted or displaced: %+v", nodes)
	}
	if !telemetryRead[bool](t, byID["shared"]["identity_conflict"]) || telemetryRead[bool](t, byID["shared"]["cpu_available"]) || telemetryRead[string](t, byID["shared"]["heartbeat_state"]) != "identity_conflict" || telemetryRead[int](t, byID["shared"]["observation_count"]) != 2 {
		t.Fatalf("conflicting peer identity was arbitrarily trusted: %+v", byID["shared"])
	}
	stats := telemetryRead[map[string]json.RawMessage](t, telemetryRequest(t, h, "/api/stats"))
	cpuAvg := telemetryRead[*float64](t, stats["cpu_avg"])
	if telemetryRead[int](t, stats["total"]) != 3 || telemetryRead[int](t, stats["cpu_samples"]) != 2 || cpuAvg == nil || *cpuAvg != 50 || telemetryRead[int](t, stats["duplicate_observations"]) != 2 || telemetryRead[int](t, stats["conflicting_nodes"]) != 1 {
		t.Fatalf("duplicate observations biased the fleet aggregation: %+v", stats)
	}
	for left, right := 0, len(peers)-1; left < right; left, right = left+1, right-1 {
		peers[left], peers[right] = peers[right], peers[left]
	}
	stats = telemetryRead[map[string]json.RawMessage](t, telemetryRequest(t, h, "/api/stats"))
	cpuAvg = telemetryRead[*float64](t, stats["cpu_avg"])
	if telemetryRead[int](t, stats["total"]) != 3 || telemetryRead[int](t, stats["conflicting_nodes"]) != 1 || cpuAvg == nil || *cpuAvg != 50 {
		t.Fatalf("peer arrival order changed the accepted population: %+v", stats)
	}
}

func TestTelemetryRealityMeshCapacityIsReportedAndUnverified(t *testing.T) {
	mgr := newTestManager(t)
	t.Cleanup(mgr.Stop)
	now := time.Now()
	mgr.UpdateHeartbeat("active", "g", "linux", "test", "amd64", 0, 0, 1, 0, 1, 0, 0, 0, 0, 0, "127.0.0.1", dashboardSample(now))
	bound := int64(3500)
	capacityAt := now.Add(-time.Hour).UnixMilli()
	mgr.SetOffering("active", fleet.Offering{Type: fleet.OfferingCPU, CPUCores: 4, RAMGB: 8, Capacity: &protocol.CapacityEnvelope{
		AtUnixMS: capacityAt, Scope: protocol.CapacityScopeVisible, Limitations: []string{"namespace may hide host"},
		CPUMillicores: protocol.CapacityBound{State: protocol.CapacityMeasured, UpperBound: &bound, Sources: []string{"reported-source"}, Uncertainty: []protocol.CapacityUncertainty{protocol.CapacityHiddenAncestors}},
	}})
	mgr.UpdateHeartbeat("inactive", "g", "linux", "test", "amd64", 0, 0, 1, 0, 1, 0, 0, 0, 0, 0, "127.0.0.2", dashboardSample(now))
	mgr.HandleDisconnect("inactive")
	mgr.SetOffering("inactive", fleet.Offering{Type: fleet.OfferingCPU, CPUCores: 6, RAMGB: 12})
	h := NewHandler(mgr, "local", false, nil, nil)
	out := telemetryRead[map[string]json.RawMessage](t, telemetryRequest(t, h, "/api/mesh"))
	if string(out["reservoir"]) != "null" {
		t.Fatalf("unverified active and inactive offerings were advertised as available capacity: %s", out["reservoir"])
	}
	reported := telemetryRead[*fleet.Reservoir](t, out["reported_reservoir"])
	if string(out["reservoir"]) != "null" || telemetryRead[string](t, out["reservoir_state"]) != "unknown" || reported == nil || telemetryRead[string](t, out["reported_reservoir_state"]) != "reported_unverified" || telemetryRead[string](t, out["reported_reservoir_scope"]) != "local_inventory_including_inactive" || reported.TotalCPUCores != 10 || reported.AliveNodes != 1 {
		t.Fatalf("reported inventory was mistaken for available capacity: %+v", out)
	}
	nodes := telemetryRead[[]map[string]json.RawMessage](t, telemetryRequest(t, h, "/api/nodes"))
	var active map[string]json.RawMessage
	for _, node := range nodes {
		if telemetryRead[string](t, node["id"]) == "active" {
			active = node
		}
	}
	offering := telemetryRead[map[string]json.RawMessage](t, active["offering"])
	reportedCapacity := telemetryRead[protocol.CapacityEnvelope](t, offering["reported_capacity"])
	if telemetryRead[string](t, offering["capacity_state"]) != "reported_unverified" || reportedCapacity.AtUnixMS != capacityAt || reportedCapacity.CPUMillicores.State != protocol.CapacityMeasured || reportedCapacity.CPUMillicores.UpperBound == nil || *reportedCapacity.CPUMillicores.UpperBound != bound || len(reportedCapacity.CPUMillicores.Sources) != 1 || len(reportedCapacity.CPUMillicores.Uncertainty) != 1 || len(reportedCapacity.Limitations) != 1 {
		t.Fatalf("reported capacity lost its age or was elevated: %+v", offering)
	}

	mgr.SetOffering("active", fleet.Offering{Type: fleet.OfferingCPU, CPUCores: 4, RAMGB: math.NaN()})
	out = telemetryRead[map[string]json.RawMessage](t, telemetryRequest(t, h, "/api/mesh"))
	if string(out["reported_reservoir"]) != "null" || telemetryRead[string](t, out["reported_reservoir_state"]) != "invalid_or_overflow" {
		t.Fatalf("invalid reported capacity produced an aggregate: %+v", out)
	}
}

func TestTelemetryRealityEmptyReservoirRemainsUnknown(t *testing.T) {
	mgr := newTestManager(t)
	t.Cleanup(mgr.Stop)
	h := NewHandler(mgr, "empty", false, nil, nil)
	out := telemetryRead[map[string]json.RawMessage](t, telemetryRequest(t, h, "/api/mesh"))
	if string(out["reservoir"]) != "null" || string(out["reported_reservoir"]) != "null" || telemetryRead[string](t, out["reported_reservoir_state"]) != "unknown" {
		t.Fatalf("empty inventory was presented as measured zero capacity: %+v", out)
	}
}
