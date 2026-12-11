package main

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	mrand "math/rand"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/gorilla/websocket"
	"github.com/omega-vps/protocol"
	"github.com/omega-vps/sentry/internal/platform"
	"github.com/omega-vps/sentry/internal/resource"
)

// ── Exec Command Whitelist ──
// The sentry only executes commands that are in this whitelist.
// This prevents arbitrary command execution even if auth is bypassed.
// Configure via SENTRY_EXEC_WHITELIST env var (comma-separated).

var defaultSentryExecWhitelist = []string{
	"uptime",
	"df -h",
	"df -h /",
	"free -m",
	"free -h",
	"ps aux",
	"ps aux --sort=-%mem | head -20",
	"top -b -n1 | head -30",
	"netstat -tlnp",
	"ss -tlnp",
	"ss -tulpn",
	"ip addr",
	"ip a",
	"hostname",
	"hostname -f",
	"uname -a",
	"cat /etc/os-release",
	"cat /proc/loadavg",
	"cat /proc/meminfo",
	"cat /proc/cpuinfo | head -20",
	"cat /proc/diskstats | head -20",
	"systemctl status --no-pager",
	"systemctl list-units --state=running --no-pager | head -30",
	"docker ps",
	"docker ps -a",
	"docker stats --no-stream",
	"docker info",
	"ls -la",
	"ls -la /",
	"ls -la /tmp",
	"pwd",
	"date",
	"date -u",
	"whoami",
	"id",
	"ip route",
	"route -n",
	"ping -c 3 1.1.1.1",
	"ping -c 3 8.8.8.8",
	"curl -sI https://example.com",
	"curl -s https://api.ipify.org",
	"journalctl --no-pager -n 50",
	"journalctl --no-pager -u sshd | tail -20",
	"nvidia-smi",
	"df -i",
	"du -sh /* 2>/dev/null | head -20",
	"lsblk",
	"cat /proc/net/dev",
	"vmstat 1 3",
	"iostat -x 1 3",
}

func parseSentryExecWhitelist() []string {
	if os.Getenv("FABRIC_TRUSTED_EXEC") == "1" {
		return nil // nil means allow all; explicit trusted Cell mode
	}
	env := os.Getenv("SENTRY_EXEC_WHITELIST")
	if env == "" {
		return defaultSentryExecWhitelist
	}
	if env == "*" {
		return nil // nil means allow all
	}
	list := strings.Split(env, ",")
	for i := range list {
		list[i] = strings.TrimSpace(list[i])
	}
	return list
}

// validWorkloadID checks that a workload ID contains only safe characters.
// This prevents shell injection through workload_id params.
var validWorkloadID = regexp.MustCompile(`^[a-zA-Z0-9_\-\.]+$`)

// ── Executor: platform-aware command execution ──

type Executor struct {
	nodeID        string
	token         string
	resultCh      chan protocol.CommandResult
	statsCol      *platform.Collector
	distro        *platform.DistroInfo      // detected at startup — knows Ubuntu vs Arch vs Alpine
	execWhitelist []string                  // allowed commands for exec; nil = allow all
	stateEventFn  func(protocol.StateEvent) // called when a meaningful state change is detected
	edgeStartFn   func(map[string]string) protocol.CommandResult
	exitFn        func(code int)                    // called on shutdown with exit code; overridable for testing
	goos          string                            // restart platform override; empty uses runtime.GOOS
	rebootFn      func(*exec.Cmd) error             // runs Linux reboot command; nil uses cmd.Run
	terminals     *agentTerminals                   // interactive PTY sessions (lazy)
	termPush      func(protocol.TerminalSessionMsg) // WS push for terminal output
	proxies       *agentProxies                     // proxy tunnel sessions (lazy)
	proxyPush     func(protocol.ProxySessionMsg)    // WS push for proxy output
}

func newExecutor(nodeID, token string, resultCh chan protocol.CommandResult, stateEventFn func(protocol.StateEvent), edgeStartFn func(map[string]string) protocol.CommandResult) *Executor {
	execWhitelist := parseSentryExecWhitelist()
	if execWhitelist == nil {
		slog.Info("[Executor] Exec policy: unrestricted admin mode enabled by explicit configuration")
	} else {
		slog.Info("[Executor] Exec whitelist: commands", "count", len(execWhitelist))
	}
	return &Executor{
		nodeID:        nodeID,
		token:         token,
		resultCh:      resultCh,
		statsCol:      platform.NewCollector(),
		distro:        platform.GetDistro(), // detect once at startup
		execWhitelist: execWhitelist,
		stateEventFn:  stateEventFn,
		edgeStartFn:   edgeStartFn,
	}
}

func (e *Executor) Execute(cmd protocol.Command) {
	e.ExecuteContext(context.Background(), cmd)
}

// ExecuteContext binds exec subprocesses and result delivery to their owner.
func (e *Executor) ExecuteContext(ctx context.Context, cmd protocol.Command) {
	slog.Info("[Executor] Running", "action", cmd.Action, "id", cmd.CmdID)
	var result protocol.CommandResult

	switch cmd.Action {
	case "optimize":
		result = e.doOptimize()
	case "restart_service":
		result = e.doRestartService(cmd.Params)
	case "shutdown":
		result = e.doShutdown()
	case "update_config":
		result = e.doUpdateConfig(cmd.Params)
	case "exec":
		result = e.doExecContext(ctx, cmd.Params)
	case "write_file":
		result = e.doWriteFile(cmd.Params)
	case "write_file_chunk":
		result = e.doWriteFileChunk(cmd.Params)
	case "read_file":
		result = e.doReadFile(cmd.Params)
	case "delete_file":
		result = e.doDeleteFile(cmd.Params)
	case "mkdir":
		result = e.doMkdir(cmd.Params)
	case "turbo_fetch":
		result = e.doTurboFetch(cmd.Params)
	case "quarantine_peer":
		result = e.doQuarantinePeer(cmd.Params)
	case "deploy_workload":
		result = e.doDeployWorkload(cmd.Params)
	case "remove_workload":
		result = e.doRemoveWorkload(cmd.Params)
	case "list_workloads":
		result = e.doListWorkloads(cmd.Params)
	case "open_data_channel":
		result = e.doOpenDataChannel(cmd.Params)
	case "restart_vps":
		result = e.doRestartVPS(cmd.Params)
	case "self_update":
		result = e.doSelfUpdate(cmd.Params)
	case "deploy_watchdog":
		result = e.doDeployWatchdog(cmd.Params)
	case "terminal_open":
		result = e.doTerminalOpen(cmd.Params)
	case "terminal_input":
		result = e.doTerminalInput(cmd.Params)
	case "terminal_resize":
		result = e.doTerminalResize(cmd.Params)
	case "terminal_close":
		result = e.doTerminalClose(cmd.Params)
	case "proxy_open":
		result = e.doProxyOpen(cmd.Params)
	case "proxy_input":
		result = e.doProxyInput(cmd.Params)
	case "proxy_close":
		result = e.doProxyClose(cmd.Params)
	case "kernel_tune":
		result = e.doKernelTune(cmd.Params)
	case "edge_cache_start":
		if e.edgeStartFn == nil {
			result = protocol.CommandResult{Success: false, Output: "edge cache start hook unavailable"}
		} else {
			result = e.edgeStartFn(cmd.Params)
		}
	default:
		result = protocol.CommandResult{
			CmdID: cmd.CmdID, Success: false,
			Output: fmt.Sprintf("unknown action: %s", cmd.Action),
		}
	}
	result.CmdID = cmd.CmdID
	select {
	case e.resultCh <- result:
		return
	default:
	}
	select {
	case e.resultCh <- result:
	case <-ctx.Done():
	}
}

func (e *Executor) doOptimize() protocol.CommandResult {
	slog.Info("[Optimize] Auto-compacting...")
	d := e.distro
	out := []string{"distro: " + d.Name + " " + d.Version}

	switch runtime.GOOS {
	case "linux":
		// Clear page cache (works on ALL Linux distros: Ubuntu, Arch, Alpine, Fedora, etc.)
		exec.Command("sync").Run()
		exec.Command("sh", "-c", "echo 3 > /proc/sys/vm/drop_caches 2>/dev/null").Run()
		out = append(out, "cache flushed")

		// Clean temp files (same path on all distros)
		exec.Command("rm", "-rf", "/tmp/*", "/var/tmp/*").Run()
		out = append(out, "temp cleaned")

		// Package-manager-specific cache cleaning
		switch d.Family {
		case platform.FamilyDebian:
			if out2, err := exec.Command("sh", "-c",
				"apt-get clean -y 2>/dev/null && apt-get autoremove -y 2>/dev/null").CombinedOutput(); err == nil {
				out = append(out, "apt: "+strings.TrimSpace(string(out2)))
			}
		case platform.FamilyArch:
			exec.Command("sh", "-c",
				"pacman -Sc --noconfirm 2>/dev/null; paccache -r 2>/dev/null").Run()
			out = append(out, "pacman cache cleaned")
		case platform.FamilyAlpine:
			exec.Command("sh", "-c", "apk cache clean 2>/dev/null").Run()
			out = append(out, "apk cache cleaned")
		case platform.FamilyFedora, platform.FamilyRHEL:
			exec.Command("sh", "-c", "dnf clean all 2>/dev/null").Run()
			out = append(out, "dnf cache cleaned")
		default:
			out = append(out, "pkg cache: no action for "+string(d.Family))
		}

		// Log rotation — different paths per distro
		switch d.Init {
		case "systemd":
			exec.Command("journalctl", "--vacuum-time=3d").Run()
			out = append(out, "journal trimmed to 3 days")
		case "openrc":
			exec.Command("sh", "-c",
				"find /var/log -name '*.log' -mtime +3 -delete 2>/dev/null").Run()
			out = append(out, "logs older than 3 days deleted")
		default:
			exec.Command("sh", "-c",
				"find /var/log -name '*.log' -mtime +3 -delete 2>/dev/null").Run()
			out = append(out, "logs cleaned")
		}

	case "windows":
		// Use context timeout to prevent interactive cleanmgr from hanging indefinitely
		cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cleanCancel()
		exec.CommandContext(cleanCtx, "cmd", "/c", "cleanmgr /sagerun:1 2>nul").Run()
		exec.CommandContext(cleanCtx, "cmd", "/c", "del /q /s %TEMP%\\* 2>nul").Run()
		exec.CommandContext(cleanCtx, "powershell", "-Command",
			"Get-ChildItem -Path $env:WINDIR\\Temp -Recurse | Remove-Item -Force -Recurse -ErrorAction SilentlyContinue").Run()
		out = append(out, "windows temp cleaned")
	default:
		out = append(out, "no optimize action for "+runtime.GOOS)
	}

	return protocol.CommandResult{Success: true, Output: strings.Join(out, "; ")}
}

func (e *Executor) doRestartService(params map[string]string) protocol.CommandResult {
	svc := params["service"]
	if svc == "" {
		return protocol.CommandResult{Success: false, Output: "missing 'service' param"}
	}

	// Use distro-agnostic service management — works on systemd, openrc, runit, sysvinit, and Windows
	out, err := e.distro.ServiceAction(svc, "restart")
	if err != nil {
		// Windows fallback: use sc
		if runtime.GOOS == "windows" {
			out2, err2 := exec.Command("sc", "restart", svc).CombinedOutput()
			if err2 != nil {
				return protocol.CommandResult{Success: false,
					Output: fmt.Sprintf("distro: %s | sc fallback: %s", out, string(out2)+" - "+err2.Error())}
			}
			return protocol.CommandResult{Success: true, Output: string(out2)}
		}
		return protocol.CommandResult{Success: false, Output: out + ": " + err.Error()}
	}
	return protocol.CommandResult{Success: true, Output: out}
}

func (e *Executor) doShutdown() protocol.CommandResult {
	slog.Info("[Executor] Shutdown command received")
	go func() {
		time.Sleep(1 * time.Second)
		if e.exitFn != nil {
			e.exitFn(0)
		} else {
			os.Exit(0)
		}
	}()
	return protocol.CommandResult{Success: true, Output: "shutting down"}
}

func (e *Executor) doUpdateConfig(params map[string]string) protocol.CommandResult {
	for k, v := range params {
		slog.Info("[Executor] Config", "key", k, "value", v)
	}
	return protocol.CommandResult{Success: true, Output: "config applied"}
}

func (e *Executor) doRestartVPS(params map[string]string) protocol.CommandResult {
	reason := params["reason"]
	slog.Info("[Executor] VPS restart requested", "reason", reason)

	goos := e.goos
	if goos == "" {
		goos = runtime.GOOS
	}

	// Try graceful reboot first
	if goos == "linux" {
		// Send a restart command in the background
		rebootFn := e.rebootFn
		go func() {
			time.Sleep(2 * time.Second) // give result time to send
			cmd := exec.Command("sudo", "reboot")
			if rebootFn != nil {
				_ = rebootFn(cmd)
			} else {
				_ = cmd.Run()
			}
		}()
		return protocol.CommandResult{Success: true, Output: "restart initiated (sudo reboot)"}
	}

	// Windows / other: just exit and rely on supervisor/container to restart
	go func() {
		time.Sleep(2 * time.Second)
		if e.exitFn != nil {
			e.exitFn(0)
		} else {
			os.Exit(0)
		}
	}()
	return protocol.CommandResult{Success: true, Output: "restart initiated (exit + supervisor)"}
}

