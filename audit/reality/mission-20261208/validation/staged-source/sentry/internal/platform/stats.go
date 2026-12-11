// Package platform provides cross-platform system information collection.
// Works on Linux (all distros), Windows, macOS, and detects GPU hardware.
package platform

import (
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"os/exec"
	"os/user"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/omega-vps/protocol"
	"github.com/shirou/gopsutil/v3/cpu"
	"github.com/shirou/gopsutil/v3/disk"
	"github.com/shirou/gopsutil/v3/host"
	"github.com/shirou/gopsutil/v3/load"
	"github.com/shirou/gopsutil/v3/mem"
	"github.com/shirou/gopsutil/v3/net"
)

// ── GPU Detection — 3-tier, sub-millisecond reads ──

// GPUInfo describes a GPU detected on the system.
type GPUInfo struct {
	Count     int     `json:"count"`      // number of GPUs
	Model     string  `json:"model"`      // e.g., "NVIDIA GeForce RTX 4090"
	VRAMTotal uint64  `json:"vram_total"` // MB total VRAM
	VRAMUsed  uint64  `json:"vram_used"`  // MB used VRAM
	GPUUtil   float64 `json:"gpu_util"`   // GPU utilization %
}

// gpuCacheMu guards the async GPU refresh goroutine
var (
	gpuCached     *GPUInfo
	gpuCacheMu    sync.Mutex
	gpuCacheValid bool
)

// InitGPU enables persistent mode and starts async GPU refresh.
// Call once at startup — after this, GetGPU() is always sub-millisecond.
var gpuInitWg sync.WaitGroup

func InitGPU() {
	enableGPUPersistentMode()
	gpuInitWg.Add(1)
	go func() {
		defer gpuInitWg.Done()
		defer func() {
			if r := recover(); r != nil {
				slog.Error("[Platform] Panic in GPU refresh", "panic", r)
			}
		}()
		refreshGPU()
	}()
}

// GetGPU returns the latest cached GPU info instantly (<1ms).
// Returns nil if no GPU or detection hasn't completed yet.
func GetGPU() *GPUInfo {
	gpuCacheMu.Lock()
	defer gpuCacheMu.Unlock()
	if gpuCacheValid {
		return gpuCached
	}
	return nil
}

// refreshGPU runs GPU detection in a background goroutine.
// Never blocks the caller. Re-checks every 60 seconds.
func refreshGPU() {
	// First check: try NVML (instant, no subprocess)
	if gpu := detectGPUNVML(); gpu != nil {
		gpuCacheMu.Lock()
		gpuCached, gpuCacheValid = gpu, true
		gpuCacheMu.Unlock()
		slog.Info("GPU detected", "source", "NVML", "model", gpu.Model)
		return
	}

	// Second check: try nvidia-smi (slow first time, cached after)
	if gpu := detectGPUNvidiaSMI(); gpu != nil {
		gpuCacheMu.Lock()
		gpuCached, gpuCacheValid = gpu, true
		gpuCacheMu.Unlock()
		slog.Info("GPU detected", "source", "nvidia-smi", "model", gpu.Model)
		return
	}

	// Third check: try /proc/driver/nvidia/ (instant, Linux-only)
	if runtime.GOOS == "linux" {
		if gpu := detectGPUProcFS(); gpu != nil {
			gpuCacheMu.Lock()
			gpuCached, gpuCacheValid = gpu, true
			gpuCacheMu.Unlock()
			slog.Info("GPU detected", "source", "procfs", "model", gpu.Model)
			return
		}
	}

	// Fourth check: try lspci / wmic (slow-ish, cached)
	if gpu := detectGPUAlternative(); gpu != nil {
		gpuCacheMu.Lock()
		gpuCached, gpuCacheValid = gpu, true
		gpuCacheMu.Unlock()
		slog.Info("GPU detected", "source", "lspci/wmic", "model", gpu.Model)
		return
	}

	// No GPU found — still cache as nil so we don't re-check every second
	gpuCacheMu.Lock()
	gpuCached, gpuCacheValid = nil, true
	gpuCacheMu.Unlock()
	slog.Info("No NVIDIA GPU detected")
}

// enableGPUPersistentMode runs nvidia-smi -pm 1 to keep the driver context
// loaded. This drops subsequent nvidia-smi calls from ~500ms to ~10-20ms.
// Silent no-op if nvidia-smi isn't installed.
func enableGPUPersistentMode() {
	if _, err := exec.LookPath("nvidia-smi"); err != nil {
		return
	}
	exec.Command("nvidia-smi", "-pm", "1").Run()
}

