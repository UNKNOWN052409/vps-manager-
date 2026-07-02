// Package platform provides cross-platform system information collection.
// Works on Linux (all distros), Windows, and macOS.
package platform

import (
	"os"
	"os/exec"
	"runtime"
	"time"

	"github.com/shirou/gopsutil/v3/cpu"
	"github.com/shirou/gopsutil/v3/disk"
	"github.com/shirou/gopsutil/v3/host"
	"github.com/shirou/gopsutil/v3/load"
	"github.com/shirou/gopsutil/v3/mem"
	"github.com/shirou/gopsutil/v3/net"
)

// Stats holds a snapshot of system metrics.
type Stats struct {
	CPUPercent  float64 // average across all cores
	RAMUsedMB   float64
	RAMTotalMB  float64
	DiskFreeMB  uint64
	DiskTotalMB uint64
	NetSent     uint64 // bytes since last call (delta)
	NetRecv     uint64
	Load1       float64
	Load5       float64
	Uptime      uint64 // seconds
	Platform    string // "linux", "windows"
	Distro      string // "ubuntu 22.04", "Windows Server 2022"
	Arch        string
}

// Collector periodically samples system stats.
type Collector struct {
	prevSent uint64
	prevRecv uint64
}

// NewCollector creates a collector with seeded net counters.
func NewCollector() *Collector {
	sent, recv := netCounters()
	return &Collector{prevSent: sent, prevRecv: recv}
}

// Sample collects a fresh stats snapshot.
func (c *Collector) Sample() *Stats {
	s := &Stats{
		Platform: runtime.GOOS,
		Arch:     runtime.GOARCH,
	}

	// CPU
	if p, err := cpu.Percent(200*time.Millisecond, false); err == nil && len(p) > 0 {
		s.CPUPercent = p[0]
	}

	// Memory
	if v, err := mem.VirtualMemory(); err == nil {
		s.RAMUsedMB = float64(v.Used) / 1024 / 1024
		s.RAMTotalMB = float64(v.Total) / 1024 / 1024
	}

	// Disk (root partition)
	if usage, err := disk.Usage("/"); err == nil {
		s.DiskFreeMB = usage.Free / 1024 / 1024
		s.DiskTotalMB = usage.Total / 1024 / 1024
	}

	// Network delta
	sent, recv := netCounters()
	if sent >= c.prevSent {
		s.NetSent = sent - c.prevSent
	}
	if recv >= c.prevRecv {
		s.NetRecv = recv - c.prevRecv
	}
	c.prevSent = sent
	c.prevRecv = recv

	// Load
	if l, err := load.Avg(); err == nil {
		s.Load1 = l.Load1
		s.Load5 = l.Load5
	}

	// Uptime
	if u, err := host.Uptime(); err == nil {
		s.Uptime = u
	}

	// Distro / platform info
	if info, err := host.Info(); err == nil {
		s.Distro = info.Platform + " " + info.PlatformVersion
		if s.Distro == " " {
			s.Distro = info.OS
		}
	}

	return s
}

func netCounters() (sent, recv uint64) {
	counters, err := net.IOCounters(false)
	if err != nil || len(counters) == 0 {
		return 0, 0
	}
	for _, c := range counters {
		sent += c.BytesSent
		recv += c.BytesRecv
	}
	return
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

func installSystemd(binaryPath, nodeID, nexusAddr, authToken string) string {
	unit := `[Unit]
Description=OmegaVPS Sentry Agent
After=network.target

[Service]
Type=simple
ExecStart=` + binaryPath + `
Restart=always
RestartSec=10
Environment=SENTRY_NODE_ID=` + nodeID + `
Environment=NEXUS_ADDR=` + nexusAddr + `
Environment=NEXUS_AUTH_TOKEN=` + authToken + `

[Install]
WantedBy=multi-user.target
`

	if err := os.WriteFile("/etc/systemd/system/omegavps-sentry.service", []byte(unit), 0644); err != nil {
		return "Write failed: " + err.Error() + "\n\nManual unit:\n" + unit
	}
	return "Unit written.\nRun:\n  sudo systemctl daemon-reload\n  sudo systemctl enable --now omegavps-sentry"
}

func removeSystemd() string {
	exec.Command("systemctl", "stop", "omegavps-sentry").Run()
	exec.Command("systemctl", "disable", "omegavps-sentry").Run()
	os.Remove("/etc/systemd/system/omegavps-sentry.service")
	return "SystemD service removed."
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
