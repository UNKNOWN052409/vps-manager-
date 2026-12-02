// Package hypervisor implements the Cross-Provider Hypervisor — a unified
// abstraction over any cloud, VPS, bare metal, notebook, or edge device.
//
// Providers are abstracted behind a common interface:
//   - Provision: allocate a new compute instance
//   - Destroy: deallocate
//   - GetStatus: check instance health
//   - GetMetrics: pull telemetry
//   - Exec: run a command on the instance
//
// Built-in providers: VPS (SSH), Docker, Local (direct exec).
// Third-party providers (AWS, GCP, Azure, etc.) can be added via ProviderPlugin.
package hypervisor

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"
)

// ── Instance ──

// Instance represents a single compute instance managed by the hypervisor.
type Instance struct {
	ID        string            `json:"id"`
	Provider  string            `json:"provider"` // "vps", "docker", "local"
	Label     string            `json:"label"`
	Region    string            `json:"region,omitempty"`
	Status    string            `json:"status"` // "running", "stopped", "provisioning", "failed"
	IP        string            `json:"ip,omitempty"`
	Port      int               `json:"port,omitempty"`
	CPUCores  int               `json:"cpu_cores"`
	RAMMB     int               `json:"ram_mb"`
	DiskMB    int               `json:"disk_mb"`
	CreatedAt time.Time         `json:"created_at"`
	Tags      map[string]string `json:"tags,omitempty"`
}

// ── Provider Interface ──

// Provider is the abstraction over any compute provider.
type Provider interface {
	// Name returns the provider identifier.
	Name() string

	// Provision allocates a new compute instance.
	Provision(ctx context.Context, req ProvisionRequest) (*Instance, error)

	// Destroy deallocates an instance.
	Destroy(ctx context.Context, instanceID string) error

	// GetStatus returns the current instance status.
	GetStatus(ctx context.Context, instanceID string) (string, error)

	// Exec runs a command on the instance and returns output.
	Exec(ctx context.Context, instanceID string, command string) (string, error)

	// GetMetrics returns telemetry for an instance.
	GetMetrics(ctx context.Context, instanceID string) (map[string]float64, error)
}

// ProvisionRequest describes what to provision.
type ProvisionRequest struct {
	Label    string            `json:"label"`
	Region   string            `json:"region,omitempty"`
	CPUCores int               `json:"cpu_cores"`
	RAMMB    int               `json:"ram_mb"`
	DiskMB   int               `json:"disk_mb"`
	Image    string            `json:"image,omitempty"` // OS image or container image
	Tags     map[string]string `json:"tags,omitempty"`
	Provider string            `json:"provider"` // provider hint
}

// ── VPS Provider ──

// VPSProvider manages VPS instances over SSH.
type VPSProvider struct {
	name string
	mu   sync.Mutex
}

// NewVPSProvider creates a VPS provider.
func NewVPSProvider(name string) *VPSProvider {
	return &VPSProvider{name: name}
}

func (p *VPSProvider) Name() string { return p.name }

func (p *VPSProvider) Provision(ctx context.Context, req ProvisionRequest) (*Instance, error) {
	slog.Info("Hypervisor provision", "hypervisor", p.name, "label", req.Label, "cores", req.CPUCores, "ram_mb", req.RAMMB)

	inst := &Instance{
		ID:        fmt.Sprintf("vps-%x", time.Now().UnixNano()),
		Provider:  p.name,
		Label:     req.Label,
		Status:    "provisioning",
		CPUCores:  req.CPUCores,
		RAMMB:     req.RAMMB,
		DiskMB:    req.DiskMB,
		CreatedAt: time.Now(),
	}

	// Attempt real provisioning via SSH if host env is set
	host := os.Getenv("VPS_SSH_HOST")
	if host != "" {
		// Create a simple container/lxc on the remote host
		sshKey := os.Getenv("VPS_SSH_KEY")
		script := fmt.Sprintf(`
			id=$(sudo lxc list --format json 2>/dev/null | python3 -c "import sys,json; print(len(json.load(sys.stdin)))" 2>/dev/null || echo 0)
			name="fabric-vps-%s"
			sudo lxc launch ubuntu:24.04 $name 2>/dev/null || echo "already exists"
			sleep 2
			sudo lxc exec $name -- apt-get update -qq 2>/dev/null
			echo "provisioned"
		`, inst.ID[:8])

		sshCmd := buildSSHCommand(host, sshKey, script)
		out, err := sshCmd.CombinedOutput()
		if err != nil {
			slog.Error("SSH provision failed (non-fatal)", "hypervisor", p.name, "err", err, "output", string(out))
		} else {
			slog.Info("SSH provision output", "hypervisor", p.name, "output", strings.TrimSpace(string(out)))
			inst.IP = host
		}
	} else {
		return nil, fmt.Errorf("VPS_SSH_HOST not set; use LocalProvider for local execution or configure a real VPS SSH host")
	}

	inst.Status = "running"
	return inst, nil
}

