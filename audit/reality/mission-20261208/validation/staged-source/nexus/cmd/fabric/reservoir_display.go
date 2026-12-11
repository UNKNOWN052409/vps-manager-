package main

import (
	"fmt"
	"math"
	"strings"
)

// Only numbers decoded from the API are accepted. Missing or malformed values
// must not acquire the meaning of a measured zero during display.
func reservoirDisplayNumber(value interface{}, kind string) string {
	n, ok := value.(float64)
	if !ok || math.IsNaN(n) || math.IsInf(n, 0) || n < 0 {
		return "unknown"
	}
	switch kind {
	case "cpu":
		if n > 100 {
			return "unknown"
		}
		return fmt.Sprintf("%g%%", n)
	case "ram":
		return fmt.Sprintf("%gGB", n)
	case "disk":
		if n != math.Trunc(n) {
			return "unknown"
		}
		return fmt.Sprintf("%gGiB", n/(1024*1024*1024))
	case "count", "cores":
		if n != math.Trunc(n) {
			return "unknown"
		}
		if kind == "cores" {
			return fmt.Sprintf("%.1f", n)
		}
		return fmt.Sprintf("%.0f", n)
	case "gb":
		if n > 0 && n < 0.05 {
			return fmt.Sprintf("%g GB", n)
		}
		return fmt.Sprintf("%.1f GB", n)
	case "whole_gb":
		if n != math.Trunc(n) {
			return fmt.Sprintf("%g GB", n)
		}
		return fmt.Sprintf("%.0f GB", n)
	}
	return "unknown"
}

func reservoirDisplayText(value interface{}) string {
	text, _ := value.(string)
	if strings.TrimSpace(text) == "" {
		return "unknown"
	}
	return text
}

func reservoirDisplayNodeMetric(node map[string]interface{}, key, kind string, hostMetric bool) string {
	if reasons, ok := node["unknown_reasons"].(map[string]interface{}); ok {
		if reason, ok := reasons[key].(string); ok && strings.TrimSpace(reason) != "" {
			return "unknown"
		}
	}
	if hostMetric {
		if state, present := node["heartbeat_state"]; present && state != "fresh" {
			return "unknown"
		}
		if node["connection_state"] == "disconnected" {
			return "unknown"
		}
	}
	return reservoirDisplayNumber(node[key], kind)
}