func (e *Executor) doDeployWatchdog(params map[string]string) protocol.CommandResult {
	// ── Deploy Watchdog Process Supervisor ──
	// Downloads the watchdog binary from GitHub raw (or custom URL) and
	// starts it as a systemd service or background process.
	//
	// The watchdog monitors the sentry agent and restarts it on crash,
	// providing crash auto-recovery without manual intervention.

	// Detect binary URL
	downloadURL := params["url"]
	if downloadURL == "" {
		mirror := os.Getenv("FABRIC_CELL_MIRROR")
		if mirror == "" {
			mirror = "https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/master/packages/fabric-cell/bin"
		} else {
			mirror = strings.TrimRight(mirror, "/")
		}
		downloadURL = fmt.Sprintf("%s/watchdog-linux-amd64", mirror)
	}

	installDir := "/opt/omegavps/bin"
	watchdogPath := filepath.Join(installDir, "watchdog")

	slog.Warn("[DeployWatchdog] Downloading from", "url", downloadURL)

	// ── Create install directory ──
	exec.Command("mkdir", "-p", installDir).Run()

	// ── Download watchdog binary ──
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, downloadURL, nil)
	if err != nil {
		return protocol.CommandResult{Success: false, Output: fmt.Sprintf("create request: %v", err)}
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return protocol.CommandResult{Success: false, Output: fmt.Sprintf("download: %v", err)}
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return protocol.CommandResult{Success: false, Output: fmt.Sprintf("download returned %s", resp.Status)}
	}

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return protocol.CommandResult{Success: false, Output: fmt.Sprintf("read body: %v", err)}
	}

	if len(data) < 512*1024 {
		return protocol.CommandResult{Success: false, Output: fmt.Sprintf("binary too small: %d bytes", len(data))}
	}

	// ── Atomic write ──
	tmpPath := fmt.Sprintf("%s.tmp.%d", watchdogPath, os.Getpid())
	if err := os.WriteFile(tmpPath, data, 0755); err != nil {
		return protocol.CommandResult{Success: false, Output: fmt.Sprintf("write: %v", err)}
	}
	if err := os.Rename(tmpPath, watchdogPath); err != nil {
		os.Remove(tmpPath)
		return protocol.CommandResult{Success: false, Output: fmt.Sprintf("rename: %v", err)}
	}

	slog.Info("[DeployWatchdog] Installed", "path", watchdogPath, "bytes", len(data))

	// ── Install as systemd service (if available) ──
	svcName := "fabric-watchdog"
	svcContent := fmt.Sprintf(`[Unit]
Description=Fabric Watchdog - Sentry Process Supervisor
After=network.target

[Service]
Type=simple
ExecStart=%s
Restart=always
RestartSec=10
Environment=WATCHDOG_SERVICES=fabric-sentry

[Install]
WantedBy=multi-user.target
`, watchdogPath)

	svcPath := "/etc/systemd/system/" + svcName + ".service"
	if err := os.WriteFile(svcPath, []byte(svcContent), 0644); err == nil {
		// systemd available — enable and start
		exec.Command("systemctl", "daemon-reload").Run()
		exec.Command("systemctl", "enable", svcName).Run()
		exec.Command("systemctl", "start", svcName).Run()
		slog.Info("[DeployWatchdog] Started as systemd service", "service", svcName)
	} else {
		// Fallback: run directly in background
		slog.Info("[DeployWatchdog] systemd not available, running directly")
		cmd := exec.Command(watchdogPath)
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		cmd.Env = append(os.Environ(), "WATCHDOG_SERVICES=fabric-sentry")
		if err := cmd.Start(); err != nil {
			return protocol.CommandResult{Success: false, Output: fmt.Sprintf("start: %v", err)}
		}
	}

	return protocol.CommandResult{
		Success: true,
		Output:  fmt.Sprintf("watchdog deployed at %s (%d bytes)", watchdogPath, len(data)),
	}
}

func (e *Executor) doSelfUpdate(params map[string]string) protocol.CommandResult {
	// ── Self-Update: download new binary and replace current process ──
	// This is the mechanism behind `fabric fleet upgrade`. The server sends
	// a `self_update` command to all cells, and each cell downloads the new
	// binary, replaces itself, and restarts. No SSH required.
	//
	// The binary URL is configurable via params["url"]. If empty, constructs
	// from the default GitHub raw mirror based on GOOS+GOARCH.

	// ── Platform detection ──
	osName := runtime.GOOS
	arch := runtime.GOARCH
	if osName == "darwin" {
		osName = "darwin"
	}

	switch arch {
	case "amd64":
		arch = "amd64"
	case "arm64":
		arch = "arm64"
	default:
		return protocol.CommandResult{Success: false, Output: fmt.Sprintf("unsupported arch: %s", arch)}
	}

	sentryBinary := fmt.Sprintf("fabric-sentry-%s-%s", osName, arch)

	// Priority: params["url"] > env FABRIC_CELL_MIRROR > default GitHub raw
	downloadURL := params["url"]
	if downloadURL == "" {
		mirror := os.Getenv("FABRIC_CELL_MIRROR")
		if mirror == "" {
			mirror = "https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/master/packages/fabric-cell/bin"
		} else {
			mirror = strings.TrimRight(mirror, "/")
		}
		downloadURL = fmt.Sprintf("%s/%s", mirror, sentryBinary)
	}

	slog.Warn("[SelfUpdate] Downloading update from", "url", downloadURL)

	// ── Download with HTTP ──
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, downloadURL, nil)
	if err != nil {
		return protocol.CommandResult{Success: false, Output: fmt.Sprintf("create request: %v", err)}
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return protocol.CommandResult{Success: false, Output: fmt.Sprintf("download: %v", err)}
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return protocol.CommandResult{Success: false, Output: fmt.Sprintf("download returned %s", resp.Status)}
	}

	if resp.ContentLength > 0 && resp.ContentLength < 1*1024*1024 {
		return protocol.CommandResult{Success: false, Output: fmt.Sprintf("binary too small: %d bytes", resp.ContentLength)}
	}

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return protocol.CommandResult{Success: false, Output: fmt.Sprintf("read body: %v", err)}
	}

	if len(data) < 1*1024*1024 {
		return protocol.CommandResult{Success: false, Output: fmt.Sprintf("binary too small: %d bytes", len(data))}
	}

	// ── Find current binary path ──
	currentPath, err := os.Executable()
	if err != nil {
		return protocol.CommandResult{Success: false, Output: fmt.Sprintf("find executable: %v", err)}
	}

	// On Linux, if running from /usr/lib/node_modules/@fancide/fabric-cell/bin/
	// we need to find the actual binary path
	if runtime.GOOS == "linux" {
		// Check if we're the npm-managed binary
		if strings.Contains(currentPath, "node_modules/@fancide/fabric-cell") {
			// Replace the binary in the npm package path
			currentPath = filepath.Join(filepath.Dir(currentPath), sentryBinary)
		}
	}

	// ── Write with atomic rename ──
	tmpPath := fmt.Sprintf("%s.tmp.%d", currentPath, os.Getpid())
	if err := os.WriteFile(tmpPath, data, 0755); err != nil {
		return protocol.CommandResult{Success: false, Output: fmt.Sprintf("write temp: %v", err)}
	}

	// Verify the downloaded binary is executable (try running --version)
	// This prevents bricking the cell with a corrupt binary
	verifyCtx, verifyCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer verifyCancel()
	verifyCmd := exec.CommandContext(verifyCtx, tmpPath, "--version")
	if err := verifyCmd.Run(); err != nil {
		os.Remove(tmpPath)
		return protocol.CommandResult{Success: false, Output: fmt.Sprintf("binary verification failed: %v (corrupt download?)", err)}
	}

	// Atomic rename
	if err := os.Rename(tmpPath, currentPath); err != nil {
		os.Remove(tmpPath)
		return protocol.CommandResult{Success: false, Output: fmt.Sprintf("rename: %v", err)}
	}

	slog.Info("[SelfUpdate] Updated binary", "path", currentPath, "bytes", len(data))

	// ── Re-execute ──
	// Send result BEFORE re-executing (result goes through resultCh which is buffered)
	result := protocol.CommandResult{Success: true, Output: fmt.Sprintf(
		"updated to %d bytes at %s; re-executing...", len(data), currentPath)}

	e.resultCh <- result

	// Re-exec: replace current process with new binary
	// Pass all original args to maintain service behavior
	if runtime.GOOS == "linux" {
		// Use execve on Linux — replaces process in-place
		syscall.Exec(currentPath, os.Args, os.Environ())
	} else {
		// On Windows, start new process and exit
		cmd := exec.Command(currentPath, os.Args[1:]...)
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		cmd.Stdin = os.Stdin
		cmd.Env = os.Environ()
		if err := cmd.Start(); err != nil {
			slog.Warn("[SelfUpdate] restart failed:", "err", err)
			return protocol.CommandResult{Success: false, Output: fmt.Sprintf("restart: %v", err)}
		}
		// Graceful exit of old process
		go func() {
			time.Sleep(2 * time.Second)
			os.Exit(0)
		}()
	}

	return protocol.CommandResult{Success: true, Output: "re-executing with new binary"}
}

func (e *Executor) doExec(params map[string]string) protocol.CommandResult {
	return e.doExecContext(context.Background(), params)
}

