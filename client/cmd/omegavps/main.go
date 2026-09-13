package main

// ═══════════════════════════════════════════════════════════════
// Fabric CLI — Universal Compute OS
//
// One binary, one command — connect any compute surface into a Fabric.
// Works with Render, Zo Computer, Oracle, Hetzner, notebooks, laptops, and edge boxes.
//
// Build:  go build -ldflags="-s -w" -o omegavps main.go
// Usage:  omegavps connect <nexus> <token>     # Interactive shell mode
//         omegavps exec <cell> <cmd>            # Run one command
//         omegavps ls                           # List connected cells
//         omegavps install <nexus> <token>      # Install sentry on THIS machine
//
// Where manual infrastructure breaks down, Fabric resolves capability and intent.
// ═══════════════════════════════════════════════════════════════

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/gorilla/websocket"
)

// ── Config ──
const Version = "2.0.0"

type Config struct {
	NexusAddr string `json:"nexus_addr"`
	Token     string `json:"token"`
	UseTLS    bool   `json:"use_tls"`
}

func (c *Config) BaseURL() string {
	scheme := "http"
	if c.UseTLS {
		scheme = "https"
	}
	return fmt.Sprintf("%s://%s", scheme, c.NexusAddr)
}

func (c *Config) WSURL() string {
	scheme := "ws"
	if c.UseTLS {
		scheme = "wss"
	}
	return fmt.Sprintf("%s://%s/ws", scheme, c.NexusAddr)
}

// ═══════════════════════════════════════════════════════════════
// MAIN
// ═══════════════════════════════════════════════════════════════

func main() {
	log.SetFlags(0)
	log.SetPrefix("")

	if len(os.Args) < 2 {
		// No args → Launch TUI
		cfg := loadConfig()
		runTUI(cfg)
		return
	}

	cmd := os.Args[1]
	switch cmd {
	case "exec":
		cmdExec(os.Args[2:])
	case "cluster-exec", "cexec", "mount-exec":
		cmdClusterExec(os.Args[2:])
	case "ls", "list":
		cmdList(os.Args[2:])
	case "shell", "ssh":
		cmdShell(os.Args[2:])
	case "term":
		cmdTerm(os.Args[2:])
	case "tunnel":
		cmdTunnel(os.Args[2:])
	case "connect":
		cmdTunnel(os.Args[2:])
	case "runtime":
		cmdRuntime(os.Args[2:])
	case "install":
		cmdInstall(os.Args[2:])
	case "help", "--help", "-h":
		printHelp()
	default:
		// Try to run as SSH-like: omegavps <user@host:port> <command>
		if strings.Contains(cmd, "@") || strings.Contains(cmd, ":") || len(os.Args) > 2 {
			sshLike(os.Args[1:])
			return
		}
		fmt.Printf("Unknown command: %s\n\n", cmd)
		printHelp()
		os.Exit(1)
	}
}

func printHelp() {
	fmt.Print(`Fabric CLI v` + Version + ` — Universal Compute OS
  Connect any compute surface, then execute by Cell today and by Intent next.

USAGE:
  omegavps exec <cell-id> <command>     Run a command on a Cell
  omegavps cluster-exec <command>       Run command across all alive Cells
  omegavps shell <cell-id>              Interactive shell session
  omegavps ls                           List connected Cells
  omegavps connect <core> <token>       Start interactive session picker
  omegavps install <core> <token>       Install Cell agent on THIS machine
  omegavps help                         Show this help

COMPATIBILITY SYNTAX:
  omegavps <cell-id>                    Open a Cell shell
  omegavps <cell-id> <command>          Run command on a Cell

ENV VARS:
  OMEGAVPS_NEXUS   Core address (default: localhost:9092)
  OMEGAVPS_TOKEN   Auth token
  OMEGAVPS_TLS     Set to "true" for HTTPS/WSS

EXAMPLES:
  omegavps exec gpu-cell "python train.py"
  omegavps cluster-exec "hostname && nproc && uptime"
  omegavps shell home-pc
  omegavps ls
  OMEGAVPS_NEXUS=core.example.com:443 OMEGAVPS_TLS=true omegavps exec cell-a uptime
  omegavps install core.example.com:443 my-token
`)
}

// ── Config loading ──

func loadConfig() Config {
	return Config{
		NexusAddr: getEnv("OMEGAVPS_NEXUS", "localhost:9092"),
		Token:     getEnv("OMEGAVPS_TOKEN", ""),
		UseTLS:    getEnv("OMEGAVPS_TLS", "false") == "true",
	}
}

