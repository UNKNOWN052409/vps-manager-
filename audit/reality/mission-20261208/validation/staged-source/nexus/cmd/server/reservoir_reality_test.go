package main

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/omega-vps/nexus/internal/fleet"
	"github.com/omega-vps/protocol"
)

func reservoirRealityManager(t *testing.T) *fleet.Manager {
	t.Helper()
	mgr, err := fleet.NewManager(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(mgr.Stop)
	return mgr
}

// These fixture producer observations are not evidence of authenticated
// production connections, successful reservations or independent resources.
func reservoirRealityObservation(id string, at time.Time) protocol.Heartbeat {
	return protocol.Heartbeat{
		NodeID: id, NodeGroup: "reservoir-test", Platform: "linux", Arch: "amd64",
		CPU: 0, RAM: 0, RAMTotal: 1024, Disk: 0, DiskTotal: 4096,
		Sample: &protocol.HeartbeatSample{
			AtUnixMS: at.UnixMilli(), Source: protocol.HeartbeatSourceHostOS,
			Valid: map[string]bool{"cpu": true, "ram": true, "disk": true},
		},
	}
}

func reservoirRealityRecord(mgr *fleet.Manager, msg protocol.Heartbeat, offering fleet.Offering) {
	mgr.UpdateHeartbeat(msg.NodeID, msg.NodeGroup, msg.Platform, msg.Distro, msg.Arch,
		msg.CPU, msg.RAM, msg.RAMTotal, msg.Disk, msg.DiskTotal,
		msg.NetSent, msg.NetRecv, msg.Load1, msg.Load5, msg.Uptime, "127.0.0.1", msg.Sample)
	mgr.SetOffering(msg.NodeID, offering)
}

func reservoirRealityResponse(t *testing.T, mgr *fleet.Manager) map[string]interface{} {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/reservoir", nil)
	req.Header.Set("Authorization", "Bearer reservoir-test-token")
	w := httptest.NewRecorder()
	handleReservoir(mgr, newAuthTokenStore("reservoir-test-token"))(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	var response map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatalf("invalid JSON response: %v; body=%s", err, w.Body.String())
	}
	return response
}

func reservoirRealityObject(t *testing.T, value interface{}) map[string]interface{} {
	t.Helper()
	object, ok := value.(map[string]interface{})
	if !ok {
		t.Fatalf("expected JSON object, got %#v", value)
	}
	return object
}

func reservoirRealityNodes(t *testing.T, response map[string]interface{}) map[string]map[string]interface{} {
	t.Helper()
	raw, ok := response["nodes"].([]interface{})
	if !ok {
		t.Fatalf("nodes must be an array, got %#v", response["nodes"])
	}
	nodes := make(map[string]map[string]interface{}, len(raw))
	for _, item := range raw {
		node := reservoirRealityObject(t, item)
		id, ok := node["id"].(string)
		if !ok || nodes[id] != nil {
			t.Fatalf("missing or duplicate node identity: %#v", node)
		}
		nodes[id] = node
	}
	return nodes
}

func reservoirRealityRequireNull(t *testing.T, object map[string]interface{}, keys ...string) {
	t.Helper()
	for _, key := range keys {
		if value, exists := object[key]; !exists || value != nil {
			t.Errorf("%s must be explicit null, got %#v (present=%v)", key, value, exists)
		}
	}
}

func TestReservoirRealityCapacitySeparatesReportsFromAvailability(t *testing.T) {
	mgr := reservoirRealityManager(t)
	now := time.Now()
	fresh := reservoirRealityObservation("fresh", now.Add(-time.Second))
	stale := reservoirRealityObservation("disconnected", now.Add(-10*time.Minute))
	reservoirRealityRecord(mgr, fresh, fleet.Offering{Type: fleet.OfferingFull, CPUCores: 4, RAMGB: 8, GPUs: 1, DiskGB: 100, BWGB: 10})
	// Replacing a heartbeat for the same identity must not double count it.
	reservoirRealityRecord(mgr, fresh, fleet.Offering{Type: fleet.OfferingFull, CPUCores: 4, RAMGB: 8, GPUs: 1, DiskGB: 100, BWGB: 10})
	reservoirRealityRecord(mgr, stale, fleet.Offering{Type: fleet.OfferingCPU, CPUCores: 6, RAMGB: 12, GPUs: 2, DiskGB: 200, BWGB: 20})
	mgr.HandleDisconnect(stale.NodeID)

	response := reservoirRealityResponse(t, mgr)
	reservoirRealityRequireNull(t, response, "reservoir", "configured_reservoir", "independent_resource_proof")
	if response["reservoir_state"] != "unknown" || response["reservoir_reason"] != "authenticated_fresh_eligible_reservation_snapshot_unavailable" || response["reservoir_scope"] != "available_authenticated_fresh_eligible_reservations" {
		t.Errorf("availability lacks its unknown reason/scope: %#v", response)
	}
	if response["configured_reservoir_reason"] == nil || response["configured_reservoir_scope"] == nil || response["independent_resource_proof_reason"] == nil || response["independent_resource_proof_scope"] == nil {
		t.Error("unavailable configuration/independent evidence lacks an explanation")
	}
	if response["reported_reservoir_state"] != "reported_unverified" || response["reported_reservoir_scope"] != "local_inventory_including_inactive" {
		t.Errorf("reports were presented as available capacity: %#v", response)
	}
	reported := reservoirRealityObject(t, response["reported_reservoir"])
	for key, want := range map[string]float64{"total_cpu_cores": 10, "total_ram_gb": 20, "total_gpus": 3, "total_disk_gb": 300, "total_bw_gb": 30} {
		if reported[key] != want {
			t.Errorf("%s=%v, want reported inventory total %g", key, reported[key], want)
		}
	}
	inventory := reservoirRealityObject(t, response["inventory"])
	if inventory["total_nodes"] != float64(2) || inventory["reported_alive_nodes"] != float64(1) || inventory["reporting_nodes"] != float64(2) {
		t.Errorf("inventory counts are inconsistent: %#v", inventory)
	}
	nodes := reservoirRealityNodes(t, response)
	reservoirRealityRequireNull(t, nodes["fresh"], "alive")
	if nodes["fresh"]["reported_alive"] != true || nodes["fresh"]["connection_state"] != "unknown" {
		t.Error("reported ALIVE state became authenticated transport evidence")
	}
	if nodes["disconnected"]["alive"] != false || nodes["disconnected"]["connection_state"] != "disconnected" || nodes["disconnected"]["confirmed_disconnect_at"] == nil || nodes["disconnected"]["heartbeat_state"] != "stale" {
		t.Errorf("lost disconnect/staleness provenance: %#v", nodes["disconnected"])
	}
	reservoirRealityRequireNull(t, nodes["disconnected"], "cpu_usage", "ram_usage", "ram_total", "disk_free", "disk_total")
	if reservoirRealityObject(t, nodes["disconnected"]["sample"])["at_unix_ms"] != float64(stale.Sample.AtUnixMS) {
		t.Error("heartbeat receipt replaced original sample time")
	}
}

func TestReservoirRealityMetricUnknownsRemainNull(t *testing.T) {
	mgr := reservoirRealityManager(t)
	now := time.Now()
	tests := []struct {
		id      string
		change  func(*protocol.Heartbeat)
		state   string
		unknown []string
	}{
		{id: "measured-zero", state: "fresh"},
		{id: "missing", change: func(h *protocol.Heartbeat) { h.Sample = nil }, state: "missing", unknown: []string{"cpu_usage", "ram_usage", "ram_total", "disk_free", "disk_total"}},
		{id: "stale", change: func(h *protocol.Heartbeat) { h.Sample.AtUnixMS = now.Add(-10 * time.Minute).UnixMilli() }, state: "stale", unknown: []string{"cpu_usage", "ram_usage", "ram_total", "disk_free", "disk_total"}},
		{id: "future", change: func(h *protocol.Heartbeat) { h.Sample.AtUnixMS = now.Add(time.Minute).UnixMilli() }, state: "future", unknown: []string{"cpu_usage", "ram_usage", "ram_total", "disk_free", "disk_total"}},
		{id: "wrong-source", change: func(h *protocol.Heartbeat) { h.Sample.Source = "fixture" }, state: "unknown", unknown: []string{"cpu_usage", "ram_usage", "ram_total", "disk_free", "disk_total"}},
		{id: "invalid-flags", change: func(h *protocol.Heartbeat) { h.Sample.Valid = map[string]bool{} }, state: "fresh", unknown: []string{"cpu_usage", "ram_usage", "ram_total", "disk_free", "disk_total"}},
		{id: "collector-error", change: func(h *protocol.Heartbeat) { h.Sample.Errors = map[string]string{"cpu": "unavailable"} }, state: "fresh", unknown: []string{"cpu_usage"}},
		{id: "nan-cpu", change: func(h *protocol.Heartbeat) { h.CPU = math.NaN() }, state: "fresh", unknown: []string{"cpu_usage"}},
		{id: "infinite-cpu", change: func(h *protocol.Heartbeat) { h.CPU = math.Inf(1) }, state: "fresh", unknown: []string{"cpu_usage"}},
		{id: "negative-cpu", change: func(h *protocol.Heartbeat) { h.CPU = -1 }, state: "fresh", unknown: []string{"cpu_usage"}},
		{id: "excess-cpu", change: func(h *protocol.Heartbeat) { h.CPU = 101 }, state: "fresh", unknown: []string{"cpu_usage"}},
		{id: "invalid-ram", change: func(h *protocol.Heartbeat) { h.RAM = h.RAMTotal + 1 }, state: "fresh", unknown: []string{"ram_usage", "ram_total"}},
		{id: "infinite-ram", change: func(h *protocol.Heartbeat) { h.RAMTotal = math.Inf(1) }, state: "fresh", unknown: []string{"ram_usage", "ram_total"}},
		{id: "invalid-disk", change: func(h *protocol.Heartbeat) { h.Disk = h.DiskTotal + 1 }, state: "fresh", unknown: []string{"disk_free", "disk_total"}},
		{id: "disconnected", state: "fresh", unknown: []string{"cpu_usage", "ram_usage", "ram_total", "disk_free", "disk_total"}},
	}
	for _, test := range tests {
		h := reservoirRealityObservation(test.id, now.Add(-time.Second))
		if test.change != nil {
			test.change(&h)
		}
		reservoirRealityRecord(mgr, h, fleet.Offering{})
		if test.id == "disconnected" {
			mgr.HandleDisconnect(test.id)
		}
	}
	response := reservoirRealityResponse(t, mgr)
	nodes := reservoirRealityNodes(t, response)
	for _, test := range tests {
		t.Run(test.id, func(t *testing.T) {
			node := nodes[test.id]
			if node["heartbeat_state"] != test.state {
				t.Errorf("heartbeat state=%v, want %s", node["heartbeat_state"], test.state)
			}
			reservoirRealityRequireNull(t, node, test.unknown...)
			reasons := reservoirRealityObject(t, node["unknown_reasons"])
			for _, key := range test.unknown {
				if reason, ok := reasons[key].(string); !ok || reason == "" {
					t.Errorf("unknown %s lacks its reason", key)
				}
			}
		})
	}
	zero := nodes["measured-zero"]
	for key, want := range map[string]float64{"cpu_usage": 0, "ram_usage": 0, "ram_total": 1024, "disk_free": 0, "disk_total": 4096} {
		if zero[key] != want {
			t.Errorf("measured %s=%v, want %g", key, zero[key], want)
		}
	}
	reservoirRealityRequireNull(t, zero, "cpu_cores", "ram_gb", "gpus", "disk_gb", "bw_gb", "reported_capacity")
	if zero["offering_type"] != "" || zero["offering_state"] != "unknown" {
		t.Error("omitted offering became a full resource contribution")
	}
	reservoirRealityRequireNull(t, response, "reservoir", "reported_reservoir")
}

func TestReservoirRealityReportedCapacityRejectsIncompleteAndOverflow(t *testing.T) {
	complete := fleet.Offering{Type: fleet.OfferingFull, CPUCores: 1, RAMGB: 1, GPUs: 1, DiskGB: 1, BWGB: 1}
	maxInt := int(^uint(0) >> 1)
	for _, test := range []struct {
		name    string
		first   fleet.Offering
		second  fleet.Offering
		unknown []string
	}{
		{name: "withdrawn-offer", first: complete, unknown: []string{"total_cpu_cores", "total_ram_gb", "total_gpus", "total_disk_gb", "total_bw_gb"}},
		{name: "zero-is-not-a-measurement", first: complete, second: fleet.Offering{Type: fleet.OfferingFull}, unknown: []string{"total_cpu_cores", "total_ram_gb", "total_gpus", "total_disk_gb", "total_bw_gb"}},
		{name: "invalid-report", first: complete, second: fleet.Offering{Type: fleet.OfferingFull, CPUCores: -1, RAMGB: math.NaN(), GPUs: -1, DiskGB: 1, BWGB: 1}, unknown: []string{"total_cpu_cores", "total_ram_gb", "total_gpus"}},
		{name: "infinite-report", first: complete, second: fleet.Offering{Type: fleet.OfferingFull, CPUCores: 1, RAMGB: math.Inf(1), GPUs: 1, DiskGB: 1, BWGB: 1}, unknown: []string{"total_ram_gb"}},
		{name: "integer-overflow", first: fleet.Offering{Type: fleet.OfferingFull, CPUCores: maxInt, RAMGB: 1, GPUs: maxInt, DiskGB: ^uint64(0), BWGB: ^uint64(0)}, second: complete, unknown: []string{"total_cpu_cores", "total_gpus", "total_disk_gb", "total_bw_gb"}},
		{name: "float-overflow", first: fleet.Offering{Type: fleet.OfferingFull, CPUCores: 1, RAMGB: math.MaxFloat64, GPUs: 1, DiskGB: 1, BWGB: 1}, second: fleet.Offering{Type: fleet.OfferingFull, CPUCores: 1, RAMGB: math.MaxFloat64, GPUs: 1, DiskGB: 1, BWGB: 1}, unknown: []string{"total_ram_gb"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			mgr := reservoirRealityManager(t)
			now := time.Now().Add(-time.Second)
			reservoirRealityRecord(mgr, reservoirRealityObservation("first", now), test.first)
			reservoirRealityRecord(mgr, reservoirRealityObservation("second", now), test.second)
			response := reservoirRealityResponse(t, mgr)
			reservoirRealityRequireNull(t, response, "reservoir")
			reported := reservoirRealityObject(t, response["reported_reservoir"])
			reservoirRealityRequireNull(t, reported, test.unknown...)
			reasons := reservoirRealityObject(t, reported["unknown_reasons"])
			for _, key := range test.unknown {
				if reason, ok := reasons[key].(string); !ok || reason == "" {
					t.Errorf("unknown %s lacks a reason", key)
				}
			}
			if test.name == "withdrawn-offer" {
				inventory := reservoirRealityObject(t, response["inventory"])
				if inventory["total_nodes"] != float64(2) || inventory["reporting_nodes"] != float64(1) {
					t.Error("missing offer was silently dropped from the total's scope")
				}
			}
			if test.name == "invalid-report" {
				node := reservoirRealityNodes(t, response)["second"]
				reservoirRealityRequireNull(t, node, "cpu_cores", "ram_gb", "gpus")
				if reported["total_disk_gb"] != float64(2) || reported["total_bw_gb"] != float64(2) {
					t.Error("invalid scalar poisoned independent valid reported fields")
				}
			}
		})
	}
}

func TestReservoirRealityEnvelopePreservesZeroAgeAndUncertainty(t *testing.T) {
	for _, age := range []time.Duration{time.Second, 10 * time.Minute} {
		t.Run(age.String(), func(t *testing.T) {
			mgr := reservoirRealityManager(t)
			now := time.Now()
			zero := int64(0)
			envelope := &protocol.CapacityEnvelope{
				AtUnixMS: now.Add(-age).UnixMilli(), Scope: protocol.CapacityScopeVisible,
				CPUMillicores: protocol.CapacityBound{State: protocol.CapacityMeasured, UpperBound: &zero, Sources: []string{"fixture_visible_quota"}},
				MemoryTotalBytes: protocol.CapacityBound{State: protocol.CapacityUnknown, UpperBound: nil,
					Sources: []string{"fixture_visible_memory"}, Uncertainty: []protocol.CapacityUncertainty{protocol.CapacityHiddenAncestors}},
				Limitations: []string{"fixture_not_independent_resource_proof"},
			}
			reservoirRealityRecord(mgr, reservoirRealityObservation("envelope", now.Add(-time.Second)), fleet.Offering{Capacity: envelope})
			response := reservoirRealityResponse(t, mgr)
			reservoirRealityRequireNull(t, response, "reservoir", "configured_reservoir", "independent_resource_proof")
			node := reservoirRealityNodes(t, response)["envelope"]
			wire := reservoirRealityObject(t, node["reported_capacity"])
			if wire["at_unix_ms"] != float64(envelope.AtUnixMS) || wire["scope"] != "visible" {
				t.Error("capacity envelope's original age/scope was replaced")
			}
			cpu := reservoirRealityObject(t, wire["cpu_millicores"])
			memory := reservoirRealityObject(t, wire["memory_total_bytes"])
			if cpu["upper_bound"] != float64(0) || cpu["state"] != "measured" || memory["state"] != "unknown" {
				t.Error("measured zero and unknown were conflated")
			}
			reservoirRealityRequireNull(t, memory, "upper_bound")
			if uncertainty, ok := memory["uncertainty"].([]interface{}); !ok || len(uncertainty) != 1 || uncertainty[0] != "hidden_ancestors" {
				t.Error("reported uncertainty was discarded")
			}
			wantState := "fresh"
			if age == 10*time.Minute {
				wantState = "stale"
			}
			if node["reported_capacity_state"] != wantState || node["heartbeat_state"] != "fresh" {
				t.Error("heartbeat receipt refreshed a stale capacity observation")
			}
			reservoirRealityRequireNull(t, node, "cpu_cores", "ram_gb")
			if got := mgr.GetNode("envelope").Offering.Capacity; got.AtUnixMS != envelope.AtUnixMS || *got.CPUMillicores.UpperBound != 0 {
				t.Error("reading reservoir mutated stored source evidence")
			}
		})
	}
}

func TestReservoirRealityEmptyAndUnavailableInventoryStayDistinct(t *testing.T) {
	for _, unavailable := range []bool{false, true} {
		mgr := reservoirRealityManager(t)
		if unavailable {
			mgr = nil
		}
		response := reservoirRealityResponse(t, mgr)
		reservoirRealityRequireNull(t, response, "reservoir", "configured_reservoir", "reported_reservoir", "independent_resource_proof")
		if response["reported_reservoir_state"] != "unknown" || response["reported_reservoir_reason"] == nil {
			t.Error("no reports became a known zero resource pool")
		}
		if unavailable {
			reservoirRealityRequireNull(t, response, "inventory")
			if response["inventory_state"] != "unknown" || response["inventory_reason"] != "fleet_snapshot_unavailable" || response["reported_reservoir_reason"] != "fleet_snapshot_unavailable" {
				t.Error("unavailable inventory was mistaken for an observed empty fleet")
			}
		} else if inventory := reservoirRealityObject(t, response["inventory"]); inventory["total_nodes"] != float64(0) {
			t.Error("empty inventory lost its known zero count")
		}
		if nodes := reservoirRealityNodes(t, response); len(nodes) != 0 {
			t.Error("empty inventory fabricated nodes")
		}
	}
}

func TestReservoirRealityAuthorizationRemainsRequired(t *testing.T) {
	for _, test := range []struct {
		name   string
		tokens *authTokenStore
		header string
	}{
		{name: "missing-store", header: "Bearer reservoir-test-token"},
		{name: "missing-bearer", tokens: newAuthTokenStore("reservoir-test-token")},
		{name: "invalid-bearer", tokens: newAuthTokenStore("reservoir-test-token"), header: "Bearer invalid"},
		{name: "bare-token", tokens: newAuthTokenStore("reservoir-test-token"), header: "reservoir-test-token"},
	} {
		t.Run(test.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/reservoir", nil)
			req.Header.Set("Authorization", test.header)
			w := httptest.NewRecorder()
			// Authentication must reject before touching an unavailable manager.
			handleReservoir(nil, test.tokens)(w, req)
			if w.Code != http.StatusUnauthorized {
				t.Fatalf("status=%d, want 401; body=%s", w.Code, w.Body.String())
			}
		})
	}
	mgr := reservoirRealityManager(t)
	tokens := newAuthTokenStore("administrator")
	tokens.BindLookup(func(token string) (string, bool) { return "member", token == "member-session" })
	req := httptest.NewRequest(http.MethodGet, "/api/reservoir", nil)
	req.Header.Set("Authorization", "Bearer member-session")
	w := httptest.NewRecorder()
	handleReservoir(mgr, tokens)(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("existing valid session lost access: status=%d", w.Code)
	}
	tokens.BindLookup(nil)
	w = httptest.NewRecorder()
	handleReservoir(mgr, tokens)(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("revoked session retained access: status=%d", w.Code)
	}
}