func (e *Executor) doExecContext(ctx context.Context, params map[string]string) protocol.CommandResult {
	script := params["cmd"]
	if script == "" {
		return protocol.CommandResult{Success: false, Output: "missing 'cmd' param"}
	}

	// SECURITY: Check exec whitelist before running anything.
	// This prevents arbitrary command execution even if auth is bypassed.
	if e.execWhitelist != nil {
		allowed := false
		for _, allowedCmd := range e.execWhitelist {
			if script == allowedCmd {
				allowed = true
				break
			}
		}
		if !allowed {
			slog.Warn("[Executor] BLOCKED exec not in whitelist", "node", e.nodeID, "cmd", script)
			return protocol.CommandResult{
				Success: false,
				Output:  fmt.Sprintf("command %q is not in the exec whitelist. Add it to SENTRY_EXEC_WHITELIST for this trusted Cell.", script),
			}
		}
	}

	if raw, ok := params["timeout_ms"]; ok {
		ms, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || ms <= 0 || ms > int64((1<<63-1)/time.Millisecond) {
			return protocol.CommandResult{Success: false, Output: "invalid timeout_ms: expected a positive millisecond duration"}
		}
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(ms)*time.Millisecond)
		defer cancel()
	}
	if err := ctx.Err(); err != nil {
		return protocol.CommandResult{Success: false, Output: err.Error()}
	}

	// Keep parameters as data: never interpolate input or chunk values into the script.
	keys := make([]string, 0, len(params))
	for key := range params {
		if key != "cmd" && key != "timeout_ms" {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	env := os.Environ()
	for _, key := range keys {
		name := strings.ToUpper(key)
		if name == "" || strings.IndexFunc(name, func(r rune) bool {
			return !(r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_')
		}) >= 0 || strings.ContainsRune(params[key], 0) {
			return protocol.CommandResult{Success: false, Output: fmt.Sprintf("invalid exec parameter %q for PARAM_ environment", key)}
		}
		env = append(env, "PARAM_"+name+"="+params[key])
	}

	// Use the distro shell while preserving the existing command allowlist.
	shell := ""
	if e.distro != nil {
		shell = e.distro.Shell
	}
	var cmd *exec.Cmd
	switch {
	case runtime.GOOS == "windows":
		cmd = exec.CommandContext(ctx, "cmd", "/c", script)
	case shell != "":
		cmd = exec.CommandContext(ctx, shell, "-c", script)
	default:
		cmd = exec.CommandContext(ctx, "sh", "-c", script)
	}
	cmd.Env = env
	if input, ok := params["input"]; ok {
		cmd.Stdin = strings.NewReader(input)
	}
	out, err := runExecProcess(ctx, cmd)
	if ctx.Err() != nil {
		return protocol.CommandResult{Success: false, Output: string(out) + ": " + ctx.Err().Error()}
	}
	if err != nil {
		// Emit state event for process crash
		if e.stateEventFn != nil {
			payload, _ := json.Marshal(map[string]string{"cmd": script, "output": string(out)})
			previewLen := len(script)
			if previewLen > 100 {
				previewLen = 100
			}
			e.stateEventFn(protocol.StateEvent{
				Type:      protocol.StateProcessCrash,
				NodeID:    e.nodeID,
				Timestamp: float64(time.Now().Unix()),
				Message:   fmt.Sprintf("exec failed: %s", script[:previewLen]),
				Data:      payload,
			})
		}
		return protocol.CommandResult{Success: false, Output: string(out) + ": " + err.Error()}
	}
	return protocol.CommandResult{Success: true, Output: string(out)}
}

func (e *Executor) doWriteFile(params map[string]string) protocol.CommandResult {
	targetPath := params["path"]
	encoded := params["data_base64"]
	wantSHA := strings.ToLower(strings.TrimSpace(params["sha256"]))
	if targetPath == "" {
		return protocol.CommandResult{Success: false, Output: "missing path"}
	}
	if encoded == "" {
		return protocol.CommandResult{Success: false, Output: "missing data_base64"}
	}
	if strings.Contains(targetPath, "\x00") {
		return protocol.CommandResult{Success: false, Output: "path contains NUL"}
	}
	cleanPath := filepath.Clean(targetPath)
	if !filepath.IsAbs(cleanPath) {
		return protocol.CommandResult{Success: false, Output: "path must be absolute"}
	}

	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return protocol.CommandResult{Success: false, Output: "base64 decode: " + err.Error()}
	}
	if len(data) > 8*1024*1024 {
		return protocol.CommandResult{Success: false, Output: "write_file payload exceeds 8MiB"}
	}
	sum := sha256.Sum256(data)
	gotSHA := hex.EncodeToString(sum[:])
	if wantSHA != "" && gotSHA != wantSHA {
		return protocol.CommandResult{Success: false, Output: fmt.Sprintf("sha256 mismatch: got %s want %s", gotSHA, wantSHA)}
	}

	mode := os.FileMode(0644)
	if rawMode := params["mode"]; rawMode != "" {
		if parsed, err := strconv.ParseUint(rawMode, 8, 32); err == nil {
			mode = os.FileMode(parsed)
		}
	}
	if err := os.MkdirAll(filepath.Dir(cleanPath), 0755); err != nil {
		return protocol.CommandResult{Success: false, Output: "mkdir: " + err.Error()}
	}
	tmpPath := fmt.Sprintf("%s.tmp.%d", cleanPath, os.Getpid())
	if err := os.WriteFile(tmpPath, data, mode); err != nil {
		return protocol.CommandResult{Success: false, Output: "write temp: " + err.Error()}
	}
	if err := os.Rename(tmpPath, cleanPath); err != nil {
		os.Remove(tmpPath)
		return protocol.CommandResult{Success: false, Output: "rename: " + err.Error()}
	}
	return protocol.CommandResult{Success: true, Output: fmt.Sprintf("wrote %d bytes to %s sha256=%s", len(data), cleanPath, gotSHA)}
}

func (e *Executor) doWriteFileChunk(params map[string]string) protocol.CommandResult {
	targetPath := params["path"]
	transferID := params["transfer_id"]
	encoded := params["data_base64"]
	wantSHA := strings.ToLower(strings.TrimSpace(params["sha256"]))
	if targetPath == "" || transferID == "" {
		return protocol.CommandResult{Success: false, Output: "missing path or transfer_id"}
	}
	if strings.Contains(targetPath, "\x00") || strings.Contains(transferID, string(os.PathSeparator)) || strings.Contains(transferID, "\x00") {
		return protocol.CommandResult{Success: false, Output: "invalid path or transfer_id"}
	}
	cleanPath := filepath.Clean(targetPath)
	if !filepath.IsAbs(cleanPath) {
		return protocol.CommandResult{Success: false, Output: "path must be absolute"}
	}
	index, err := strconv.Atoi(params["index"])
	if err != nil || index < 0 {
		return protocol.CommandResult{Success: false, Output: "invalid chunk index"}
	}
	total, err := strconv.Atoi(params["total"])
	if err != nil || total <= 0 || index >= total {
		return protocol.CommandResult{Success: false, Output: "invalid chunk total"}
	}
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return protocol.CommandResult{Success: false, Output: "base64 decode: " + err.Error()}
	}
	if len(data) > 8*1024*1024 {
		return protocol.CommandResult{Success: false, Output: "write_file_chunk payload exceeds 8MiB"}
	}
	if err := os.MkdirAll(filepath.Dir(cleanPath), 0755); err != nil {
		return protocol.CommandResult{Success: false, Output: "mkdir: " + err.Error()}
	}
	mode := os.FileMode(0644)
	if rawMode := params["mode"]; rawMode != "" {
		if parsed, err := strconv.ParseUint(rawMode, 8, 32); err == nil {
			mode = os.FileMode(parsed)
		}
	}
	tmpPath := filepath.Join(filepath.Dir(cleanPath), "."+filepath.Base(cleanPath)+"."+transferID+".part")
	flag := os.O_CREATE | os.O_WRONLY | os.O_APPEND
	if index == 0 {
		flag |= os.O_TRUNC
	}
	f, err := os.OpenFile(tmpPath, flag, mode)
	if err != nil {
		return protocol.CommandResult{Success: false, Output: "open chunk temp: " + err.Error()}
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return protocol.CommandResult{Success: false, Output: "write chunk: " + err.Error()}
	}
	if err := f.Close(); err != nil {
		return protocol.CommandResult{Success: false, Output: "close chunk temp: " + err.Error()}
	}
	if index != total-1 {
		return protocol.CommandResult{Success: true, Output: fmt.Sprintf("stored chunk %d/%d for %s", index+1, total, cleanPath)}
	}
	dataAll, err := os.ReadFile(tmpPath)
	if err != nil {
		return protocol.CommandResult{Success: false, Output: "read assembled temp: " + err.Error()}
	}
	sum := sha256.Sum256(dataAll)
	gotSHA := hex.EncodeToString(sum[:])
	if wantSHA != "" && gotSHA != wantSHA {
		os.Remove(tmpPath)
		return protocol.CommandResult{Success: false, Output: fmt.Sprintf("sha256 mismatch: got %s want %s", gotSHA, wantSHA)}
	}
	if err := os.Chmod(tmpPath, mode); err != nil {
		os.Remove(tmpPath)
		return protocol.CommandResult{Success: false, Output: "chmod temp: " + err.Error()}
	}
	if err := os.Rename(tmpPath, cleanPath); err != nil {
		os.Remove(tmpPath)
		return protocol.CommandResult{Success: false, Output: "rename: " + err.Error()}
	}
	return protocol.CommandResult{Success: true, Output: fmt.Sprintf("assembled %d chunks to %s sha256=%s", total, cleanPath, gotSHA)}
}

func (e *Executor) doMkdir(params map[string]string) protocol.CommandResult {
	targetPath := params["path"]
	if targetPath == "" {
		return protocol.CommandResult{Success: false, Output: "missing path"}
	}
	if strings.Contains(targetPath, "\x00") {
		return protocol.CommandResult{Success: false, Output: "path contains NUL"}
	}
	cleanPath := filepath.Clean(targetPath)
	if !filepath.IsAbs(cleanPath) {
		return protocol.CommandResult{Success: false, Output: "path must be absolute"}
	}
	mode := os.FileMode(0755)
	if rawMode := params["mode"]; rawMode != "" {
		if parsed, err := strconv.ParseUint(rawMode, 8, 32); err == nil {
			mode = os.FileMode(parsed)
		}
	}
	if err := os.MkdirAll(cleanPath, mode); err != nil {
		return protocol.CommandResult{Success: false, Output: "mkdir: " + err.Error()}
	}
	if err := os.Chmod(cleanPath, mode); err != nil {
		return protocol.CommandResult{Success: false, Output: "chmod: " + err.Error()}
	}
	return protocol.CommandResult{Success: true, Output: "created directory " + cleanPath}
}

func (e *Executor) doReadFile(params map[string]string) protocol.CommandResult {
	path := params["path"]
	if path == "" {
		return protocol.CommandResult{Success: false, Output: "missing path"}
	}
	if strings.Contains(path, "\x00") {
		return protocol.CommandResult{Success: false, Output: "path contains NUL"}
	}
	clean := filepath.Clean(path)
	if !filepath.IsAbs(clean) {
		return protocol.CommandResult{Success: false, Output: "path must be absolute"}
	}
	data, err := os.ReadFile(clean)
	if err != nil {
		return protocol.CommandResult{Success: false, Output: "read: " + err.Error()}
	}
	// Optional max bytes limit
	if maxBytesStr := params["max_bytes"]; maxBytesStr != "" {
		if maxBytes, err := strconv.ParseInt(maxBytesStr, 10, 64); err == nil && maxBytes > 0 && int64(len(data)) > maxBytes {
			return protocol.CommandResult{Success: false, Output: fmt.Sprintf("read_file payload exceeds max_bytes %d", maxBytes)}
		}
	}
	if len(data) > 8*1024*1024 {
		return protocol.CommandResult{Success: false, Output: "read_file payload exceeds 8MiB"}
	}
	encoded := base64.StdEncoding.EncodeToString(data)
	// Optional SHA256 verification
	wantSHA := strings.ToLower(strings.TrimSpace(params["sha256"]))
	if wantSHA != "" {
		sum := sha256.Sum256(data)
		gotSHA := hex.EncodeToString(sum[:])
		if gotSHA != wantSHA {
			return protocol.CommandResult{Success: false, Output: fmt.Sprintf("sha256 mismatch: got %s want %s", gotSHA, wantSHA)}
		}
	}
	return protocol.CommandResult{Success: true, Output: encoded}
}

func (e *Executor) doDeleteFile(params map[string]string) protocol.CommandResult {
	path := params["path"]
	if path == "" {
		return protocol.CommandResult{Success: false, Output: "missing path"}
	}
	if strings.Contains(path, "\x00") {
		return protocol.CommandResult{Success: false, Output: "path contains NUL"}
	}
	clean := filepath.Clean(path)
	if !filepath.IsAbs(clean) {
		return protocol.CommandResult{Success: false, Output: "path must be absolute"}
	}
	info, err := os.Stat(clean)
	if err != nil {
		if os.IsNotExist(err) {
			return protocol.CommandResult{Success: true, Output: "already absent"}
		}
		return protocol.CommandResult{Success: false, Output: "stat: " + err.Error()}
	}
	if info.IsDir() {
		return protocol.CommandResult{Success: false, Output: "path is a directory"}
	}
	if err := os.Remove(clean); err != nil {
		return protocol.CommandResult{Success: false, Output: "remove: " + err.Error()}
	}
	return protocol.CommandResult{Success: true, Output: "deleted"}
}

func (e *Executor) doTurboFetch(params map[string]string) protocol.CommandResult {
	target := params["url"]
	start, err := strconv.ParseInt(params["start"], 10, 64)
	if err != nil || start < 0 {
		return protocol.CommandResult{Success: false, Output: "invalid start"}
	}
	end, err := strconv.ParseInt(params["end"], 10, 64)
	if err != nil || end < start {
		return protocol.CommandResult{Success: false, Output: "invalid end"}
	}
	if end-start+1 > 64*1024*1024 {
		return protocol.CommandResult{Success: false, Output: "range too large; max 64MiB per native turbo chunk"}
	}
	u, err := url.Parse(target)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return protocol.CommandResult{Success: false, Output: "url must be http or https"}
	}
	timeout := 55 * time.Second
	if raw := params["timeout"]; raw != "" {
		if d, err := time.ParseDuration(raw); err == nil && d > 0 && d < timeout {
			timeout = d
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return protocol.CommandResult{Success: false, Output: err.Error()}
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, end))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return protocol.CommandResult{Success: false, Output: err.Error()}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent {
		if resp.StatusCode == http.StatusOK {
			return protocol.CommandResult{Success: false, Output: "origin ignored Range request; Turbo requires HTTP 206 Partial Content"}
		}
		return protocol.CommandResult{Success: false, Output: fmt.Sprintf("origin returned %s", resp.Status)}
	}
	limit := end - start + 1
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return protocol.CommandResult{Success: false, Output: err.Error()}
	}
	if int64(len(data)) != limit {
		return protocol.CommandResult{Success: false, Output: fmt.Sprintf("range size mismatch: got %d want %d", len(data), limit)}
	}
	return protocol.CommandResult{Success: true, Output: base64.StdEncoding.EncodeToString(data)}
}

func (e *Executor) doQuarantinePeer(params map[string]string) protocol.CommandResult {
	peerID := params["peer_id"]
	action := params["action"]
	if peerID == "" {
		return protocol.CommandResult{Success: false, Output: "missing 'peer_id' param"}
	}

	// SECURITY: Validate peerID is a valid IP address before using in firewall commands.
	// This prevents shell injection via crafted peer_id values.
	if net.ParseIP(peerID) == nil {
		return protocol.CommandResult{Success: false,
			Output: fmt.Sprintf("invalid peer_id %q: must be a valid IP address", peerID)}
	}

	switch action {
	case "block":
		slog.Warn("[SECURITY] Blocking peer", "peer", peerID)

		// Distro-aware firewall blocking
		switch e.distro.Family {
		case platform.FamilyDebian:
			// Try ufw first, fallback iptables
			if _, err := exec.LookPath("ufw"); err == nil {
				exec.Command("sh", "-c", fmt.Sprintf(
					"ufw deny from %s 2>/dev/null; ufw deny out to %s 2>/dev/null",
					peerID, peerID)).Run()
			} else {
				blockWithIptables(peerID)
			}
		case platform.FamilyFedora, platform.FamilyRHEL:
			// firewalld on Fedora/RHEL
			if _, err := exec.LookPath("firewall-cmd"); err == nil {
				exec.Command("sh", "-c", fmt.Sprintf(
					"firewall-cmd --permanent --add-rich-rule='rule family=ipv4 source address=%s drop' 2>/dev/null; "+
						"firewall-cmd --reload 2>/dev/null", peerID)).Run()
			} else {
				blockWithIptables(peerID)
			}
		case platform.FamilyAlpine:
			// Alpine typically uses iptables
			blockWithIptables(peerID)
		case platform.FamilyArch:
			// Arch: iptables or nftables
			if _, err := exec.LookPath("nft"); err == nil {
				exec.Command("sh", "-c", fmt.Sprintf(
					"nft add rule inet filter input ip saddr %s drop 2>/dev/null; "+
						"nft add rule inet filter output ip daddr %s drop 2>/dev/null",
					peerID, peerID)).Run()
			} else {
				blockWithIptables(peerID)
			}
		default:
			blockWithIptables(peerID)
		}

		// Kill active connections — distro-aware
		switch e.distro.Init {
		case "systemd":
			exec.Command("sh", "-c", fmt.Sprintf(
				"ss -K dst %s 2>/dev/null; fuser -k %s/tcp 2>/dev/null", peerID, peerID)).Run()
		case "openrc":
			exec.Command("sh", "-c", fmt.Sprintf(
				"fuser -k %s/tcp 2>/dev/null; fuser -k %s/udp 2>/dev/null", peerID, peerID)).Run()
		default:
			exec.Command("sh", "-c", fmt.Sprintf(
				"fuser -k %s/tcp 2>/dev/null", peerID)).Run()
		}

		return protocol.CommandResult{Success: true,
			Output: fmt.Sprintf("peer %s blocked (%s firewall rules, connections killed)",
				peerID, e.distro.Family)}

	case "unblock":
		slog.Warn("[SECURITY] Unblocking peer", "peer", peerID)
		unblockWithIptables(peerID)
		return protocol.CommandResult{Success: true,
			Output: fmt.Sprintf("peer %s unblocked", peerID)}

	default:
		return protocol.CommandResult{Success: false,
			Output: fmt.Sprintf("unknown quarantine action: %s", action)}
	}
}