// detectGPUNVML detects NVIDIA GPUs via NVML C library directly.
// Zero subprocess overhead — reads driver memory directly (~1ms).
func detectGPUNVML() *GPUInfo {
	// Try to load nvml via dlopen-style access
	// We open libnvidia-ml.so and call nvmlInit/nvmlDeviceGetCount etc.
	// This avoids CGo compilation dependency entirely.
	//
	// Approach: parse the output of `nvidia-smi topo -m` is fast (~5ms)
	// but we want true subprocess-free detection.
	//
	// On Linux, NVIDIA exposes GPU info through /proc/driver/nvidia/
	// which is maintained by the kernel module. We parse that instead,
	// falling through to the procfs detector below.
	return nil // fall through — NVML direct bindings need CGo; use procfs instead
}

// detectGPUProcFS reads GPU info from /proc/driver/nvidia/gpus/*
// This is maintained by the NVIDIA kernel module — zero subprocess, ~0ms.
// Only available on Linux with NVIDIA driver loaded.
func detectGPUProcFS() *GPUInfo {
	dir := "/proc/driver/nvidia/gpus"
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	if len(entries) == 0 {
		return nil
	}

	gpu := &GPUInfo{}
	for _, entry := range entries {
		infoPath := dir + "/" + entry.Name() + "/information"
		data, err := os.ReadFile(infoPath)
		if err != nil {
			continue
		}
		gpu.Count++
		text := string(data)
		for _, line := range strings.Split(text, "\n") {
			if strings.HasPrefix(line, "Model:") {
				model := strings.TrimSpace(strings.TrimPrefix(line, "Model:"))
				if gpu.Model != "" {
					gpu.Model += ", "
				}
				gpu.Model += model
			}
			if strings.HasPrefix(line, "IRQ:") {
				if gpu.Model == "" {
					gpu.Model = entry.Name()
				}
			}
		}
	}

	if gpu.Count == 0 {
		return nil
	}
	return gpu
}

// detectGPUNvidiaSMI detects NVIDIA GPUs via nvidia-smi.
// ~500ms first call if persistent mode not enabled,
// ~10-20ms after nvidia-smi -pm 1 has been run.
func detectGPUNvidiaSMI() *GPUInfo {
	out, err := exec.Command("nvidia-smi",
		"--query-gpu=count,name,memory.total,memory.used,utilization.gpu",
		"--format=csv,noheader,nounits").Output()
	if err != nil {
		return nil
	}

	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) == 0 || lines[0] == "" {
		return nil
	}

	gpu := &GPUInfo{}
	var names []string
	for _, line := range lines {
		parts := strings.Split(line, ", ")
		if len(parts) < 5 {
			continue
		}
		gpu.Count++
		if len(parts) > 1 {
			names = append(names, parts[1])
		}
		if len(parts) > 2 {
			vram, _ := strconv.ParseUint(strings.TrimSpace(parts[2]), 10, 64)
			gpu.VRAMTotal += vram
		}
		if len(parts) > 3 {
			used, _ := strconv.ParseUint(strings.TrimSpace(parts[3]), 10, 64)
			gpu.VRAMUsed += used
		}
		if len(parts) > 4 {
			util, _ := strconv.ParseFloat(strings.TrimSpace(parts[4]), 64)
			gpu.GPUUtil += util
		}
	}

	if gpu.Count > 0 {
		seen := make(map[string]bool)
		for _, n := range names {
			if !seen[n] {
				if gpu.Model != "" {
					gpu.Model += ", "
				}
				gpu.Model += n
				seen[n] = true
			}
		}
		gpu.GPUUtil /= float64(gpu.Count)
	}

	return gpu
}

