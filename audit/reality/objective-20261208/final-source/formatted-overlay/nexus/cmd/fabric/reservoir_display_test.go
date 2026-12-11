package main

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

// Synthetic wire responses exercise presentation only. They are not evidence
// of production connections, reservations, measurements or independent resources.
const reservoirDisplayRealityResponse = `{
  "reservoir":null,"reservoir_state":"unknown",
  "reservoir_reason":"authenticated_fresh_eligible_reservation_snapshot_unavailable",
  "reservoir_scope":"available_authenticated_fresh_eligible_reservations",
  "configured_reservoir":null,"configured_reservoir_state":"unknown",
  "configured_reservoir_reason":"configuration_provenance_unavailable_in_fleet_snapshot",
  "configured_reservoir_scope":"configured_inventory_with_source_provenance",
  "independent_resource_proof":null,"independent_resource_proof_state":"unknown",
  "independent_resource_proof_reason":"independent_resource_attestation_unavailable",
  "independent_resource_proof_scope":"independent_resource_attestation",
  "reported_reservoir":{"total_cpu_cores":10,"total_ram_gb":0,"total_disk_gb":20,
    "total_gpus":null,"total_bw_gb":null,"unknown_reasons":{"total_gpus":"incomplete_reports"}},
  "reported_reservoir_state":"reported_unverified",
  "reported_reservoir_reason":"node_reports_are_not_reservations_or_independent_resource_proof",
  "reported_reservoir_scope":"local_inventory_including_inactive",
  "inventory":{"total_nodes":1,"reported_alive_nodes":1,"reported_crashed_nodes":0},
  "inventory_scope":"local_fleet_snapshot_including_inactive",
  "metrics_scope":"fresh_reported_host_samples_excluding_confirmed_disconnects",
  "offering_scope":"node_reports_not_available_resources",
  "nodes":[{"id":"cell-wire","group":"prod","status":"ALIVE","offering_type":"full",
    "heartbeat_state":"fresh","connection_state":"unknown",
    "cpu_usage":0,"ram_total":0,"disk_total":0,"gpus":0}]
}`

