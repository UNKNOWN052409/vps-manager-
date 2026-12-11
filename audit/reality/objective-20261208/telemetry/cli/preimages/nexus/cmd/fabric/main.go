// Fabric CLI — Universal Compute OS
//
// Usage:
//
//	fabric run <cmd> --budget X --deadline Y     # Run a command with intent
//	fabric run <blueprint>                        # Run a blueprint
//	fabric blueprint create ./bp.yaml             # Register a blueprint
//	fabric blueprint list                         # List blueprints
//	fabric blueprint get <id>                     # Show blueprint details
//	fabric intent list                            # List intents
//	fabric intent get <id>                        # Show intent status
//	fabric trace list                             # List execution traces
//	fabric trace get <id>                         # Show full trace
//	fabric trace ui                               # Open Trace UI URL
//	fabric ls                                     # List connected Cells
//	fabric help                                   # Show help
package main

import (
	"bufio"
	"bytes"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	neturl "net/url"
	"os"
	"os/exec"
	"os/signal"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/omega-vps/nexus/internal/bandwidth_merger/bond"
	"github.com/omega-vps/protocol"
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
	timeout := 120 * time.Second
	if raw := os.Getenv("FABRIC_HTTP_TIMEOUT"); raw != "" {
		if parsed, err := time.ParseDuration(raw); err == nil && parsed > 0 {
			timeout = parsed
		}
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: &http.Transport{TLSClientConfig: protocol.TLSConfig("")},
	}
}

func apiURL(cfg Config, path string) string {
	return cfg.BaseURL() + path
}

// closeRespBody closes resp.Body and logs any error.
func closeRespBody(resp *http.Response) {
	if resp != nil && resp.Body != nil {
		if err := resp.Body.Close(); err != nil {
			slog.Warn("response body close error", "err", err)
		}
	}
}

func doRequest(cfg Config, method, path string, body interface{}) (*http.Response, error) {
	return doRequestWithRetry(cfg, method, path, body, 0)
}

func doRequestWithRetry(cfg Config, method, path string, body interface{}, depth int) (*http.Response, error) {
	// Negative retry depth must not expand the one-retry budget.
	if depth < 0 {
		depth = 0
	}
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
	// Only read methods have a replay-safe contract here. Even PUT/DELETE
	// callers have no endpoint-level guarantee of duplicate-safe side effects.
	retrySafe := req.Method == http.MethodGet || req.Method == http.MethodHead
	resp, err := client.Do(req)
	if err != nil {
		if !retrySafe {
			return nil, fmt.Errorf("%w (not retried; remote completion uncertain)", err)
		}
		return nil, err
	}

	switch {
	case resp.StatusCode >= 400 && resp.StatusCode < 500 && resp.StatusCode != 429:
		// Client error (non-rate-limit) — read body, close, return error.
		bodyBytes, _ := io.ReadAll(resp.Body)
		closeRespBody(resp)
		snippet := redactSensitive(string(bodyBytes))
		if len(snippet) > 512 {
			snippet = snippet[:512]
		}
		return nil, fmt.Errorf("API error %d: %s", resp.StatusCode, snippet)

	case resp.StatusCode == 429:
		// Rate-limited — only replay safe reads, at most once.
		bodyBytes, _ := io.ReadAll(resp.Body)
		closeRespBody(resp)
		retryAfter := parseRetryAfter(resp.Header.Get("Retry-After"))
		if retrySafe && depth < 1 {
			slog.Warn("rate limited, retrying", "path", path, "retry_after", retryAfter)
			time.Sleep(retryAfter)
			return doRequestWithRetry(cfg, method, path, body, depth+1)
		}
		snippet := redactSensitive(string(bodyBytes))
		if len(snippet) > 512 {
			snippet = snippet[:512]
		}
		if !retrySafe {
			return nil, fmt.Errorf("API error 429 (not retried; remote completion uncertain): %s", snippet)
		}
		return nil, fmt.Errorf("API error 429 (retry exhausted): %s", snippet)

	case resp.StatusCode >= 500:
		// A server error does not prove that a remote side effect failed.
		bodyBytes, _ := io.ReadAll(resp.Body)
		closeRespBody(resp)
		if retrySafe && depth < 1 {
			slog.Warn("server error, retrying", "path", path, "status", resp.StatusCode)
			retryAfter := time.Second
			if value := resp.Header.Get("Retry-After"); value != "" {
				retryAfter = parseRetryAfter(value)
			}
			time.Sleep(retryAfter)
			return doRequestWithRetry(cfg, method, path, body, depth+1)
		}
		snippet := redactSensitive(string(bodyBytes))
		if len(snippet) > 512 {
			snippet = snippet[:512]
		}
		if !retrySafe {
			return nil, fmt.Errorf("API error %d (not retried; remote completion uncertain): %s", resp.StatusCode, snippet)
		}
		return nil, fmt.Errorf("API error %d: %s", resp.StatusCode, snippet)

	default:
		return resp, nil
	}
}

// redactSensitive removes potential credential patterns from error snippets.
func redactSensitive(s string) string {
	// Replace Bearer tokens
	re := regexp.MustCompile(`Bearer\s+[A-Za-z0-9._~+/=-]{10,}`)
	s = re.ReplaceAllString(s, "Bearer ***")
	// Replace Authorization header values
	re2 := regexp.MustCompile(`(?i)(authorization|api_key|apikey|token|password|secret)\s*[:=]\s*\S{6,}`)
	s = re2.ReplaceAllString(s, "${1}: ***")
	return s
}

// parseRetryAfter parses Retry-After header (seconds or HTTP-date).
func parseRetryAfter(val string) time.Duration {
	const fallback = 500 * time.Millisecond
	const maximum = 30 * time.Second
	val = strings.TrimSpace(val)
	if val == "" {
		return fallback
	}
	// Delta-seconds must contain only digits. Reject signs and overflow before
	// converting to a duration, then clamp to avoid excessive or negative waits.
	digits := true
	for _, c := range val {
		if c < '0' || c > '9' {
			digits = false
			break
		}
	}
	if digits {
		secs, err := strconv.ParseUint(val, 10, 64)
		if err != nil {
			return fallback
		}
		if secs > 30 {
			return maximum
		}
		return time.Duration(secs) * time.Second
	}
	if when, err := http.ParseTime(val); err == nil {
		delay := time.Until(when)
		if delay < 0 {
			return 0
		}
		if delay > maximum {
			return maximum
		}
		return delay
	}
	return fallback
}