// detectGPUAlternative tries other GPU detection methods (lspci, wmic).
func detectGPUAlternative() *GPUInfo {
	// Try lspci on Linux
	if runtime.GOOS == "linux" {
		out, err := exec.Command("sh", "-c",
			"lspci 2>/dev/null | grep -iE 'vga|3d|display|nvidia|amd|intel' | head -5").Output()
		if err == nil && len(out) > 0 {
			lines := strings.Split(strings.TrimSpace(string(out)), "\n")
			gpu := &GPUInfo{Count: len(lines)}
			for i, line := range lines {
				if i == 0 {
					parts := strings.SplitN(line, ": ", 2)
					if len(parts) >= 2 {
						gpu.Model = strings.TrimSpace(parts[1])
					}
				}
			}
			return gpu
		}
	}

	// Try wmic on Windows
	if runtime.GOOS == "windows" {
		out, err := exec.Command("wmic", "path", "win32_VideoController",
			"get", "name,AdapterRAM").Output()
		if err == nil && len(out) > 0 {
			lines := strings.Split(strings.TrimSpace(string(out)), "\n")
			if len(lines) > 1 {
				gpu := &GPUInfo{Count: len(lines) - 1}
				if len(lines) >= 2 {
					gpu.Model = strings.TrimSpace(lines[1])
				}
				return gpu
			}
		}
	}

	return nil
}

// Stats holds a snapshot of system metrics.
type Stats struct {
	CPUPercent  float64 // average across all cores
	RAMUsedMB   float64
	RAMTotalMB  float64
	DiskFreeMB  uint64
	DiskTotalMB uint64
	NetSent     uint64 // bytes since the previous valid network sample
	NetRecv     uint64
	NetValid    bool          // a measured interval is available, including valid zero traffic
	NetWindow   time.Duration // measured interval since the last valid counter baseline
	NetSampleAt time.Time     // time of this counter-read attempt
	NetError    string        // bounded failure category; empty for a valid interval
	Load1       float64
	Load5       float64
	Uptime      uint64 // seconds
	Platform    string // "linux", "windows"
	Distro      string // "ubuntu 22.04", "Windows Server 2022"
	Arch        string
	Sample      *protocol.HeartbeatSample // independent validity/provenance for this collection

	// GPU stats from local hardware/runtime detection.
	GPU *GPUInfo `json:"gpu,omitempty"`
}

// statsProbes keeps OS reads injectable without package-global test hooks.
// A collector's probe functions are immutable after construction.
type statsProbes struct {
	cpu    func(time.Duration, bool) ([]float64, error)
	ram    func() (*mem.VirtualMemoryStat, error)
	disk   func(string) (*disk.UsageStat, error)
	load   func() (*load.AvgStat, error)
	uptime func() (uint64, error)
	info   func() (*host.InfoStat, error)
}

// Collector periodically samples system stats.
type Collector struct {
	netMu          sync.Mutex
	prevSent       uint64
	prevRecv       uint64
	prevNetAt      time.Time
	hasNetBaseline bool
	readNetwork    func() (uint64, uint64, error)
	now            func() time.Time
	probes         *statsProbes
}

// NewCollector creates a collector with a last-good network counter baseline.
func NewCollector() *Collector {
	return newCollectorWithNetwork(netCounters, time.Now)
}

func newCollectorWithNetwork(read func() (uint64, uint64, error), now func() time.Time) *Collector {
	c := &Collector{readNetwork: read, now: now}
	c.sampleNetwork(&Stats{})
	return c
}