// blockWithIptables adds iptables rules to block all traffic to/from a peer.
func blockWithIptables(peerID string) {
	cmd := fmt.Sprintf(
		"iptables -C INPUT -s %s -j DROP 2>/dev/null || iptables -A INPUT -s %s -j DROP 2>/dev/null; "+
			"iptables -C OUTPUT -d %s -j DROP 2>/dev/null || iptables -A OUTPUT -d %s -j DROP 2>/dev/null; "+
			"ip6tables -C INPUT -s %s -j DROP 2>/dev/null || ip6tables -A INPUT -s %s -j DROP 2>/dev/null; "+
			"ip6tables -C OUTPUT -d %s -j DROP 2>/dev/null || ip6tables -A OUTPUT -d %s -j DROP 2>/dev/null",
		peerID, peerID, peerID, peerID, peerID, peerID, peerID, peerID)
	exec.Command("sh", "-c", cmd).Run()
}

// unblockWithIptables removes iptables block rules.
func unblockWithIptables(peerID string) {
	cmd := fmt.Sprintf(
		"iptables -D INPUT -s %s -j DROP 2>/dev/null; "+
			"iptables -D OUTPUT -d %s -j DROP 2>/dev/null; "+
			"ip6tables -D INPUT -s %s -j DROP 2>/dev/null; "+
			"ip6tables -D OUTPUT -d %s -j DROP 2>/dev/null",
		peerID, peerID, peerID, peerID)
	exec.Command("sh", "-c", cmd).Run()
}

// parseServices parses the SENTRY_SERVICES env var like "web:8080,api:3000"
// into a slice of protocol.ServiceAdvert.
func parseServices(raw string) []protocol.ServiceAdvert {
	if raw == "" {
		return nil
	}
	var svcs []protocol.ServiceAdvert
	for _, s := range strings.Split(raw, ",") {
		s = strings.TrimSpace(s)
		parts := strings.SplitN(s, ":", 2)
		if len(parts) != 2 {
			continue
		}
		port, err := strconv.Atoi(strings.TrimSpace(parts[1]))
		if err != nil {
			continue
		}
		svcs = append(svcs, protocol.ServiceAdvert{
			Name: strings.TrimSpace(parts[0]),
			Port: port,
		})
	}
	return svcs
}

// ── Workload Executor (Multi-Instance CLI Runner) ──

// doDeployWorkload sets up and starts a workload on this node.
// Supports Lightning AI CLI, Colab CLI, and custom commands.
// Each workload gets its own venv, config dir, and GPU assignment.
func (e *Executor) doDeployWorkload(params map[string]string) protocol.CommandResult {
	wlID := params["workload_id"]
	wlType := params["workload_type"]
	account := params["account"]
	gpuIdx := params["gpu_index"]
	if wlID == "" || wlType == "" {
		return protocol.CommandResult{Success: false, Output: "missing workload_id or workload_type"}
	}

	// SECURITY: Validate workload_id — alphanumeric + dash + underscore only
	if !regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]*$`).MatchString(wlID) {
		return protocol.CommandResult{Success: false, Output: "invalid workload_id: must be alphanumeric with hyphens and underscores"}
	}

	workDir := fmt.Sprintf("/opt/omegavps/workloads/%s", wlID)
	// SECURITY: Clean path and ensure it stays under workloads root (prevents directory traversal)
	workDir = filepath.Clean(workDir)
	if !strings.HasPrefix(workDir, "/opt/omegavps/workloads/") {
		return protocol.CommandResult{Success: false, Output: "invalid workload_id: path traversal detected"}
	}

	slog.Info("[Workload] Deploying", "id", wlID, "type", wlType, "account", account, "gpu", gpuIdx, "dir", workDir)

	// Create work directory
	exec.Command("mkdir", "-p", workDir).Run()

	// Collect creds from params (prefixed with cred_)
	var lightningToken, lightningOrg, colabKey string
	for k, v := range params {
		switch k {
		case "cred_lightning_token":
			lightningToken = v
		case "cred_lightning_org":
			lightningOrg = v
		case "cred_colab_key":
			colabKey = v
		}
	}

	// Install based on workload type
	var cmds []string
	switch protocol.WorkloadType(wlType) {
	case protocol.WorkloadLightningAI:
		cmds = e.buildLightningAISetup(workDir, account, lightningToken, lightningOrg, gpuIdx)
	case protocol.WorkloadColab:
		cmds = e.buildColabSetup(workDir, account, colabKey)
	case protocol.WorkloadCustom:
		cmds = e.buildCustomSetup(workDir, params)
	default:
		return protocol.CommandResult{Success: false, Output: fmt.Sprintf("unknown workload type: %s", wlType)}
	}

	// Execute setup commands
	var out strings.Builder
	out.WriteString(fmt.Sprintf("[%s] ", wlType))
	for _, c := range cmds {
		slog.Info("[Workload] Running", "cmd", c)
		shell := e.distro.Shell
		if shell == "" {
			shell = "sh"
		}
		outp, err := exec.Command(shell, "-c", c).CombinedOutput()
		out.WriteString(string(outp))
		if err != nil {
			out.WriteString(fmt.Sprintf(" (err: %v)", err))
		}
		out.WriteString("; ")
	}

	// Start the workload process in background
	startCmd := e.buildWorkloadStartCmd(wlID, wlType, workDir, account, gpuIdx)
	slog.Info("[Workload] Starting", "cmd", startCmd)
	shell := e.distro.Shell
	if shell == "" {
		shell = "sh"
	}
	go func() {
		// Run in background — process stays alive until removed
		cmd := exec.Command(shell, "-c", startCmd)
		cmd.Dir = workDir
		if out, err := cmd.CombinedOutput(); err != nil {
			slog.Info("[Workload] exited", "id", wlID, "err", err, "output", string(out))
		}
	}()

	out.WriteString(fmt.Sprintf("started %s in %s", wlID, workDir))
	slog.Info("[Workload] ✅ deployed successfully", "id", wlID)
	return protocol.CommandResult{Success: true, Output: out.String()}
}

// doRemoveWorkload stops and removes a workload.
func (e *Executor) doRemoveWorkload(params map[string]string) protocol.CommandResult {
	wlID := params["workload_id"]
	if wlID == "" {
		return protocol.CommandResult{Success: false, Output: "missing workload_id"}
	}

	// SECURITY: Validate workload ID contains only safe characters
	// to prevent shell injection via pkill/fuser/rm commands.
	if !validWorkloadID.MatchString(wlID) {
		slog.Warn("[Workload] BLOCKED remove with invalid workload_id:", "id", wlID)
		return protocol.CommandResult{Success: false,
			Output: fmt.Sprintf("invalid workload_id %q: only letters, digits, hyphens, underscores, and dots allowed", wlID)}
	}

	slog.Info("[Workload] Removing", "id", wlID)

	// Kill the workload process using pgrep + kill (safe because wlID is validated)
	killCmd := exec.Command("sh", "-c", fmt.Sprintf("pkill -f '%s' 2>/dev/null; kill $(pgrep -f '%s') 2>/dev/null", wlID, wlID))
	killCmd.Run()

	// Remove work dir
	workDir := fmt.Sprintf("/opt/omegavps/workloads/%s", wlID)
	exec.Command("rm", "-rf", workDir).Run()

	return protocol.CommandResult{Success: true, Output: fmt.Sprintf("workload %s removed", wlID)}
}

// doListWorkloads returns status of all workloads on this node.
func (e *Executor) doListWorkloads(params map[string]string) protocol.CommandResult {
	// List running processes matching workload pattern
	shell := e.distro.Shell
	if shell == "" {
		shell = "sh"
	}
	out, _ := exec.Command(shell, "-c",
		"ps aux | grep 'omegavps/workloads' | grep -v grep 2>/dev/null || echo 'no workloads'").Output()

	// Check workload dirs
	dirs, _ := exec.Command("ls", "/opt/omegavps/workloads/").Output()

	output := fmt.Sprintf("processes:\n%s\nworkloads:\n%s", string(out), string(dirs))
	return protocol.CommandResult{Success: true, Output: output}
}

// ── Data Channel (Peer-to-Peer File Transfer) ──
// doOpenDataChannel opens a temporary TCP listener for direct peer-to-peer
// file transfer. This eliminates triangle routing through Nexus.
func (e *Executor) doOpenDataChannel(params map[string]string) protocol.CommandResult {
	channelID := params["channel_id"]
	peerIP := params["peer_ip"]
	peerPortStr := params["peer_port"]
	token := params["token"]
	filePath := params["file_path"]
	direction := params["direction"]
	sizeStr := params["size"]

	if channelID == "" || peerIP == "" || peerPortStr == "" || token == "" || direction == "" {
		return protocol.CommandResult{Success: false, Output: "missing required params"}
	}

	peerPort, err := strconv.Atoi(peerPortStr)
	if err != nil {
		return protocol.CommandResult{Success: false, Output: "invalid peer_port"}
	}

	var size int64
	if sizeStr != "" {
		size, _ = strconv.ParseInt(sizeStr, 10, 64)
	}

	slog.Info("[DataChannel] Opening channel", "direction", direction, "id", channelID, "peer", peerIP, "port", peerPort, "file", filePath, "size", size)

	// Create context with timeout to prevent goroutine leaks.
	// cancel() is captured by the goroutines and called on their exit.
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)

	switch direction {
	case "receive":
		listener, err := net.Listen("tcp", ":0")
		if err != nil {
			cancel()
			return protocol.CommandResult{Success: false, Output: fmt.Sprintf("listen: %v", err)}
		}
		actualPort := listener.Addr().(*net.TCPAddr).Port

		go func() {
			defer cancel()
			defer listener.Close()

			// Accept with context — closes on timeout OR context cancel
			type acceptResult struct {
				conn net.Conn
				err  error
			}
			acceptCh := make(chan acceptResult, 1)
			go func() {
				c, e := listener.Accept()
				acceptCh <- acceptResult{c, e}
			}()

			select {
			case <-ctx.Done():
				slog.Warn("[DataChannel] receive timeout/cancelled", "id", channelID)
				return
			case ar := <-acceptCh:
				if ar.err != nil {
					slog.Info("[DataChannel] accept:", "id", channelID, "err", ar.err)
					return
				}
				conn := ar.conn
				defer conn.Close()

				// Verify token
				var buf [1024]byte
				n, _ := conn.Read(buf[:])
				receivedToken := strings.TrimSpace(string(buf[:n]))
				if receivedToken != token {
					slog.Info("[DataChannel] token mismatch", "id", channelID)
					conn.Write([]byte("ERROR: auth failed"))
					return
				}
				conn.Write([]byte("AUTH_OK"))

				f, err := os.Create(filePath)
				if err != nil {
					slog.Info("[DataChannel] create file:", "id", channelID, "err", err)
					return
				}
				defer f.Close()

				written, err := io.Copy(f, conn)
				if err != nil {
					slog.Warn("[DataChannel] receive error after bytes:", "id", channelID, "count", written, "err", err)
				} else {
					slog.Info("[DataChannel] received bytes", "id", channelID, "count", written)
				}
			}
		}()

		return protocol.CommandResult{
			Success: true,
			Output:  fmt.Sprintf("listening on port %d for channel %s", actualPort, channelID),
		}

	case "send":
		go func() {
			defer cancel()
			var addr string
			if strings.Contains(peerIP, ":") && !strings.HasPrefix(peerIP, "[") {
				addr = net.JoinHostPort(peerIP, strconv.Itoa(peerPort))
			} else {
				addr = net.JoinHostPort(peerIP, strconv.Itoa(peerPort))
			}
			conn, err := net.DialTimeout("tcp", addr, 10*time.Second)
			if err != nil {
				slog.Info("[DataChannel] dial:", "id", channelID, "err", err)
				return
			}
			defer conn.Close()

			// Send auth token with deadline
			conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
			conn.Write([]byte(token + "\n"))

			// Verify auth response with deadline
			conn.SetReadDeadline(time.Now().Add(5 * time.Second))
			var resp [16]byte
			n, _ := conn.Read(resp[:])
			if strings.TrimSpace(string(resp[:n])) != "AUTH_OK" {
				slog.Warn("[DataChannel] auth rejected", "id", channelID)
				return
			}

			f, err := os.Open(filePath)
			if err != nil {
				slog.Info("[DataChannel] open file:", "id", channelID, "err", err)
				return
			}
			defer f.Close()

			sent, err := io.Copy(conn, f)
			if err != nil {
				slog.Warn("[DataChannel] send error after bytes:", "id", channelID, "count", sent, "err", err)
			} else {
				slog.Info("[DataChannel] sent bytes", "id", channelID, "count", sent)
			}
		}()

		return protocol.CommandResult{
			Success: true,
			Output:  fmt.Sprintf("sending to %s:%d for channel %s", peerIP, peerPort, channelID),
		}

	default:
		cancel()
		return protocol.CommandResult{Success: false, Output: fmt.Sprintf("unknown direction: %s", direction)}
	}
}

// buildLightningAISetup returns shell commands to set up Lightning AI CLI.
func (e *Executor) buildLightningAISetup(workDir, account, token, org, gpuIdx string) []string {
	var cmds []string

	// Create Python venv if it doesn't exist
	venvPath := workDir + "/venv"
	cmds = append(cmds, fmt.Sprintf(
		"test -d %s || python3 -m venv %s", venvPath, venvPath))

	// Install Lightning AI CLI
	cmds = append(cmds, fmt.Sprintf(
		"%s/bin/pip install -q lightning-sdk lightning-cli 2>/dev/null || %s/bin/pip install -q lightning-sdk 2>/dev/null",
		venvPath, venvPath))

	// SECURITY: Use heredoc to prevent shell injection in credentials.
	// The delimiter is quoted ('ENVFILE') which prevents shell expansion/substitution.
	var envBuilder strings.Builder
	envBuilder.WriteString(fmt.Sprintf("cat > %s/.env << 'ENVFILE'\n", workDir))
	if token != "" {
		envBuilder.WriteString(fmt.Sprintf("export LIGHTNING_TOKEN=%s\n", token))
		envBuilder.WriteString(fmt.Sprintf("export LIGHTNING_USER_ID=%s\n", account))
	}
	if org != "" {
		envBuilder.WriteString(fmt.Sprintf("export LIGHTNING_ORG_ID=%s\n", org))
	}
	if gpuIdx != "-1" && gpuIdx != "" {
		envBuilder.WriteString(fmt.Sprintf("export CUDA_VISIBLE_DEVICES=%s\n", gpuIdx))
	} else {
		envBuilder.WriteString("export CUDA_VISIBLE_DEVICES=\n")
	}
	envBuilder.WriteString("ENVFILE")
	cmds = append(cmds, envBuilder.String())

	// Create startup script
	startupScript := fmt.Sprintf(`#!/bin/bash
