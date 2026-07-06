// Fabric CLI — Universal Compute OS
//
// Usage:
//   fabric run <cmd> --budget X --deadline Y     # Run a command with intent
//   fabric run <blueprint>                        # Run a blueprint
//   fabric blueprint create ./bp.yaml             # Register a blueprint
//   fabric blueprint list                         # List blueprints
//   fabric blueprint get <id>                     # Show blueprint details
//   fabric intent list                            # List intents
//   fabric intent get <id>                        # Show intent status
//   fabric trace list                             # List execution traces
//   fabric trace get <id>                         # Show full trace
//   fabric trace ui                               # Open Trace UI URL
//   fabric ls                                     # List connected Cells
//   fabric help                                   # Show help
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

const Version = "3.0.0"
var BuildTime = "unknown" // set by release script -ldflags

type Config struct {
	CoreAddr string `json:"core_addr"`
	Token    string `json:"token"`
	UseTLS   bool   `json:"use_tls"`
}

func (c *Config) BaseURL() string {
	scheme := "http"
	if c.UseTLS {
		scheme = "https"
	}
	return fmt.Sprintf("%s://%s", scheme, c.CoreAddr)
}

func loadConfig() Config {
	return Config{
		CoreAddr: getEnv("FABRIC_CORE", getEnv("OMEGAVPS_NEXUS", "localhost:9092")),
		Token:    getEnv("FABRIC_TOKEN", getEnv("OMEGAVPS_TOKEN", "")),
		UseTLS:   getEnv("FABRIC_TLS", getEnv("OMEGAVPS_TLS", "false")) == "true",
	}
}

func getEnv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func httpClient() *http.Client {
	return &http.Client{Timeout: 30 * time.Second}
}

func apiURL(cfg Config, path string) string {
	return cfg.BaseURL() + path
}

func doRequest(cfg Config, method, path string, body interface{}) (*http.Response, error) {
	client := httpClient()
	var reqBody io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reqBody = bytes.NewReader(b)
	}

	req, err := http.NewRequest(method, apiURL(cfg, path), reqBody)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if cfg.Token != "" {
		req.Header.Set("Authorization", "Bearer "+cfg.Token)
	}
	return client.Do(req)
}

func main() {
	if len(os.Args) < 2 {
		printHelp()
		return
	}

	cfg := loadConfig()

	switch os.Args[1] {
	case "run":
		cmdRun(cfg, os.Args[2:])
	case "blueprint", "bp":
		cmdBlueprint(cfg, os.Args[2:])
	case "intent":
		cmdIntent(cfg, os.Args[2:])
	case "trace":
		cmdTrace(cfg, os.Args[2:])
	case "ls", "list":
		cmdList(cfg)
	case "help", "--help", "-h":
		printHelp()
	case "--version", "-v":
		fmt.Println("Fabric CLI v" + Version + " (built " + BuildTime + ")")
	default:
		fmt.Printf("Unknown command: %s\n\n", os.Args[1])
		printHelp()
		os.Exit(1)
	}
}

func printHelp() {
	fmt.Print(`Fabric CLI v` + Version + ` (` + BuildTime + `) — Universal Compute OS

  Declare outcomes, not infrastructure.

USAGE:
  fabric run <command> [--budget N] [--deadline TIME] [--gpu]
    Execute a command with intent-based scheduling

  fabric run <blueprint-id>
    Execute a pre-registered blueprint

  fabric blueprint create <file.yaml>
    Register a new blueprint from YAML file

  fabric blueprint list
    List all blueprints

  fabric blueprint get <id>
    Show blueprint details in YAML

  fabric blueprint delete <id>
    Remove a blueprint

  fabric intent list
    List all intents

  fabric intent get <id>
    Show intent status and details

  fabric trace list
    List execution traces

  fabric trace get <id>
    Show full execution trace

  fabric trace ui
    Print the Trace UI URL

  fabric ls
    List connected Cells

ENV VARS:
  FABRIC_CORE      Core address (default: localhost:9092)
  FABRIC_TOKEN     Auth token
  FABRIC_TLS       Set to "true" for HTTPS

EXAMPLES:
  fabric run "python train.py" --budget 8 --deadline "8 AM"
  fabric run bp-101
  fabric blueprint create ./llama-finetune.yaml
  fabric intent list
  fabric trace get intent-42
`)
}