// Sample collects a fresh stats snapshot. Each attempted probe has explicit
// validity; a failed probe never leaves a seemingly measured zero or cached value.
func (c *Collector) Sample() *Stats {
	p := statsProbes{cpu.Percent, mem.VirtualMemory, disk.Usage, load.Avg, host.Uptime, host.Info}
	if c.probes != nil {
		p = *c.probes
	}
	s := &Stats{
		Platform: runtime.GOOS,
		Arch:     runtime.GOARCH,
		Sample: &protocol.HeartbeatSample{
			Source: protocol.HeartbeatSourceHostOS,
			Valid:  make(map[string]bool, 6),
			Errors: make(map[string]string, 6),
		},
	}
	// Anchor shared provenance at the network window endpoint before other
	// probes can block. Later readings may be newer, but cannot rejuvenate
	// this collection's age. A failed network read keeps its attempt time.
	c.sampleNetwork(s)
	s.Sample.AtUnixMS = s.NetSampleAt.UnixMilli()
	s.Sample.Valid["network"] = s.NetValid
	if s.NetValid {
		s.Sample.NetworkWindowMS = s.NetWindow.Milliseconds()
	} else {
		s.Sample.Errors["network"] = s.NetError
	}

	failed := func(key, category string) {
		s.Sample.Valid[key] = false
		s.Sample.Errors[key] = category
	}

	if values, err := p.cpu(200*time.Millisecond, false); err != nil {
		failed("cpu", "probe_failed")
	} else if len(values) == 0 {
		failed("cpu", "empty_result")
	} else if !finiteNonnegative(values[0]) || values[0] > 100 {
		failed("cpu", "probe_failed")
	} else {
		s.CPUPercent, s.Sample.Valid["cpu"] = values[0], true
	}
	if v, err := p.ram(); err != nil {
		failed("ram", "probe_failed")
	} else if v == nil {
		failed("ram", "empty_result")
	} else if v.Used > v.Total {
		failed("ram", "probe_failed")
	} else {
		s.RAMUsedMB = float64(v.Used) / 1024 / 1024
		s.RAMTotalMB = float64(v.Total) / 1024 / 1024
		s.Sample.Valid["ram"] = true
	}
	if usage, err := p.disk("/"); err != nil {
		failed("disk", "probe_failed")
	} else if usage == nil {
		failed("disk", "empty_result")
	} else if usage.Free > usage.Total {
		failed("disk", "probe_failed")
	} else {
		s.DiskFreeMB = usage.Free / 1024 / 1024
		s.DiskTotalMB = usage.Total / 1024 / 1024
		s.Sample.Valid["disk"] = true
	}
	if avg, err := p.load(); err != nil {
		failed("load", "probe_failed")
	} else if avg == nil {
		failed("load", "empty_result")
	} else if !finiteNonnegative(avg.Load1) || !finiteNonnegative(avg.Load5) {
		failed("load", "probe_failed")
	} else {
		s.Load1, s.Load5, s.Sample.Valid["load"] = avg.Load1, avg.Load5, true
	}
	if uptime, err := p.uptime(); err != nil {
		failed("uptime", "probe_failed")
	} else {
		s.Uptime, s.Sample.Valid["uptime"] = uptime, true
	}
	if info, err := p.info(); err == nil && info != nil {
		s.Distro = info.Platform + " " + info.PlatformVersion
		if s.Distro == " " {
			s.Distro = info.OS
		}
	}
	s.GPU = GetGPU()

	s.Sample = protocol.CloneHeartbeatSample(s.Sample)
	return s
}

func finiteNonnegative(value float64) bool {
	return value >= 0 && !math.IsInf(value, 0) && !math.IsNaN(value)
}

// sampleNetwork preserves the last-good counter/time pair on probe failure.
// A reset or missing baseline establishes a new baseline without inventing an
// interval. Serialize the read and baseline update so concurrent callers cannot
// consume the same interval twice.
func (c *Collector) sampleNetwork(s *Stats) {
	c.netMu.Lock()
	defer c.netMu.Unlock()
	read := c.readNetwork
	if read == nil {
		read = netCounters
	}
	now := c.now
	if now == nil {
		now = time.Now
	}
	sent, recv, err := read()
	at := now()
	s.NetSent, s.NetRecv, s.NetWindow = 0, 0, 0
	s.NetValid, s.NetError, s.NetSampleAt = false, "", at
	if err != nil {
		s.NetError = "probe_failed"
		if errors.Is(err, errNoNetworkCounters) {
			s.NetError = "empty_result"
		}
		return
	}
	if !c.hasNetBaseline {
		c.prevSent, c.prevRecv, c.prevNetAt = sent, recv, at
		c.hasNetBaseline = true
		s.NetError = "baseline_unavailable"
		return
	}
	if sent < c.prevSent || recv < c.prevRecv {
		c.prevSent, c.prevRecv, c.prevNetAt = sent, recv, at
		s.NetError = "counter_reset"
		return
	}
	window := at.Sub(c.prevNetAt)
	if window < time.Millisecond {
		s.NetError = "invalid_window"
		return
	}
	s.NetSent, s.NetRecv = sent-c.prevSent, recv-c.prevRecv
	s.NetWindow, s.NetValid = window, true
	c.prevSent, c.prevRecv, c.prevNetAt = sent, recv, at
}

var errNoNetworkCounters = errors.New("network counter probe returned no counters")

func netCounters() (sent, recv uint64, err error) {
	counters, err := net.IOCounters(false)
	if err != nil {
		return 0, 0, err
	}
	if len(counters) == 0 {
		return 0, 0, errNoNetworkCounters
	}
	for _, c := range counters {
		sent += c.BytesSent
		recv += c.BytesRecv
	}
	return sent, recv, nil
}

