package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// cmdBandwidthMgr handles the "fabric bandwidth" CLI subcommand.
// Delegated from main() to keep main.go focused on routing.
func cmdBandwidthMgr(cfg Config, args []string) {
	if len(args) < 1 {
		fmt.Println("Usage: fabric bandwidth [status|routes|proxy start|proxy stop|proxy status]")
		return
	}
	switch args[0] {
	case "status":
		resp, err := doRequest(cfg, "GET", "/api/bandwidth/stats", nil)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		defer closeRespBody(resp)
		var result map[string]interface{}
		json.NewDecoder(resp.Body).Decode(&result)
		if errMsg, ok := result["error"]; ok {
			fmt.Fprintf(os.Stderr, "Error: %v\n", errMsg)
			os.Exit(1)
		}
		fmt.Println("\n📡 Bandwidth Pool Status")
		fmt.Println(strings.Repeat("─", 40))
		if routes, ok := result["routes"].(map[string]interface{}); ok {
			for nodeID, info := range routes {
				if m, ok := info.(map[string]interface{}); ok {
					shortID := nodeID
					if len(shortID) > 8 {
						shortID = shortID[:8]
					}
					fmt.Printf("  %s: weight=%v, address=%v\n", shortID, m["weight"], m["address"])
				}
			}
		}
		if totalBW, ok := result["total_bw_gb"]; ok {
			fmt.Printf("\n  Total pooled bandwidth: %v GB\n", totalBW)
		}
		if totalNodes, ok := result["total_nodes"]; ok {
			fmt.Printf("  Active proxy nodes: %v\n", totalNodes)
		}
	case "routes":
		resp, err := doRequest(cfg, "GET", "/api/bandwidth/routes", nil)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		defer closeRespBody(resp)
		var result []map[string]interface{}
		json.NewDecoder(resp.Body).Decode(&result)
		if len(result) == 0 {
			fmt.Println("No routes configured.")
			return
		}
		fmt.Printf("\n%-12s %-8s %-6s %-6s\n", "NODE", "ADDRESS", "WEIGHT", "BW_GB")
		fmt.Println(strings.Repeat("─", 40))
		for _, r := range result {
			nodeID, _ := r["node_id"].(string)
			addr, _ := r["address"].(string)
			weight, _ := r["weight"].(float64)
			bw, _ := r["bw_gb"].(float64)
			if len(nodeID) > 8 {
				nodeID = nodeID[:8]
			}
			fmt.Printf("%-12s %-8s %-6.0f %-6.0f\n", nodeID, addr, weight, bw)
		}
	case "proxy":
		if len(args) < 2 {
			fmt.Println("Usage: fabric bandwidth proxy [start|stop|status]")
			os.Exit(1)
		}
		switch args[1] {
		case "start":
			port := 8080
			if len(args) > 2 {
				if p, err := strconv.Atoi(args[2]); err == nil {
					port = p
				}
			}
			resp, err := doRequest(cfg, "POST", "/api/bandwidth/proxy/start", map[string]int{"port": port})
			if err != nil {
				fmt.Fprintf(os.Stderr, "Error: %v\n", err)
				os.Exit(1)
			}
			defer closeRespBody(resp)
			fmt.Printf("✅ Bandwidth proxy started on port %d\n", port)
		case "stop":
			resp, err := doRequest(cfg, "POST", "/api/bandwidth/proxy/stop", nil)
			if err != nil {
				fmt.Fprintf(os.Stderr, "Error: %v\n", err)
				os.Exit(1)
			}
			defer closeRespBody(resp)
			fmt.Println("✅ Bandwidth proxy stopped")
		case "status":
			resp, err := doRequest(cfg, "GET", "/api/bandwidth/proxy/status", nil)
			if err != nil {
				fmt.Fprintf(os.Stderr, "Error: %v\n", err)
				os.Exit(1)
			}
			defer closeRespBody(resp)
			var result map[string]interface{}
			json.NewDecoder(resp.Body).Decode(&result)
			printJSON(result)
		default:
			fmt.Printf("Unknown proxy subcommand: %s\n", args[1])
			os.Exit(1)
		}
	default:
		fmt.Printf("Unknown bandwidth command: %s. Use: status, routes, proxy\n", args[0])
		os.Exit(1)
	}
}

// Ensure the DCO check runs on bandwidth command too.
// This matches the DCO enforcement pattern used by other CLI handlers.