// ── RUN ──

func cmdRun(cfg Config, args []string) {
	if len(args) < 1 {
		fmt.Println("Usage: fabric run <command> [--budget N] [--deadline TIME] [--gpu]")
		fmt.Println("       fabric run <blueprint-id>")
		os.Exit(1)
	}

	// Check if it's a blueprint ID
	if strings.HasPrefix(args[0], "bp-") {
		// Run a blueprint
		resp, err := doRequest(cfg, "POST", "/api/blueprints/"+args[0]+"/execute", nil)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		defer resp.Body.Close()
		var result map[string]interface{}
		json.NewDecoder(resp.Body).Decode(&result)
		printJSON(result)
		return
	}

	// Parse flags
	budget := 0.0
	deadline := ""
	gpu := false
	goal := "run"

	cmdArgs := args
	for i := 0; i < len(cmdArgs); i++ {
		switch cmdArgs[i] {
		case "--budget":
			if i+1 < len(cmdArgs) {
				fmt.Sscanf(cmdArgs[i+1], "%f", &budget)
				i++
			}
		case "--deadline":
			if i+1 < len(cmdArgs) {
				deadline = cmdArgs[i+1]
				i++
			}
		case "--gpu":
			gpu = true
		case "--serve", "--deploy":
			goal = "serve"
		case "--train":
			goal = "train"
		}
	}

	command := strings.Join(cmdArgs, " ")
	// Remove flags from command
	for _, flag := range []string{"--budget", "--deadline", "--gpu", "--serve", "--deploy", "--train"} {
		command = strings.ReplaceAll(command, flag, "")
	}
	// Remove numeric values after budget
	command = strings.TrimSpace(command)

	// Create intent
	intent := map[string]interface{}{
		"label":   command,
		"goal":    goal,
		"payload": command,
		"budget":  map[string]interface{}{"max_cost_usd": budget},
	}
	if deadline != "" {
		t, err := time.Parse("15:04", deadline)
		if err == nil {
			// If only time given, set it for today
			now := time.Now()
			deadlineTime := time.Date(now.Year(), now.Month(), now.Day(), t.Hour(), t.Minute(), 0, 0, now.Location())
			if deadlineTime.Before(now) {
				deadlineTime = deadlineTime.Add(24 * time.Hour)
			}
			deadline = deadlineTime.Format(time.RFC3339)
		} else if _, err := time.Parse(time.RFC3339, deadline); err != nil {
			// Try "8 AM" format
			t, err := time.Parse("3 PM", deadline)
			if err == nil {
				now := time.Now()
				deadlineTime := time.Date(now.Year(), now.Month(), now.Day(), t.Hour(), t.Minute(), 0, 0, now.Location())
				if deadlineTime.Before(now) {
					deadlineTime = deadlineTime.Add(24 * time.Hour)
				}
				deadline = deadlineTime.Format(time.RFC3339)
			}
		}
		intent["deadline"] = deadline
	}
	if gpu {
		intent["gpu"] = "preferred"
	}

	resp, err := doRequest(cfg, "POST", "/api/intents", map[string]interface{}{
		"intents": []interface{}{intent},
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	defer resp.Body.Close()

	var result map[string]interface{}
	json.NewDecoder(resp.Body).Decode(&result)
	printJSON(result)
}

// ── BLUEPRINT ──

func cmdBlueprint(cfg Config, args []string) {
	if len(args) < 1 {
		fmt.Println("Usage: fabric blueprint [create|list|get|delete]")
		os.Exit(1)
	}

	switch args[0] {
	case "create":
		if len(args) < 2 {
			fmt.Println("Usage: fabric blueprint create <file.yaml>")
			os.Exit(1)
		}
		data, err := os.ReadFile(args[1])
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error reading file: %v\n", err)
			os.Exit(1)
		}

		resp, err := doRequest(cfg, "POST", "/api/blueprints", map[string]interface{}{
			"yaml": string(data),
		})
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		defer resp.Body.Close()
		var result map[string]interface{}
		json.NewDecoder(resp.Body).Decode(&result)
		if errMsg, ok := result["error"]; ok {
			fmt.Fprintf(os.Stderr, "Error: %v\n", errMsg)
			os.Exit(1)
		}
		fmt.Printf("✅ Blueprint created: %s (%s)\n", result["id"], result["name"])

	case "list":
		resp, err := doRequest(cfg, "GET", "/api/blueprints", nil)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		defer resp.Body.Close()
		var blueprints []map[string]interface{}
		json.NewDecoder(resp.Body).Decode(&blueprints)
		if len(blueprints) == 0 {
			fmt.Println("No blueprints found.")
			return
		}
		fmt.Printf("%-6s %-24s %-12s %-10s %s\n", "ID", "NAME", "STATUS", "EXECUTIONS", "ENTRY")
		fmt.Println(strings.Repeat("─", 70))
		for _, bp := range blueprints {
			id, _ := bp["id"].(string)
			name, _ := bp["name"].(string)
			status, _ := bp["status"].(string)
			execs := 0
			if e, ok := bp["executions"].(float64); ok {
				execs = int(e)
			}
			entry, _ := bp["entry"].(string)
			fmt.Printf("%-6s %-24s %-12s %-10d %s\n", id, name, status, execs, entry)
		}

	case "get":
		if len(args) < 2 {
			fmt.Println("Usage: fabric blueprint get <id>")
			os.Exit(1)
		}
		resp, err := doRequest(cfg, "GET", "/api/blueprints/"+args[1], nil)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		defer resp.Body.Close()
		var result map[string]interface{}
		json.NewDecoder(resp.Body).Decode(&result)
		if errMsg, ok := result["error"]; ok {
			fmt.Fprintf(os.Stderr, "Error: %v\n", errMsg)
			os.Exit(1)
		}
		printJSON(result)

	case "delete":
		if len(args) < 2 {
			fmt.Println("Usage: fabric blueprint delete <id>")
			os.Exit(1)
		}
		resp, err := doRequest(cfg, "DELETE", "/api/blueprints/"+args[1], nil)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		defer resp.Body.Close()
		fmt.Printf("✅ Blueprint %s deleted\n", args[1])

	default:
		fmt.Printf("Unknown blueprint command: %s\n", args[0])
		os.Exit(1)
	}
}

// ── INTENT ──

func cmdIntent(cfg Config, args []string) {
	if len(args) < 1 {
		fmt.Println("Usage: fabric intent [list|get]")
		os.Exit(1)
	}

	switch args[0] {
	case "list":
		resp, err := doRequest(cfg, "GET", "/api/intents", nil)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		defer resp.Body.Close()
		var result map[string]interface{}
		json.NewDecoder(resp.Body).Decode(&result)
		intents, ok := result["intents"].([]interface{})
		if !ok {
			fmt.Println("No intents found.")
			return
		}
		if len(intents) == 0 {
			fmt.Println("No intents found.")
			return
		}
		fmt.Printf("%-14s %-20s %-12s %-10s %s\n", "ID", "LABEL", "STATUS", "COST", "CREATED")
		fmt.Println(strings.Repeat("─", 80))
		for _, raw := range intents {
			it, _ := raw.(map[string]interface{})
			id, _ := it["id"].(string)
			label, _ := it["label"].(string)
			status, _ := it["status"].(string)
			cost := 0.0
			if b, ok := it["budget"].(map[string]interface{}); ok {
				if m, ok := b["max_cost_usd"].(float64); ok {
					cost = m
				}
			}
			created, _ := it["created_at"].(string)
			if len(label) > 18 {
				label = label[:18] + ".."
			}
			fmt.Printf("%-14s %-20s %-12s $%-9.2f %s\n", id, label, status, cost, created)
		}

	case "get":
		if len(args) < 2 {
			fmt.Println("Usage: fabric intent get <id>")
			os.Exit(1)
		}
		resp, err := doRequest(cfg, "GET", "/api/intents/"+args[1], nil)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		defer resp.Body.Close()
		var result map[string]interface{}
		json.NewDecoder(resp.Body).Decode(&result)
		printJSON(result)

	default:
		fmt.Printf("Unknown intent command: %s\n", args[0])
		os.Exit(1)
	}
}

// ── TRACE ──

func cmdTrace(cfg Config, args []string) {
	if len(args) < 1 {
		fmt.Println("Usage: fabric trace [list|get|ui]")
		os.Exit(1)
	}

	switch args[0] {
	case "list":
		resp, err := doRequest(cfg, "GET", "/api/trace", nil)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		defer resp.Body.Close()
		var traces []map[string]interface{}
		json.NewDecoder(resp.Body).Decode(&traces)
		if len(traces) == 0 {
			fmt.Println("No traces found.")
			return
		}
		fmt.Printf("%-14s %-20s %-12s %-10s %-8s %s\n", "INTENT", "LABEL", "STATUS", "COST", "DECISIONS", "TIME")
		fmt.Println(strings.Repeat("─", 80))
		for _, t := range traces {
			id, _ := t["intent_id"].(string)
			label, _ := t["label"].(string)
			status, _ := t["status"].(string)
			cost, _ := t["total_cost_usd"].(float64)
			decisions := 0
			if d, ok := t["decisions"].([]interface{}); ok {
				decisions = len(d)
			}
			timeMs := int64(0)
			if tm, ok := t["total_time_ms"].(float64); ok {
				timeMs = int64(tm)
			}
			if len(label) > 18 {
				label = label[:18] + ".."
			}
			fmt.Printf("%-14s %-20s %-12s $%-8.4f %-8d %s\n", id, label, status, cost, decisions, fmtDuration(timeMs))
		}

	case "get":
		if len(args) < 2 {
			fmt.Println("Usage: fabric trace get <intent-id>")
			os.Exit(1)
		}
		resp, err := doRequest(cfg, "GET", "/api/trace?id="+args[1], nil)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		defer resp.Body.Close()
		var result map[string]interface{}
		json.NewDecoder(resp.Body).Decode(&result)
		if errMsg, ok := result["error"]; ok {
			fmt.Fprintf(os.Stderr, "Error: %v\n", errMsg)
			os.Exit(1)
		}
		printJSON(result)

	case "ui":
		fmt.Printf("Trace UI available at: http://%s/trace/\n", cfg.CoreAddr)

	default:
		fmt.Printf("Unknown trace command: %s\n", args[0])
		os.Exit(1)
	}
}

// ── LIST ──

func cmdList(cfg Config) {
	resp, err := doRequest(cfg, "GET", "/api/nodes", nil)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	defer resp.Body.Close()

	var nodes []map[string]interface{}
	json.NewDecoder(resp.Body).Decode(&nodes)

	if len(nodes) == 0 {
		fmt.Println("No Cells connected.")
		return
	}

	fmt.Printf("%-20s %-16s %-12s %-10s %s\n", "CELL ID", "ADDRESS", "STATUS", "CPU", "RAM")
	fmt.Println(strings.Repeat("─", 75))
	for _, n := range nodes {
		id, _ := n["id"].(string)
		addr, _ := n["addr"].(string)
		if addr == "" {
			addr, _ = n["address"].(string)
		}
		status, _ := n["status"].(string)
		cpu := "—"
		ram := "—"
		if r, ok := n["resources"].(map[string]interface{}); ok {
			if c, ok := r["cpu"].(float64); ok {
				cpu = fmt.Sprintf("%.0f", c)
			}
			if rm, ok := r["ram_gb"].(float64); ok {
				ram = fmt.Sprintf("%.0fGB", rm)
			}
		}
		if len(id) > 18 {
			id = id[:18] + ".."
		}
		fmt.Printf("%-20s %-16s %-12s %-10s %s\n", id, addr, status, cpu, ram)
	}
}

// ── Helpers ──

func printJSON(v interface{}) {
	b, _ := json.MarshalIndent(v, "", "  ")
	fmt.Println(string(b))
}

func fmtDuration(ms int64) string {
	if ms < 1000 {
		return fmt.Sprintf("%dms", ms)
	}
	if ms < 60000 {
		return fmt.Sprintf("%.1fs", float64(ms)/1000)
	}
	return fmt.Sprintf("%.1fm", float64(ms)/60000)
}