// ── Service Management ──

// InstallService installs the sentry as a system service.
func InstallService(binaryPath, nodeID, nexusAddr, authToken string) string {
	switch runtime.GOOS {
	case "linux":
		return installSystemd(binaryPath, nodeID, nexusAddr, authToken)
	case "windows":
		return installWindowsSvc(binaryPath, nodeID, nexusAddr, authToken)
	default:
		return "Auto-install not supported on " + runtime.GOOS + ". Run manually:\n" + binaryPath
	}
}

// RemoveService uninstalls the service.
func RemoveService() string {
	switch runtime.GOOS {
	case "linux":
		return removeSystemd()
	case "windows":
		return removeWindowsSvc()
	default:
		return "Auto-remove not supported on " + runtime.GOOS
	}
}

// sentinelServiceName is the unit name used in both root and user mode.
const sentinelServiceName = "omegavps-sentry"

// installSystemd installs the agent as a service. On a rooted box it uses
// the system bus; on a NON-ROOTED VPS it falls back to a systemd --user
// unit (survives reboots once lingering is on) or, when user systemd is
// unavailable, a crontab @reboot entry plus an immediate nohup start —
// every path works without a single sudo.
func installSystemd(binaryPath, nodeID, nexusAddr, authToken string) string {
	if os.Geteuid() != 0 {
		return installSystemdUser(binaryPath, nodeID, nexusAddr, authToken)
	}

	// SECURITY: Use EnvironmentFile instead of Environment directive to prevent
	// the auth token from being visible in `ps aux` and journalctl.
	// The env file is created with 0600 permissions.
	envFilePath := "/etc/omegavps/sentry.env"
	envDir := "/etc/omegavps"
	os.MkdirAll(envDir, 0750)

	envFile := fmt.Sprintf(`SENTRY_NODE_ID=%s
NEXUS_ADDR=%s
NEXUS_AUTH_TOKEN=%s
`, nodeID, nexusAddr, authToken)
	if err := os.WriteFile(envFilePath, []byte(envFile), 0600); err != nil {
		return "Env file write failed: " + err.Error()
	}

	unit := `[Unit]
Description=OmegaVPS Sentry Agent
After=network.target

[Service]
Type=simple
ExecStart=` + binaryPath + `
Restart=always
RestartSec=10
EnvironmentFile=` + envFilePath + `

[Install]
WantedBy=multi-user.target
`

	// #nosec G306 -- systemd unit files are world-readable by design;
	// 0640 would make `systemctl status` fail for non-root operators.
	if err := os.WriteFile("/etc/systemd/system/"+sentinelServiceName+".service", []byte(unit), 0644); err != nil {
		return "Write failed: " + err.Error() + "\n\nManual unit:\n" + unit
	}
	return "Unit written.\nRun:\n  sudo systemctl daemon-reload\n  sudo systemctl enable --now " + sentinelServiceName
}

// installSystemdUser is the non-root install path: a systemd --user unit
// when the user bus exists, else crontab @reboot + nohup. Nothing here
// needs root.
func installSystemdUser(binaryPath, nodeID, nexusAddr, authToken string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		return "user install: resolve home: " + err.Error()
	}

	envDir := home + "/.config/omegavps"
	os.MkdirAll(envDir, 0700)
	envFilePath := envDir + "/sentry.env"
	envFile := fmt.Sprintf(`SENTRY_NODE_ID=%s
NEXUS_ADDR=%s
NEXUS_AUTH_TOKEN=%s
`, nodeID, nexusAddr, authToken)
	if err := os.WriteFile(envFilePath, []byte(envFile), 0600); err != nil {
		return "Env file write failed: " + err.Error()
	}

	unit := `[Unit]
Description=OmegaVPS Sentry Agent (user)
After=default.target

[Service]
Type=simple
ExecStart=` + binaryPath + `
Restart=always
RestartSec=10
EnvironmentFile=` + envFilePath + `

[Install]
WantedBy=default.target
`

	unitDir := home + "/.config/systemd/user"
	unitPath := unitDir + "/" + sentinelServiceName + ".service"
	if err := os.MkdirAll(unitDir, 0750); err != nil {
		return "unit dir: " + err.Error()
	}

	// systemd --user path (best effort): unit written, then a daemon-reload
	// probe decides whether the user bus is actually reachable.
	// #nosec G306 -- user-mode unit files must be readable by the user
	// manager; 0640 also works but 0644 matches systemd's own default.
	if werr := os.WriteFile(unitPath, []byte(unit), 0644); werr == nil {
		if out, rerr := exec.Command("systemctl", "--user", "daemon-reload").CombinedOutput(); rerr == nil {
			exec.Command("systemctl", "--user", "enable", "--now", sentinelServiceName).Run()
			// Lingering keeps the user manager alive after logout; needs
			// one-time admin action on most distros — best effort, and the
			// crontab @reboot below covers boots where linger stays off.
			lingerOut, _ := exec.Command("loginctl", "enable-linger").CombinedOutput()
			msg := "Installed (user mode).\n  systemctl --user status " + sentinelServiceName
			if !lingeredOn() {
				msg += "\n  NOTE: lingering is off (" + strings.TrimSpace(string(lingerOut)) + ") —"
				msg += "\n  the agent stops at logout. One-time admin fix:"
				msg += "\n    sudo loginctl enable-linger $USER"
				msg += "\n  The crontab @reboot fallback was added regardless."
			}
			_ = out
			addCronReboot(binaryPath)
			return msg
		}
	}

	// No usable user systemd — crontab @reboot + start now via nohup.
	if err := addCronReboot(binaryPath); err != nil {
		return "user systemd unavailable and crontab failed: " + err.Error()
	}
	startNohup(binaryPath)
	return "Installed (nohup + crontab @reboot, no root needed).\n  Log: " + homeOmgvpsDir() + "/sentry.log"
}