func getEnv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func httpClient(cfg Config) *http.Client {
	if cfg.UseTLS {
		insecure := os.Getenv("FABRIC_TLS_INSECURE") == "1" || os.Getenv("OMEGAVPS_TLS_INSECURE") == "1"
		return &http.Client{
			Transport: &http.Transport{
				TLSClientConfig: &tls.Config{InsecureSkipVerify: insecure},
			},
			Timeout: 30 * time.Second,
		}
	}
	return &http.Client{Timeout: 30 * time.Second}
}

func newAPIRequest(cfg Config, method, path string, body []byte) (*http.Request, error) {
	var rdr *bytes.Reader
	if body == nil {
		rdr = bytes.NewReader(nil)
	} else {
		rdr = bytes.NewReader(body)
	}
	req, err := http.NewRequest(method, cfg.BaseURL()+path, rdr)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if cfg.Token != "" {
		req.Header.Set("Authorization", "Bearer "+cfg.Token)
	}
	return req, nil
}

func doAPI(cfg Config, method, path string, body []byte) (*http.Response, error) {
	req, err := newAPIRequest(cfg, method, path, body)
	if err != nil {
		return nil, err
	}
	return httpClient(cfg).Do(req)
}

// ═══════════════════════════════════════════════════════════════
// COMMAND: exec — Run command on a Cell
// ═══════════════════════════════════════════════════════════════

func cmdExec(args []string) {
	if len(args) < 2 {
		fmt.Println("Usage: omegavps exec <cell-id> <command>")
		fmt.Println("  OMEGAVPS_NEXUS=host:port omegavps exec my-cell 'ls -la'")
		os.Exit(1)
	}

	nodeID := args[0]
	command := strings.Join(args[1:], " ")

	cfg := loadConfig()

	payload := map[string]string{
		"node_id": nodeID,
		"command": command,
		"timeout": "60s",
	}
	body, _ := json.Marshal(payload)

	resp, err := doAPI(cfg, http.MethodPost, "/api/nodes/exec", body)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	defer resp.Body.Close()

	var result struct {
		Success bool   `json:"success"`
		Output  string `json:"output"`
		Error   string `json:"error"`
	}
	json.NewDecoder(resp.Body).Decode(&result)

	if result.Error != "" {
		fmt.Fprintf(os.Stderr, "Error: %s\n", result.Error)
		os.Exit(1)
	}

	fmt.Print(result.Output)

	if !result.Success {
		os.Exit(1)
	}
}

// ═══════════════════════════════════════════════════════════════
// COMMAND: cluster-exec — Run command across all alive Cells
// ═══════════════════════════════════════════════════════════════

func cmdClusterExec(args []string) {
	if len(args) < 1 {
		fmt.Println("Usage: omegavps cluster-exec <command>")
		fmt.Println("  OMEGAVPS_NEXUS=core.example.com:443 OMEGAVPS_TLS=true omegavps cluster-exec 'hostname && nproc'")
		os.Exit(1)
	}

	command := strings.Join(args, " ")
	cfg := loadConfig()
	payload := map[string]string{
		"command":  command,
		"strategy": "node",
		"reducer":  "concat",
		"timeout":  "90s",
	}
	body, _ := json.Marshal(payload)

	resp, err := doAPI(cfg, http.MethodPost, "/api/cluster/exec", body)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	defer resp.Body.Close()

	var result struct {
		Success bool     `json:"success"`
		Output  string   `json:"output"`
		Error   string   `json:"error"`
		Nodes   []string `json:"nodes"`
	}
	json.NewDecoder(resp.Body).Decode(&result)
	if result.Error != "" {
		fmt.Fprintf(os.Stderr, "Error: %s\n", result.Error)
		os.Exit(1)
	}
	fmt.Print(result.Output)
	if !strings.HasSuffix(result.Output, "\n") {
		fmt.Println()
	}
	if !result.Success {
		os.Exit(1)
	}
}

// ═══════════════════════════════════════════════════════════════
// COMMAND: ls — List connected Cells
// ═══════════════════════════════════════════════════════════════