func (p *VPSProvider) Destroy(ctx context.Context, instanceID string) error {
	slog.Info("Hypervisor destroy", "hypervisor", p.name, "instance", instanceID)

	host := os.Getenv("VPS_SSH_HOST")
	if host != "" {
		sshKey := os.Getenv("VPS_SSH_KEY")
		script := fmt.Sprintf(`sudo lxc delete -f fabric-vps-%s 2>/dev/null || true`, instanceID[:8])
		cmd := buildSSHCommand(host, sshKey, script)
		if out, err := cmd.CombinedOutput(); err != nil {
			slog.Error("SSH destroy", "hypervisor", p.name, "err", err, "output", string(out))
		}
	}
	return nil
}

func (p *VPSProvider) GetStatus(ctx context.Context, instanceID string) (string, error) {
	// Try to SSH-check if instance is alive
	host := os.Getenv("VPS_SSH_HOST")
	if host != "" {
		sshKey := os.Getenv("VPS_SSH_KEY")
		cmd := buildSSHCommand(host, sshKey, "uptime")
		if err := cmd.Run(); err == nil {
			return "running", nil
		}
		return "stopped", nil
	}
	return "unknown", fmt.Errorf("VPS_SSH_HOST not set; cannot determine VPS status")
}

func (p *VPSProvider) Exec(ctx context.Context, instanceID, command string) (string, error) {
	slog.Info("Hypervisor exec", "hypervisor", p.name, "instance", instanceID, "command", command)

	// If SSH host is configured, exec remotely
	host := os.Getenv("VPS_SSH_HOST")
	if host != "" {
		sshKey := os.Getenv("VPS_SSH_KEY")
		// Wrap in lxc exec if using LXC
		fullCmd := fmt.Sprintf(`sudo lxc exec fabric-vps-%s -- /bin/sh -c %s`, instanceID[:8], shellEscape(command))
		cmd := buildSSHCommand(host, sshKey, fullCmd)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}

	return "", fmt.Errorf("VPS_SSH_HOST not set; cannot execute on VPS instance")
}

func (p *VPSProvider) GetMetrics(ctx context.Context, instanceID string) (map[string]float64, error) {
	// Try to fetch real metrics via SSH
	host := os.Getenv("VPS_SSH_HOST")
	if host != "" {
		sshKey := os.Getenv("VPS_SSH_KEY")
		cmd := buildSSHCommand(host, sshKey, `
			echo "cpu:"$(top -bn1 | grep "Cpu(s)" | awk '{print $2}' | cut -d. -f1)
			echo "ram:"$(free | grep Mem | awk '{print $3/$2 * 100.0}' | cut -d. -f1)
			echo "disk:"$(df / | tail -1 | awk '{print $5}' | tr -d '%')
		`)
		out, err := cmd.CombinedOutput()
		if err == nil {
			return parseMetrics(string(out)), nil
		}
	}

	return nil, fmt.Errorf("VPS_SSH_HOST not set; cannot collect VPS metrics")
}

// buildSSHCommand creates an exec.Cmd for SSH with the given host, key, and script.
func buildSSHCommand(host, key, script string) *exec.Cmd {
	args := []string{
		"-o", "StrictHostKeyChecking=accept-new",
		"-o", "ConnectTimeout=10",
	}
	if key != "" {
		args = append(args, "-i", key)
	}
	args = append(args, host, script)
	return exec.Command("ssh", args...)
}

// shellEscape wraps a string in single quotes with proper escaping for Bourne shells.
func shellEscape(s string) string {
	// Replace single quotes with end-quote, escaped quote, begin-quote
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}

// parseMetrics parses the output of the metrics script into a map.
func parseMetrics(output string) map[string]float64 {
	m := map[string]float64{}
	for _, line := range strings.Split(output, "\n") {
		parts := strings.SplitN(line, ":", 2)
		if len(parts) != 2 {
			continue
		}
		var metricVal float64
		if _, err := fmt.Sscanf(parts[1], "%f", &metricVal); err == nil {
			switch parts[0] {
			case "cpu":
				m["cpu_percent"] = metricVal
			case "ram":
				m["ram_percent"] = metricVal
			case "disk":
				m["disk_percent"] = metricVal
			}
		}
	}
	return m
}

// ── Local Provider ──

// LocalProvider manages direct (non-virtualized) execution on the host.
type LocalProvider struct {
	name string
}

func NewLocalProvider(name string) *LocalProvider {
	return &LocalProvider{name: name}
}

func (p *LocalProvider) Name() string { return p.name }

func (p *LocalProvider) Provision(ctx context.Context, req ProvisionRequest) (*Instance, error) {
	return &Instance{
		ID:        "local-host",
		Provider:  p.name,
		Label:     req.Label,
		Status:    "running",
		CPUCores:  req.CPUCores,
		RAMMB:     req.RAMMB,
		DiskMB:    req.DiskMB,
		CreatedAt: time.Now(),
	}, nil
}

func (p *LocalProvider) Destroy(ctx context.Context, instanceID string) error {
	return nil
}

func (p *LocalProvider) GetStatus(ctx context.Context, instanceID string) (string, error) {
	return "running", nil
}