cd %s
source %s/venv/bin/activate
source %s/.env
# Run Lightning AI in VPS/CPU mode
lightning run app --cloud=false --detach=false 2>&1 || \
lightning run app --detach=false 2>&1 || \
lightning_sdk run 2>&1
`, workDir, workDir, workDir)
	cmds = append(cmds, fmt.Sprintf(
		"cat > %s/start.sh << 'WLSCRIPT'\n%s\nWLSCRIPT\nchmod +x %s/start.sh",
		workDir, startupScript, workDir))

	return cmds
}

// buildColabSetup returns shell commands for Colab CLI.
func (e *Executor) buildColabSetup(workDir, account, apiKey string) []string {
	var cmds []string

	venvPath := workDir + "/venv"
	cmds = append(cmds, fmt.Sprintf(
		"test -d %s || python3 -m venv %s", venvPath, venvPath))
	cmds = append(cmds, fmt.Sprintf(
		"%s/bin/pip install -q colab-cli 2>/dev/null || %s/bin/pip install -q jupyterlab 2>/dev/null",
		venvPath, venvPath))

	// SECURITY: Use heredoc to prevent shell injection in credentials
	var envBuilder strings.Builder
	envBuilder.WriteString(fmt.Sprintf("cat > %s/.env << 'ENVFILE'\n", workDir))
	if apiKey != "" {
		envBuilder.WriteString(fmt.Sprintf("export COLAB_API_KEY=%s\n", apiKey))
	}
	envBuilder.WriteString(fmt.Sprintf("export COLAB_ACCOUNT=%s\n", account))
	envBuilder.WriteString("ENVFILE")
	cmds = append(cmds, envBuilder.String())

	startupScript := fmt.Sprintf(`#!/bin/bash