func cmdList(args []string) {
	cfg := loadConfig()

	resp, err := doAPI(cfg, http.MethodGet, "/api/nodes", nil)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	defer resp.Body.Close()

	var nodes []struct {
		ID       string  `json:"id"`
		Group    string  `json:"group"`
		Status   string  `json:"status"`
		Platform string  `json:"platform"`
		CPUUsage float64 `json:"cpu_usage"`
		RAMUsage float64 `json:"ram_usage"`
		IP       string  `json:"ip,omitempty"`
	}
	json.NewDecoder(resp.Body).Decode(&nodes)

	if len(nodes) == 0 {
		fmt.Println("No Cells connected.")
		return
	}

	fmt.Printf("%-20s %-10s %-8s %-12s %-8s %s\n", "NODE ID", "STATUS", "PLATFORM", "CPU%", "RAM(MB)", "IP")
	fmt.Println(strings.Repeat("─", 80))
	for _, n := range nodes {
		ramStr := fmt.Sprintf("%.0f", n.RAMUsage)
		cpuStr := fmt.Sprintf("%.1f", n.CPUUsage)
		ip := n.IP
		if ip == "" {
			ip = "-"
		}
		fmt.Printf("%-20s %-10s %-8s %-12s %-8s %s\n",
			n.ID, n.Status, n.Platform, cpuStr, ramStr, ip)
	}
}

// ═══════════════════════════════════════════════════════════════
// COMMAND: shell — Interactive shell via WebSocket
// ═══════════════════════════════════════════════════════════════

func cmdShell(args []string) {
	if len(args) < 1 {
		fmt.Println("Usage: omegavps shell <cell-id>")
		os.Exit(1)
	}

	nodeID := args[0]
	cfg := loadConfig()

	fmt.Printf("Connecting to Cell %s via Core %s...\n", nodeID, cfg.NexusAddr)
	fmt.Print("Type 'exit' or Ctrl+C to quit.\n\n")

	// Connect to Nexus WebSocket — token in Authorization header, NOT in URL query param
	// (URL-embedded tokens are leaked via server logs, referrer headers, and browser history.)
	dialer := websocket.DefaultDialer
	if cfg.UseTLS {
		insecure := os.Getenv("FABRIC_TLS_INSECURE") == "1" || os.Getenv("OMEGAVPS_TLS_INSECURE") == "1"
		dialer.TLSClientConfig = &tls.Config{InsecureSkipVerify: insecure}
	}

	wsURL := cfg.WSURL() + "?mode=shell&node=" + nodeID
	header := http.Header{}
	header.Set("Authorization", "Bearer "+cfg.Token)
	conn, _, err := dialer.Dial(wsURL, header)
	if err != nil {
		// Fallback: use exec API in a loop (polling mode)
		fmt.Fprintf(os.Stderr, "WebSocket fallback (shell mode via polling): %v\n", err)
		shellPolling(nodeID, cfg)
		return
	}
	defer conn.Close()

	// Interactive: read stdin, send to WS, print output
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go func() {
		<-sigCh
		fmt.Println("\nDisconnecting...")
		cancel()
		conn.Close()
	}()

	// Read from WebSocket and print
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			default:
			}

			_, msg, err := conn.ReadMessage()
			if err != nil {
				return
			}
			fmt.Print(string(msg))
		}
	}()

	// Read stdin and send to WebSocket
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		select {
		case <-ctx.Done():
			return
		default:
		}

		line := scanner.Text()
		if line == "exit" || line == "quit" {
			break
		}

		err := conn.WriteMessage(websocket.TextMessage, []byte(line+"\n"))
		if err != nil {
			fmt.Fprintf(os.Stderr, "Write error: %v\n", err)
			break
		}
	}

	fmt.Println("Disconnected.")
}

// shellPolling — fallback interactive shell using exec API polling
func shellPolling(nodeID string, cfg Config) {
	scanner := bufio.NewScanner(os.Stdin)
	history := []string{}

	fmt.Println("Interactive shell (polling mode). Type 'exit' to quit.")
	fmt.Print("$ ")

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "exit" || line == "quit" {
			break
		}
		if line == "" {
			fmt.Print("$ ")
			continue
		}

		history = append(history, line)

		payload := map[string]string{
			"node_id": nodeID,
			"command": line,
			"timeout": "30s",
		}
		body, _ := json.Marshal(payload)

		resp, err := doAPI(cfg, http.MethodPost, "/api/nodes/exec", body)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			fmt.Print("$ ")
			continue
		}

		defer resp.Body.Close()

		var result struct {
			Success bool   `json:"success"`
			Output  string `json:"output"`
			Error   string `json:"error"`
		}
		json.NewDecoder(resp.Body).Decode(&result)

		if result.Error != "" {
			fmt.Fprintf(os.Stderr, "Error: %s\n", result.Error)
		} else {
			if !result.Success {
				fmt.Fprint(os.Stderr, result.Output)
			} else {
				fmt.Print(result.Output)
			}
		}

		fmt.Print("$ ")
	}
	fmt.Println()
}