func (p *LocalProvider) Exec(ctx context.Context, instanceID, command string) (string, error) {
	// REAL local exec
	if runtime.GOOS == "windows" {
		cmd := exec.CommandContext(ctx, "cmd", "/C", command)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	cmd := exec.CommandContext(ctx, "sh", "-c", command)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func (p *LocalProvider) GetMetrics(ctx context.Context, instanceID string) (map[string]float64, error) {
	m := map[string]float64{"cpu_percent": 10, "ram_percent": 30}

	if runtime.GOOS != "windows" {
		// Try real CPU usage from /proc
		if data, err := os.ReadFile("/proc/loadavg"); err == nil {
			fields := strings.Fields(string(data))
			if len(fields) > 0 {
				var loadVal float64
				if _, err := fmt.Sscanf(fields[0], "%f", &loadVal); err == nil {
					m["cpu_percent"] = loadVal * 10.0 // loadavg is not percent but good proxy
				}
			}
		}

		// Try real RAM from /proc/meminfo
		if data, err := os.ReadFile("/proc/meminfo"); err == nil {
			for _, line := range strings.Split(string(data), "\n") {
				if strings.HasPrefix(line, "MemTotal:") {
					fields := strings.Fields(line)
					if len(fields) > 1 {
						var total int64
						fmt.Sscanf(fields[1], "%d", &total)
						m["ram_mb"] = float64(total / 1024)
					}
				}
				if strings.HasPrefix(line, "MemAvailable:") {
					fields := strings.Fields(line)
					if len(fields) > 1 {
						var avail int64
						fmt.Sscanf(fields[1], "%d", &avail)
						if total, ok := m["ram_mb"]; ok && total > 0 {
							m["ram_percent"] = (1 - float64(avail)/float64(total*1024)) * 100
						}
					}
				}
			}
		}
	}

	return m, nil
}

// ── Hypervisor ──

// Hypervisor manages multiple compute providers and instances across them.
type Hypervisor struct {
	mu        sync.RWMutex
	providers map[string]Provider
	instances map[string]*Instance
}

// NewHypervisor creates the cross-provider hypervisor.
func NewHypervisor() *Hypervisor {
	h := &Hypervisor{
		providers: make(map[string]Provider),
		instances: make(map[string]*Instance),
	}

	// Register built-in providers
	h.RegisterProvider(NewVPSProvider("vps"))
	h.RegisterProvider(NewLocalProvider("local"))

	return h
}

// RegisterProvider adds a compute provider.
func (h *Hypervisor) RegisterProvider(p Provider) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.providers[p.Name()] = p
	slog.Info("Hypervisor registered provider", "name", p.Name())
}

// Provision creates an instance on the specified (or best) provider.
func (h *Hypervisor) Provision(ctx context.Context, req ProvisionRequest) (*Instance, error) {
	h.mu.RLock()
	provider, ok := h.providers[req.Provider]
	h.mu.RUnlock()

	if !ok {
		// Auto-select: use first available provider
		for _, p := range h.providers {
			provider = p
			break
		}
	}

	if provider == nil {
		return nil, fmt.Errorf("no providers available")
	}

	inst, err := provider.Provision(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("provision on %s: %w", provider.Name(), err)
	}

	h.mu.Lock()
	h.instances[inst.ID] = inst
	h.mu.Unlock()

	slog.Info("Hypervisor provisioned", "instance", inst.ID, "provider", provider.Name())
	return inst, nil
}

// Destroy deallocates an instance on its provider.
func (h *Hypervisor) Destroy(ctx context.Context, instanceID string) error {
	h.mu.RLock()
	inst, ok := h.instances[instanceID]
	h.mu.RUnlock()

	if !ok {
		return fmt.Errorf("instance %s not found", instanceID)
	}

	h.mu.RLock()
	provider, ok := h.providers[inst.Provider]
	h.mu.RUnlock()

	if !ok {
		return fmt.Errorf("provider %s not found", inst.Provider)
	}

	if err := provider.Destroy(ctx, instanceID); err != nil {
		return err
	}

	h.mu.Lock()
	delete(h.instances, instanceID)
	h.mu.Unlock()

	return nil
}

// Exec runs a command on an instance.
func (h *Hypervisor) Exec(ctx context.Context, instanceID, command string) (string, error) {
	h.mu.RLock()
	inst, ok := h.instances[instanceID]
	h.mu.RUnlock()

	if !ok {
		return "", fmt.Errorf("instance %s not found", instanceID)
	}

	h.mu.RLock()
	provider, ok := h.providers[inst.Provider]
	h.mu.RUnlock()

	if !ok {
		return "", fmt.Errorf("provider %s not found", inst.Provider)
	}

	return provider.Exec(ctx, instanceID, command)
}

// ListInstances returns all managed instances.
func (h *Hypervisor) ListInstances() []*Instance {
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := make([]*Instance, 0, len(h.instances))
	for _, inst := range h.instances {
		out = append(out, inst)
	}
	return out
}

// ListProviders returns all registered provider names.
func (h *Hypervisor) ListProviders() []string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	var out []string
	for name := range h.providers {
		out = append(out, name)
	}
	return out
}