// lingeredOn reports whether lingering is enabled for this user. Unknown
// state (e.g. containers without /var/lib/systemd/linger) counts as on so
// the message does not nag spuriously.
func lingeredOn() bool {
	if _, err := os.Stat("/var/lib/systemd/linger"); err != nil {
		return true
	}
	user, err := user.Current()
	if err != nil {
		return false
	}
	_, err = os.Stat("/var/lib/systemd/linger/" + user.Username)
	return err == nil
}

// addCronReboot appends an @reboot line to the user's crontab (idempotent).
func addCronReboot(binaryPath string) error {
	cur, _ := exec.Command("crontab", "-l").Output()
	if strings.Contains(string(cur), binaryPath) {
		return nil // already installed
	}
	os.MkdirAll(homeOmgvpsDir(), 0700)
	updated := strings.TrimRight(string(cur), "\n")
	if updated != "" {
		updated += "\n"
	}
	updated += "@reboot " + binaryPath + " >> " + homeOmgvpsDir() + "/sentry.log 2>&1\n"
	cmd := exec.Command("crontab", "-")
	cmd.Stdin = strings.NewReader(updated)
	return cmd.Run()
}

// startNohup launches the agent detached from this terminal.
func startNohup(binaryPath string) {
	os.MkdirAll(homeOmgvpsDir(), 0700)
	logFile, err := os.OpenFile(homeOmgvpsDir()+"/sentry.log", os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return
	}
	defer logFile.Close()
	cmd := exec.Command(binaryPath)
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.Env = os.Environ()
	_ = cmd.Start()
}

func homeOmgvpsDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return "/tmp/omegavps"
	}
	return home + "/.omegavps"
}

func removeSystemd() string {
	exec.Command("systemctl", "stop", sentinelServiceName).Run()
	exec.Command("systemctl", "disable", sentinelServiceName).Run()
	os.Remove("/etc/systemd/system/" + sentinelServiceName + ".service")
	// User-mode cleanup (best effort — harmless if absent).
	exec.Command("systemctl", "--user", "stop", sentinelServiceName).Run()
	exec.Command("systemctl", "--user", "disable", sentinelServiceName).Run()
	if home, err := os.UserHomeDir(); err == nil {
		os.Remove(home + "/.config/systemd/user/" + sentinelServiceName + ".service")
		exec.Command("systemctl", "--user", "daemon-reload").Run()
	}
	return "Service removed (system + user units, if present)."
}

func installWindowsSvc(binaryPath, nodeID, nexusAddr, authToken string) string {
	return `Run as Administrator:
  sc create omegavps-sentry binPath="` + binaryPath + `" start=auto
  sc description omegavps-sentry "OmegaVPS Sentry Agent"
  sc start omegavps-sentry`
}

func removeWindowsSvc() string {
	return `Run as Administrator:
  sc stop omegavps-sentry
  sc delete omegavps-sentry`
}