func main() {
	if len(os.Args) < 2 {
		printHelp()
		return
	}

	cfg := loadConfig()

	switch os.Args[1] {
	case "run", "x":
		cmdRun(cfg, os.Args[2:])
	case "blueprint", "bp":
		cmdBlueprint(cfg, os.Args[2:])
	case "intent":
		cmdIntent(cfg, os.Args[2:])
	case "trace":
		cmdTrace(cfg, os.Args[2:])
	case "inspect":
		cmdInspect(cfg, os.Args[2:])
	case "open", "notebook":
		cmdOpen(cfg, os.Args[2:])
	case "publish", "expose":
		cmdPublish(cfg, os.Args[2:])
	case "backup":
		cmdBackup(cfg, os.Args[2:])
	case "stage":
		cmdStage(cfg, os.Args[2:])
	case "turbo", "download":
		cmdTurbo(cfg, os.Args[2:])
	case "connect", "link":
		if len(os.Args) > 2 && !strings.HasPrefix(os.Args[2], "--") {
			// Positional args: fabric connect <url> <token> [route] [iface] [auto]
			cmdBondConnect(cfg, os.Args[2:])
		} else {
			// Flag mode: fabric connect --mode auto --cell ...
			cmdConnect(cfg, os.Args[2:])
		}
	case "laptop", "max":
		cmdLaptop(cfg, os.Args[2:])
	case "bandwidth":
		if len(os.Args) > 2 && (os.Args[2] == "status" || os.Args[2] == "routes" || os.Args[2] == "proxy") {
			cmdBandwidthMgr(cfg, os.Args[2:])
		} else {
			cmdLaptop(cfg, os.Args[2:])
		}
	case "share":
		cmdShare(cfg, os.Args[2:])
	case "edge":
		cmdEdge(cfg, os.Args[2:])
	case "proxy":
		cmdProxy(cfg, os.Args[2:])
	case "status", "features":
		cmdStatus(cfg, os.Args[2:])
	case "doctor":
		cmdDoctor(cfg, os.Args[2:])
	case "kernel":
		cmdKernel(cfg, os.Args[2:])
	case "intelligence", "infer", "inference":
		cmdIntelligence(cfg, os.Args[2:])
	case "autonomy", "auto":
		cmdAutonomy(cfg, os.Args[2:])
	case "policy", "arbiter", "arbitrate":
		cmdPolicy(cfg, os.Args[2:])
	case "context", "ctx":
		cmdContext(cfg, os.Args[2:])
	case "optimize", "optimiser", "optimizer", "opt":
		cmdOptimize(cfg, os.Args[2:])
	case "vpn", "tunnel":
		cmdVPN(cfg, os.Args[2:])
	case "cognition", "exec", "compile":
		cmdCognition(cfg, os.Args[2:])
	case "transport", "paths", "route":
		cmdTransport(cfg, os.Args[2:])
	case "semantic", "memory", "smem":
		cmdSemantic(cfg, os.Args[2:])
	case "distribute", "dobj", "ring":
		cmdDistribute(cfg, os.Args[2:])
	case "fabric", "ucf", "compute":
		cmdComputeFabric(cfg, os.Args[2:])
	case "fleet":
		cmdFleet(cfg, os.Args[2:])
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

  fabric inspect [reservoir|capability|genome|health]
    Inspect runtime state: knowledge reservoir, living capability graph,
    execution genome registry, or system health

  fabric open notebook <name> [--provider p]
    Open an interactive notebook session on a capable Cell

  fabric publish api <name> [--port N] [--target <workload-id>]
    Expose a workload as an API endpoint

  fabric fleet upgrade [--node <id>] [--url <url>]
    Upgrade all cells to latest binary (no SSH required)

  fabric fleet tunnel
    Show bandwidth aggregation pool / proxy info per cell

  fabric fleet status
    Comprehensive fleet health: alive/crashed/recovering + tunnel info

  fabric fleet deploy-watchdog [--url <url>]
    Deploy crash-recovery watchdog on all cells

  fabric backup data [--all]
    Trigger a data backup across all Cells

  fabric stage <source> <target> --cell <cell-id>
    Stage a file to a Cell before execution

  fabric turbo <url> [-o file] [--parallel N] [--chunks N] [--retries N]
    Download a URL through Fabric Turbo v2 multi-Cell ranged downloader

  fabric status
    Show what Fabric features are currently visible/ready, blockers, and exact commands

  fabric doctor
    Diagnose Fabric health and print recovery recommendations

  fabric kernel
    Show Cognitive Fabric Kernel pillar/component readiness

  fabric intelligence
    Show local/offline inference backends. Cloud AI is not required.

  fabric autonomy
    Show self-management decisions from the observe→predict→prevent→repair loop.

  fabric policy
    Show deterministic safety-first policy arbitration settings

  fabric optimize
    Show active CMA-ES passive optimizer state and best parameters.
    Use --json for machine-readable output.

  fabric connect [--mode auto|proxy|wireguard] [--cell id] [--endpoint public-ip] [--start]
    Safe one-shot connection planner. Writes apply/rollback files; never changes
    laptop routes/DNS by default.

  fabric laptop --max-bandwidth --phone --share
    One-command laptop mode: upgrade fleet, start bandwidth proxy, print phone/PAC config.

  fabric share bandwidth --name friend --ttl 24h
    Create a limited bandwidth-share npm one-liner for a phone/friend device.

  fabric share download <url> --name game.zip --ttl 24h
    Create a signed public Turbo download URL for one file you are allowed to distribute.

  fabric edge deploy --port 8088 --public-base http://EDGE-IP:8088
    Start public edge cache mode on connected Cells. Users download from edge directly.

  fabric proxy --listen 127.0.0.1:1080
    Start a local authenticated forward proxy to the public Fabric Core.

  fabric vpn status
    Show honest direct VPN/TUN readiness and blockers

  fabric vpn wireguard --cell <cell-id> --endpoint <public-ip-or-dns> --start -o fabric-wg.conf
    Configure a Linux VPS Cell as a real WireGuard laptop-wide VPN gateway

ENV VARS:
  FABRIC_CORE      Core address (default: localhost:9092)
  FABRIC_TOKEN     Auth token
  FABRIC_TLS       Set to "true" for HTTPS

EXAMPLES:
  fabric laptop --max-bandwidth --phone --share
  fabric share bandwidth --name phone --ttl 24h
  fabric run "python train.py" --cores 8 --ram 16 --budget 8 --deadline "8 AM"
  fabric run bp-101
  fabric blueprint create ./llama-finetune.yaml
  fabric intent list
  fabric trace get intent-42
  fabric turbo https://example.com/file.bin -o file.bin --parallel 4
`)
}

// ── TURBO ──

func cmdTurbo(cfg Config, args []string) {
	if len(args) < 1 {
		fmt.Println("Usage: fabric turbo <url> [-o file] [--parallel N] [--chunks N] [--retries N]")
		os.Exit(1)
	}
	target := args[0]
	outPath := ""
	query := neturl.Values{}
	query.Set("url", target)
	for i := 1; i < len(args); i++ {
		switch args[i] {
		case "-o", "--out", "--output":
			if i+1 < len(args) {
				outPath = args[i+1]
				i++
			}
		case "--parallel", "--chunks", "--retries", "--max-mb", "--chunk-timeout":
			if i+1 >= len(args) {
				fmt.Fprintf(os.Stderr, "Missing value for %s\n", args[i])
				os.Exit(1)
			}
			key := strings.TrimPrefix(args[i], "--")
			key = strings.ReplaceAll(key, "-", "_")
			query.Set(key, args[i+1])
			i++
		default:
			fmt.Fprintf(os.Stderr, "Unknown turbo flag: %s\n", args[i])
			os.Exit(1)
		}
	}
	if outPath == "" {
		if u, err := neturl.Parse(target); err == nil {
			outPath = path.Base(u.Path)
		}
		if outPath == "" || outPath == "." || outPath == "/" {
			outPath = "fabric-download.bin"
		}
	}

	client := httpClient()
	req, err := http.NewRequest("GET", apiURL(cfg, "/api/turbo/download?")+query.Encode(), nil)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	if cfg.Token != "" {
		req.Header.Set("Authorization", "Bearer "+cfg.Token)
	}
	resp, err := client.Do(req)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	defer closeRespBody(resp)
	if resp.StatusCode >= 400 {
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 4096))
		if readErr != nil {
			body = []byte("<read error: " + readErr.Error() + ">")
		}
		fmt.Fprintf(os.Stderr, "Turbo failed: %s\n%s\n", resp.Status, strings.TrimSpace(string(body)))
		os.Exit(1)
	}

	f, err := os.Create(outPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error creating %s: %v\n", outPath, err)
		os.Exit(1)
	}
	n, copyErr := io.Copy(f, resp.Body)
	closeErr := f.Close()
	if copyErr != nil || closeErr != nil {
		fmt.Fprintf(os.Stderr, "Download failed: copy=%v close=%v\n", copyErr, closeErr)
		os.Exit(1)
	}
	fmt.Printf("✅ Turbo downloaded %s (%d bytes)\n", outPath, n)
	fmt.Printf("   chunks=%s nodes=%s trace=%s\n", resp.Header.Get("X-Fabric-Turbo-Chunks"), resp.Header.Get("X-Fabric-Turbo-Nodes"), resp.Header.Get("X-Fabric-Turbo-Trace"))
}

// ── VISIBLE FEATURE STATUS ──

func cmdStatus(cfg Config, args []string) {
	jsonOut := false
	for _, a := range args {
		if a == "--json" {
			jsonOut = true
		}
	}
	resp, err := doRequest(cfg, "GET", "/api/features/status", nil)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	defer closeRespBody(resp)
	var result map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	if resp.StatusCode >= 400 || jsonOut {
		printJSON(result)
		if resp.StatusCode >= 400 {
			os.Exit(1)
		}
		return
	}
	fmt.Println("Fabric by Fancide — feature status")
	fmt.Println(strings.Repeat("─", 58))
	fmt.Printf("Core: %v\n", result["core"])
	fmt.Printf("Kernel: ready=%v degraded=%v\n", result["kernel_ready"], result["kernel_degraded"])
	fmt.Printf("Cells: alive=%v linux=%v windows=%v recovering=%v crashed_recent=%v crashed_old=%v\n", result["alive_cells"], result["alive_linux"], result["alive_windows"], result["recovering_cells"], result["crashed_cells"], result["historical_crashed_cells"])
	fmt.Printf("Next: %v\n\n", result["next_best"])
	if pillars, ok := result["pillars"].([]interface{}); ok && len(pillars) > 0 {
		fmt.Println("Fabric OS pillars:")
		for _, item := range pillars {
			p, _ := item.(map[string]interface{})
			mark := "❌"
			if ready, _ := p["ready"].(bool); ready {
				mark = "✅"
			}
			degraded := ""
			if d, _ := p["degraded"].(bool); d {
				degraded = " degraded"
			}
			fmt.Printf("%s %v (%v/%v ready)%s\n", mark, p["pillar"], p["ready_count"], p["components"], degraded)
		}
		fmt.Println()
	}
	features, _ := result["features"].([]interface{})
	for _, item := range features {
		f, _ := item.(map[string]interface{})
		ready, _ := f["ready"].(bool)
		mark := "❌"
		if ready {
			mark = "✅"
		}
		fmt.Printf("%s %s — %s\n", mark, f["name"], f["state"])
		if blockers, ok := f["blockers"].([]interface{}); ok && len(blockers) > 0 {
			fmt.Println("   Blockers:")
			for _, b := range blockers {
				fmt.Printf("   - %v\n", b)
			}
		}
		if commands, ok := f["commands"].([]interface{}); ok && len(commands) > 0 {
			fmt.Println("   Try:")
			for _, c := range commands {
				fmt.Printf("   $ %v\n", c)
			}
		}
		fmt.Println()
	}
}

func cmdDoctor(cfg Config, args []string) {
	jsonOut := false
	for _, a := range args {
		if a == "--json" {
			jsonOut = true
		}
	}
	features, fErr := getAPIJSON(cfg, "/api/features/status")
	kernel, kErr := getAPIJSON(cfg, "/api/kernel/status")
	autonomy, aErr := getAPIJSON(cfg, "/api/autonomy/status")
	inference, iErr := getAPIJSON(cfg, "/api/inference/status")
	optimizerSt, oErr := getAPIJSON(cfg, "/api/optimizer/status")

	recs := make([]map[string]interface{}, 0)
	addRec := func(severity, area, problem string, commands ...string) {
		recs = append(recs, map[string]interface{}{"severity": severity, "area": area, "problem": problem, "commands": commands})
	}
	if fErr != nil {
		addRec("critical", "core", "cannot reach feature status: "+fErr.Error(), "check FABRIC_CORE/FABRIC_TOKEN", "fabric status")
	}
	if kErr != nil {
		addRec("critical", "kernel", "cannot reach kernel status: "+kErr.Error(), "fabric kernel")
	}
	if aErr != nil {
		addRec("warning", "autonomy", "autonomy status unavailable: "+aErr.Error(), "fabric autonomy")
	}
	if iErr != nil {
		addRec("warning", "intelligence", "inference status unavailable: "+iErr.Error(), "fabric intelligence")
	}
	if oErr != nil {
		addRec("warning", "optimizer", "optimizer status unavailable: "+oErr.Error(), "fabric optimize")
	} else {
		cmaes, _ := optimizerSt["cmaes"].(map[string]interface{})
		if cmaes != nil {
			if conv, _ := cmaes["converged"].(bool); conv {
				addRec("ok", "optimizer", "passive CMA-ES optimizer has converged; params at ceiling level", "fabric optimize")
			} else if gen, _ := cmaes["generation"].(float64); gen < 3 {
				addRec("info", "optimizer", fmt.Sprintf("passive CMA-ES still exploring (gen=%.0f); no ceiling yet", gen), "fabric optimize")
			} else {
				addRec("info", "optimizer", fmt.Sprintf("passive CMA-ES optimizing (gen=%.0f, best=%.4f)", gen, num(cmaes["best_fitness"])), "fabric optimize")
			}
		}
	}

	alive := num(features["alive_cells"])
	linuxAlive := num(features["alive_linux"])
	recovering := num(features["recovering_cells"])
	crashedRecent := num(features["crashed_cells"])
	crashedOld := num(features["historical_crashed_cells"])
	if alive == 0 && fErr == nil {
		addRec("critical", "cells", "no alive Cells; Fabric can observe itself but cannot execute distributed work", "fabric connect", "start a Cell with sentry/cell agent")
	}
	if recovering > 0 {
		addRec("warning", "recovery", fmt.Sprintf("%.0f Cell(s) are reconnecting; waiting before declaring crash", recovering), "fabric autonomy", "fabric ls")
	}
	if crashedRecent > 0 {
		addRec("critical", "recovery", fmt.Sprintf("%.0f recent Cell crash(es) need repair/restart", crashedRecent), "fabric autonomy", "fabric ls")
	}
	if crashedOld > 0 {
		addRec("info", "history", fmt.Sprintf("%.0f stale crashed Cell record(s) are archived, not active outages", crashedOld), "curl -X POST /api/fleet/stale-crashes/prune")
	}
	if linuxAlive == 0 && fErr == nil {
		addRec("info", "wireguard", "full-device WireGuard VPN remains blocked until a real Linux VPS Cell is alive", "fabric vpn status", "fabric vpn wireguard --preflight --cell <linux-vps-cell> --endpoint <public-ip>")
	}
	if ready, _ := kernel["ready"].(bool); kErr == nil && !ready {
		addRec("warning", "kernel", "one or more Fabric OS pillars are blocked", "fabric kernel")
	}
	if degraded, _ := kernel["degraded"].(bool); kErr == nil && degraded {
		addRec("warning", "kernel", "kernel is degraded; inspect blocked/degraded components", "fabric kernel", "fabric autonomy")
	}
	if persisted, _ := kernel["persisted"].(bool); kErr == nil && !persisted {
		addRec("warning", "kernel", "kernel persistence is disabled; restart history will be lost", "unset NEXUS_MEMORY_ONLY", "set FABRIC_STATE_DIR or FABRIC_KERNEL_STATE_DIR")
	}
	if mandatory, _ := inference["mandatory_cloud_ai"].(bool); iErr == nil && mandatory {
		addRec("critical", "intelligence", "cloud AI is unexpectedly mandatory; Fabric should stay offline-first", "fabric intelligence")
	}
	if critical := num(autonomy["critical"]); aErr == nil && critical > 0 {
		addRec("critical", "autonomy", fmt.Sprintf("autonomy has %.0f active critical decision(s)", critical), "fabric autonomy")
	}
	if len(recs) == 0 {
		addRec("ok", "fabric", "all visible Fabric surfaces are healthy", "fabric status", "fabric kernel")
	}

	result := map[string]interface{}{"features": features, "kernel": kernel, "autonomy": autonomy, "inference": inference, "recommendations": recs}
	if jsonOut {
		printJSON(result)
		return
	}

	fmt.Println("Fabric Doctor")
	fmt.Println(strings.Repeat("─", 58))
	fmt.Printf("Core: %v\n", features["core"])
	fmt.Printf("Kernel: ready=%v degraded=%v persisted=%v\n", kernel["ready"], kernel["degraded"], kernel["persisted"])
	fmt.Printf("Cells: alive=%.0f linux=%.0f recovering=%.0f crashed_recent=%.0f crashed_old=%.0f\n", alive, linuxAlive, recovering, crashedRecent, crashedOld)
	fmt.Printf("Autonomy: warnings=%.0f critical=%.0f auto_safe=%.0f\n", num(autonomy["warnings"]), num(autonomy["critical"]), num(autonomy["auto_safe_actions"]))
	if oErr == nil {
		cmaes, _ := optimizerSt["cmaes"].(map[string]interface{})
		if cmaes != nil {
			fmt.Printf("Optimizer: gen=%.0f eval=%.0f best=%.4f converged=%v\n", num(cmaes["generation"]), num(cmaes["evaluations"]), num(cmaes["best_fitness"]), cmaes["converged"])
		}
	}

	fmt.Println("Recommendations:")
	for _, rec := range recs {
		mark := "ℹ️"
		switch rec["severity"] {
		case "critical":
			mark = "🚨"
		case "warning":
			mark = "⚠️"
		case "ok":
			mark = "✅"
		}
		fmt.Printf("%s [%s] %s\n", mark, rec["area"], rec["problem"])
		if commands, ok := rec["commands"].([]string); ok {
			for _, c := range commands {
				fmt.Printf("   $ %s\n", c)
			}
		}
	}
}

func getAPIJSON(cfg Config, path string) (map[string]interface{}, error) {
	resp, err := doRequest(cfg, "GET", path, nil)
	if err != nil {
		return map[string]interface{}{}, err
	}
	defer closeRespBody(resp)
	var result map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return map[string]interface{}{}, err
	}
	if resp.StatusCode >= 400 {
		if msg, _ := result["error"].(string); msg != "" {
			return result, fmt.Errorf("%s", msg)
		}
		return result, fmt.Errorf("HTTP %s", resp.Status)
	}
	return result, nil
}

func num(v interface{}) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case float32:
		return float64(n)
	case int:
		return float64(n)
	case int64:
		return float64(n)
	case json.Number:
		f, _ := n.Float64()
		return f
	default:
		return 0
	}
}

func cmdKernel(cfg Config, args []string) {
	jsonOut := false
	for _, a := range args {
		if a == "--json" {
			jsonOut = true
		}
	}
	resp, err := doRequest(cfg, "GET", "/api/kernel/status", nil)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	defer closeRespBody(resp)
	var result map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	if resp.StatusCode >= 400 || jsonOut {
		printJSON(result)
		if resp.StatusCode >= 400 {
			os.Exit(1)
		}
		return
	}
	fmt.Println("Cognitive Fabric Kernel")
	fmt.Println(strings.Repeat("─", 58))
	fmt.Printf("Kernel: %v uptime=%v ready=%v degraded=%v persisted=%v subscribers=%v dropped=%v\n", result["kernel_id"], result["uptime"], result["ready"], result["degraded"], result["persisted"], result["event_subscribers"], result["dropped_deliveries"])
	if path, _ := result["persist_path"].(string); path != "" {
		fmt.Printf("State: %s\n", path)
	}
	fmt.Println()
	if pillars, ok := result["pillars"].([]interface{}); ok {
		fmt.Println("Pillars:")
		for _, item := range pillars {
			p, _ := item.(map[string]interface{})
			mark := "❌"
			if ready, _ := p["ready"].(bool); ready {
				mark = "✅"
			}
			degraded := ""
			if d, _ := p["degraded"].(bool); d {
				degraded = " degraded"
			}
			fmt.Printf("%s %v (%v/%v ready)%s\n", mark, p["pillar"], p["ready_count"], p["components"], degraded)
			if blockers, ok := p["blockers"].([]interface{}); ok && len(blockers) > 0 {
				for _, b := range blockers {
					fmt.Printf("   - %v\n", b)
				}
			}
		}
	}
	if comps, ok := result["components"].([]interface{}); ok {
		fmt.Println("\nComponents:")
		for _, item := range comps {
			c, _ := item.(map[string]interface{})
			mark := "❌"
			if ready, _ := c["ready"].(bool); ready {
				mark = "✅"
			}
			fmt.Printf("%s %v [%v] — %v\n", mark, c["name"], c["pillar"], c["state"])
		}
	}
}

func cmdIntelligence(cfg Config, args []string) {
	jsonOut := false
	for _, a := range args {
		if a == "--json" {
			jsonOut = true
		}
	}
	resp, err := doRequest(cfg, "GET", "/api/inference/status", nil)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	defer closeRespBody(resp)
	var result map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	if resp.StatusCode >= 400 || jsonOut {
		printJSON(result)
		if resp.StatusCode >= 400 {
			os.Exit(1)
		}
		return
	}
	fmt.Println("Fabric Embedded Intelligence")
	fmt.Println(strings.Repeat("─", 58))
	fmt.Printf("Offline-first: %v\n", result["offline_first"])
	fmt.Printf("Mandatory cloud AI: %v\n\n", result["mandatory_cloud_ai"])
	if backends, ok := result["backends"].([]interface{}); ok {
		fmt.Println("Backends:")
		for _, item := range backends {
			b, _ := item.(map[string]interface{})
			mark := "❌"
			if available, _ := b["available"].(bool); available {
				mark = "✅"
			}
			def := ""
			if d, _ := b["default"].(bool); d {
				def = " default"
			}
			fmt.Printf("%s %v [%v]%s\n", mark, b["name"], b["kind"], def)
			if tasks, ok := b["tasks"].([]interface{}); ok && len(tasks) > 0 {
				fmt.Printf("   tasks: %s\n", joinInterfaces(tasks, ", "))
			}
		}
	}
}

func cmdAutonomy(cfg Config, args []string) {
	jsonOut := false
	for _, a := range args {
		if a == "--json" {
			jsonOut = true
		}
	}
	resp, err := doRequest(cfg, "GET", "/api/autonomy/status", nil)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	defer closeRespBody(resp)
	var result map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	if resp.StatusCode >= 400 || jsonOut {
		printJSON(result)
		if resp.StatusCode >= 400 {
			os.Exit(1)
		}
		return
	}
	fmt.Println("Fabric Autonomy Loop")
	fmt.Println(strings.Repeat("─", 58))
	fmt.Printf("Nodes observed: %v\n", result["nodes_observed"])
	fmt.Printf("Warnings: %v  Critical: %v  Auto-safe actions: %v\n\n", result["warnings"], result["critical"], result["auto_safe_actions"])
	decisions, _ := result["decisions"].([]interface{})
	if len(decisions) == 0 {
		fmt.Println("No active autonomy decisions.")
		return
	}
	limit := 12
	if len(decisions) < limit {
		limit = len(decisions)
	}
	for i := 0; i < limit; i++ {
		d, _ := decisions[i].(map[string]interface{})
		mark := "ℹ️"
		switch d["severity"] {
		case "critical":
			mark = "🚨"
		case "warning":
			mark = "⚠️"
		}
		fmt.Printf("%s %v %v on %v — %v\n", mark, d["stage"], d["action"], d["node_id"], d["reason"])
		fmt.Printf("   risk=%v confidence=%v auto_safe=%v\n", d["risk"], d["confidence"], d["auto_safe"])
	}
}

func cmdPolicy(cfg Config, args []string) {
	jsonOut := false
	for _, a := range args {
		if a == "--json" {
			jsonOut = true
		}
	}
	resp, err := doRequest(cfg, "GET", "/api/kernel/policy/status", nil)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	defer closeRespBody(resp)
	var result map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	if resp.StatusCode >= 400 || jsonOut {
		printJSON(result)
		if resp.StatusCode >= 400 {
			os.Exit(1)
		}
		return
	}
	fmt.Println("Fabric Policy Arbiter")
	fmt.Println(strings.Repeat("─", 58))
	fmt.Printf("Mode: %v\n", result["mode"])
	fmt.Printf("Safety-first: %v\n", result["safety_first"])
	fmt.Printf("Safety veto risk: %v\n", result["safety_veto_risk"])
	if weights, ok := result["default_weights"].(map[string]interface{}); ok {
		fmt.Println("Default weights:")
		keys := make([]string, 0, len(weights))
		for k := range weights {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Printf("  %s: %v\n", k, weights[k])
		}
	}
}

func cmdOptimize(cfg Config, args []string) {
	jsonOut := false
	for _, a := range args {
		if a == "--json" {
			jsonOut = true
		}
	}
	resp, err := doRequest(cfg, "GET", "/api/optimizer/status", nil)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	defer closeRespBody(resp)
	var result map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	if resp.StatusCode >= 400 || jsonOut {
		printJSON(result)
		if resp.StatusCode >= 400 {
			os.Exit(1)
		}
		return
	}

	cmaes, _ := result["cmaes"].(map[string]interface{})
	gen := num(cmaes["generation"])
	evals := num(cmaes["evaluations"])
	best := num(cmaes["best_fitness"])
	sigma := num(cmaes["sigma"])
	converged, _ := cmaes["converged"].(bool)
	applyCount := num(result["apply_count"])
	domainCount := num(result["domain_count"])

	fmt.Printf("Online Optimizer (CMA-ES) gen=%.0f eval=%.0f best=%.4f sigma=%.3f converged=%v params=%.0f\n",
		gen, evals, best, sigma, converged, domainCount)
	fmt.Printf("Applied: %.0f times, last=%v\n",
		applyCount, result["last_apply"])

	if params, ok := result["params"].([]interface{}); ok {
		fmt.Println("Active Parameters:")
		for _, p := range params {
			pm := p.(map[string]interface{})
			cur := num(pm["current"])
			minV := num(pm["min"])
			maxV := num(pm["max"])
			pct := (cur - minV) / (maxV - minV) * 100
			fmt.Printf("  %s = %.1f %s [%.0f%%] (%s)\n",
				pm["name"], cur, pm["unit"], pct, pm["description"])
		}
	}
}

func cmdContext(cfg Config, args []string) {
	jsonOut := false
	for _, a := range args {
		if a == "--json" {
			jsonOut = true
		}
	}
	resp, err := doRequest(cfg, "GET", "/api/kernel/context", nil)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	defer closeRespBody(resp)
	var result map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	if resp.StatusCode >= 400 || jsonOut {
		printJSON(result)
		if resp.StatusCode >= 400 {
			os.Exit(1)
		}
		return
	}
	fmt.Println("Fabric Shared Execution Context")
	fmt.Println(strings.Repeat("─", 58))
	fmt.Printf("Contexts: %v\n\n", result["count"])
	contexts, _ := result["contexts"].([]interface{})
	if len(contexts) == 0 {
		fmt.Println("No shared execution contexts yet.")
		return
	}
	limit := 12
	if len(contexts) < limit {
		limit = len(contexts)
	}
	for i := 0; i < limit; i++ {
		ctx, _ := contexts[i].(map[string]interface{})
		fmt.Printf("• %v intent=%q workload=%v priority=%v\n", ctx["id"], ctx["intent"], ctx["workload_id"], ctx["priority"])
		if annotations, ok := ctx["annotations"].(map[string]interface{}); ok && len(annotations) > 0 {
			keys := make([]string, 0, len(annotations))
			for k := range annotations {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				fmt.Printf("   %s=%v\n", k, annotations[k])
			}
		}
	}
}

func joinInterfaces(values []interface{}, sep string) string {
	parts := make([]string, 0, len(values))
	for _, v := range values {
		parts = append(parts, fmt.Sprint(v))
	}
	return strings.Join(parts, sep)
}

// ── LOCAL AUTHENTICATED PROXY FORWARDER ──

func cmdEdge(cfg Config, args []string) {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		fmt.Println("Usage:")
		fmt.Println("  fabric edge deploy [--port 8088] [--listen :8088] [--cache-dir /var/cache/fabric-edge] [--nodes id1,id2] [--public-base http://EDGE-IP:8088]")
		fmt.Println("  fabric edge capacity")
		fmt.Println("")
		fmt.Println("Starts public edge cache mode on connected Cells. Bytes are served by the edge Cell, not by laptop Core.")
		return
	}
	switch args[0] {
	case "deploy", "start":
		cmdEdgeDeploy(cfg, args[1:])
	case "capacity", "status":
		resp, err := doRequest(cfg, "GET", "/api/download/capacity", nil)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		defer closeRespBody(resp)
		var out map[string]interface{}
		_ = json.NewDecoder(resp.Body).Decode(&out)
		printJSON(out)
	default:
		fmt.Fprintf(os.Stderr, "Unknown edge subcommand: %s\n", args[0])
		os.Exit(1)
	}
}

func cmdEdgeDeploy(cfg Config, args []string) {
	params := map[string]string{"port": "8088"}
	var nodes []string
	publicBase := ""
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--port":
			if i+1 >= len(args) {
				fmt.Fprintln(os.Stderr, "missing --port value")
				os.Exit(1)
			}
			params["port"] = args[i+1]
			i++
		case "--listen":
			if i+1 >= len(args) {
				fmt.Fprintln(os.Stderr, "missing --listen value")
				os.Exit(1)
			}
			params["listen"] = args[i+1]
			i++
		case "--cache-dir":
			if i+1 >= len(args) {
				fmt.Fprintln(os.Stderr, "missing --cache-dir value")
				os.Exit(1)
			}
			params["cache_dir"] = args[i+1]
			i++
		case "--max-cache-bytes":
			if i+1 >= len(args) {
				fmt.Fprintln(os.Stderr, "missing --max-cache-bytes value")
				os.Exit(1)
			}
			params["max_cache_bytes"] = args[i+1]
			i++
		case "--max-object-bytes":
			if i+1 >= len(args) {
				fmt.Fprintln(os.Stderr, "missing --max-object-bytes value")
				os.Exit(1)
			}
			params["max_object_bytes"] = args[i+1]
			i++
		case "--public-base":
			if i+1 >= len(args) {
				fmt.Fprintln(os.Stderr, "missing --public-base value")
				os.Exit(1)
			}
			publicBase = strings.TrimRight(args[i+1], "/")
			i++
		case "--nodes":
			if i+1 >= len(args) {
				fmt.Fprintln(os.Stderr, "missing --nodes value")
				os.Exit(1)
			}
			for _, n := range strings.Split(args[i+1], ",") {
				if n = strings.TrimSpace(n); n != "" {
					nodes = append(nodes, n)
				}
			}
			i++
		default:
			fmt.Fprintf(os.Stderr, "Unknown edge deploy flag: %s\n", args[i])
			os.Exit(1)
		}
	}
	body := map[string]interface{}{"action": "edge_cache_start", "params": params}
	if len(nodes) > 0 {
		body["nodes"] = nodes
	}
	resp, err := doRequest(cfg, "POST", "/api/fleet/upgrade", body)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	defer closeRespBody(resp)
	var result map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		fmt.Fprintf(os.Stderr, "decode edge deploy response: %v\n", err)
		os.Exit(1)
	}
	fmt.Println("🌍 Fabric public edge cache deploy result")
	fmt.Println(strings.Repeat("─", 48))
	printJSON(result)
	if publicBase != "" {
		fmt.Println("")
		fmt.Println("Edge URL form for an existing signed download link:")
		fmt.Printf("  %s/dl/<fdl_token>/<filename>\n", publicBase)
	}
	fmt.Println("")
	fmt.Println("Truth: edge cache mode moves bytes to the VPS edge. 10Gbps still requires enough public Mbps and external benchmark proof.")
}

func cmdShareDownload(cfg Config, args []string) {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		fmt.Println("Usage: fabric share download <url> [--name file.bin] [--ttl 24h]")
		fmt.Println("Creates a signed public Turbo download URL for one file you own or may distribute.")
		return
	}
	origin := args[0]
	name := ""
	ttl := "24h"
	for i := 1; i < len(args); i++ {
		switch args[i] {
		case "--name", "-n":
			if i+1 >= len(args) {
				fmt.Fprintln(os.Stderr, "missing --name value")
				os.Exit(1)
			}
			name = args[i+1]
			i++
		case "--ttl":
			if i+1 >= len(args) {
				fmt.Fprintln(os.Stderr, "missing --ttl value")
				os.Exit(1)
			}
			ttl = args[i+1]
			i++
		default:
			fmt.Fprintf(os.Stderr, "Unknown download share flag: %s\n", args[i])
			os.Exit(1)
		}
	}
	resp, err := doRequest(cfg, "POST", "/api/share/download", map[string]string{"url": origin, "name": name, "ttl": ttl})
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	defer closeRespBody(resp)
	var result map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		fmt.Fprintf(os.Stderr, "decode download share response: %v\n", err)
		os.Exit(1)
	}
	fmt.Println("🎮 Fabric signed download URL created")
	fmt.Println(strings.Repeat("─", 40))
	fmt.Printf("Name:    %v\n", result["name"])
	fmt.Printf("Origin:  %v\n", result["origin_host"])
	fmt.Printf("Expires: %v\n", result["expires"])
	fmt.Println("")
	fmt.Println(result["url"])
	fmt.Println("")
	fmt.Println("Truth: this is a signed Turbo URL, not a 10Gbps claim. Run a benchmark before sharing at scale.")
}

func cmdShare(cfg Config, args []string) {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		fmt.Println("Usage:")
		fmt.Println("  fabric share bandwidth [--name <label>] [--ttl 24h]")
		fmt.Println("  fabric share download <url> [--name file.bin] [--ttl 24h]")
		fmt.Println("")
		fmt.Println("Creates scoped share links. Download shares are for files you own or are allowed to distribute.")
		return
	}
	if args[0] == "download" || args[0] == "dl" {
		cmdShareDownload(cfg, args[1:])
		return
	}
	if args[0] != "bandwidth" && args[0] != "bw" && args[0] != "internet" {
		fmt.Fprintf(os.Stderr, "Unknown share type: %s\n", args[0])
		os.Exit(1)
	}
	name := "friend"
	ttl := "24h"
	for i := 1; i < len(args); i++ {
		switch args[i] {
		case "--name", "-n":
			if i+1 >= len(args) {
				fmt.Fprintln(os.Stderr, "missing --name value")
				os.Exit(1)
			}
			name = args[i+1]
			i++
		case "--ttl":
			if i+1 >= len(args) {
				fmt.Fprintln(os.Stderr, "missing --ttl value")
				os.Exit(1)
			}
			ttl = args[i+1]
			i++
		default:
			fmt.Fprintf(os.Stderr, "Unknown share flag: %s\n", args[i])
			os.Exit(1)
		}
	}
	resp, err := doRequest(cfg, "POST", "/api/share/bandwidth", map[string]string{"name": name, "ttl": ttl})
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	defer closeRespBody(resp)
	var result map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		fmt.Fprintf(os.Stderr, "decode share response: %v\n", err)
		os.Exit(1)
	}
	fmt.Println("🔗 Fabric bandwidth share created")
	fmt.Println(strings.Repeat("─", 40))
	fmt.Printf("Name:    %v\n", result["name"])
	fmt.Printf("Expires: %v\n", result["expires"])
	fmt.Println("")
	fmt.Println("Send this ONE command:")
	fmt.Println(result["command"])
	fmt.Println("")
	fmt.Println("Phone note: Termux can start the local proxy. Whole-phone mobile-data routing needs Android VPN/WireGuard mode; Wi-Fi proxy/PAC works for apps that respect proxy settings.")
}

// cmdBandwidthMgr is defined in cmd_bandwidth.go

func cmdLaptop(cfg Config, args []string) {
	listen := "127.0.0.1:1080"
	pacListen := "0.0.0.0:1081"
	phone := false
	share := false
	applySystemProxy := false
	runUpgrade := false
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--max-bandwidth", "--bandwidth", "--bw":
			// default mode for this command
		case "--phone":
			phone = true
			listen = "0.0.0.0:1080"
		case "--share":
			share = true
			listen = "0.0.0.0:1080"
		case "--listen", "-l":
			if i+1 >= len(args) {
				fmt.Fprintln(os.Stderr, "missing --listen value")
				os.Exit(1)
			}
			listen = args[i+1]
			i++
		case "--pac-listen":
			if i+1 >= len(args) {
				fmt.Fprintln(os.Stderr, "missing --pac-listen value")
				os.Exit(1)
			}
			pacListen = args[i+1]
			i++
		case "--apply-system-proxy":
			applySystemProxy = true
		case "--upgrade", "--auto-upgrade":
			runUpgrade = true
		case "--help", "-h":
			fmt.Println("Usage: fabric laptop [--max-bandwidth] [--phone] [--share] [--apply-system-proxy]")
			fmt.Println("")
			fmt.Println("Starts one-command laptop bandwidth mode. No route/DNS/system proxy changes unless --apply-system-proxy is passed.")
			fmt.Println("  --phone               Listen on LAN and print phone proxy/PAC config")
			fmt.Println("  --share               Print a LAN PAC URL another device can use")
			fmt.Println("  --listen <addr>       Proxy listen address (default 127.0.0.1:1080, phone/share 0.0.0.0:1080)")
			fmt.Println("  --pac-listen <addr>   PAC config listen address (default 0.0.0.0:1081)")
			fmt.Println("  --apply-system-proxy  Explicitly set Windows system proxy to this Fabric proxy")
			fmt.Println("  --upgrade             Run fleet upgrade/watchdog before starting proxy")
			return
		default:
			fmt.Fprintf(os.Stderr, "Unknown laptop flag: %s\n", args[i])
			os.Exit(1)
		}
	}
	if cfg.Token == "" {
		fmt.Fprintln(os.Stderr, "FABRIC_TOKEN/OMEGAVPS_TOKEN is required for fabric laptop")
		os.Exit(1)
	}

	fmt.Println("🧵 Fabric laptop mode")
	fmt.Println(strings.Repeat("─", 40))
	if _, err := getAPIJSON(cfg, "/health"); err != nil {
		fmt.Fprintf(os.Stderr, "Core health check failed: %v\n", err)
		os.Exit(1)
	}
	fmt.Println("✅ Core reachable")

	if runUpgrade {
		fmt.Println("↻ Running fleet upgrade/watchdog path...")
		cmdFleetUpgrade(cfg, []string{})
	} else {
		fmt.Println("↻ Auto-update path ready. Run with --upgrade when Cells are alive, or use: fabric fleet upgrade")
	}

	lanIP := localIPv4()
	proxyHost, proxyPort, err := net.SplitHostPort(listen)
	if err != nil {
		fmt.Fprintf(os.Stderr, "invalid --listen address: %v\n", err)
		os.Exit(1)
	}
	if proxyHost == "" || proxyHost == "0.0.0.0" || proxyHost == "::" {
		proxyHost = lanIP
	}
	pacHost, pacPort, err := net.SplitHostPort(pacListen)
	if err != nil {
		fmt.Fprintf(os.Stderr, "invalid --pac-listen address: %v\n", err)
		os.Exit(1)
	}
	if pacHost == "" || pacHost == "0.0.0.0" || pacHost == "::" {
		pacHost = lanIP
	}

	if phone || share {
		pacURL := fmt.Sprintf("http://%s:%s/proxy.pac", pacHost, pacPort)
		go servePAC(pacListen, proxyHost, proxyPort)
		fmt.Println("📱 Phone / device config")
		fmt.Printf("   HTTP proxy: %s\n", proxyHost)
		fmt.Printf("   Port:       %s\n", proxyPort)
		fmt.Printf("   PAC URL:    %s\n", pacURL)
		if share {
			fmt.Println("   Share this only on trusted LAN/VPN. This is not an internet-safe public proxy URL.")
		}
	}

	if applySystemProxy {
		if err := applyWindowsSystemProxy(proxyHost, proxyPort); err != nil {
			fmt.Fprintf(os.Stderr, "system proxy apply failed: %v\n", err)
			os.Exit(1)
		}
		fmt.Println("✅ Windows system proxy enabled. Disable with:")
		fmt.Println(`   reg add "HKCU\Software\Microsoft\Windows\CurrentVersion\Internet Settings" /v ProxyEnable /t REG_DWORD /d 0 /f`)
	} else {
		fmt.Println("No system proxy changes applied. Browser/system proxy must be set manually unless you pass --apply-system-proxy.")
	}

	p := &bandwidthProxy{cfg: cfg}
	p.init()
	fmt.Printf("🌐 Fabric max-bandwidth proxy listening on http://%s\n", listen)
	fmt.Printf("   Aggregating %d cell(s) with least-active scheduling\n", len(p.backends))
	if err := http.ListenAndServe(listen, p); err != nil {
		fmt.Fprintf(os.Stderr, "laptop proxy failed: %v\n", err)
		os.Exit(1)
	}
}

func localIPv4() string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return "127.0.0.1"
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			var ip net.IP
			switch v := addr.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}
			ip4 := ip.To4()
			if ip4 == nil || ip4.IsLoopback() {
				continue
			}
			return ip4.String()
		}
	}
	return "127.0.0.1"
}

func servePAC(listen, proxyHost, proxyPort string) {
	mux := http.NewServeMux()
	pac := fmt.Sprintf(`function FindProxyForURL(url, host) { return "PROXY %s:%s; DIRECT"; }`, proxyHost, proxyPort)
	mux.HandleFunc("/proxy.pac", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-ns-proxy-autoconfig")
		_, _ = w.Write([]byte(pac))
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		fmt.Fprintf(w, "Fabric proxy config\nPAC: http://%s/proxy.pac\nHTTP proxy: %s:%s\n", r.Host, proxyHost, proxyPort)
	})
	if err := http.ListenAndServe(listen, mux); err != nil {
		fmt.Fprintf(os.Stderr, "PAC server failed: %v\n", err)
	}
}

func applyWindowsSystemProxy(proxyHost, proxyPort string) error {
	if os.PathSeparator != '\\' {
		return fmt.Errorf("--apply-system-proxy is currently implemented for Windows only")
	}
	proxy := fmt.Sprintf("http=%s:%s;https=%s:%s", proxyHost, proxyPort, proxyHost, proxyPort)
	if err := runReg("add", `HKCU\Software\Microsoft\Windows\CurrentVersion\Internet Settings`, "/v", "ProxyEnable", "/t", "REG_DWORD", "/d", "1", "/f"); err != nil {
		return err
	}
	return runReg("add", `HKCU\Software\Microsoft\Windows\CurrentVersion\Internet Settings`, "/v", "ProxyServer", "/t", "REG_SZ", "/d", proxy, "/f")
}

func runReg(args ...string) error {
	cmd := exec.Command("reg", args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("reg %s failed: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

func cmdProxy(cfg Config, args []string) {
	listen := "127.0.0.1:1080"
	bandwidthMode := false
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--listen", "-l":
			if i+1 >= len(args) {
				fmt.Fprintln(os.Stderr, "missing --listen value")
				os.Exit(1)
			}
			listen = args[i+1]
			i++
		case "--bandwidth", "--bw", "-b":
			bandwidthMode = true
		case "--help", "-h":
			fmt.Println("Usage: fabric proxy [flags]")
			fmt.Println("")
			fmt.Println("Start a local authenticated forward proxy to the Fabric mesh.")
			fmt.Println("")
			fmt.Println("Flags:")
			fmt.Println("  --listen, -l <addr>    Listen address (default: 127.0.0.1:1080)")
			fmt.Println("  --bandwidth, --bw, -b  Multi-cell bandwidth aggregation mode.")
			fmt.Println("                          Routes traffic through ALL alive cells,")
			fmt.Println("                          least-active scheduling for max throughput.")
			fmt.Println("  --help, -h             Show this help")
			fmt.Println("")
			fmt.Println("Examples:")
			fmt.Println("  fabric proxy")
			fmt.Println("  fabric proxy --listen 0.0.0.0:8080")
			fmt.Println("  fabric proxy --bandwidth          # Use all 3 cells")
			fmt.Println("")
			fmt.Println("Set your browser/system proxy to the listen address.")
			return
		default:
			fmt.Fprintf(os.Stderr, "Unknown proxy flag: %s\n", args[i])
			os.Exit(1)
		}
	}
	if cfg.Token == "" {
		fmt.Fprintln(os.Stderr, "FABRIC_TOKEN/OMEGAVPS_TOKEN is required for fabric proxy")
		os.Exit(1)
	}

	if bandwidthMode {
		p := &bandwidthProxy{cfg: cfg}
		p.init()
		fmt.Printf("🌐 Fabric bandwidth proxy listening on http://%s\n", listen)
		fmt.Printf("   Aggregating %d cell(s) — least-active max-bandwidth scheduling\n", len(p.backends))
		fmt.Println("   No routes, DNS, or system proxy settings are changed.")
		if err := http.ListenAndServe(listen, p); err != nil {
			fmt.Fprintf(os.Stderr, "proxy failed: %v\n", err)
			os.Exit(1)
		}
		return
	}

	p := &localProxy{cfg: cfg}
	fmt.Printf("Fabric local proxy listening on http://%s -> %s (Ctrl+C to stop)\n", listen, cfg.BaseURL())
	fmt.Println("No routes, DNS, or system proxy settings are changed by this process.")
	if err := http.ListenAndServe(listen, p); err != nil {
		fmt.Fprintf(os.Stderr, "proxy failed: %v\n", err)
		os.Exit(1)
	}
}

type bandwidthProxy struct {
	cfg      Config
	backends []*bwBackend
	mu       sync.Mutex
	next     int // tie-breaker for least-active scheduling
}

type bwBackend struct {
	nodeID   string
	address  string // IP:port of cell, informational only
	alive    bool
	active   int
	failures int
}

func (p *bandwidthProxy) init() {
	if err := p.refreshBackends(true); err != nil {
		fmt.Fprintf(os.Stderr, "Warning: couldn't fetch cell list: %v\n", err)
	}
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for range ticker.C {
			_ = p.refreshBackends(false)
		}
	}()
}

func (p *bandwidthProxy) refreshBackends(verbose bool) error {
	resp, err := doRequest(p.cfg, "GET", "/api/fleet/tunnel", nil)
	if err != nil {
		return err
	}
	defer closeRespBody(resp)

	var nodes []map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&nodes); err != nil {
		return err
	}

	current := map[string]*bwBackend{}
	p.mu.Lock()
	for _, b := range p.backends {
		current[b.nodeID] = b
	}
	p.mu.Unlock()

	fresh := make([]*bwBackend, 0, len(nodes))
	for _, n := range nodes {
		nodeID, _ := n["node_id"].(string)
		if nodeID == "" {
			continue
		}
		proxyPort := 3128
		if p, ok := n["proxy_port"].(float64); ok {
			proxyPort = int(p)
		}
		ip, _ := n["address"].(string)
		status, _ := n["status"].(string)
		status = strings.ToLower(status)
		if status != "alive" && status != "overloaded" {
			continue
		}
		b := current[nodeID]
		if b == nil {
			b = &bwBackend{nodeID: nodeID}
		}
		b.address = net.JoinHostPort(ip, strconv.Itoa(proxyPort))
		b.alive = true
		b.failures = 0
		fresh = append(fresh, b)
	}

	p.mu.Lock()
	p.backends = fresh
	p.mu.Unlock()

	if verbose {
		if len(fresh) == 0 {
			fmt.Println("   ⚠️  No alive cells found. Add --bandwidth after cells connect, or use without --bandwidth for single-cell mode.")
		} else {
			for _, b := range fresh {
				fmt.Printf("   • %s (proxy at %s)\n", b.nodeID, b.address)
			}
		}
	}
	return nil
}

func (p *bandwidthProxy) pickBackend() *bwBackend {
	p.mu.Lock()
	defer p.mu.Unlock()
	var best *bwBackend
	for i := 0; i < len(p.backends); i++ {
		b := p.backends[(p.next+i)%len(p.backends)]
		if !b.alive {
			continue
		}
		if best == nil || b.active < best.active || (b.active == best.active && b.failures < best.failures) {
			best = b
		}
	}
	if best == nil {
		return nil
	}
	best.active++
	p.next++
	return best
}

func (p *bandwidthProxy) releaseBackend(b *bwBackend, success bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if b.active > 0 {
		b.active--
	}
	if success {
		b.failures = 0
		return
	}
	b.failures++
	if b.failures >= 3 {
		b.alive = false
	}
}

func (p *bandwidthProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	backend := p.pickBackend()
	if backend == nil {
		_ = p.refreshBackends(false)
		backend = p.pickBackend()
	}
	if backend == nil {
		http.Error(w, "no alive cells available for bandwidth pool", http.StatusServiceUnavailable)
		return
	}

	if r.Method == http.MethodConnect {
		p.handleConnect(w, r, backend)
		return
	}
	p.handleHTTP(w, r, backend)
}

func (p *bandwidthProxy) dialNodeProxyWS(nodeID, target string) (net.Conn, error) {
	scheme := "ws"
	if p.cfg.UseTLS {
		scheme = "wss"
	}
	u := neturl.URL{Scheme: scheme, Host: p.cfg.CoreAddr, Path: "/api/proxy/ws"}
	q := u.Query()
	q.Set("target", target)
	q.Set("node_id", nodeID)
	u.RawQuery = q.Encode()

	dialer := websocket.Dialer{HandshakeTimeout: 30 * time.Second}
	if p.cfg.UseTLS {
		dialer.TLSClientConfig = &tls.Config{ServerName: strings.Split(p.cfg.CoreAddr, ":")[0]}
		if os.Getenv("FABRIC_TLS_INSECURE") == "1" {
			dialer.TLSClientConfig.InsecureSkipVerify = true
		}
	}
	h := http.Header{}
	h.Set("Authorization", "Bearer "+p.cfg.Token)
	ws, resp, err := dialer.Dial(u.String(), h)
	if err != nil {
		if resp != nil && resp.Body != nil {
			body, readErr := io.ReadAll(io.LimitReader(resp.Body, 2048))
			_ = resp.Body.Close()
			if readErr != nil {
				return nil, fmt.Errorf("%w: <body read error: %v>", err, readErr)
			}
			return nil, fmt.Errorf("%w: %s", err, strings.TrimSpace(string(body)))
		}
		return nil, err
	}
	return &wsNetConn{ws: ws, readCh: make(chan []byte, 64), closed: make(chan struct{})}, nil
}

func (p *bandwidthProxy) handleConnect(w http.ResponseWriter, r *http.Request, backend *bwBackend) {
	success := false
	defer func() { p.releaseBackend(backend, success) }()

	core, err := p.dialNodeProxyWS(backend.nodeID, r.Host)
	if err != nil {
		http.Error(w, "connect Fabric bandwidth websocket via "+backend.nodeID+": "+err.Error(), http.StatusBadGateway)
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		core.Close()
		http.Error(w, "hijack unsupported", http.StatusInternalServerError)
		return
	}
	client, _, err := hj.Hijack()
	if err != nil {
		core.Close()
		return
	}
	if _, err := client.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n")); err != nil {
		core.Close()
		client.Close()
		return
	}
	success = true
	done := make(chan struct{}, 2)
	go func() { proxyCopy(core, client); done <- struct{}{} }()
	go func() { proxyCopy(client, core); done <- struct{}{} }()
	<-done
}

func (p *bandwidthProxy) handleHTTP(w http.ResponseWriter, r *http.Request, backend *bwBackend) {
	success := false
	defer func() { p.releaseBackend(backend, success) }()

	if r.URL == nil || !r.URL.IsAbs() {
		http.Error(w, "proxy requests must use absolute URLs", http.StatusBadRequest)
		return
	}
	addr := r.URL.Host
	if !strings.Contains(addr, ":") {
		if r.URL.Scheme == "https" {
			addr += ":443"
		} else {
			addr += ":80"
		}
	}
	core, err := p.dialNodeProxyWS(backend.nodeID, addr)
	if err != nil {
		http.Error(w, "connect Fabric bandwidth websocket via "+backend.nodeID+": "+err.Error(), http.StatusBadGateway)
		return
	}
	defer core.Close()
	out := r.Clone(r.Context())
	out.RequestURI = ""
	out.Header = out.Header.Clone()
	if err := out.Write(core); err != nil {
		http.Error(w, "write proxy request: "+err.Error(), http.StatusBadGateway)
		return
	}
	resp, err := http.ReadResponse(bufio.NewReader(core), out)
	if err != nil {
		http.Error(w, "read proxy response: "+err.Error(), http.StatusBadGateway)
		return
	}
	defer closeRespBody(resp)
	for k, vals := range resp.Header {
		for _, v := range vals {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
	success = resp.StatusCode < 500
}

type localProxy struct{ cfg Config }

func (p *localProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodConnect {
		p.handleConnect(w, r)
		return
	}
	p.handleHTTP(w, r)
}

func (p *localProxy) dialProxyWS(target string) (net.Conn, error) {
	scheme := "ws"
	if p.cfg.UseTLS {
		scheme = "wss"
	}
	u := neturl.URL{Scheme: scheme, Host: p.cfg.CoreAddr, Path: "/api/proxy/ws"}
	q := u.Query()
	q.Set("target", target)
	u.RawQuery = q.Encode()
	dialer := websocket.Dialer{HandshakeTimeout: 30 * time.Second}
	if p.cfg.UseTLS {
		dialer.TLSClientConfig = &tls.Config{ServerName: strings.Split(p.cfg.CoreAddr, ":")[0]}
		if os.Getenv("FABRIC_TLS_INSECURE") == "1" {
			dialer.TLSClientConfig.InsecureSkipVerify = true
		}
	}
	h := http.Header{}
	h.Set("Authorization", "Bearer "+p.cfg.Token)
	ws, resp, err := dialer.Dial(u.String(), h)
	if err != nil {
		if resp != nil && resp.Body != nil {
			body, readErr := io.ReadAll(io.LimitReader(resp.Body, 2048))
			_ = resp.Body.Close()
			if readErr != nil {
				return nil, fmt.Errorf("%w: <body read error: %v>", err, readErr)
			}
			return nil, fmt.Errorf("%w: %s", err, strings.TrimSpace(string(body)))
		}
		return nil, err
	}
	return &wsNetConn{ws: ws, readCh: make(chan []byte, 64), closed: make(chan struct{})}, nil
}

type wsNetConn struct {
	ws      *websocket.Conn
	readCh  chan []byte
	closed  chan struct{}
	readBuf []byte
	readMu  sync.Mutex
	writeMu sync.Mutex
	once    sync.Once
}

func (c *wsNetConn) Read(p []byte) (int, error) {
	c.readMu.Lock()
	defer c.readMu.Unlock()
	if len(c.readBuf) == 0 {
		_, b, err := c.ws.ReadMessage()
		if err != nil {
			return 0, err
		}
		c.readBuf = b
	}
	n := copy(p, c.readBuf)
	c.readBuf = c.readBuf[n:]
	return n, nil
}

func (c *wsNetConn) Write(p []byte) (int, error) {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if err := c.ws.WriteMessage(websocket.BinaryMessage, p); err != nil {
		return 0, err
	}
	return len(p), nil
}
func (c *wsNetConn) Close() error {
	c.once.Do(func() { close(c.closed); _ = c.ws.Close() })
	return nil
}
func (c *wsNetConn) LocalAddr() net.Addr {
	local := c.ws.LocalAddr()
	return &wsNetAddr{network: "fabric-ws", addr: local.String()}
}
func (c *wsNetConn) RemoteAddr() net.Addr {
	remote := c.ws.RemoteAddr()
	return &wsNetAddr{network: "fabric-ws", addr: remote.String()}
}
func (c *wsNetConn) SetDeadline(t time.Time) error {
	if err := c.ws.SetReadDeadline(t); err != nil {
		return err
	}
	return c.ws.SetWriteDeadline(t)
}
func (c *wsNetConn) SetReadDeadline(t time.Time) error  { return c.ws.SetReadDeadline(t) }
func (c *wsNetConn) SetWriteDeadline(t time.Time) error { return c.ws.SetWriteDeadline(t) }

// wsNetAddr is a real net.Addr implementation backed by the WebSocket connection's
// actual local/remote addresses, not a dummy/placeholder.
type wsNetAddr struct {
	network string
	addr    string
}

func (a *wsNetAddr) Network() string { return a.network }
func (a *wsNetAddr) String() string  { return a.addr }

func (p *localProxy) handleConnect(w http.ResponseWriter, r *http.Request) {
	core, err := p.dialProxyWS(r.Host)
	if err != nil {
		http.Error(w, "connect Fabric proxy websocket: "+err.Error(), http.StatusBadGateway)
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		core.Close()
		http.Error(w, "hijack unsupported", http.StatusInternalServerError)
		return
	}
	client, _, err := hj.Hijack()
	if err != nil {
		core.Close()
		return
	}
	_, _ = client.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))
	go proxyCopy(core, client)
	go proxyCopy(client, core)
}

func (p *localProxy) handleHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL == nil || !r.URL.IsAbs() {
		http.Error(w, "proxy requests must use absolute URLs", http.StatusBadRequest)
		return
	}
	addr := r.URL.Host
	if !strings.Contains(addr, ":") {
		if r.URL.Scheme == "https" {
			addr += ":443"
		} else {
			addr += ":80"
		}
	}
	core, err := p.dialProxyWS(addr)
	if err != nil {
		http.Error(w, "connect Fabric proxy websocket: "+err.Error(), http.StatusBadGateway)
		return
	}
	defer core.Close()
	out := r.Clone(r.Context())
	out.RequestURI = ""
	out.Header = out.Header.Clone()
	if err := out.Write(core); err != nil {
		http.Error(w, "write proxy request: "+err.Error(), http.StatusBadGateway)
		return
	}
	resp, err := http.ReadResponse(bufio.NewReader(core), out)
	if err != nil {
		http.Error(w, "read proxy response: "+err.Error(), http.StatusBadGateway)
		return
	}
	defer closeRespBody(resp)
	for k, vals := range resp.Header {
		for _, v := range vals {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

func proxyCopy(dst io.WriteCloser, src io.ReadCloser) {
	defer dst.Close()
	defer src.Close()
	_, _ = io.Copy(dst, src)
}

// ── SAFE CONNECT ORCHESTRATOR ──

func cmdConnect(cfg Config, args []string) {
	mode := "auto"
	cellID := ""
	endpoint := ""
	outDir := "fabric-connect-kit"
	start := false
	port := "51820"
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--mode":
			if i+1 >= len(args) {
				fmt.Fprintln(os.Stderr, "missing --mode value")
				os.Exit(1)
			}
			mode = args[i+1]
			i++
		case "--cell", "--node":
			if i+1 >= len(args) {
				fmt.Fprintln(os.Stderr, "missing --cell value")
				os.Exit(1)
			}
			cellID = args[i+1]
			i++
		case "--endpoint":
			if i+1 >= len(args) {
				fmt.Fprintln(os.Stderr, "missing --endpoint value")
				os.Exit(1)
			}
			endpoint = args[i+1]
			i++
		case "--port":
			if i+1 >= len(args) {
				fmt.Fprintln(os.Stderr, "missing --port value")
				os.Exit(1)
			}
			port = args[i+1]
			i++
		case "--out", "-o":
			if i+1 >= len(args) {
				fmt.Fprintln(os.Stderr, "missing --out value")
				os.Exit(1)
			}
			outDir = args[i+1]
			i++
		case "--start":
			start = true
		case "--install-routes", "--apply-routes":
			fmt.Fprintln(os.Stderr, "Refusing to modify laptop routes from fabric connect. Use the generated WireGuard config/apply script manually after reviewing it.")
			os.Exit(2)
		default:
			fmt.Fprintf(os.Stderr, "Unknown connect flag: %s\n", args[i])
			os.Exit(1)
		}
	}

	nodes, _ := fetchNodes(cfg)
	chosen := pickNode(nodes, cellID)
	if cellID == "" && chosen != nil {
		cellID, _ = chosen["id"].(string)
	}
	if mode == "auto" {
		if endpoint != "" && chosen != nil && strings.EqualFold(fmt.Sprint(chosen["platform"]), "linux") {
			mode = "wireguard"
		} else {
			mode = "proxy"
		}
	}
	if err := os.MkdirAll(outDir, 0700); err != nil {
		fmt.Fprintf(os.Stderr, "create %s: %v\n", outDir, err)
		os.Exit(1)
	}
	proxy := "127.0.0.1:1080"
	coreHost := strings.Split(cfg.CoreAddr, ":")[0]
	if err := writeSafeProxyKit(outDir, proxy, coreHost); err != nil {
		fmt.Fprintf(os.Stderr, "write proxy kit: %v\n", err)
		os.Exit(1)
	}
	plan := map[string]interface{}{
		"mode":                   mode,
		"cell":                   cellID,
		"safe_by_default":        true,
		"laptop_changes_applied": false,
		"kit_dir":                outDir,
		"proxy":                  proxy,
		"proxy_start_command":    "fabric proxy --listen " + proxy,
		"upstream_core":          cfg.BaseURL(),
		"notes": []string{
			"No route, DNS, driver, or system proxy change was applied by this command.",
			"For Modal/gVisor/notebook Cells, use the generated proxy scripts or app-level proxy settings.",
			"For real Linux VPS Cells with root + public UDP, WireGuard gives laptop-wide VPN after you manually activate the generated config.",
		},
	}
	if mode == "wireguard" {
		if cellID == "" || endpoint == "" {
			fmt.Fprintln(os.Stderr, "wireguard mode needs --cell and --endpoint")
			os.Exit(1)
		}
		wgOut := filepath.Join(outDir, "fabric-wg.conf")
		wgArgs := []string{"--cell", cellID, "--endpoint", endpoint, "--port", port, "-o", wgOut}
		if start {
			wgArgs = append(wgArgs, "--start")
		}
		cmdVPNWireGuard(cfg, wgArgs)
		plan["wireguard_config"] = wgOut
		plan["manual_activate"] = "sudo wg-quick up " + wgOut + "  # or import in WireGuard app"
	} else if mode != "proxy" {
		fmt.Fprintf(os.Stderr, "unknown connect mode: %s\n", mode)
		os.Exit(1)
	}
	b, err := json.MarshalIndent(plan, "", "  ")
	if err != nil {
		fmt.Fprintf(os.Stderr, "Warning: could not marshal plan: %v\n", err)
	} else {
		if err := os.WriteFile(filepath.Join(outDir, "plan.json"), b, 0600); err != nil {
			fmt.Fprintf(os.Stderr, "Warning: could not write plan.json: %v\n", err)
		}
	}
	fmt.Println("✅ Fabric safe connect kit written: " + outDir)
	fmt.Println("   No laptop route/DNS/proxy changes were applied.")
	fmt.Println("   See all feature readiness: fabric status")
	fmt.Println("   Start local proxy first: fabric proxy --listen " + proxy)
	fmt.Println("   Proxy test: curl -x http://" + proxy + " https://api.ipify.org")
	fmt.Println("   Windows apply: powershell -ExecutionPolicy Bypass -File " + filepath.Join(outDir, "enable-proxy.ps1"))
	fmt.Println("   Windows rollback: powershell -ExecutionPolicy Bypass -File " + filepath.Join(outDir, "disable-proxy.ps1"))
}

// ── BOND CONNECT (Phase 1) ──
// fabric connect <url> <token> [route] [iface] [auto]
//
// Positional args:
//   url     — server address (host:port or ws[s]://...)
//   token   — 32-byte hex authentication token
//   route   — (optional) route hint for this connection
//   iface   — (optional) network interface to bind
//   auto    — (optional) "auto" enables device auto-detection
//
// No flags. Pure positional for minimum typing.
//
// Creates a userspace tunnel bond (no kernel modules, no root).
func cmdBondConnect(cfg Config, args []string) {
	if len(args) < 2 {
		fmt.Println("Usage: fabric connect <url> <token> [route] [iface] [auto]")
		fmt.Println("")
		fmt.Println("  url     — VPS server address (host:port or ws[s]://host)")
		fmt.Println("  token   — 32-byte hex authentication token")
		fmt.Println("  route   — (optional) route hint for connection")
		fmt.Println("  iface   — (optional) network interface to bind")
		fmt.Println("  auto    — (optional) if 'auto', auto-detect device mode")
		fmt.Println("")
		fmt.Println("  Examples:")
		fmt.Println("    fabric connect vps.example.com:37893 abc123...")
		fmt.Println("    fabric connect wss://hub.fabric.dev/connect abc123...")
		fmt.Println("    fabric connect 10.0.0.1:37893 abc123... auto")
		os.Exit(1)
	}

	url := args[0]
	token := args[1]
	_ = "" // route hint (reserved for future use)
	if len(args) > 2 && !strings.EqualFold(args[2], "auto") {
		_ = args[2] // route hint
	}
	autoMode := false
	for i := 2; i < len(args); i++ {
		if strings.EqualFold(args[i], "auto") {
			autoMode = true
		}
	}

	// Validate token format (32 bytes = 64 hex chars).
	if len(token) != 64 {
		fmt.Fprintf(os.Stderr, "Error: token must be 32 bytes (64 hex characters)\n")
		os.Exit(1)
	}
	if _, err := hexDecodeString(token); err != nil {
		fmt.Fprintf(os.Stderr, "Error: invalid token (not valid hex): %v\n", err)
		os.Exit(1)
	}

	// Determine mode.
	mode := "tunnel"
	if strings.HasPrefix(url, "ws") || strings.HasPrefix(url, "http") {
		mode = "proxy"
	} else if autoMode {
		// On Windows without admin, default to proxy mode.
		if os.PathSeparator == '\\' {
			mode = "proxy"
		}
		fmt.Printf("🔍 Auto-detecting mode for %s...\n", url)
	}

	fmt.Printf("🔗 Fabric connect: %s mode\n", mode)
	fmt.Println(strings.Repeat("─", 40))

	if mode == "tunnel" {
		fmt.Printf("   Starting userspace tunnel bond to %s...\n", url)
		fmt.Println("   (No kernel modules, no root required)")

		b, err := bond.Connect(url, token)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: bond connect: %v\n", err)
			fmt.Println("   Falling back to SOCKS5 proxy mode...")
			mode = "proxy"
		} else {
			fmt.Printf("✅ Tunnel bond active on UDP port %d\n", b.Port())
			fmt.Printf("   Peers: %d\n", b.PeerCount())
			fmt.Println("")
			fmt.Println("   Configure your browser/system proxy to:")
			fmt.Printf("   SOCKS5 127.0.0.1:1080 (or use fabric proxy --bandwidth)\n")
			fmt.Println("")
			fmt.Println("   Press Ctrl+C to stop.")

			// Save config for reconnection.
			if err := saveBondConfig(url, token); err != nil {
				fmt.Fprintf(os.Stderr, "   Warning: could not save config: %v\n", err)
			}

			// Block until interrupted.
			sig := make(chan os.Signal, 1)
			signal.Notify(sig, os.Interrupt)
			<-sig
			fmt.Println("\nShutting down...")
			b.Stop()
			return
		}
	}

	// Proxy mode fallback.
	if mode == "proxy" {
		fmt.Println("   Starting SOCKS5 proxy (bandwidth aggregation mode)...")
		fmt.Println("   (No routes, DNS, or system proxy changed)")

		listen := "127.0.0.1:1080"
		p := &bandwidthProxy{cfg: cfg}
		p.init()
		fmt.Printf("🌐 Bandwidth proxy listening on http://%s\n", listen)
		fmt.Printf("   Aggregating %d cell(s)\n", len(p.backends))
		if err := http.ListenAndServe(listen, p); err != nil {
			fmt.Fprintf(os.Stderr, "Proxy failed: %v\n", err)
			os.Exit(1)
		}
	}
}

// hexDecodeString validates and decodes a hex string.
func hexDecodeString(s string) ([]byte, error) {
	if len(s)%2 != 0 {
		return nil, fmt.Errorf("odd length")
	}
	b := make([]byte, len(s)/2)
	for i := 0; i < len(s); i += 2 {
		high := fromHexChar(s[i])
		low := fromHexChar(s[i+1])
		if high < 0 || low < 0 {
			return nil, fmt.Errorf("invalid hex at position %d", i)
		}
		b[i/2] = byte(high<<4 | low)
	}
	return b, nil
}

func fromHexChar(c byte) int {
	switch {
	case '0' <= c && c <= '9':
		return int(c - '0')
	case 'a' <= c && c <= 'f':
		return int(c - 'a' + 10)
	case 'A' <= c && c <= 'F':
		return int(c - 'A' + 10)
	default:
		return -1
	}
}

// saveBondConfig saves the bond URL and token for reconnection.
func saveBondConfig(url, token string) error {
	configDir := filepath.Join(userHomeDir(), ".fabric")
	if err := os.MkdirAll(configDir, 0700); err != nil {
		return err
	}

	cfg := map[string]string{
		"url":   url,
		"token": token,
	}
	b, _ := json.MarshalIndent(cfg, "", "  ")
	return os.WriteFile(filepath.Join(configDir, "connect.json"), b, 0600)
}

func userHomeDir() string {
	if h := os.Getenv("HOME"); h != "" {
		return h
	}
	if h := os.Getenv("USERPROFILE"); h != "" {
		return h
	}
	return "."
}

func fetchNodes(cfg Config) ([]map[string]interface{}, error) {
	resp, err := doRequest(cfg, "GET", "/api/nodes", nil)
	if err != nil {
		return nil, err
	}
	defer closeRespBody(resp)
	var nodes []map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&nodes); err != nil {
		return nil, err
	}
	return nodes, nil
}

func pickNode(nodes []map[string]interface{}, preferred string) map[string]interface{} {
	for _, n := range nodes {
		id, _ := n["id"].(string)
		status := strings.ToLower(fmt.Sprint(n["status"]))
		if preferred != "" && id != preferred {
			continue
		}
		if status == "alive" || status == "overloaded" || status == "StatusAlive" {
			return n
		}
	}
	if preferred == "" && len(nodes) > 0 {
		return nodes[0]
	}
	return nil
}

func writeSafeProxyKit(dir, proxy, coreHost string) error {
	bypass := "localhost;127.0.0.1;<local>;" + coreHost + ";*.sryze.cc;*.trycloudflare.com;*.cloudflare.com;*.cloudflared.com"
	enablePS := fmt.Sprintf(`$ErrorActionPreference = 'Stop'
$RegPath = 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Internet Settings'
$Snapshot = Join-Path $PSScriptRoot 'proxy-before.json'
Get-ItemProperty -Path $RegPath -Name ProxyEnable,ProxyServer,ProxyOverride -ErrorAction SilentlyContinue |
  Select-Object ProxyEnable,ProxyServer,ProxyOverride |
  ConvertTo-Json | Set-Content -Encoding UTF8 $Snapshot
Set-ItemProperty -Path $RegPath -Name ProxyEnable -Type DWord -Value 1
Set-ItemProperty -Path $RegPath -Name ProxyServer -Type String -Value 'http=%s;https=%s'
Set-ItemProperty -Path $RegPath -Name ProxyOverride -Type String -Value '%s'
Write-Host 'Fabric user proxy enabled: %s'
Write-Host 'Rollback: powershell -ExecutionPolicy Bypass -File disable-proxy.ps1'
`, proxy, proxy, bypass, proxy)
	disablePS := `$ErrorActionPreference = 'Stop'
$RegPath = 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Internet Settings'
$Snapshot = Join-Path $PSScriptRoot 'proxy-before.json'
if (Test-Path $Snapshot) {
  $s = Get-Content $Snapshot | ConvertFrom-Json
  if ($null -ne $s.ProxyEnable) { Set-ItemProperty -Path $RegPath -Name ProxyEnable -Type DWord -Value ([int]$s.ProxyEnable) } else { Set-ItemProperty -Path $RegPath -Name ProxyEnable -Type DWord -Value 0 }
  if ($s.ProxyServer) { Set-ItemProperty -Path $RegPath -Name ProxyServer -Type String -Value $s.ProxyServer }
  if ($s.ProxyOverride) { Set-ItemProperty -Path $RegPath -Name ProxyOverride -Type String -Value $s.ProxyOverride }
  Write-Host 'Previous proxy settings restored.'
} else {
  Set-ItemProperty -Path $RegPath -Name ProxyEnable -Type DWord -Value 0
  Write-Host 'Proxy disabled (no snapshot found).'
}
`
	envSH := fmt.Sprintf("#!/usr/bin/env sh\n# Source this file for app-level proxy only; it does not change system routes.\nexport http_proxy=http://%s\nexport https_proxy=http://%s\nexport HTTP_PROXY=$http_proxy\nexport HTTPS_PROXY=$https_proxy\necho 'Fabric app proxy env active for this shell: %s'\n", proxy, proxy, proxy)
	if err := os.WriteFile(filepath.Join(dir, "enable-proxy.ps1"), []byte(enablePS), 0600); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "disable-proxy.ps1"), []byte(disablePS), 0600); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "proxy-env.sh"), []byte(envSH), 0600); err != nil {
		return err
	}
	return nil
}

// ── VPN / DIRECT TUNNEL ──

func cmdVPN(cfg Config, args []string) {
	if len(args) < 1 {
		fmt.Println("Usage: fabric vpn status | fabric vpn wireguard --cell <id> --endpoint <host> [--start] [-o file]")
		os.Exit(1)
	}
	switch args[0] {
	case "status":
		resp, err := doRequest(cfg, "GET", "/api/tunnel/direct/status", nil)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		defer closeRespBody(resp)
		var result map[string]interface{}
		if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
			fmt.Fprintf(os.Stderr, "Error decoding VPN status: %v\n", err)
			os.Exit(1)
		}
		printJSON(result)
	case "wireguard", "wg":
		cmdVPNWireGuard(cfg, args[1:])
	default:
		fmt.Printf("Unknown vpn command: %s\n", args[0])
		os.Exit(1)
	}
}

func cmdVPNWireGuard(cfg Config, args []string) {
	req := map[string]interface{}{}
	outPath := "fabric-wg.conf"
	start := false
	preflight := false
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--cell", "--node":
			if i+1 >= len(args) {
				fmt.Fprintln(os.Stderr, "missing --cell value")
				os.Exit(1)
			}
			req["node_id"] = args[i+1]
			i++
		case "--endpoint":
			if i+1 >= len(args) {
				fmt.Fprintln(os.Stderr, "missing --endpoint value")
				os.Exit(1)
			}
			req["endpoint"] = args[i+1]
			i++
		case "--port":
			if i+1 >= len(args) {
				fmt.Fprintln(os.Stderr, "missing --port value")
				os.Exit(1)
			}
			var port int
			if _, err := fmt.Sscanf(args[i+1], "%d", &port); err != nil {
				fmt.Fprintf(os.Stderr, "invalid --port value: %v\n", err)
				os.Exit(1)
			}
			req["listen_port"] = port
			i++
		case "--interface":
			if i+1 >= len(args) {
				fmt.Fprintln(os.Stderr, "missing --interface value")
				os.Exit(1)
			}
			req["interface"] = args[i+1]
			i++
		case "--client-address":
			if i+1 >= len(args) {
				fmt.Fprintln(os.Stderr, "missing --client-address value")
				os.Exit(1)
			}
			req["client_address"] = args[i+1]
			i++
		case "--dns":
			if i+1 >= len(args) {
				fmt.Fprintln(os.Stderr, "missing --dns value")
				os.Exit(1)
			}
			req["dns"] = args[i+1]
			i++
		case "--allowed-ips":
			if i+1 >= len(args) {
				fmt.Fprintln(os.Stderr, "missing --allowed-ips value")
				os.Exit(1)
			}
			req["allowed_ips"] = args[i+1]
			i++
		case "-o", "--out", "--output":
			if i+1 >= len(args) {
				fmt.Fprintln(os.Stderr, "missing output path")
				os.Exit(1)
			}
			outPath = args[i+1]
			i++
		case "--start", "--apply":
			start = true
		case "--preflight", "--check":
			preflight = true
		default:
			fmt.Fprintf(os.Stderr, "Unknown wireguard flag: %s\n", args[i])
			os.Exit(1)
		}
	}
	if req["node_id"] == nil {
		fmt.Fprintln(os.Stderr, "--cell <cell-id> is required")
		os.Exit(1)
	}
	endpoint := "/api/tunnel/wireguard/plan"
	if preflight {
		endpoint = "/api/tunnel/wireguard/preflight"
	} else if start {
		endpoint = "/api/tunnel/wireguard/start"
	}
	resp, err := doRequest(cfg, "POST", endpoint, req)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	defer closeRespBody(resp)
	var result map[string]interface{}
	json.NewDecoder(resp.Body).Decode(&result)
	if preflight {
		printJSON(result)
		if resp.StatusCode >= 400 || result["ok"] == false {
			os.Exit(1)
		}
		return
	}
	if resp.StatusCode >= 400 || result["ok"] == false {
		printJSON(result)
		os.Exit(1)
	}
	conf := ""
	if raw, ok := result["client_config"].(string); ok {
		conf = raw
	}
	if conf == "" {
		if plan, ok := result["plan"].(map[string]interface{}); ok {
			conf, _ = plan["client_config"].(string)
		}
	}
	if conf == "" {
		printJSON(result)
		return
	}
	if err := os.WriteFile(outPath, []byte(conf), 0600); err != nil {
		fmt.Fprintf(os.Stderr, "write %s: %v\n", outPath, err)
		os.Exit(1)
	}
	if start {
		fmt.Printf("✅ WireGuard gateway configured and server-side verified. Client config written: %s\n", outPath)
		if verify, ok := result["verify_output"].(string); ok && strings.TrimSpace(verify) != "" {
			fmt.Println("Server verify:")
			fmt.Println(strings.TrimSpace(verify))
		}
		fmt.Println("Activate it with WireGuard app or: sudo wg-quick up " + outPath)
	} else {
		fmt.Printf("✅ WireGuard client config planned: %s\n", outPath)
		fmt.Println("Run again with --start to configure the Cell gateway.")
	}
}

// ── RUN ──

func cmdRun(cfg Config, args []string) {
	if len(args) < 1 {
		fmt.Println("Usage: fabric run <command> [--budget N] [--deadline TIME] [--gpu] [--cores N] [--ram GB] [--cell id] [--notebook]")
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
		defer closeRespBody(resp)
		var result map[string]interface{}
		if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
			fmt.Fprintf(os.Stderr, "Error decoding blueprint execution response: %v\n", err)
			os.Exit(1)
		}
		printJSON(result)
		return
	}

	// Parse flags
	budget := 0.0
	deadline := ""
	gpu := false
	cores := 0.0
	ramGB := 0.0
	cellID := ""
	notebook := false
	goal := "run"

	cmdArgs := args
	commandParts := []string{}
	for i := 0; i < len(cmdArgs); i++ {
		switch cmdArgs[i] {
		case "--budget":
			if i+1 < len(cmdArgs) {
				if _, err := fmt.Sscanf(cmdArgs[i+1], "%f", &budget); err != nil {
					fmt.Fprintf(os.Stderr, "invalid --budget value: %v\n", err)
					os.Exit(1)
				}
				i++
			}
		case "--deadline":
			if i+1 < len(cmdArgs) {
				deadline = cmdArgs[i+1]
				i++
			}
		case "--gpu":
			gpu = true
		case "--cores", "--cpu":
			if i+1 >= len(cmdArgs) {
				fmt.Fprintln(os.Stderr, "missing --cores value")
				os.Exit(1)
			}
			if _, err := fmt.Sscanf(cmdArgs[i+1], "%f", &cores); err != nil || cores <= 0 {
				fmt.Fprintf(os.Stderr, "invalid --cores value: %s\n", cmdArgs[i+1])
				os.Exit(1)
			}
			i++
		case "--ram", "--memory":
			if i+1 >= len(cmdArgs) {
				fmt.Fprintln(os.Stderr, "missing --ram value")
				os.Exit(1)
			}
			if _, err := fmt.Sscanf(cmdArgs[i+1], "%f", &ramGB); err != nil || ramGB <= 0 {
				fmt.Fprintf(os.Stderr, "invalid --ram value: %s\n", cmdArgs[i+1])
				os.Exit(1)
			}
			i++
		case "--cell", "--node":
			if i+1 >= len(cmdArgs) {
				fmt.Fprintln(os.Stderr, "missing --cell value")
				os.Exit(1)
			}
			cellID = cmdArgs[i+1]
			i++
		case "--notebook", "--colab", "--jupyter":
			notebook = true
		case "--serve", "--deploy":
			goal = "serve"
		case "--train":
			goal = "train"
		default:
			commandParts = append(commandParts, cmdArgs[i])
		}
	}

	command := strings.TrimSpace(strings.Join(commandParts, " "))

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
	resources := map[string]interface{}{}
	if cores > 0 {
		resources["cores"] = cores
	}
	if ramGB > 0 {
		resources["ram_gb"] = ramGB
	}
	if notebook {
		resources["notebook"] = true
		intent["placement"] = "notebook_preferred"
	}
	if cellID != "" {
		intent["cell_id"] = cellID
		intent["placement"] = "pinned"
	}
	if len(resources) > 0 {
		intent["resources"] = resources
	}

	resp, err := doRequest(cfg, "POST", "/api/intents", intent)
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
	id, _ := result["id"].(string)
	if id != "" {
		// Server auto-executes after creation via POST /api/intents.
		// We poll for completion instead of double-executing.
		deadline := time.Now().Add(2 * time.Minute)
		for time.Now().Before(deadline) {
			time.Sleep(1 * time.Second)
			getResp, err := doRequest(cfg, "GET", "/api/intents/"+id, nil)
			if err != nil {
				continue
			}
			var current map[string]interface{}
			json.NewDecoder(getResp.Body).Decode(&current)
			getResp.Body.Close()
			status, _ := current["status"].(string)
			if status == "completed" || status == "failed" || status == "cancelled" {
				printJSON(current)
				if status != "completed" {
					os.Exit(1)
				}
				return
			}
		}
		result["execution"] = map[string]interface{}{"status": "still_running", "intent_id": id}
	}
	printJSON(result)
}

// ── BLUEPRINT ──

func cmdBlueprint(cfg Config, args []string) {
	if len(args) < 1 {
		fmt.Println("Usage: fabric blueprint [create|list|get|execute|delete]")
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
		defer closeRespBody(resp)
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
		defer closeRespBody(resp)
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
		defer closeRespBody(resp)
		var result map[string]interface{}
		json.NewDecoder(resp.Body).Decode(&result)
		if errMsg, ok := result["error"]; ok {
			fmt.Fprintf(os.Stderr, "Error: %v\n", errMsg)
			os.Exit(1)
		}
		printJSON(result)

	case "execute":
		if len(args) < 2 {
			fmt.Println("Usage: fabric blueprint execute <id>")
			os.Exit(1)
		}
		resp, err := doRequest(cfg, "POST", "/api/blueprints/"+args[1]+"/execute", nil)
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
		fmt.Printf("✅ Blueprint %s submitted for execution. Intent: %s\n", args[1], result["intent_id"])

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
		defer closeRespBody(resp)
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
		defer closeRespBody(resp)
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
		defer closeRespBody(resp)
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
		defer closeRespBody(resp)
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
		defer closeRespBody(resp)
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

// ── FLEET ──

func cmdFleet(cfg Config, args []string) {
	if len(args) < 1 {
		fmt.Println("Usage: fabric fleet <subcommand>")
		fmt.Println("")
		fmt.Println("Subcommands:")
		fmt.Println("  upgrade            Upgrade all connected cells (no SSH required)")
		fmt.Println("  tunnel             Show bandwidth aggregation pool / proxy info")
		fmt.Println("  status             Show comprehensive fleet health")
		fmt.Println("  deploy-watchdog    Deploy crash-recovery watchdog on all cells")
		os.Exit(1)
	}

	switch args[0] {
	case "upgrade", "update", "deploy":
		cmdFleetUpgrade(cfg, args[1:])
	case "tunnel", "proxy", "bandwidth":
		cmdFleetTunnel(cfg)
	case "status", "health", "info":
		cmdFleetStatus(cfg)
	case "deploy-watchdog", "watchdog":
		cmdFleetWatchdog(cfg, args[1:])
	default:
		fmt.Printf("Unknown fleet subcommand: %s\n", args[0])
		fmt.Println("Valid subcommands: upgrade, tunnel, status, deploy-watchdog")
		os.Exit(1)
	}
}

func cmdFleetUpgrade(cfg Config, args []string) {
	// Parse optional flags
	targetNodes := []string{}
	customURL := ""
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--node", "-n":
			if i+1 < len(args) {
				targetNodes = append(targetNodes, args[i+1])
				i++
			}
		case "--url":
			if i+1 < len(args) {
				customURL = args[i+1]
				i++
			}
		case "--help", "-h":
			fmt.Println("Usage: fabric fleet upgrade [flags]")
			fmt.Println("")
			fmt.Println("Upgrade all connected cells to the latest binary. No SSH required.")
			fmt.Println("")
			fmt.Println("Flags:")
			fmt.Println("  --node, -n <id>     Upgrade specific cell (can repeat)")
			fmt.Println("  --url <url>         Custom binary download URL")
			fmt.Println("  --help, -h          Show this help")
			return
		}
	}

	fmt.Print("🚀 Fleet upgrade initiated...\n\n")

	// Build request body
	body := map[string]interface{}{}
	if len(targetNodes) > 0 {
		body["nodes"] = targetNodes
	}
	if customURL != "" {
		body["url"] = customURL
	}

	bodyJSON, _ := json.Marshal(body)
	resp, err := doRequest(cfg, "POST", "/api/fleet/upgrade", bytes.NewReader(bodyJSON))
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	defer closeRespBody(resp)

	var result map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		fmt.Fprintf(os.Stderr, "Error decoding response: %v\n", err)
		os.Exit(1)
	}

	if !result["success"].(bool) {
		if errMsg, ok := result["error"].(string); ok {
			fmt.Fprintf(os.Stderr, "❌ %s\n", errMsg)
		} else {
			fmt.Fprintf(os.Stderr, "❌ Fleet upgrade failed\n")
		}
		os.Exit(1)
	}

	total := int(result["total"].(float64))
	succeeded := int(result["succeeded"].(float64))
	failed := int(result["failed"].(float64))
	allUpgraded := result["all_upgraded"].(bool)

	fmt.Printf("  Total cells targeted: %d\n", total)
	fmt.Printf("  Upgraded:             %d ✅\n", succeeded)
	if failed > 0 {
		fmt.Printf("  Failed:               %d ❌\n", failed)
	}
	fmt.Println()

	// Show per-cell results
	if rawResults, ok := result["results"]; ok {
		if results, ok := rawResults.([]interface{}); ok {
			fmt.Printf("%-30s %-10s  %s\n", "CELL", "STATUS", "OUTPUT")
			fmt.Println(strings.Repeat("─", 90))
			for _, r := range results {
				if rmap, ok := r.(map[string]interface{}); ok {
					nodeID, _ := rmap["node_id"].(string)
					suc, _ := rmap["success"].(bool)
					output, _ := rmap["output"].(string)
					statusStr := "✅"
					if !suc {
						statusStr = "❌"
					}
					shortID := nodeID
					if len(shortID) > 28 {
						shortID = shortID[:28] + ".."
					}
					preview := output
					if len(preview) > 60 {
						preview = preview[:60] + "..."
					}
					fmt.Printf("%-30s %-10s %s\n", shortID, statusStr, strings.ReplaceAll(preview, "\n", " "))
				}
			}
		}
	}
	fmt.Println()

	// Post-upgrade: deploy watchdog if all upgraded
	if allUpgraded {
		fmt.Println("✅ All cells upgraded! Deploying watchdog for crash auto-recovery...")
		cmdFleetWatchdog(cfg, []string{})
		fmt.Println()
		fmt.Println("📡 Tunnel info — cells acting as bandwidth pool:")
		cmdFleetTunnel(cfg)
		fmt.Println()
		fmt.Println("✅ Fleet upgrade complete. Cells will auto-restart with new binary.")
	} else {
		fmt.Println("⚠️  Some cells failed. Check logs with `fabric doctor`.")
		fmt.Println("   Retry: fabric fleet upgrade")
	}
}

func cmdFleetTunnel(cfg Config) {
	resp, err := doRequest(cfg, "GET", "/api/fleet/tunnel", nil)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		return
	}
	defer closeRespBody(resp)

	var nodes []map[string]interface{}
	json.NewDecoder(resp.Body).Decode(&nodes)

	if len(nodes) == 0 {
		fmt.Println("  No active cells in tunnel pool.")
		return
	}

	fmt.Printf("  %-25s %-18s %-10s %-6s %s\n", "CELL", "ADDRESS", "PLATFORM", "PROXY", "STATUS")
	fmt.Printf("  %s\n", strings.Repeat("─", 75))
	for _, n := range nodes {
		id, _ := n["node_id"].(string)
		addr, _ := n["address"].(string)
		platform, _ := n["platform"].(string)
		proxyPort := 0
		if p, ok := n["proxy_port"].(float64); ok {
			proxyPort = int(p)
		}
		status, _ := n["status"].(string)
		shortID := id
		if len(shortID) > 23 {
			shortID = shortID[:23] + ".."
		}
		fmt.Printf("  %-25s %-18s %-10s :%-5d %s\n", shortID, addr, platform, proxyPort, status)
	}
}

func cmdFleetStatus(cfg Config) {
	resp, err := doRequest(cfg, "GET", "/api/nodes", nil)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	defer closeRespBody(resp)

	var nodes []map[string]interface{}
	json.NewDecoder(resp.Body).Decode(&nodes)

	alive := 0
	linux := 0
	windows := 0
	recovering := 0
	crashed := 0

	for _, n := range nodes {
		status, _ := n["status"].(string)
		status = strings.ToLower(status)
		platform, _ := n["platform"].(string)
		switch status {
		case "alive", "overloaded":
			alive++
			if strings.Contains(strings.ToLower(platform), "linux") {
				linux++
			} else if strings.Contains(strings.ToLower(platform), "windows") {
				windows++
			}
		case "recovering":
			recovering++
		case "crashed":
			crashed++
		}
	}

	fmt.Println("📊 Fleet Status")
	fmt.Println(strings.Repeat("─", 40))
	fmt.Printf("  Total cells:     %d\n", len(nodes))
	fmt.Printf("  Alive:           %d ✅\n", alive)
	fmt.Printf("    ├ Linux:       %d\n", linux)
	fmt.Printf("    └ Windows:     %d\n", windows)
	if recovering > 0 {
		fmt.Printf("  Recovering:      %d ⚠️\n", recovering)
	}
	if crashed > 0 {
		fmt.Printf("  Crashed:         %d ❌\n", crashed)
	}
	fmt.Println()

	// Show tunnel info
	fmt.Println("🌐 Bandwidth Tunnel Pool:")
	cmdFleetTunnel(cfg)
}

func cmdFleetWatchdog(cfg Config, args []string) {
	customURL := ""
	for i := 0; i < len(args); i++ {
		if args[i] == "--url" && i+1 < len(args) {
			customURL = args[i+1]
			i++
		}
	}

	resp, err := doRequest(cfg, "GET", "/api/nodes", nil)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		return
	}
	defer closeRespBody(resp)

	var nodes []map[string]interface{}
	json.NewDecoder(resp.Body).Decode(&nodes)

	targets := []string{}
	for _, n := range nodes {
		status, _ := n["status"].(string)
		if status == "alive" || status == "overloaded" {
			if id, ok := n["id"].(string); ok {
				targets = append(targets, id)
			}
		}
	}

	if len(targets) == 0 {
		fmt.Println("  No alive cells to deploy watchdog.")
		return
	}

	fmt.Printf("🐕 Deploying watchdog on %d cell(s)...\n", len(targets))

	body := map[string]interface{}{
		"nodes":  targets,
		"action": "deploy_watchdog",
	}
	if customURL != "" {
		body["url"] = customURL
	}

	bodyJSON, _ := json.Marshal(body)
	resp, err = doRequest(cfg, "POST", "/api/fleet/upgrade", bytes.NewReader(bodyJSON))
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		return
	}
	defer closeRespBody(resp)

	var result map[string]interface{}
	json.NewDecoder(resp.Body).Decode(&result)

	if ok, _ := result["success"].(bool); ok {
		succeeded := int(result["succeeded"].(float64))
		fmt.Printf("  ✅ Watchdog deployed on %d/%d cells\n", succeeded, len(targets))
	} else {
		fmt.Printf("  ❌ Watchdog deployment failed: %v\n", result["error"])
	}
}

// ── LIST ──

func cmdList(cfg Config) {
	resp, err := doRequest(cfg, "GET", "/api/nodes", nil)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	defer closeRespBody(resp)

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

// ── INSPECT ──

func cmdInspect(cfg Config, args []string) {
	target := "reservoir"
	if len(args) > 0 {
		target = args[0]
	}

	switch target {
	case "reservoir":
		// Live resource pool visualization — Reservoir View
		resp, err := doRequest(cfg, "GET", "/api/reservoir", nil)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		defer closeRespBody(resp)
		var result map[string]interface{}
		json.NewDecoder(resp.Body).Decode(&result)

		reservoir, _ := result["reservoir"].(map[string]interface{})
		nodesRaw, _ := result["nodes"].([]interface{})

		fmt.Println("\U0001f4e1 Resource Reservoir")
		fmt.Println(strings.Repeat("\u2500", 50))
		if reservoir != nil {
			if alive, ok := reservoir["alive_nodes"].(float64); ok {
				fmt.Printf("Alive Cells:   %.0f\n", alive)
			}
			if total, ok := reservoir["total_nodes"].(float64); ok {
				fmt.Printf("Total Cells:   %.0f\n", total)
			}
			if crashed, ok := reservoir["crashed_nodes"].(float64); ok {
				fmt.Printf("Crashed Cells: %.0f\n", crashed)
			}
			fmt.Println()
			fmt.Println("  Aggregate Capacity")
			fmt.Println(strings.Repeat("\u2500", 50))
			if cpu, ok := reservoir["total_cpu_cores"].(float64); ok {
				fmt.Printf("    CPU Cores:   %.1f\n", cpu)
			}
			if ram, ok := reservoir["total_ram_gb"].(float64); ok {
				fmt.Printf("    RAM:         %.1f GB\n", ram)
			}
			if disk, ok := reservoir["total_disk_gb"].(float64); ok {
				fmt.Printf("    Disk:        %.0f GB\n", disk)
			}
			if gpus, ok := reservoir["total_gpus"].(float64); ok {
				fmt.Printf("    GPUs:        %.0f\n", gpus)
			}
			if bw, ok := reservoir["total_bw_gb"].(float64); ok {
				fmt.Printf("    Bandwidth:   %.0f GB\n", bw)
			}
			if models, ok := reservoir["gpu_models"].([]interface{}); ok && len(models) > 0 {
				fmt.Printf("    GPU Models:  %v\n", strings.Join(func() []string {
					out := make([]string, len(models))
					for i, m := range models {
						out[i] = fmt.Sprintf("%v", m)
					}
					return out
				}(), ", "))
			}
			if fn, ok := reservoir["full_nodes"].(float64); ok {
				fmt.Printf("    Full nodes:  %.0f\n", fn)
			}
			if cn, ok := reservoir["cpu_nodes"].(float64); ok && cn > 0 {
				fmt.Printf("    CPU nodes:   %.0f\n", cn)
			}
			if gn, ok := reservoir["gpu_nodes"].(float64); ok && gn > 0 {
				fmt.Printf("    GPU nodes:   %.0f\n", gn)
			}
		}

		if len(nodesRaw) > 0 {
			fmt.Println()
			fmt.Println("  Cell Details")
			fmt.Println(strings.Repeat("\u2500", 90))
			fmt.Printf("%-22s %-14s %-12s %-10s %-8s %-8s %-8s %s\n",
				"NODE ID", "GROUP", "STATUS", "OFFERING", "CPU", "RAM", "DISK", "GPU")
			fmt.Println(strings.Repeat("\u2500", 90))
			for _, raw := range nodesRaw {
				n, _ := raw.(map[string]interface{})
				id, _ := n["id"].(string)
				group, _ := n["group"].(string)
				status, _ := n["status"].(string)
				offering, _ := n["offering_type"].(string)
				cpu, _ := n["cpu_usage"].(float64)
				ramTotal, _ := n["ram_total"].(float64)
				diskTotal, _ := n["disk_total"].(float64)
				gpus, _ := n["gpus"].(float64)

				if len(id) > 20 {
					id = id[:20]
				}
				if len(group) > 12 {
					group = group[:12]
				}
				if len(offering) > 8 {
					offering = offering[:8]
				}
				cpuStr := fmt.Sprintf("%.0f%%", cpu)
				ramStr := fmt.Sprintf("%.0fGB", ramTotal)
				diskStr := fmt.Sprintf("%.0fGB", diskTotal)
				gpuStr := fmt.Sprintf("%.0f", gpus)
				if gpus == 0 {
					gpuStr = "-"
				}
				fmt.Printf("%-22s %-14s %-12s %-10s %-8s %-8s %-8s %s\n",
					id, group, status, offering, cpuStr, ramStr, diskStr, gpuStr)
			}
		} else {
			fmt.Println()
			fmt.Println("No Cells connected.")
		}

	case "knowledge":
		// Query Knowledge Fabric stats
		resp, err := doRequest(cfg, "GET", "/api/knowledgefabric/stats", nil)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		defer closeRespBody(resp)
		var result map[string]interface{}
		json.NewDecoder(resp.Body).Decode(&result)
		fmt.Println("\U0001f4da Knowledge Fabric Reservoir")
		fmt.Println(strings.Repeat("\u2500", 40))
		if peers, ok := result["peers"].(float64); ok {
			fmt.Printf("Peers:          %.0f\n", peers)
		}
		if sizeFloat, ok := result["store_size"].(float64); ok {
			fmt.Printf("Store entries:  %.0f\n", sizeFloat)
		} else if size, ok := result["store_size"].(int); ok {
			fmt.Printf("Store entries:  %d\n", size)
		}
		if rec, ok := result["recent_knowledge"].([]interface{}); ok {
			fmt.Printf("Recent knowledge items:\n")
			for _, r := range rec {
				if m, ok := r.(map[string]interface{}); ok {
					fmt.Printf("  • %s/%s: %v\n", m["domain"], m["key"], m["value"])
				}
			}
		}

	case "capability", "graph", "cells":
		resp, err := doRequest(cfg, "GET", "/api/livingcap/cells", nil)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		defer closeRespBody(resp)
		var cells []map[string]interface{}
		json.NewDecoder(resp.Body).Decode(&cells)
		fmt.Println("🔧 Living Capability Graph")
		fmt.Println(strings.Repeat("─", 60))
		for _, c := range cells {
			id, _ := c["id"].(string)
			provider, _ := c["provider"].(string)
			uptime, _ := c["uptime_pct"].(float64)
			cpu, _ := c["avg_cpu_pct"].(float64)
			ram, _ := c["avg_ram_pct"].(float64)
			cost, _ := c["actual_cost_per_hour"].(float64)
			fmt.Printf("  %s (%s) — uptime=%.1f%% cpu=%.0f%% ram=%.0f%% $%.4f/hr\n",
				id[:min(len(id), 16)], provider, uptime, cpu, ram, cost)
		}

	case "genome", "genomes":
		resp, err := doRequest(cfg, "GET", "/api/genomes/stats", nil)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		defer closeRespBody(resp)
		var result map[string]interface{}
		json.NewDecoder(resp.Body).Decode(&result)
		fmt.Println("🧬 Execution Genome Registry")
		fmt.Println(strings.Repeat("─", 40))
		if count, ok := result["total_genomes"].(float64); ok {
			fmt.Printf("Genomes tracked: %.0f\n", count)
		}
		if execs, ok := result["total_executions"].(float64); ok {
			fmt.Printf("Total executions: %.0f\n", execs)
		}
		if genomes, ok := result["genomes"].([]interface{}); ok {
			for _, g := range genomes {
				if m, ok := g.(map[string]interface{}); ok {
					id, _ := m["workload_id"].(string)
					wt, _ := m["workload_type"].(string)
					ec, _ := m["exec_count"].(float64)
					sr, _ := m["success_rate"].(float64)
					fmt.Printf("  %s [%s] — %d execs, %.0f%% success\n",
						id[:min(len(id), 12)], wt, int(ec), sr)
				}
			}
		}

	case "health", "status":
		resp, err := doRequest(cfg, "GET", "/api/health", nil)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		defer closeRespBody(resp)
		var result map[string]interface{}
		json.NewDecoder(resp.Body).Decode(&result)
		fmt.Println("💚 System Health")
		fmt.Println(strings.Repeat("─", 40))
		printJSON(result)

	default:
		fmt.Printf("Unknown inspect target: %s\n", target)
		fmt.Println("Available: reservoir, capability, genome, health")
		os.Exit(1)
	}
}

// ── OPEN NOTEBOOK ──

func cmdOpen(cfg Config, args []string) {
	if len(args) < 1 {
		fmt.Println("Usage: fabric open notebook <name> [--provider p] [--gpu]")
		os.Exit(1)
	}

	name := args[0]
	provider := ""
	gpu := false
	for i := 1; i < len(args); i++ {
		switch args[i] {
		case "--provider":
			if i+1 < len(args) {
				provider = args[i+1]
				i++
			}
		case "--gpu":
			gpu = true
		}
	}

	body := map[string]interface{}{
		"name":     name,
		"provider": provider,
	}
	if gpu {
		body["gpu"] = true
	}

	// Request a notebook cell
	resp, err := doRequest(cfg, "POST", "/api/notebooks", body)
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

	url, _ := result["url"].(string)
	token, _ := result["token"].(string)
	fmt.Printf("✅ Notebook '%s' provisioned\n", name)
	if url != "" {
		fmt.Printf("   URL:   %s\n", url)
	}
	if token != "" {
		fmt.Printf("   Token: %s\n", token)
	}
}

// ── PUBLISH API ──

func cmdPublish(cfg Config, args []string) {
	if len(args) < 1 {
		fmt.Println("Usage: fabric publish api <name> [--port N] [--target <workload-id>]")
		os.Exit(1)
	}

	name := args[0]
	port := 8080
	target := ""

	for i := 1; i < len(args); i++ {
		switch args[i] {
		case "--port":
			if i+1 < len(args) {
				fmt.Sscanf(args[i+1], "%d", &port)
				i++
			}
		case "--target":
			if i+1 < len(args) {
				target = args[i+1]
				i++
			}
		}
	}

	resp, err := doRequest(cfg, "POST", "/api/endpoints", map[string]interface{}{
		"name":   name,
		"port":   port,
		"target": target,
	})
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

	fmt.Printf("🌐 Published API '%s'\n", name)
	fmt.Printf("   Endpoint: %s\n", result["url"])
	_ = port
}

// ── BACKUP ──

func parseBackupRequest(args []string) (map[string]interface{}, error) {
	body := map[string]interface{}{"scope": "workload"}
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--all":
			body["scope"] = "all"
			if _, ok := body["target"]; !ok {
				body["target"] = "."
			}
		case "--scope":
			if i+1 >= len(args) {
				return nil, fmt.Errorf("missing value for --scope")
			}
			body["scope"] = args[i+1]
			i++
		case "--target":
			if i+1 >= len(args) {
				return nil, fmt.Errorf("missing value for --target")
			}
			body["target"] = args[i+1]
			i++
		default:
			if strings.HasPrefix(args[i], "-") {
				return nil, fmt.Errorf("unknown backup flag: %s", args[i])
			}
			if _, exists := body["target"]; exists {
				return nil, fmt.Errorf("multiple backup targets provided")
			}
			body["target"] = args[i]
		}
	}
	if _, ok := body["target"]; !ok {
		return nil, fmt.Errorf("backup target required: fabric backup <file-or-dir>")
	}
	return body, nil
}

func cmdBackup(cfg Config, args []string) {
	body, err := parseBackupRequest(args)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		fmt.Println("Usage: fabric backup <file-or-dir> [--scope workload|cell|global] or fabric backup --all")
		os.Exit(1)
	}

	resp, err := doRequest(cfg, "POST", "/api/backup", body)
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

	fmt.Println("💾 Backup initiated")
	if id, ok := result["id"].(string); ok {
		fmt.Printf("   Backup ID: %s\n", id)
	}
	if size, ok := result["size_bytes"].(float64); ok {
		if size > 1<<30 {
			fmt.Printf("   Size: %.1f GB\n", size/(1<<30))
		} else if size > 1<<20 {
			fmt.Printf("   Size: %.1f MB\n", size/(1<<20))
		} else {
			fmt.Printf("   Size: %.0f KB\n", size/1024)
		}
	}
}

// ── STAGE ──

// cmdStage handles "fabric stage" CLI subcommand.
// Extracted for testability; os.Exit paths are covered by integration tests against a live server.
func cmdStage(cfg Config, args []string) {
	if len(args) < 1 {
		fmt.Println("Usage: fabric stage <source> <target> --cell <cell-id>")
		fmt.Println("       fabric stage location <dataset-id> --cell <cell-id> [--size-gb <GB>]")
		os.Exit(1)
	}

	if args[0] == "location" {
		if len(args) < 3 {
			fmt.Println("Usage: fabric stage location <dataset-id> --cell <cell-id> [--size-gb <GB>]")
			os.Exit(1)
		}
		datasetID := args[1]
		cellID := ""
		sizeGB := 0.0
		for i := 2; i < len(args); i++ {
			if args[i] == "--cell" && i+1 < len(args) {
				cellID = args[i+1]
				i++
			} else if args[i] == "--size-gb" && i+1 < len(args) {
				if s, err := strconv.ParseFloat(args[i+1], 64); err == nil {
					sizeGB = s
				}
				i++
			}
		}
		if cellID == "" {
			fmt.Fprintf(os.Stderr, "Error: --cell <cell-id> is required\n")
			os.Exit(1)
		}
		resp, err := doRequest(cfg, "POST", "/api/datalocality/record", map[string]interface{}{
			"dataset_id": datasetID,
			"cell_id":    cellID,
			"size_gb":    sizeGB,
		})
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
		fmt.Printf("✅ Data location recorded: %s on %s (%v GB)\n", datasetID, cellID, result["size_gb"])
		return
	}

	if len(args) < 2 {
		fmt.Println("Usage: fabric stage <source> <target> --cell <cell-id>")
		os.Exit(1)
	}

	source := args[0]
	target := args[1]
	cellID := ""

	for i := 2; i < len(args); i++ {
		if args[i] == "--cell" && i+1 < len(args) {
			cellID = args[i+1]
			i++
		}
	}

	if cellID == "" {
		fmt.Fprintf(os.Stderr, "Error: --cell <cell-id> is required\n")
		os.Exit(1)
	}

	resp, err := doRequest(cfg, "POST", "/api/stage", map[string]string{
		"source":  source,
		"target":  target,
		"cell_id": cellID,
	})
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

	id, _ := result["id"].(string)
	status, _ := result["status"].(string)
	size, _ := result["size_bytes"].(float64)
	if status != "staged" {
		reason, _ := result["error"].(string)
		fmt.Fprintf(os.Stderr, "Stage failed for %s → %s on %s: %s\n", source, target, cellID, reason)
		fmt.Fprintf(os.Stderr, "   Transfer ID: %s [%s]\n", id, status)
		os.Exit(1)
	}
	fmt.Printf("✅ Staged %s (%d bytes) to %s\n", source, int64(size), cellID)
	fmt.Printf("   Transfer ID: %s [%s]\n", id, status)
}

// ── Execution Cognition CLI ──
// fabric cognition status | compile | plan
func cmdCognition(cfg Config, args []string) {
	if len(args) == 0 {
		fmt.Println("Usage: fabric cognition <status|compile|plan> [args]")
		fmt.Println("  status            Show execution cognition engine status")
		fmt.Println("  compile           Compile an intent into an execution graph")
		fmt.Println("  plan              Compile + reason + plan in one step")
		return
	}
	jsonOut := hasFlag(args, "--json")
	switch args[0] {
	case "status":
		resp, err := doRequest(cfg, "GET", "/api/execution/cognition/status", nil)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		defer closeRespBody(resp)
		var result map[string]interface{}
		json.NewDecoder(resp.Body).Decode(&result)
		if resp.StatusCode >= 400 || jsonOut {
			printJSON(result)
			return
		}
		fmt.Println("\n🧠 Execution Cognition Engine")
		fmt.Println(strings.Repeat("─", 52))
		fmt.Printf("Intents compiled:  %.0f\n", result["total_intents"])
		fmt.Printf("Plans generated:   %.0f\n", result["total_plans"])
		fmt.Printf("Checkpoints:       %.0f\n", result["total_checkpoints"])
		fmt.Printf("Failures:          %.0f\n", result["total_failures"])
		fmt.Printf("Avg compile time:  %.0fms\n", result["avg_compile_time_ms"])
		if genome, ok := result["genome"].(map[string]interface{}); ok {
			fmt.Printf("Genome actions:    %.0f\n", genome["actions_tracked"])
			fmt.Printf("Genome providers:  %.0f\n", genome["providers_tracked"])
			fmt.Printf("Success rate:      %.1f%%\n", genome["avg_success_rate"].(float64)*100)
		}
	case "compile":
		if len(args) < 4 {
			fmt.Fprintln(os.Stderr, "Usage: fabric cognition compile <intent-id> <label> <goal> [payload]")
			os.Exit(1)
		}
		payload := ""
		if len(args) > 4 {
			payload = args[4]
		}
		body := map[string]string{"intent_id": args[1], "label": args[2], "goal": args[3], "payload": payload}
		b := mustMarshal(body)
		resp, err := doRequest(cfg, "POST", "/api/execution/cognition/compile", bytes.NewReader(b))
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		defer closeRespBody(resp)
		var result map[string]interface{}
		json.NewDecoder(resp.Body).Decode(&result)
		if jsonOut {
			printJSON(result)
			return
		}
		fmt.Printf("\n📋 Execution Graph: %s (%s)\n", result["label"], result["category"])
		fmt.Println(strings.Repeat("─", 52))
		nodes, _ := result["nodes"].([]interface{})
		for _, n := range nodes {
			node, _ := n.(map[string]interface{})
			deps, _ := node["dependencies"].([]interface{})
			mark := "   "
			if cp, _ := node["checkpoint"].(bool); cp {
				mark = "🔒 "
			}
			fmt.Printf("%s%s: %s (deps: %v)\n", mark, node["action"], node["label"], deps)
		}
		fmt.Printf("\nTotal nodes: %d, version: %.0f\n", len(nodes), result["version"])
	case "plan":
		if len(args) < 3 {
			fmt.Fprintln(os.Stderr, "Usage: fabric cognition plan <intent-id> <goal>")
			os.Exit(1)
		}
		body := map[string]string{"intent_id": args[1], "goal": args[2]}
		b := mustMarshal(body)
		resp, err := doRequest(cfg, "POST", "/api/execution/cognition/plan", bytes.NewReader(b))
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		defer closeRespBody(resp)
		var result map[string]interface{}
		json.NewDecoder(resp.Body).Decode(&result)
		if jsonOut {
			printJSON(result)
			return
		}
		fmt.Printf("\n📋 Execution Plan: %s\n", result["label"])
		fmt.Println(strings.Repeat("─", 52))
		steps, _ := result["steps"].([]interface{})
		for _, s := range steps {
			step, _ := s.(map[string]interface{})
			cp := ""
			if c, _ := step["checkpoint"].(bool); c {
				cp = " 🔒"
			}
			fmt.Printf(" #%.0f %s → %s  cell=%s cost=$%.4f%s\n",
				step["sequence"], step["action"], step["node_id"], step["cell_id"], step["estimated_cost"], cp)
		}
		fmt.Printf("\nTotal cost: $%.4f, parallelism: %.0f, checkpoints: %.0f\n",
			result["total_cost"], result["parallelism"], result["checkpoints"])
	default:
		fmt.Fprintf(os.Stderr, "Unknown subcommand: %s\n", args[0])
		os.Exit(1)
	}
}

// ── Adaptive Transport CLI ──
// fabric transport status | paths | best-path | record
func cmdTransport(cfg Config, args []string) {
	if len(args) == 0 {
		fmt.Println("Usage: fabric transport <status|paths|best-path|record> [args]")
		fmt.Println("  status            Show adaptive transport engine status")
		fmt.Println("  paths             List paths between cells")
		fmt.Println("  best-path         Show best path between two cells")
		fmt.Println("  record            Record a path measurement")
		return
	}
	jsonOut := hasFlag(args, "--json")
	apiCall := func(method, path string, body io.Reader) map[string]interface{} {
		resp, err := doRequest(cfg, method, path, body)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		defer closeRespBody(resp)
		var result map[string]interface{}
		json.NewDecoder(resp.Body).Decode(&result)
		return result
	}
	switch args[0] {
	case "status":
		result := apiCall("GET", "/api/transport/status", nil)
		if jsonOut {
			printJSON(result)
			return
		}
		fmt.Println("\n🌐 Adaptive Transport Engine")
		fmt.Println(strings.Repeat("─", 52))
		fmt.Printf("Paths tracked:     %.0f\n", result["paths_tracked"])
		fmt.Printf("Healthy paths:     %.0f\n", result["healthy_paths"])
		fmt.Printf("Avg RTT:           %.1fms\n", result["avg_rtt_ms"])
		fmt.Printf("Failovers:         %.0f\n", result["failover_count"])
		fmt.Printf("Congestion patts:  %.0f\n", result["congestion_patterns"])
		if breakdown, ok := result["path_breakdown"].(map[string]interface{}); ok {
			fmt.Println("Path types:")
			for k, v := range breakdown {
				fmt.Printf("  %s: %.0f\n", k, v)
			}
		}
		if bw, ok := result["bandwidth_pool"].(map[string]interface{}); ok {
			fmt.Printf("Bandwidth pool:    %.0f active, %.0f Mbps allocated\n",
				bw["active_allocations"], bw["allocated_mbps"])
		}
	case "paths":
		from := flagValue(args, "--from", "")
		to := flagValue(args, "--to", "")
		if from == "" || to == "" {
			fmt.Fprintln(os.Stderr, "Usage: fabric transport paths --from <cell> --to <cell>")
			os.Exit(1)
		}
		resp, err := doRequest(cfg, "GET", "/api/transport/paths?from="+from+"&to="+to, nil)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		defer closeRespBody(resp)
		if jsonOut {
			var result interface{}
			json.NewDecoder(resp.Body).Decode(&result)
			printJSON(result)
			return
		}
		var paths []interface{}
		json.NewDecoder(resp.Body).Decode(&paths)
		if len(paths) == 0 {
			fmt.Println("No paths found")
			return
		}
		fmt.Printf("\nPaths %s → %s:\n", from, to)
		for _, p := range paths {
			pr, _ := p.(map[string]interface{})
			score := calcPathScore(pr)
			fmt.Printf("  %s: RTT=%.0fms jitter=%.0fms loss=%.2f bw=%.0f score=%.2f\n",
				pr["path_type"], pr["rtt_ms"], pr["jitter_ms"], pr["packet_loss"], pr["bandwidth_mbps"], score)
		}
	case "best-path":
		from := flagValue(args, "--from", "")
		to := flagValue(args, "--to", "")
		if from == "" || to == "" {
			fmt.Fprintln(os.Stderr, "Usage: fabric transport best-path --from <cell> --to <cell>")
			os.Exit(1)
		}
		result := apiCall("GET", "/api/transport/best-path?from="+from+"&to="+to, nil)
		if jsonOut {
			printJSON(result)
			return
		}
		if errStr, ok := result["error"]; ok {
			fmt.Println("Error:", errStr)
			return
		}
		fmt.Printf("\n🌟 Best path %s → %s:\n", from, to)
		if pt, _ := result["path_type"].(string); pt != "" {
			fmt.Printf("  Type:  %s\n", pt)
			fmt.Printf("  RTT:   %.0f ms\n", result["rtt_ms"])
			fmt.Printf("  Loss:  %.2f%%\n", result["packet_loss"].(float64)*100)
			fmt.Printf("  BW:    %.0f Mbps\n", result["bandwidth_mbps"])
			fmt.Printf("  Rel:   %.0f%%\n", result["reliability"].(float64)*100)
		}
	case "record":
		from := flagValue(args, "--from", "")
		to := flagValue(args, "--to", "")
		ptype := flagValue(args, "--type", "direct_tcp")
		rtt := parseFloatFlag(args, "--rtt", 0)
		jit := parseFloatFlag(args, "--jitter", 0)
		loss := parseFloatFlag(args, "--loss", 0)
		bw := parseFloatFlag(args, "--bw", 0)
		if from == "" || to == "" {
			fmt.Fprintln(os.Stderr, "Usage: fabric transport record --from <cell> --to <cell> --rtt <ms> [--jitter <ms>] [--loss <0-1>] [--bw <mbps>]")
			os.Exit(1)
		}
		body := map[string]interface{}{"from": from, "to": to, "path_type": ptype, "rtt_ms": rtt, "jitter_ms": jit, "packet_loss": loss, "bandwidth_mbps": bw}
		b := mustMarshal(body)
		apiCall("POST", "/api/transport/record", bytes.NewReader(b))
		fmt.Println("✅ Path recorded")
	default:
		fmt.Fprintf(os.Stderr, "Unknown subcommand: %s\n", args[0])
		os.Exit(1)
	}
}

func calcPathScore(pr map[string]interface{}) float64 {
	rtt, _ := pr["rtt_ms"].(float64)
	jit, _ := pr["jitter_ms"].(float64)
	loss, _ := pr["packet_loss"].(float64)
	rel, _ := pr["reliability"].(float64)
	if rel == 0 {
		rel = 0.5
	}
	return (1-math.Min(rtt/500, 1))*0.3 + (1-math.Min(jit/100, 1))*0.15 + (1-loss)*0.25 + rel*0.15 + 0.15
}

// ── Semantic Memory CLI ──
// fabric semantic status | store | get | associate | related | episodic
func cmdSemantic(cfg Config, args []string) {
	if len(args) == 0 {
		fmt.Println("Usage: fabric semantic <status|store|get|associate|related|episodic>")
		return
	}
	jsonOut := hasFlag(args, "--json")
	switch args[0] {
	case "status":
		resp, err := doRequest(cfg, "GET", "/api/semantic-memory/status", nil)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		defer closeRespBody(resp)
		var result map[string]interface{}
		json.NewDecoder(resp.Body).Decode(&result)
		if jsonOut {
			printJSON(result)
			return
		}
		fmt.Println("\nSemantic Memory")
		fmt.Println(strings.Repeat("─", 52))
		if p, ok := result["memory_pressure"].(float64); ok {
			fmt.Printf("Pressure:   %.1f%%\n", p*100)
		}
	case "store":
		if len(args) < 4 {
			fmt.Fprintln(os.Stderr, "Usage: fabric semantic store <id> <kind> <tags...>")
			os.Exit(1)
		}
		body := map[string]interface{}{"id": args[1], "kind": args[2], "tags": args[3:]}
		b := mustMarshal(body)
		resp, err := doRequest(cfg, "POST", "/api/semantic-memory/store", bytes.NewReader(b))
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		resp.Body.Close()
		if !jsonOut {
			fmt.Println("Stored")
		}
	case "get":
		if len(args) < 2 {
			fmt.Fprintln(os.Stderr, "Usage: fabric semantic get <id|--kind=X|--tag=X>")
			os.Exit(1)
		}
		kind := flagValue(args, "--kind", "")
		tag := flagValue(args, "--tag", "")
		id := args[1]
		path := "/api/semantic-memory/get?id=" + id
		if kind != "" {
			path = "/api/semantic-memory/get?kind=" + kind
		}
		if tag != "" {
			path = "/api/semantic-memory/get?tag=" + tag
		}
		resp, err := doRequest(cfg, "GET", path, nil)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		defer closeRespBody(resp)
		jsonOutput(resp, jsonOut)
	case "associate":
		if len(args) < 4 {
			fmt.Fprintln(os.Stderr, "Usage: fabric semantic associate <from_id> <to_id> <kind> [weight]")
			os.Exit(1)
		}
		weight := 1.0
		if len(args) > 4 {
			weight = parseFloat(args[4], 1.0)
		}
		body := map[string]interface{}{"from_id": args[1], "to_id": args[2], "kind": args[3], "weight": weight}
		b := mustMarshal(body)
		resp, err := doRequest(cfg, "POST", "/api/semantic-memory/associate", bytes.NewReader(b))
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		resp.Body.Close()
		if !jsonOut {
			fmt.Println("Associated")
		}
	case "related":
		if len(args) < 2 {
			fmt.Fprintln(os.Stderr, "Usage: fabric semantic related <id>")
			os.Exit(1)
		}
		resp, err := doRequest(cfg, "GET", "/api/semantic-memory/related?id="+args[1], nil)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		defer closeRespBody(resp)
		jsonOutput(resp, jsonOut)
	case "episodic":
		limit := flagValue(args, "--limit", "50")
		filter := flagValue(args, "--type", "")
		path := "/api/semantic-memory/episodic?limit=" + limit
		if filter != "" {
			path += "&type=" + filter
		}
		resp, err := doRequest(cfg, "GET", path, nil)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		defer closeRespBody(resp)
		jsonOutput(resp, jsonOut)
	default:
		fmt.Fprintf(os.Stderr, "Unknown: %s\n", args[0])
		os.Exit(1)
	}
}

// ── Distributed Object Fabric CLI ──
// fabric dobj status | ring | locate | gc
func cmdDistribute(cfg Config, args []string) {
	if len(args) == 0 {
		fmt.Println("Usage: fabric distribute|dobj <status|ring|locate|gc>")
		return
	}
	jsonOut := hasFlag(args, "--json")
	switch args[0] {
	case "status":
		resp, err := doRequest(cfg, "GET", "/api/distributed-fabric/status", nil)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		defer closeRespBody(resp)
		jsonOutput(resp, jsonOut)
	case "ring":
		resp, err := doRequest(cfg, "GET", "/api/distributed-fabric/ring", nil)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		defer closeRespBody(resp)
		var result map[string]interface{}
		json.NewDecoder(resp.Body).Decode(&result)
		if jsonOut {
			printJSON(result)
			return
		}
		fmt.Println("\nConsistent Hashing Ring")
		fmt.Printf("Nodes:       %.0f\n", result["nodes"])
		fmt.Printf("Online:      %.0f\n", result["online"])
		fmt.Printf("VSlots:      %.0f\n", result["virtual_slots"])
		fmt.Printf("Replicas:    %.0f\n", result["replication"])
		fmt.Printf("Rebalances:  %.0f\n", result["total_rebalances"])
	case "locate":
		key := flagValue(args, "--key", "")
		if key == "" {
			fmt.Fprintln(os.Stderr, "Use: fabric dobj locate --key <name>")
			os.Exit(1)
		}
		resp, err := doRequest(cfg, "GET", "/api/distributed-fabric/locate?key="+key, nil)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		defer closeRespBody(resp)
		jsonOutput(resp, jsonOut)
	case "gc":
		if len(args) > 1 && args[1] == "run" {
			resp, err := doRequest(cfg, "POST", "/api/distributed-fabric/gc", nil)
			if err != nil {
				fmt.Fprintf(os.Stderr, "Error: %v\n", err)
				os.Exit(1)
			}
			defer closeRespBody(resp)
			jsonOutput(resp, jsonOut)
			if !jsonOut {
				fmt.Println("GC run complete")
			}
		} else {
			resp, err := doRequest(cfg, "GET", "/api/distributed-fabric/gc", nil)
			if err != nil {
				fmt.Fprintf(os.Stderr, "Error: %v\n", err)
				os.Exit(1)
			}
			defer closeRespBody(resp)
			jsonOutput(resp, jsonOut)
		}
	default:
		fmt.Fprintf(os.Stderr, "Unknown: %s\n", args[0])
		os.Exit(1)
	}
}

// ── Universal Compute Fabric CLI ──
// fabric fabric status | cells | execute | health
func cmdComputeFabric(cfg Config, args []string) {
	if len(args) == 0 {
		fmt.Println("Usage: fabric fabric|ucf|compute <status|cells|execute|health>")
		return
	}
	jsonOut := hasFlag(args, "--json")
	switch args[0] {
	case "status":
		resp, err := doRequest(cfg, "GET", "/api/compute-fabric/status", nil)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		defer closeRespBody(resp)
		var result map[string]interface{}
		json.NewDecoder(resp.Body).Decode(&result)
		if jsonOut {
			printJSON(result)
			return
		}
		fmt.Println("\nUniversal Compute Fabric")
		fmt.Println(strings.Repeat("─", 52))
		fmt.Printf("Total cells:   %.0f\n", result["total_cells"])
		fmt.Printf("Alive cells:   %.0f\n", result["alive_cells"])
		fmt.Printf("Total cores:   %.0f\n", result["total_cores"])
		fmt.Printf("Total RAM:     %.1f GB\n", result["total_ram_gb"])
		fmt.Printf("Total disk:    %.0f GB\n", result["total_disk_gb"])
		fmt.Printf("Uptime:        %.0fs\n", result["uptime_seconds"])
	case "cells", "ls":
		provider := flagValue(args, "--provider", "")
		region := flagValue(args, "--region", "")
		path := "/api/compute-fabric/cells?"
		if provider != "" {
			path += "provider=" + provider + "&"
		}
		if region != "" {
			path += "region=" + region + "&"
		}
		resp, err := doRequest(cfg, "GET", path, nil)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		defer closeRespBody(resp)
		jsonOutput(resp, jsonOut)
	case "execute":
		if len(args) < 2 {
			fmt.Fprintln(os.Stderr, "Usage: fabric fabric execute <workload-id> [--cmd <command>] [--cores=N] [--ram=N] [--strategy=spread]")
			os.Exit(1)
		}
		cores := parseIntFlag(args, "--cores", 1)
		ram := parseFloatFlag(args, "--ram", 1.0)
		strategy := flagValue(args, "--strategy", "single")
		replicas := parseIntFlag(args, "--replicas", 1)
		body := map[string]interface{}{
			"workload_id": args[1], "min_cpu_cores": cores, "min_ram_gb": ram,
			"replicas": replicas, "strategy": strategy,
		}
		if cmd := flagValue(args, "--cmd", ""); cmd != "" {
			body["command"] = cmd
		}
		resp, err := doRequest(cfg, "POST", "/api/compute-fabric/execute", body)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		defer closeRespBody(resp)
		var result map[string]interface{}
		json.NewDecoder(resp.Body).Decode(&result)
		if jsonOut {
			printJSON(result)
			return
		}
		cells, _ := result["cell_ids"].([]interface{})
		fmt.Printf("\nCompute fabric %s for %s on %d cells\n", result["status"], result["workload_id"], len(cells))
		for _, c := range cells {
			fmt.Printf("  - %v\n", c)
		}
		if out, _ := result["output"].(string); out != "" {
			fmt.Println(out)
		}
	case "health":
		resp, err := doRequest(cfg, "POST", "/api/compute-fabric/health", nil)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		defer closeRespBody(resp)
		var result map[string]interface{}
		json.NewDecoder(resp.Body).Decode(&result)
		if jsonOut {
			printJSON(result)
			return
		}
		fmt.Printf("Healthy:   %.0f\n", result["healthy"])
		fmt.Printf("Unhealthy: %.0f\n", result["unhealthy"])
		fmt.Printf("Retired:   %.0f\n", result["retired"])
	default:
		fmt.Fprintf(os.Stderr, "Unknown: %s\n", args[0])
		os.Exit(1)
	}
}

// ── Helpers ──

// ── CLI Flag Helpers ──

func hasFlag(args []string, flag string) bool {
	for _, a := range args {
		if a == flag {
			return true
		}
	}
	return false
}

func flagValue(args []string, flag, defaultVal string) string {
	for i, a := range args {
		if a == flag && i+1 < len(args) {
			return args[i+1]
		}
	}
	return defaultVal
}

func parseFloatFlag(args []string, flag string, defaultVal float64) float64 {
	v := flagValue(args, flag, "")
	if v == "" {
		return defaultVal
	}
	var f float64
	if _, err := fmt.Sscanf(v, "%f", &f); err != nil {
		return defaultVal
	}
	return f
}

func parseIntFlag(args []string, flag string, defaultVal int) int {
	v := flagValue(args, flag, "")
	if v == "" {
		return defaultVal
	}
	var n int
	if _, err := fmt.Sscanf(v, "%d", &n); err != nil {
		return defaultVal
	}
	return n
}

func parseFloat(s string, defaultVal float64) float64 {
	var f float64
	if _, err := fmt.Sscanf(s, "%f", &f); err != nil {
		return defaultVal
	}
	return f
}

func mustMarshal(v interface{}) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		fmt.Fprintf(os.Stderr, "FATAL: json.Marshal: %v\n", err)
		os.Exit(1)
	}
	return b
}

func jsonOutput(resp *http.Response, jsonOut bool) {
	var result interface{}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		fmt.Fprintf(os.Stderr, "Error decoding response: %v\n", err)
		return
	}
	if jsonOut || resp.StatusCode >= 400 {
		printJSON(result)
		return
	}
	fmt.Println(result)
}

func printJSON(v interface{}) {
	b := mustMarshal(v)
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