// formatReservoirDisplay is pure: it preserves the API's distinction between
// reports, measurements, authenticated availability and resource attestation.
// Legacy reservoir totals are displayed only as unverified inventory reports.
func formatReservoirDisplay(result map[string]interface{}) string {
	var out strings.Builder
	reported, _ := result["reported_reservoir"].(map[string]interface{})
	inventory, _ := result["inventory"].(map[string]interface{})
	_, currentEnvelope := result["reported_reservoir"]
	legacy := false
	if !currentEnvelope {
		if old, ok := result["reservoir"].(map[string]interface{}); ok {
			legacy, reported = true, old
			inventory = map[string]interface{}{
				"total_nodes": old["total_nodes"], "reported_alive_nodes": old["alive_nodes"],
				"reported_crashed_nodes": old["crashed_nodes"],
			}
		}
	}
	fmt.Fprintln(&out, "📡 Resource Reservoir")
	fmt.Fprintln(&out, strings.Repeat("─", 50))
	for _, section := range []struct{ label, key string }{
		{"Available capacity", "reservoir"},
		{"Configured capacity", "configured_reservoir"},
		{"Independent resource proof", "independent_resource_proof"},
		{"Reported Inventory", "reported_reservoir"},
	} {
		state := reservoirDisplayText(result[section.key+"_state"])
		reason := reservoirDisplayText(result[section.key+"_reason"])
		scope := reservoirDisplayText(result[section.key+"_scope"])
		if result[section.key] == nil {
			state = "unknown"
		}
		if legacy {
			state, reason, scope = "unknown", "legacy_response_without_availability_provenance", "unknown"
			if section.key == "reported_reservoir" {
				state, scope = "reported_unverified", "legacy_reported_inventory"
			}
		}
		fmt.Fprintf(&out, "%s: %s\n  Reason: %s\n  Scope: %s\n", section.label, state, reason, scope)
	}
	fmt.Fprintf(&out, "\nReported Alive Cells:   %s\nTotal Cells:   %s\nReported Crashed Cells: %s\n",
		reservoirDisplayNumber(inventory["reported_alive_nodes"], "count"),
		reservoirDisplayNumber(inventory["total_nodes"], "count"),
		reservoirDisplayNumber(inventory["reported_crashed_nodes"], "count"))
	fmt.Fprintf(&out, "Inventory scope: %s\n", reservoirDisplayText(result["inventory_scope"]))
	fmt.Fprintln(&out, "\n  Reported Inventory Totals (unverified; including inactive reports)")
	for _, field := range []struct{ label, key, kind string }{
		{"CPU Cores", "total_cpu_cores", "cores"}, {"RAM", "total_ram_gb", "gb"},
		{"Disk", "total_disk_gb", "whole_gb"}, {"GPUs", "total_gpus", "count"},
		{"Bandwidth", "total_bw_gb", "whole_gb"},
	} {
		value := reservoirDisplayNumber(reported[field.key], field.kind)
		reasons, _ := reported["unknown_reasons"].(map[string]interface{})
		if reason, ok := reasons[field.key].(string); ok && strings.TrimSpace(reason) != "" {
			value = "unknown"
		}
		fmt.Fprintf(&out, "    %-12s %s\n", field.label+":", value)
		if value == "unknown" {
			fmt.Fprintf(&out, "      Reason: %s\n", reservoirDisplayText(reasons[field.key]))
		}
	}
	if models, ok := reported["gpu_models"].([]interface{}); ok {
		var names []string
		for _, model := range models {
			if name, ok := model.(string); ok && name != "" {
				names = append(names, name)
			}
		}
		if len(names) > 0 {
			fmt.Fprintf(&out, "    GPU Models:  %s\n", strings.Join(names, ", "))
		}
	}
	nodes, nodesKnown := result["nodes"].([]interface{})
	if len(nodes) == 0 {
		switch {
		case legacy && nodesKnown:
			fmt.Fprintln(&out, "\nNo Cells connected (legacy inventory report; authenticated connection state unknown).")
		case inventory != nil && nodesKnown:
			fmt.Fprintln(&out, "\nNo cells reported in inventory.")
		default:
			fmt.Fprintln(&out, "\nNode inventory unavailable.")
		}
		return out.String()
	}
	fmt.Fprintf(&out, "\nMetrics scope: %s\nOffering scope: %s\n",
		reservoirDisplayText(result["metrics_scope"]), reservoirDisplayText(result["offering_scope"]))
	fmt.Fprintln(&out, "\n  Cell Details (reported status; GPU counts are reported offerings)")
	fmt.Fprintf(&out, "%-22s %-14s %-12s %-10s %-8s %-8s %-8s %s\n",
		"NODE ID", "GROUP", "STATUS", "OFFERING", "CPU", "RAM", "DISK", "GPU")
	for _, raw := range nodes {
		node, ok := raw.(map[string]interface{})
		if !ok {
			fmt.Fprintln(&out, "unknown node record")
			continue
		}
		fmt.Fprintf(&out, "%-22.20s %-14.12s %-12s %-10.8s %-8s %-8s %-8s %s\n",
			reservoirDisplayText(node["id"]), reservoirDisplayText(node["group"]),
			reservoirDisplayText(node["status"]), reservoirDisplayText(node["offering_type"]),
			reservoirDisplayNodeMetric(node, "cpu_usage", "cpu", true),
			reservoirDisplayNodeMetric(node, "ram_total", "ram", true),
			reservoirDisplayNodeMetric(node, "disk_total", "disk", true),
			reservoirDisplayNodeMetric(node, "gpus", "count", false))
	}
	return out.String()
}