// ═══════════════════════════════════════════════════════════════
// COMMAND: connect — List Cells and open shell
// ═══════════════════════════════════════════════════════════════

func cmdConnect(args []string) {
	if len(args) >= 1 {
		os.Setenv("OMEGAVPS_NEXUS", args[0])
	}
	if len(args) >= 2 {
		os.Setenv("OMEGAVPS_TOKEN", args[1])
	}

	// List Cells
	fmt.Print("Fabric — Connected Cells\n\n")
	cmdList(nil)

	fmt.Println("\nEnter Cell ID to connect (or 'q' to quit): ")
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Scan()
	nodeID := strings.TrimSpace(scanner.Text())
	if nodeID == "" || nodeID == "q" {
		return
	}

	cmdShell([]string{nodeID})
}

// ═══════════════════════════════════════════════════════════════
// COMMAND: install — Install sentry on THIS machine (like connect.sh)
// ═══════════════════════════════════════════════════════════════

func cmdInstall(args []string) {
	if len(args) < 2 {
		fmt.Println("Usage: omegavps install <core-addr> <token> [cell-id] [weave]")
		os.Exit(1)
	}

	nexusAddr := args[0]
	token := args[1]
	nodeID := ""
	if len(args) > 2 {
		nodeID = args[2]
	}
	group := "default"
	if len(args) > 3 {
		group = args[3]
	}
	if nodeID == "" {
		hostname, _ := os.Hostname()
		nodeID = hostname + "-" + strconv.FormatInt(time.Now().Unix()%100000, 10)
	}

	// Generate Cell ID
	fmt.Printf("Installing Fabric Cell agent...\n")
	fmt.Printf("  Cell:  %s\n", nodeID)
	fmt.Printf("  Group: %s\n", group)
	fmt.Printf("  Nexus: %s\n", nexusAddr)

	// Determine install dir
	installDir := "/opt/omegavps"
	if runtime.GOOS == "windows" {
		home, _ := os.UserHomeDir()
		installDir = home + "/.omegavps"
	}
	binDir := installDir + "/bin"
	dataDir := installDir + "/data"
	os.MkdirAll(binDir, 0755)
	os.MkdirAll(dataDir, 0755)

	// Write config
	envFile := installDir + "/sentry.env"
	envContent := fmt.Sprintf(`SENTRY_NODE_ID=%s
SENTRY_GROUP=%s
NEXUS_ADDR=%s
NEXUS_AUTH_TOKEN=%s
# SENTRY_EXEC_WHITELIST intentionally unset: safe default allowlist applies.
SENTRY_OFFERING=type=full
`, nodeID, group, nexusAddr, token)
	os.WriteFile(envFile, []byte(envContent), 0644)
	fmt.Printf("  Config: %s\n", envFile)

	// Find our own binary or the sentry-agent
	selfPath, _ := os.Executable()
	// If this binary is "omegavps", we need the sentry-agent
	// Try to find sentry-agent next to us or in the repo
	_ = selfPath // we may need it later
	candidates := []string{
		filepathJoin(filepathDir(selfPath), "sentry-agent"),
		filepathJoin(filepathDir(selfPath), "sentry-agent.exe"),
		"/opt/omegavps/bin/sentry-agent",
		installDir + "/sentry-agent",
	}

	var sentryBin string
	for _, c := range candidates {
		if _, err := os.Stat(c); err == nil {
			sentryBin = c
			break
		}
	}

	if sentryBin == "" {
		// Try to download or build
		fmt.Println("  Sentry binary not found locally. Installing from GitHub...")
		sentryBin = binDir + "/sentry-agent"

		// Try curl download first
		osStr := runtime.GOOS
		archStr := runtime.GOARCH
		if archStr == "x86_64" {
			archStr = "amd64"
		}

		url := fmt.Sprintf("https://github.com/UNKNOWN052409/vps-manager-/releases/latest/download/sentry-agent-%s-%s", osStr, archStr)
		cmd := exec.Command("curl", "-fsSL", "-o", sentryBin, url)
		if err := cmd.Run(); err != nil {
			// Try building from source
			fmt.Println("  Download failed. Building from source...")
			tmpDir, _ := os.MkdirTemp("", "omegavps-build")
			defer os.RemoveAll(tmpDir)

			gitCmd := exec.Command("git", "clone", "--depth=1",
				"https://github.com/UNKNOWN052409/vps-manager-.git", tmpDir+"/repo")
			if err := gitCmd.Run(); err != nil {
				fmt.Fprintf(os.Stderr, "Error: cannot get sentry binary. Install Go+git or download manually.\n")
				os.Exit(1)
			}

			build := exec.Command("go", "build", "-ldflags=-s -w", "-o", sentryBin, "./cmd/agent/")
			build.Dir = tmpDir + "/repo/sentry"
			build.Stdout = os.Stdout
			build.Stderr = os.Stderr
			if err := build.Run(); err != nil {
				fmt.Fprintf(os.Stderr, "Error: build failed: %v\n", err)
				os.Exit(1)
			}
		}
	}

	if sentryBin == "" {
		fmt.Fprintf(os.Stderr, "Error: sentry-agent binary not available\n")
		os.Exit(1)
	}

	// Install systemd service
	if runtime.GOOS == "linux" {
		svc := fmt.Sprintf(`[Unit]
Description=Fabric Cell Agent
After=network.target
[Service]
Type=simple
ExecStart=%s
EnvironmentFile=%s
Restart=always
RestartSec=5
[Install]
WantedBy=multi-user.target
`, sentryBin, envFile)

		if err := os.WriteFile("/etc/systemd/system/omegavps-sentry.service", []byte(svc), 0644); err == nil {
			exec.Command("systemctl", "daemon-reload").Run()
			exec.Command("systemctl", "enable", "omegavps-sentry").Run()
			exec.Command("systemctl", "restart", "omegavps-sentry").Run()
			fmt.Println("  Service installed via systemd")
		} else {
			// Run directly
			cmd := exec.Command(sentryBin)
			cmd.Env = os.Environ()
			cmd.Env = append(cmd.Env, "SENTRY_NODE_ID="+nodeID)
			cmd.Env = append(cmd.Env, "NEXUS_ADDR="+nexusAddr)
			cmd.Env = append(cmd.Env, "NEXUS_AUTH_TOKEN="+token)
			// SENTRY_EXEC_WHITELIST intentionally unset: safe default allowlist applies.
			cmd.Env = append(cmd.Env, "SENTRY_DISABLE_STORAGE=true")
			cmd.Env = append(cmd.Env, "SENTRY_DISABLE_PROXY=true")
			cmd.Start()
			fmt.Printf("  Sentry started (PID: %d)\n", cmd.Process.Pid)
		}
	} else if runtime.GOOS == "windows" {
		ws := exec.Command(sentryBin)
		ws.Env = os.Environ()
		ws.Env = append(ws.Env, "SENTRY_NODE_ID="+nodeID)
		ws.Env = append(ws.Env, "NEXUS_ADDR="+nexusAddr)
		// SENTRY_EXEC_WHITELIST intentionally unset: safe default allowlist applies.
		ws.Env = append(ws.Env, "SENTRY_DISABLE_STORAGE=true")
		ws.Env = append(ws.Env, "SENTRY_DISABLE_PROXY=true")
		ws.Start()
		fmt.Printf("  Sentry started (PID: %d)\n", ws.Process.Pid)
	}

	fmt.Println("\n✅ Fabric Cell agent installed!")
	fmt.Println("  Run 'omegavps ls' to see this Cell")
	fmt.Println("  Run 'omegavps shell <cell-id>' for interactive shell")
}

// ═══════════════════════════════════════════════════════════════
// COMPATIBILITY SYNTAX: omegavps <cell-id> [command]
// ═══════════════════════════════════════════════════════════════

func sshLike(args []string) {
	if len(args) == 0 {
		printHelp()
		return
	}

	nodeID := args[0]

	if len(args) >= 2 {
		// omegavps <node-id> <command...>
		cmdExec(args)
	} else {
		// omegavps <node-id>
		cmdShell([]string{nodeID})
	}
}

// ── Filepath helpers (avoid importing path/filepath for tiny binary) ──
func filepathDir(path string) string {
	idx := strings.LastIndexAny(path, "/\\")
	if idx < 0 {
		return "."
	}
	return path[:idx]
}

func filepathJoin(parts ...string) string {
	return strings.Join(parts, string(os.PathSeparator))
}