func reservoirDisplayRealityPayload(t *testing.T) map[string]interface{} {
	t.Helper()
	var result map[string]interface{}
	if err := json.Unmarshal([]byte(reservoirDisplayRealityResponse), &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func reservoirDisplayRealityRow(t *testing.T, output string) []string {
	t.Helper()
	for _, line := range strings.Split(output, "\n") {
		if strings.HasPrefix(line, "cell-wire ") {
			fields := strings.Fields(line)
			if len(fields) != 8 {
				t.Fatalf("unexpected node row: %q", line)
			}
			return fields[4:]
		}
	}
	t.Fatalf("node row missing:\n%s", output)
	return nil
}

func TestReservoirDisplayRealityEnvelope(t *testing.T) {
	result := reservoirDisplayRealityPayload(t)
	before, _ := json.Marshal(result)
	output := formatReservoirDisplay(result)
	for _, want := range []string{
		"Available capacity: unknown", "Configured capacity: unknown", "Independent resource proof: unknown",
		"authenticated_fresh_eligible_reservation_snapshot_unavailable",
		"Scope: available_authenticated_fresh_eligible_reservations",
		"configuration_provenance_unavailable_in_fleet_snapshot",
		"independent_resource_attestation_unavailable", "Reported Inventory: reported_unverified",
		"Scope: local_inventory_including_inactive", "including inactive reports", "CPU Cores:   10.0",
		"RAM:         0.0 GB", "GPUs:        unknown", "Reason: incomplete_reports",
		"Reported Alive Cells:   1", "Reported Crashed Cells: 0",
	} {
		if !strings.Contains(output, want) {
			t.Errorf("missing %q:\n%s", want, output)
		}
	}
	if strings.Contains(output, "Aggregate Capacity") || strings.Contains(output, "Available capacity: 0") {
		t.Fatalf("unverified inventory became available capacity:\n%s", output)
	}
	after, _ := json.Marshal(result)
	if string(before) != string(after) {
		t.Fatal("formatting changed the response")
	}
}

func TestReservoirDisplayRealityNullableNodeMetrics(t *testing.T) {
	for _, tc := range []struct {
		name  string
		value interface{}
	}{
		{"null", nil}, {"string", "0"}, {"boolean", false}, {"negative", -1.0},
		{"nan", math.NaN()}, {"infinity", math.Inf(1)}, {"object", map[string]interface{}{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := reservoirDisplayRealityPayload(t)
			node := result["nodes"].([]interface{})[0].(map[string]interface{})
			for _, key := range []string{"cpu_usage", "ram_total", "disk_total", "gpus"} {
				node[key] = tc.value
			}
			if got := reservoirDisplayRealityRow(t, formatReservoirDisplay(result)); !reflect.DeepEqual(got, []string{"unknown", "unknown", "unknown", "unknown"}) {
				t.Fatalf("invalid values became measurements: %v", got)
			}
		})
	}
	for _, tc := range []struct {
		name string
		edit func(map[string]interface{})
		want []string
	}{
		{"measured_zero", func(map[string]interface{}) {}, []string{"0%", "0GB", "0GiB", "0"}},
		{"missing", func(n map[string]interface{}) {
			for _, key := range []string{"cpu_usage", "ram_total", "disk_total", "gpus"} {
				delete(n, key)
			}
		}, []string{"unknown", "unknown", "unknown", "unknown"}},
		{"measured_positive", func(n map[string]interface{}) {
			n["cpu_usage"], n["ram_total"], n["disk_total"], n["gpus"] = 25.0, 8.0, float64(10*1024*1024*1024), 2.0
		}, []string{"25%", "8GB", "10GiB", "2"}},
		{"positive_fraction_is_not_zero", func(n map[string]interface{}) {
			n["cpu_usage"], n["ram_total"], n["disk_total"] = 0.125, 0.25, float64(512*1024*1024)
		}, []string{"0.125%", "0.25GB", "0.5GiB", "0"}},
		{"impossible_cpu_and_fractional_gpu", func(n map[string]interface{}) {
			n["cpu_usage"], n["gpus"] = 101.0, 0.5
		}, []string{"unknown", "0GB", "0GiB", "unknown"}},
		{"field_reason_overrides_number", func(n map[string]interface{}) {
			n["unknown_reasons"] = map[string]interface{}{"cpu_usage": "measurement_invalid_or_unavailable", "gpus": "invalid_report"}
		}, []string{"unknown", "0GB", "0GiB", "unknown"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := reservoirDisplayRealityPayload(t)
			tc.edit(result["nodes"].([]interface{})[0].(map[string]interface{}))
			if got := reservoirDisplayRealityRow(t, formatReservoirDisplay(result)); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("display row %v, want %v", got, tc.want)
			}
		})
	}
}

func TestReservoirDisplayRealityStaleDisconnected(t *testing.T) {
	for _, state := range []string{"missing", "unknown", "stale", "future", "disconnected"} {
		t.Run(state, func(t *testing.T) {
			result := reservoirDisplayRealityPayload(t)
			node := result["nodes"].([]interface{})[0].(map[string]interface{})
			if state == "disconnected" {
				node["connection_state"] = state
			} else {
				node["heartbeat_state"] = state
			}
			// Reported GPU inventory is distinct from current host measurements.
			node["gpus"] = 2.0
			if got := reservoirDisplayRealityRow(t, formatReservoirDisplay(result)); !reflect.DeepEqual(got, []string{"unknown", "unknown", "unknown", "2"}) {
				t.Fatalf("ineligible host sample became current measurements: %v", got)
			}
		})
	}
}

func TestReservoirDisplayRealityEmptyUnavailable(t *testing.T) {
	result := reservoirDisplayRealityPayload(t)
	result["nodes"] = []interface{}{}
	result["inventory"] = map[string]interface{}{"total_nodes": 0.0, "reported_alive_nodes": 0.0, "reported_crashed_nodes": 0.0}
	known := formatReservoirDisplay(result)
	if !strings.Contains(known, "Total Cells:   0") || !strings.Contains(known, "No cells reported in inventory.") {
		t.Fatalf("observed empty inventory lost its measured zero:\n%s", known)
	}
	result["inventory"] = nil
	unknown := formatReservoirDisplay(result)
	if !strings.Contains(unknown, "Total Cells:   unknown") || !strings.Contains(unknown, "Node inventory unavailable.") || strings.Contains(unknown, "Total Cells:   0") {
		t.Fatalf("missing inventory became an empty measurement:\n%s", unknown)
	}
	if output := formatReservoirDisplay(nil); !strings.Contains(output, "Available capacity: unknown") || strings.Contains(output, "No Cells connected") {
		t.Fatalf("missing response became connected-state evidence:\n%s", output)
	}
}

func TestReservoirDisplayRealityLegacyInventory(t *testing.T) {
	var result map[string]interface{}
	if err := json.Unmarshal([]byte(`{"reservoir":{"total_cpu_cores":16,"total_ram_gb":64,"total_disk_gb":2000,"total_gpus":0,"total_bw_gb":1000,"total_nodes":0,"alive_nodes":0,"crashed_nodes":0},"nodes":[]}`), &result); err != nil {
		t.Fatal(err)
	}
	output := formatReservoirDisplay(result)
	for _, want := range []string{"Reported Inventory: reported_unverified", "legacy_reported_inventory", "legacy_response_without_availability_provenance", "Available capacity: unknown", "CPU Cores:   16.0", "GPUs:        0", "authenticated connection state unknown"} {
		if !strings.Contains(output, want) {
			t.Errorf("legacy report lost provenance %q:\n%s", want, output)
		}
	}
}

func TestReservoirDisplayRealityCLIWiring(t *testing.T) {
	result := reservoirDisplayRealityPayload(t)
	node := result["nodes"].([]interface{})[0].(map[string]interface{})
	for _, key := range []string{"cpu_usage", "ram_total", "disk_total", "gpus"} {
		node[key] = nil
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/reservoir" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(result); err != nil {
			t.Error(err)
		}
	}))
	defer srv.Close()
	output := captureStdout(func() {
		cmdInspect(Config{CoreAddr: strings.TrimPrefix(srv.URL, "http://"), Token: "fixture-session"}, []string{"reservoir"})
	})
	if !strings.Contains(output, "Reported Inventory: reported_unverified") || !strings.Contains(output, "Scope: available_authenticated_fresh_eligible_reservations") {
		t.Fatalf("CLI did not render the new envelope:\n%s", output)
	}
	if got := reservoirDisplayRealityRow(t, output); !reflect.DeepEqual(got, []string{"unknown", "unknown", "unknown", "unknown"}) {
		t.Fatalf("CLI still turns nullable API measurements into zeros: %v", got)
	}
}