cd %s
source %s/venv/bin/activate
source %s/.env
exec jupyter notebook --no-browser --port=$((9000 + RANDOM %% 1000)) --ip=0.0.0.0 2>&1
`, workDir, workDir, workDir)
	cmds = append(cmds, fmt.Sprintf(
		"cat > %s/start.sh << 'WLSCRIPT'\n%s\nWLSCRIPT\nchmod +x %s/start.sh",
		workDir, startupScript, workDir))

	return cmds
}

// buildCustomSetup returns shell commands for custom workloads.
// SECURITY: All params are validated against shell metacharacters before use.
func (e *Executor) buildCustomSetup(workDir string, params map[string]string) []string {
	var cmds []string

	// Validate workDir is safe (no shell metacharacters)
	safeDir := regexp.MustCompile(`^/[a-zA-Z0-9_\-/\.]+$`)
	if !safeDir.MatchString(workDir) {
		slog.Warn("[Workload] Invalid workDir — using /tmp/workload", "dir", workDir)
		workDir = "/tmp/workload"
	}

	venvPath := workDir + "/venv"
	cmds = append(cmds, fmt.Sprintf(
		"test -d %s || python3 -m venv %s", venvPath, venvPath))

	// Custom command from params — SECURITY: validate before executing
	if cmd := params["res_command"]; cmd != "" {
		// Only allow commands that match the exec whitelist
		if e.execWhitelist != nil {
			allowed := false
			for _, allowedCmd := range e.execWhitelist {
				if cmd == allowedCmd {
					allowed = true
					break
				}
			}
			if !allowed {
				slog.Warn("[Workload] BLOCKED custom command (not in whitelist)", "cmd", cmd)
				return append(cmds, fmt.Sprintf("echo 'ERROR: command %q not allowed' && exit 1", cmd))
			}
		}
		cmds = append(cmds, cmd)
	}

	return cmds
}

// buildWorkloadStartCmd returns the command to start a workload process.
func (e *Executor) buildWorkloadStartCmd(wlID, wlType, workDir, account, gpuIdx string) string {
	envFile := workDir + "/.env"
	switch protocol.WorkloadType(wlType) {
	case protocol.WorkloadLightningAI:
		return fmt.Sprintf(
			"cd %s && source %s && nohup %s/venv/bin/lightning run app --cloud=false > %s/lightning.log 2>&1 &",
			workDir, envFile, workDir, workDir)
	case protocol.WorkloadColab:
		return fmt.Sprintf(
			"cd %s && source %s && nohup %s/venv/bin/jupyter notebook --no-browser --port=$((9000 + RANDOM %% 1000)) --ip=0.0.0.0 > %s/colab.log 2>&1 &",
			workDir, envFile, workDir, workDir)
	case protocol.WorkloadCustom:
		return fmt.Sprintf(
			"cd %s && source %s && nohup %s/start.sh > %s/custom.log 2>&1 &",
			workDir, envFile, workDir, workDir)
	default:
		return fmt.Sprintf(
			"cd %s && source %s && nohup %s/start.sh > %s/workload.log 2>&1 &",
			workDir, envFile, workDir, workDir)
	}
}

// ── Agent ──

type streamDataPayload struct {
	streamID string
	data     []byte
}

type agentCapacityInventory interface {
	Discover(context.Context) (*resource.Inventory, error)
}

type agent struct {
	id                string
	token             string
	group             string
	services          []protocol.ServiceAdvert
	serviceMu         sync.Mutex
	baseHost          string
	basePort          int
	nexusURL          url.URL
	exec              *Executor
	statsCol          *platform.Collector
	offering          *protocol.Offering
	capacityOnce      sync.Once
	capacityInventory agentCapacityInventory

	connMu sync.RWMutex
	conn   *websocket.Conn
	wsMu   sync.Mutex // serialize websocket writes (gorilla permits one writer)

	stateEventCh  chan protocol.StateEvent    // push-based state events for low-latency detection
	resultCh      chan protocol.CommandResult // command results from executor
	streamFrameCh chan protocol.StreamFrame   // reverse TCP stream control/fallback frames
	streamDataCh  chan streamDataPayload      // raw reverse TCP bytes for binary WebSocket mode
	streamsMu     sync.Mutex
	streams       map[string]net.Conn

	// Distributed computer daemons
	proxyPort   int         // forward proxy port (for bandwidth aggregation)
	storagePort int         // WebDAV storage server port (for unified filesystem)
	storageDir  string      // local directory exposed as WebDAV
	tlsConf     *tls.Config // TLS config for storage server (nil = HTTP)

	ctx    context.Context
	cancel context.CancelFunc
}

func parseOffering(raw string) *protocol.Offering {
	o := &protocol.Offering{
		Type: protocol.OfferingFull,
	}
	// Parse offering type from env var
	// SENTRY_OFFERING_TYPE=full|cpu|gpu|bandwidth|storage
	// SENTRY_OFFERING_GPU=1:RTX4090:24
	// SENTRY_OFFERING_BW=1000
	parts := strings.Split(raw, ",")
	for _, p := range parts {
		p = strings.TrimSpace(p)
		kv := strings.SplitN(p, "=", 2)
		if len(kv) != 2 {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(kv[0]))
		val := strings.TrimSpace(kv[1])
		switch key {
		case "type":
			o.Type = protocol.OfferingType(val)
		case "gpu":
			// format: count:model:vram_gb
			gpuParts := strings.SplitN(val, ":", 3)
			if len(gpuParts) >= 1 {
				o.GPUs, _ = strconv.Atoi(gpuParts[0])
			}
			if len(gpuParts) >= 2 {
				o.GPUModel = gpuParts[1]
			}
			if len(gpuParts) >= 3 {
				vram, _ := strconv.ParseFloat(gpuParts[2], 64)
				o.VRAMGB = vram
			}
		case "bw", "bandwidth":
			bw, _ := strconv.ParseUint(val, 10, 64)
			o.BWGB = bw
		case "cpu":
			// format: cores:ghz
			cpuParts := strings.SplitN(val, ":", 2)
			if len(cpuParts) >= 1 {
				o.CPUCores, _ = strconv.Atoi(cpuParts[0])
			}
			if len(cpuParts) >= 2 {
				o.CPUGHz, _ = strconv.ParseFloat(cpuParts[1], 64)
			}
			if o.CPUCores == 0 {
				o.CPUCores = runtime.NumCPU()
			}
		case "ram":
			ram, _ := strconv.ParseFloat(val, 64)
			o.RAMGB = ram
		case "disk":
			disk, _ := strconv.ParseUint(val, 10, 64)
			o.DiskGB = disk
		}
	}
	return o
}

func wsScheme() string {
	if s := os.Getenv("SENTRY_WS_SCHEME"); s != "" {
		return s
	}
	return "ws"
}

func wsSchemeForPort(host string, port int) string {
	if s := os.Getenv("SENTRY_WS_SCHEME"); s != "" {
		return s
	}
	// Port 443 implies WSS (WebSocket Secure over HTTPS)
	if port == 443 {
		return "wss"
	}
	return "ws"
}

func newAgent(id, token, group, nexusAddr, servicesRaw, offeringRaw string) *agent {
	ctx, cancel := context.WithCancel(context.Background())
	host, port := parseAddr(nexusAddr, 9090)
	var off *protocol.Offering
	if offeringRaw != "" {
		off = parseOffering(offeringRaw)
	}

	// Parse daemon ports from env (with defaults)
	proxyPort, _ := strconv.Atoi(os.Getenv("SENTRY_PROXY_PORT"))
	if proxyPort <= 0 {
		proxyPort = 3128
	}
	storagePort, _ := strconv.Atoi(os.Getenv("SENTRY_STORAGE_PORT"))
	if storagePort <= 0 {
		storagePort = 8081
	}
	storageDir := os.Getenv("SENTRY_STORAGE_DIR")
	if storageDir == "" {
		storageDir = "/opt/omegavps/mesh"
	}

	resultCh := make(chan protocol.CommandResult, 1024)
	tlsConf := ensureTLSConfig(storageDir)

	a := &agent{
		id:            id,
		token:         token,
		group:         group,
		services:      parseServices(servicesRaw),
		offering:      off,
		baseHost:      host,
		basePort:      port,
		nexusURL:      url.URL{Scheme: wsSchemeForPort(host, port), Host: net.JoinHostPort(host, strconv.Itoa(port)), Path: "/ws"},
		statsCol:      platform.NewCollector(),
		stateEventCh:  make(chan protocol.StateEvent, 1024),
		resultCh:      resultCh,
		streamFrameCh: make(chan protocol.StreamFrame, 4096),
		streamDataCh:  make(chan streamDataPayload, 4096),
		streams:       make(map[string]net.Conn),
		proxyPort:     proxyPort,
		storagePort:   storagePort,
		storageDir:    storageDir,
		tlsConf:       tlsConf,
		ctx:           ctx,
		cancel:        cancel,
	}
	// Wire up state event channel to executor
	a.exec = newExecutor(id, token, a.resultCh, func(evt protocol.StateEvent) {
		select {
		case a.stateEventCh <- evt:
		default:
			slog.Info("[Agent] State event channel full, dropping", "type", evt.Type)
		}
	}, a.startEdgeCacheFromCommand)

	// Terminal output push: same WS write path as state events. Captures
	// the live connection at send time so reconnects keep working.
	a.exec.termPush = func(msg protocol.TerminalSessionMsg) {
		a.connMu.RLock()
		conn := a.conn
		a.connMu.RUnlock()
		if conn == nil {
			return
		}
		env := protocol.NewEnvelope(protocol.TypeTerminalOut, msg)
		if err := a.writeWS(conn, websocket.TextMessage, protocol.MarshalEnv(env), 3*time.Second); err != nil {
			slog.Warn("[Terminal] output push failed", "session", msg.SessionID, "err", err)
		}
	}

	// Proxy output push: same WS write path as terminal output. Proxy
	// sessions are the tunnel data plane — bandwidth-heavy, so a failed
	// push is logged but never wedges the pump.
	a.exec.proxyPush = func(msg protocol.ProxySessionMsg) {
		a.connMu.RLock()
		conn := a.conn
		a.connMu.RUnlock()
		if conn == nil {
			return
		}
		env := protocol.NewEnvelope(protocol.TypeProxyOut, msg)
		if err := a.writeWS(conn, websocket.TextMessage, protocol.MarshalEnv(env), 3*time.Second); err != nil {
			slog.Warn("[Proxy] output push failed", "session", msg.SessionID, "err", err)
		}
	}
	return a
}

// parseAddr splits "host:port" into host and port. If no port, uses default.
func parseAddr(addr string, def int) (string, int) {
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return addr, def
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		return host, def
	}
	return host, port
}

func jitter(d time.Duration) time.Duration {
	// Add ±25% jitter to prevent thundering herd when multiple cells reconnect
	// after a tunnel blip. Uses nanosecond precision for randomness.
	frac := 0.25
	if d <= 0 {
		return 0
	}
	// #nosec G404 — math/rand is fine for timing jitter (not security-critical)
	j := int64(float64(d) * frac * (2*mrand.Float64() - 1))
	return d + time.Duration(j)
}

func (a *agent) connectLoop(resultCh chan protocol.CommandResult) {
	basePort := a.basePort
	tunnelMode := strings.Contains(a.baseHost, "ourproxy") || strings.Contains(a.baseHost, "sryze")

	// ── Adaptive Reconnect Strategy ──
	// Two regimes based on environment:
	//   Tunnel mode (Cloudflare/ourproxy): long backoff (10-60s) because
	//     disconnects are usually transient tunnel blips, not server restarts.
	//     Aggressive reconnect creates noise without benefit.
	//   Direct mode (localhost/IP): shorter backoff (2-30s) for faster
	//     recovery from actual server restarts.

	minBackoff := 2 * time.Second
	maxBackoff := 30 * time.Second
	if tunnelMode {
		minBackoff = 10 * time.Second
		maxBackoff = 60 * time.Second
	}

	backoff := minBackoff
	port := basePort
	retryCount := 0
	lastWasTunnelBlip := false

	for {
		select {
		case <-a.ctx.Done():
			return
		default:
		}

		// Reset to base port at the top of the loop
		port = basePort

		// ── Tunnel blip detection ──
		// If the last error was unexpected EOF (tunnel drop) and we're in
		// tunnel mode, use the full maxBackoff immediately. No point in
		// rapid retries — the tunnel won't heal faster.
		if lastWasTunnelBlip && tunnelMode {
			backoff = maxBackoff
			lastWasTunnelBlip = false
		} else if retryCount >= 3 && retryCount%2 == 0 {
			// Even retries in Phase 2: try a scan port (base+1, +2, ...)
			scanIdx := retryCount/2 - 1
			if scanIdx < 50 {
				port = basePort + 1 + scanIdx
				if scanIdx == 0 {
					slog.Info("Scanning nearby ports starting at...", "port", port)
				}
			} else {
				slog.Info("Full scan cycle complete", "ports", scanIdx)
				retryCount = 0
				backoff = minBackoff
			}
		} else if retryCount >= 3 {
			// Odd retries in Phase 2: back to base port with reset backoff
			backoff = minBackoff
		}

		a.nexusURL.Host = net.JoinHostPort(a.baseHost, strconv.Itoa(port))

		slog.Info("Connecting to Nexus", "url", a.nexusURL.String())
		dialer := *websocket.DefaultDialer
		dialer.Subprotocols = []string{protocol.BinaryProtocolName}
		dialer.ReadBufferSize = 65536
		dialer.WriteBufferSize = 65536
		// TLS verification control:
		// Default: secure (full certificate verification).
		// SENTRY_TLS_INSECURE=1 → skip verification (development only).
		insecure := os.Getenv("SENTRY_TLS_INSECURE")
		if insecure == "" {
			insecure = os.Getenv("FABRIC_TLS_INSECURE")
		}
		dialer.TLSClientConfig = &tls.Config{
			InsecureSkipVerify: insecure == "1",
		}
		conn, _, err := dialer.Dial(a.nexusURL.String(), nil)
		if err == nil {
			// Authenticate before publishing the connection to any other writer.
			// Startup, storage and lifespan frames require heartbeat registration.
			// Cancellation owns the transport while initialization is private.
			stopInitialCancel := context.AfterFunc(a.ctx, func() { _ = conn.Close() })
			heartbeatErr := a.sendHeartbeatTo(conn)
			stopInitialCancel()
			if heartbeatErr != nil {
				_ = conn.Close()
				err = fmt.Errorf("initial heartbeat: %w", heartbeatErr)
			}
		}
		if err != nil {
			retryCount++
			isEOF := strings.Contains(err.Error(), "EOF") || strings.Contains(err.Error(), "reset") || strings.Contains(err.Error(), "close 1006")
			if isEOF && tunnelMode {
				lastWasTunnelBlip = true
			}
			if port == basePort {
				// Base port: adaptive exponential with jitter
				if lastWasTunnelBlip && tunnelMode {
					backoff = maxBackoff
				} else if backoff < maxBackoff {
					backoff = time.Duration(float64(backoff) * 1.5)
					if backoff > maxBackoff {
						backoff = maxBackoff
					}
				}
			} else {
				backoff = minBackoff
			}
			jittered := jitter(backoff)
			slog.Warn("Connection failed, retrying", "port", port, "err", err, "backoff", jittered)
			select {
			case <-a.ctx.Done():
				return
			case <-time.After(jittered):
			}
			continue
		}

		slog.Info("Connected to Nexus", "protocol", conn.Subprotocol())
		backoff = 1 * time.Second
		retryCount = 0
		port = basePort // reset to configured on successful connect

		conn.SetReadDeadline(time.Now().Add(90 * time.Second))
		conn.SetPongHandler(func(string) error {
			conn.SetReadDeadline(time.Now().Add(90 * time.Second))
			return nil
		})
		conn.SetPingHandler(func(appData string) error {
			conn.SetReadDeadline(time.Now().Add(90 * time.Second))
			return a.writeWS(conn, websocket.PongMessage, nil, 5*time.Second)
		})

		a.connMu.Lock()
		if a.ctx.Err() != nil {
			a.connMu.Unlock()
			_ = conn.Close()
			return
		}
		a.conn = conn
		a.connMu.Unlock()

		// Advertise our storage server so Nexus can merge it into the unified filesystem
		a.advertiseStorage()

		err = a.readLoop(conn, resultCh)

		a.connMu.Lock()
		a.conn = nil
		a.connMu.Unlock()
		conn.Close()

		if err != nil {
			slog.Warn("Connection lost:", "err", err)

			// ── Post-Drop Backoff ──
			// When the connection drops (readLoop returns error), we apply
			// adaptive backoff BEFORE the next dial attempt. This prevents
			// the noisy 4-second reconnect cycle when Cloudflare tunnel
			// or network blips drop the connection (dial succeeds every time
			// because the server is up, so the old pre-dial backoff never fired).
			//
			// Tunnel blip (EOF/1006): jump to maxBackoff immediately.
			// Other errors: 1.5x exponential up to maxBackoff.

			isEOF := strings.Contains(err.Error(), "EOF") ||
				strings.Contains(err.Error(), "reset") ||
				strings.Contains(err.Error(), "close 1006")

			if isEOF && tunnelMode {
				backoff = maxBackoff
			} else if backoff < maxBackoff {
				backoff = time.Duration(float64(backoff) * 1.5)
				if backoff > maxBackoff {
					backoff = maxBackoff
				}
			}

			jittered := jitter(backoff)
			slog.Info("Reconnecting", "delay", jittered)
			select {
			case <-a.ctx.Done():
				return
			case <-time.After(jittered):
			}
		}
	}
}

func (a *agent) writeWS(conn *websocket.Conn, msgType int, data []byte, timeout time.Duration) error {
	a.wsMu.Lock()
	defer a.wsMu.Unlock()
	if timeout > 0 {
		_ = conn.SetWriteDeadline(time.Now().Add(timeout))
	}
	return conn.WriteMessage(msgType, data)
}

func (a *agent) readLoop(conn *websocket.Conn, resultCh chan protocol.CommandResult) error {
	// Send initial startup event
	a.sendStateEvent(protocol.StateEvent{
		Type:      protocol.StateNodeStartup,
		NodeID:    a.id,
		Timestamp: float64(time.Now().Unix()),
		Message:   "agent connected",
	})

	// Declare VPS lifespan so Nexus can schedule pre-emptive restarts
	// The platform is detected from system info; lifespan comes from the
	// VPS provider's known limits (handled by lifecycle manager on Nexus).
	a.sendLifespan()

	// Split into two loops: sendLoop (results+events) and readLoop (inbound commands).
	// This eliminates the 500ms blocking read that previously bottlenecked outbound
	// throughput to ~2 messages/second. Results and events now send at wire speed.
	//
	// Before:  100 results = 100 × 500ms = 50 seconds
	// After:   100 results = 100 × ~1ms   = 100 milliseconds
	ctx, cancel := context.WithCancel(a.ctx)
	defer cancel()

	go a.sendLoop(ctx, conn, resultCh)

	for {
		select {
		case <-ctx.Done():
			return nil
		default:
		}

		conn.SetReadDeadline(time.Now().Add(90 * time.Second))
		raw, err := func() (_ []byte, retErr error) {
			// Recover from gorilla/websocket panic on repeated read of
			// a failed connection (v1.5.0+).
			defer func() {
				if r := recover(); r != nil {
					retErr = fmt.Errorf("read panicked: %v", r)
				}
			}()
			_, m, e := conn.ReadMessage()
			return m, e
		}()
		if err != nil {
			return err
		}
		conn.SetReadDeadline(time.Now().Add(90 * time.Second))

		var env protocol.Envelope
		if protocol.IsBinaryFrame(raw) {
			if env, err = protocol.UnmarshalEnvBinary(raw); err != nil {
				slog.Warn("Binary decode error:", "err", err)
				continue
			}
		} else if err := json.Unmarshal(raw, &env); err != nil {
			continue
		}

		switch env.Type {
		case protocol.TypeCommand:
			cmd, err := protocol.UnmarshalCommand(env.Data)
			if err != nil {
				continue
			}
			go a.exec.ExecuteContext(ctx, cmd)

		case protocol.TypeDataChannel:
			offer, err := unmarshalDataChannelOffer(env.Data)
			if err != nil {
				continue
			}
			go a.handleDataChannel(offer)

		case protocol.TypeStreamFrame:
			var frame protocol.StreamFrame
			if err := json.Unmarshal(env.Data, &frame); err != nil {
				continue
			}
			// Preserve stream frame order. Running this in a goroutine allowed DATA to
			// race ahead of OPEN, causing "stream not found" on fresh tunnels.
			a.handleStreamFrame(frame)

		case protocol.TypeStreamData:
			streamID, payload, err := protocol.UnmarshalStreamDataBinary(env.Data)
			if err != nil {
				slog.Info("[Stream] bad binary payload:", "err", err)
				continue
			}
			a.handleStreamData(streamID, payload)

		default:
			continue
		}
	}
}

// sendLoop handles outbound messages (results + state events) in a dedicated
// goroutine. This eliminates the head-of-line blocking that occurred when the
// single readLoop had to wait 500ms between every outbound message.
func (a *agent) sendLoop(ctx context.Context, conn *websocket.Conn, resultCh chan protocol.CommandResult) {
	keepalive := time.NewTicker(10 * time.Second)
	defer keepalive.Stop()
	for {
		select {
		case <-ctx.Done():
			return

		case <-keepalive.C:
			if err := a.writeWS(conn, websocket.PingMessage, []byte("ka"), 5*time.Second); err != nil {
				slog.Warn("Keepalive ping failed:", "err", err)
				return
			}

		case result := <-resultCh:
			env := protocol.NewEnvelope(protocol.TypeResult, result)
			data := protocol.MarshalEnv(env)
			if err := a.writeWS(conn, websocket.TextMessage, data, 5*time.Second); err != nil {
				slog.Warn("Result send failed:", "err", err)
			}

		case evt := <-a.stateEventCh:
			env := protocol.NewEnvelope(protocol.TypeStateEvent, evt)
			data := protocol.MarshalEnv(env)
			if err := a.writeWS(conn, websocket.TextMessage, data, 3*time.Second); err != nil {
				slog.Warn("State event send failed:", "err", err)
			}

		case frame := <-a.streamFrameCh:
			env := protocol.NewEnvelope(protocol.TypeStreamFrame, frame)
			data := protocol.MarshalEnv(env)
			msgType := websocket.TextMessage
			if conn.Subprotocol() == protocol.BinaryProtocolName {
				data = protocol.MarshalEnvBinary(env)
				msgType = websocket.BinaryMessage
			}
			if err := a.writeWS(conn, msgType, data, 30*time.Second); err != nil {
				slog.Warn("Stream frame send failed:", "err", err)
			}

		case payload := <-a.streamDataCh:
			if conn.Subprotocol() == protocol.BinaryProtocolName {
				data := protocol.MarshalStreamDataBinary(payload.streamID, payload.data)
				if err := a.writeWS(conn, websocket.BinaryMessage, data, 60*time.Second); err != nil {
					slog.Warn("Stream data send failed:", "err", err)
				}
			} else {
				frame := protocol.StreamFrame{StreamID: payload.streamID, Op: "data", DataB64: base64.StdEncoding.EncodeToString(payload.data)}
				env := protocol.NewEnvelope(protocol.TypeStreamFrame, frame)
				data := protocol.MarshalEnv(env)
				if err := a.writeWS(conn, websocket.TextMessage, data, 30*time.Second); err != nil {
					slog.Warn("Stream data fallback send failed:", "err", err)
				}
			}
		}
	}
}

// sendStateEvent sends a state event to Nexus immediately (push-based).
// This replaces the need to wait for the next heartbeat poll.
func (a *agent) sendStateEvent(evt protocol.StateEvent) {
	a.connMu.RLock()
	conn := a.conn
	a.connMu.RUnlock()
	if conn == nil {
		return
	}
	env := protocol.NewEnvelope(protocol.TypeStateEvent, evt)
	data := protocol.MarshalEnv(env)
	if err := a.writeWS(conn, websocket.TextMessage, data, 3*time.Second); err != nil {
		slog.Warn("State event send failed:", "err", err)
	}
}

// unmarshalDataChannelOffer parses a DataChannelOffer from raw JSON.
func unmarshalDataChannelOffer(data json.RawMessage) (protocol.DataChannelOffer, error) {
	var o protocol.DataChannelOffer
	err := json.Unmarshal(data, &o)
	return o, err
}

// handleDataChannel processes a peer-to-peer data channel offer from Nexus.
func (a *agent) handleDataChannel(offer protocol.DataChannelOffer) {
	slog.Info("[DataChannel] Handling channel", "id", offer.ChannelID, "direction", offer.Direction, "peer", offer.PeerIP, "port", offer.PeerPort)

	params := map[string]string{
		"channel_id": offer.ChannelID,
		"peer_ip":    offer.PeerIP,
		"peer_port":  fmt.Sprintf("%d", offer.PeerPort),
		"token":      offer.Token,
		"file_path":  offer.FilePath,
		"direction":  offer.Direction,
		"size":       fmt.Sprintf("%d", offer.Size),
	}

	result := a.exec.doOpenDataChannel(params)

	// Send result back
	env := protocol.NewEnvelope(protocol.TypeResult, result)
	data := protocol.MarshalEnv(env)
	a.connMu.RLock()
	conn := a.conn
	a.connMu.RUnlock()
	if conn == nil {
		return
	}
	if err := a.writeWS(conn, websocket.TextMessage, data, 5*time.Second); err != nil {
		slog.Warn("[Agent] sendResult write error:", "err", err)
	}
}

func (a *agent) sendStreamFrame(frame protocol.StreamFrame) {
	select {
	case a.streamFrameCh <- frame:
	case <-a.ctx.Done():
	}
}

func (a *agent) sendStreamData(streamID string, payload []byte) {
	buf := make([]byte, len(payload))
	copy(buf, payload)
	select {
	case a.streamDataCh <- streamDataPayload{streamID: streamID, data: buf}:
	case <-a.ctx.Done():
	}
}

func (a *agent) handleStreamFrame(frame protocol.StreamFrame) {
	switch frame.Op {
	case "open":
		if frame.Network == "" {
			frame.Network = "tcp"
		}
		conn, err := net.DialTimeout(frame.Network, frame.Address, 15*time.Second)
		if err != nil {
			a.sendStreamFrame(protocol.StreamFrame{StreamID: frame.StreamID, Op: "error", Error: err.Error()})
			return
		}
		a.streamsMu.Lock()
		a.streams[frame.StreamID] = conn
		a.streamsMu.Unlock()
		go a.copyStreamToCore(frame.StreamID, conn)

	case "data":
		b, err := base64.StdEncoding.DecodeString(frame.DataB64)
		if err != nil {
			a.sendStreamFrame(protocol.StreamFrame{StreamID: frame.StreamID, Op: "error", Error: err.Error()})
			return
		}
		a.handleStreamData(frame.StreamID, b)

	case "close", "error":
		a.closeStream(frame.StreamID)
	}
}

func (a *agent) handleStreamData(streamID string, payload []byte) {
	a.streamsMu.Lock()
	conn := a.streams[streamID]
	a.streamsMu.Unlock()
	if conn == nil {
		a.sendStreamFrame(protocol.StreamFrame{StreamID: streamID, Op: "error", Error: "stream not found"})
		return
	}
	_ = conn.SetWriteDeadline(time.Now().Add(60 * time.Second))
	if _, err := conn.Write(payload); err != nil {
		a.closeStream(streamID)
		a.sendStreamFrame(protocol.StreamFrame{StreamID: streamID, Op: "error", Error: err.Error()})
	}
}

func (a *agent) copyStreamToCore(streamID string, conn net.Conn) {
	buf := make([]byte, 64*1024)
	for {
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Minute))
		n, err := conn.Read(buf)
		if n > 0 {
			a.sendStreamData(streamID, buf[:n])
		}
		if err != nil {
			a.closeStream(streamID)
			if err != io.EOF {
				a.sendStreamFrame(protocol.StreamFrame{StreamID: streamID, Op: "error", Error: err.Error()})
			} else {
				a.sendStreamFrame(protocol.StreamFrame{StreamID: streamID, Op: "close"})
			}
			return
		}
	}
}

func (a *agent) closeStream(streamID string) {
	a.streamsMu.Lock()
	conn := a.streams[streamID]
	delete(a.streams, streamID)
	a.streamsMu.Unlock()
	if conn != nil {
		_ = conn.Close()
	}
}

// sendLifespan tells Nexus about this node's expected lifetime so the
// lifecycle manager can schedule pre-emptive restarts before the VPS expires.
func (a *agent) sendLifespan() {
	a.connMu.RLock()
	conn := a.conn
	a.connMu.RUnlock()
	if conn == nil {
		return
	}

	// Detect platform from runtime info
	platform := "custom"
	if runtime.GOOS == "linux" {
		// Check for known VPS platforms via environment hints
		// Lightning AI sets LIGHTNING_* env vars; Colab sets COLAB_*
		if os.Getenv("LIGHTNING_INSTANCE_ID") != "" || os.Getenv("LIGHTNING_WORKSPACE_ID") != "" {
			platform = "lightning_ai"
		} else if os.Getenv("COLAB_GPU") != "" || os.Getenv("COLAB_RELEASE_TAG") != "" {
			platform = "colab"
		} else if os.Getenv("VULTR_API_KEY") != "" {
			platform = "vultr"
		}
	}

	lifespan := protocol.VPSLifespan{
		PlatformHint: platform,
		Elapsed:      0, // Nexus will compute from heartbeat timestamps
	}

	env := protocol.NewEnvelope(protocol.TypeLifespan, lifespan)
	data := protocol.MarshalEnv(env)

	a.connMu.RLock()
	conn = a.conn
	a.connMu.RUnlock()
	if conn == nil {
		return
	}

	if err := a.writeWS(conn, websocket.TextMessage, data, 5*time.Second); err != nil {
		slog.Warn("[Agent] lifespan write error:", "err", err)
	}
	slog.Info("[Agent] Declared lifespan", "platform", platform)
}

// sendHeartbeat sends one heartbeat with real system stats (1s interval).
// advertiseStorage tells Nexus about our WebDAV storage server so it can
// merge this node's SSD into the unified mesh filesystem.
func (a *agent) advertiseStorage() {
	// Respect the disable flag — tiny cells and test agents don't need storage
	if os.Getenv("SENTRY_DISABLE_STORAGE") == "true" {
		return
	}
	a.connMu.RLock()
	conn := a.conn
	a.connMu.RUnlock()
	if conn == nil {
		return
	}

	options := map[string]string{
		"port": fmt.Sprintf("%d", a.storagePort),
		"dir":  a.storageDir,
	}
	if a.tlsConf != nil {
		options["tls"] = "true"
	}
	mount := protocol.StorageMount{
		ID:         fmt.Sprintf("node-%s", a.id),
		Driver:     protocol.StorageWebDAV,
		MountPoint: "/mesh",
		Options:    options,
	}

	env := protocol.NewEnvelope(protocol.TypeStorageMount, mount)
	data := protocol.MarshalEnv(env)
	if err := a.writeWS(conn, websocket.TextMessage, data, 3*time.Second); err != nil {
		slog.Warn("[Storage] Advertise failed:", "err", err)
	} else {
		slog.Info("[Storage] Advertised WebDAV on : for unified filesystem", "port", a.storagePort)
	}
}

func (a *agent) serviceSnapshot() []protocol.ServiceAdvert {
	a.serviceMu.Lock()
	defer a.serviceMu.Unlock()
	out := make([]protocol.ServiceAdvert, len(a.services))
	copy(out, a.services)
	return out
}

func (a *agent) addServiceAdvert(name string, port int) {
	a.serviceMu.Lock()
	defer a.serviceMu.Unlock()
	for i := range a.services {
		if a.services[i].Name == name {
			a.services[i].Port = port
			return
		}
	}
	a.services = append(a.services, protocol.ServiceAdvert{Name: name, Port: port})
}

// heartbeatOffering owns its outgoing copy. Inventory is reused per agent and
// consulted each heartbeat; cached observations retain their original timestamp.
func (a *agent) heartbeatOffering(stats *platform.Stats) *protocol.Offering {
	a.capacityOnce.Do(func() {
		if a.capacityInventory == nil {
			a.capacityInventory = resource.NewResourceInventory()
		}
	})
	offering := &protocol.Offering{Type: protocol.OfferingFull, DiskGB: stats.DiskTotalMB / 1024}
	if a.offering != nil {
		*offering = *a.offering
	}
	cpuCap, ramCap := offering.CPUCores, offering.RAMGB
	// Failed/unknown discovery must never reuse configured or host-wide capacity.
	offering.CPUCores, offering.RAMGB, offering.Capacity = 0, 0, nil
	if inv, err := a.capacityInventory.Discover(context.Background()); err == nil && inv != nil {
		offering.Capacity = inv.CapacityEnvelope()
		offering.CPUCores = inv.CPUCount
		offering.RAMGB = float64(inv.MemTotalBytes) / float64(int64(1)<<30)
		// Positive configured values are downward caps, never measurements. A
		// missing observed bound stays unknown rather than being manufactured.
		capBound := func(bound *protocol.CapacityBound, ceiling int64, source string) {
			if bound.UpperBound != nil && ceiling < *bound.UpperBound {
				bound.UpperBound = &ceiling
				bound.Sources = append(bound.Sources, source)
			}
		}
		if cpuCap > 0 {
			if offering.CPUCores > cpuCap {
				offering.CPUCores = cpuCap
			}
			if int64(cpuCap) <= (1<<63-1)/1000 {
				capBound(&offering.Capacity.CPUMillicores, int64(cpuCap)*1000, "offering/cpu_cap")
			}
		}
		if ramCap > 0 && ramCap < float64(int64(1)<<33) {
			if offering.RAMGB > ramCap {
				offering.RAMGB = ramCap
			}
			bytes := int64(ramCap * float64(int64(1)<<30))
			capBound(&offering.Capacity.MemoryTotalBytes, bytes, "offering/ram_cap")
			capBound(&offering.Capacity.MemoryAvailableBytes, bytes, "offering/ram_cap")
		}
	}
	if stats.GPU != nil {
		offering.GPUs = stats.GPU.Count
		offering.GPUModel = stats.GPU.Model
		offering.VRAMGB = float64(stats.GPU.VRAMTotal) / 1024
	}
	return offering
}

func (a *agent) sendHeartbeat() {
	a.connMu.RLock()
	conn := a.conn
	a.connMu.RUnlock()
	if conn == nil {
		return
	}

	if err := a.sendHeartbeatTo(conn); err != nil {
		slog.Warn("Heartbeat failed:", "err", err)
	}
}

// sendHeartbeatTo also initializes an unpublished connection with the full
// authenticated telemetry envelope used by periodic heartbeats.
func (a *agent) sendHeartbeatTo(conn *websocket.Conn) error {
	if a.statsCol == nil {
		return fmt.Errorf("heartbeat telemetry collector is unavailable")
	}
	stats := a.statsCol.Sample()

	offering := a.heartbeatOffering(stats)

	hb := protocol.Heartbeat{
		NodeID:    a.id,
		CPU:       stats.CPUPercent,
		RAM:       stats.RAMUsedMB,
		RAMTotal:  stats.RAMTotalMB,
		Disk:      stats.DiskFreeMB,
		DiskTotal: stats.DiskTotalMB,
		NetSent:   stats.NetSent,
		NetRecv:   stats.NetRecv,
		Sample:    protocol.CloneHeartbeatSample(stats.Sample),
		Uptime:    stats.Uptime,
		Load1:     stats.Load1,
		Load5:     stats.Load5,
		Token:     a.token,
		NodeGroup: a.group,
		Platform:  stats.Platform,
		// Distro detection — Ubuntu vs Arch vs Alpine vs everything else
		// Uses real /etc/os-release + uname + init detection
		Distro:   platform.GetDistro().DistroSummary(),
		Arch:     stats.Arch,
		Services: a.serviceSnapshot(),
		Offering: offering,
	}

	env := protocol.NewEnvelope(protocol.TypeHeartbeat, hb)
	data := protocol.MarshalEnv(env)
	return a.writeWS(conn, websocket.TextMessage, data, 10*time.Second)
}

func (a *agent) sendShutdown() {
	a.connMu.RLock()
	conn := a.conn
	a.connMu.RUnlock()
	if conn == nil {
		return
	}

	// Send state event first (instant notification)
	a.sendStateEvent(protocol.StateEvent{
		Type:      protocol.StateNodeShutdown,
		NodeID:    a.id,
		Timestamp: float64(time.Now().Unix()),
		Message:   "agent shutting down gracefully",
	})

	sd := protocol.Shutdown{NodeID: a.id, Token: a.token}
	env := protocol.NewEnvelope(protocol.TypeShutdown, sd)
	data := protocol.MarshalEnv(env)
	if err := a.writeWS(conn, websocket.TextMessage, data, 3*time.Second); err != nil {
		slog.Warn("[Agent] sendShutdown write error:", "err", err)
	}
}

// ── TLS Configuration ──
// The storage server uses HTTPS to protect file data in transit.
// If SENTRY_TLS_CERT and SENTRY_TLS_KEY are set, use those files.
// Otherwise, generate a self-signed cert in the storage directory.
// The self-signed cert is regenerated on first run and cached.

func ensureTLSConfig(storageDir string) *tls.Config {
	certFile := os.Getenv("SENTRY_TLS_CERT")
	keyFile := os.Getenv("SENTRY_TLS_KEY")

	if certFile != "" && keyFile != "" {
		// User-provided cert files
		cert, err := tls.LoadX509KeyPair(certFile, keyFile)
		if err != nil {
			slog.Warn("[TLS] Failed to load certs — falling back to self-signed", "cert", certFile, "key", keyFile, "err", err)
		} else {
			slog.Info("[TLS] Using cert", "cert", certFile, "key", keyFile)
			return &tls.Config{Certificates: []tls.Certificate{cert}}
		}
	}

	// Generate self-signed cert in storage dir
	os.MkdirAll(storageDir, 0755)
	certPath := filepath.Join(storageDir, "mesh-cert.pem")
	keyPath := filepath.Join(storageDir, "mesh-key.pem")

	// Try loading cached cert first
	cert, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err == nil {
		slog.Info("[TLS] Using cached self-signed cert", "path", certPath)
		return &tls.Config{Certificates: []tls.Certificate{cert}}
	}

	// Generate a new self-signed cert
	slog.Info("[TLS] Generating self-signed cert", "path", certPath)
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		slog.Warn("[TLS] Key gen failed: — storage server will use HTTP", "err", err)
		return nil
	}

	template := x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject: pkix.Name{
			Organization: []string{"OmegaVPS Mesh"},
			CommonName:   "mesh-node",
		},
		NotBefore:             time.Now().Add(-1 * time.Hour),
		NotAfter:              time.Now().Add(365 * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}

	// Add IP SANs
	hostname, _ := os.Hostname()
	template.DNSNames = append(template.DNSNames, hostname, "localhost", "mesh-node")

	certDER, err := x509.CreateCertificate(rand.Reader, &template, &template, &key.PublicKey, key)
	if err != nil {
		slog.Warn("[TLS] Cert creation failed: — storage server will use HTTP", "err", err)
		return nil
	}

	// Write cert PEM
	certOut, err := os.Create(certPath)
	if err != nil {
		slog.Warn("[TLS] Write cert failed: — storage server will use HTTP", "err", err)
		return nil
	}
	pem.Encode(certOut, &pem.Block{Type: "CERTIFICATE", Bytes: certDER})
	certOut.Close()

	// Write key PEM
	keyOut, err := os.Create(keyPath)
	if err != nil {
		slog.Warn("[TLS] Write key failed: — storage server will use HTTP", "err", err)
		os.Remove(certPath)
		return nil
	}
	b, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		keyOut.Close()
		os.Remove(certPath)
		os.Remove(keyPath)
		slog.Warn("[TLS] Marshal key failed: — storage server will use HTTP", "err", err)
		return nil
	}
	pem.Encode(keyOut, &pem.Block{Type: "EC PRIVATE KEY", Bytes: b})
	keyOut.Close()

	cert, err = tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		slog.Warn("[TLS] Reload failed: — storage server will use HTTP", "err", err)
		return nil
	}

	slog.Info("[TLS] Self-signed cert generated — storage server will use HTTPS")
	return &tls.Config{Certificates: []tls.Certificate{cert}}
}

// ── Forward Proxy (for bandwidth aggregation) ──
// Each sentry runs a tiny HTTP forward proxy. The Nexus bandwidth aggregator
// routes traffic through this proxy, so all nodes pool their egress bandwidth.
// Handles HTTP GET/POST/etc (forward) and CONNECT (HTTPS tunnel).

func (a *agent) startForwardProxy() {
	addr := fmt.Sprintf(":%d", a.proxyPort)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		slog.Warn("[Proxy] Failed to start forward proxy", "addr", addr, "err", err)
		return
	}

	if a.tlsConf != nil {
		// HTTPS proxy — clients connect with TLS
		tlsLn := tls.NewListener(ln, a.tlsConf)
		slog.Info("[Proxy] HTTPS forward proxy on : — encrypted bandwidth pooling 🔒", "port", a.proxyPort)
		for {
			conn, err := tlsLn.Accept()
			if err != nil {
				continue
			}
			go a.handleProxyClient(conn)
		}
	} else {
		// HTTP proxy (fallback)
		slog.Info("[Proxy] HTTP forward proxy on : — no TLS ⚠️", "port", a.proxyPort)
		for {
			conn, err := ln.Accept()
			if err != nil {
				continue
			}
			go a.handleProxyClient(conn)
		}
	}
}

func (a *agent) handleProxyClient(client net.Conn) {
	defer client.Close()
	client.SetDeadline(time.Now().Add(30 * time.Second))

	buf := make([]byte, 4096)
	n, err := client.Read(buf)
	if err != nil {
		return
	}

	// Parse the first line to determine CONNECT vs regular HTTP
	request := string(buf[:n])
	firstLine := strings.SplitN(request, "\r\n", 2)[0]
	parts := strings.SplitN(firstLine, " ", 3)
	if len(parts) < 2 {
		return
	}

	method := parts[0]
	rawURL := parts[1]

	if method == "CONNECT" {
		// HTTPS CONNECT tunnel
		hostPort := rawURL
		backend, err := net.DialTimeout("tcp", hostPort, 10*time.Second)
		if err != nil {
			client.Write([]byte("HTTP/1.1 502 Bad Gateway\r\n\r\n"))
			return
		}
		defer backend.Close()
		client.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))

		// Bidirectional copy
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { io.Copy(backend, client); wg.Done() }()
		go func() { io.Copy(client, backend); wg.Done() }()
		wg.Wait()
		return
	}

	// Regular HTTP forward proxy
	targetURL, err := url.Parse(rawURL)
	if err != nil || !targetURL.IsAbs() {
		return
	}

	// Build forward request
	req, err := http.ReadRequest(bufio.NewReader(strings.NewReader(request)))
	if err != nil {
		// Simple forward: just dial and pipe
		backend, err := net.DialTimeout("tcp", targetURL.Host, 10*time.Second)
		if err != nil {
			return
		}
		defer backend.Close()
		backend.Write(buf[:n])
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { io.Copy(backend, client); wg.Done() }()
		go func() { io.Copy(client, backend); wg.Done() }()
		wg.Wait()
		return
	}

	// Use http.Client with timeout to forward through ourselves
	req.RequestURI = ""
	httpClient := &http.Client{Timeout: 10 * time.Second}
	resp, err := httpClient.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()

	resp.Write(client)
}

// ── Storage Server (for unified filesystem) ──
// Each sentry exposes its local SSD as a simple HTTP file server.
// The Nexus mount manager auto-discovers these and merges them into
// ONE unified namespace — so 10 VPS SSDs appear as a single filesystem.
// Supports GET (read), PUT (write), MKCOL (mkdir), DELETE (rm), PROPFIND (ls).

func (a *agent) startStorageServer() {
	// Ensure storage directory exists
	os.MkdirAll(a.storageDir, 0755)

	mux := http.NewServeMux()
	mux.HandleFunc("/", a.handleStorageRequest)

	addr := fmt.Sprintf(":%d", a.storagePort)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		slog.Warn("[Storage] Failed to start", "addr", addr, "err", err)
		return
	}

	if a.tlsConf != nil {
		// HTTPS mode
		tlsLn := tls.NewListener(ln, a.tlsConf)
		server := &http.Server{Addr: addr, Handler: mux}
		slog.Info("[Storage] HTTPS WebDAV server", "port", a.storagePort, "dir", a.storageDir)
		go server.Serve(tlsLn)
	} else {
		// HTTP mode (fallback)
		server := &http.Server{Addr: addr, Handler: mux}
		slog.Info("[Storage] HTTP WebDAV server (no TLS)", "port", a.storagePort, "dir", a.storageDir)
		go server.Serve(ln)
	}
}

func (a *agent) handleStorageRequest(w http.ResponseWriter, r *http.Request) {
	// Clean and resolve path (prevent directory traversal)
	p := path.Clean(r.URL.Path)
	p = strings.TrimPrefix(p, "/")
	localPath := filepath.Join(a.storageDir, p)
	if !strings.HasPrefix(filepath.Clean(localPath), filepath.Clean(a.storageDir)) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}

	switch r.Method {
	case http.MethodGet, http.MethodHead:
		info, err := os.Stat(localPath)
		if err != nil {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		if info.IsDir() {
			// Directory listing as JSON
			entries, err := os.ReadDir(localPath)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			type entry struct {
				Name    string `json:"name"`
				IsDir   bool   `json:"is_dir"`
				Size    int64  `json:"size"`
				ModTime int64  `json:"mod_time"`
			}
			var result []entry
			for _, e := range entries {
				info, _ := e.Info()
				size := int64(0)
				var mod int64
				if info != nil {
					size = info.Size()
					mod = info.ModTime().Unix()
				}
				result = append(result, entry{
					Name: e.Name(), IsDir: e.IsDir(), Size: size, ModTime: mod,
				})
			}
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(result)
			return
		}
		http.ServeFile(w, r, localPath)

	case http.MethodPut:
		os.MkdirAll(filepath.Dir(localPath), 0755)
		f, err := os.Create(localPath)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		defer f.Close()
		io.Copy(f, r.Body)
		w.WriteHeader(http.StatusCreated)

	case "MKCOL":
		err := os.MkdirAll(localPath, 0755)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusCreated)

	case http.MethodDelete:
		err := os.RemoveAll(localPath)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)

	default:
		w.Header().Set("Allow", "GET, PUT, DELETE, MKCOL, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func main() {
	// Service install mode
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "install":
			binary, _ := os.Executable()
			id := os.Getenv("SENTRY_NODE_ID")
			if id == "" {
				id = "vps-unknown"
			}
			nexus := os.Getenv("NEXUS_ADDR")
			if nexus == "" {
				nexus = "localhost:9090"
			}
			tok := os.Getenv("NEXUS_AUTH_TOKEN")
			fmt.Println(platform.InstallService(binary, id, nexus, tok))
			return
		case "remove":
			fmt.Println(platform.RemoveService())
			return
		}
	}

	nodeID := os.Getenv("SENTRY_NODE_ID")
	if nodeID == "" {
		nodeID = "vps-unknown"
	}
	authToken := os.Getenv("NEXUS_AUTH_TOKEN")
	nexusAddr := os.Getenv("NEXUS_ADDR")
	if nexusAddr == "" {
		nexusAddr = "localhost:9090"
	}
	nodeGroup := os.Getenv("SENTRY_GROUP")
	if nodeGroup == "" {
		nodeGroup = "default"
	}

	nodeServices := os.Getenv("SENTRY_SERVICES")
	nodeOffering := os.Getenv("SENTRY_OFFERING")
	a := newAgent(nodeID, authToken, nodeGroup, nexusAddr, nodeServices, nodeOffering)

	// Start async GPU detection (sub-millisecond reads from here on)
	platform.InitGPU()

	slog.Info("Sentry starting", "id", nodeID, "group", nodeGroup, "os", runtime.GOOS, "arch", runtime.GOARCH, "nexus", nexusAddr)

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)

	go a.connectLoop(a.resultCh)

	// Heartbeat every 1s (was 10s) — sub-second keepalive for faster crash detection
	go func() {
		ticker := time.NewTicker(1 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				a.sendHeartbeat()
			case <-a.ctx.Done():
				return
			}
		}
	}()

	// Start forward proxy (for bandwidth aggregation) unless disabled for tiny Cells.
	if os.Getenv("SENTRY_DISABLE_PROXY") != "true" {
		go a.startForwardProxy()
	} else {
		slog.Info("[Proxy] Disabled by SENTRY_DISABLE_PROXY=true")
	}

	// Start storage server (for unified filesystem) unless disabled for tiny Cells.
	if os.Getenv("SENTRY_DISABLE_STORAGE") != "true" {
		go a.startStorageServer()
	} else {
		slog.Info("[Storage] Disabled by SENTRY_DISABLE_STORAGE=true")
	}

	// Start packet-pair bandwidth probe responder (for adaptive bandwidth scheduler)
	// Listens on SENTRY_PROBE_PORT (default 37893).
	// The Nexus server's PathScorer sends UDP probe bursts to this port
	// to measure path quality and bottleneck bandwidth.
	probePort := 37893
	if p := os.Getenv("SENTRY_PROBE_PORT"); p != "" {
		if parsed, err := strconv.Atoi(p); err == nil && parsed > 0 && parsed < 65536 {
			probePort = parsed
		}
	}
	ppr := newPacketpairResponder(probePort)
	if err := ppr.Start(); err != nil {
		slog.Warn("[PacketPair] Failed to start on ::", "port", probePort, "err", err)
	} else {
		slog.Info("[PacketPair] Bandwidth probe responder on :", "port", probePort)
		defer ppr.Stop()
	}

	// Auto-compact every 1h
	go func() {
		ticker := time.NewTicker(1 * time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				a.exec.Execute(protocol.Command{CmdID: "local-opt", Action: "optimize"})
			case <-a.ctx.Done():
				return
			}
		}
	}()

	sig := <-sigCh
	slog.Warn("Signal received, sending shutdown notice", "signal", sig)
	a.sendShutdown()
	time.Sleep(500 * time.Millisecond)
	a.cancel()
	slog.Info("Exited cleanly.")
	os.Exit(0)
}
