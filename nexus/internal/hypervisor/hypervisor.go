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
// Built-in providers: VPS (SSH/LXC) and Local (direct exec).
// Third-party providers (AWS, GCP, Azure, etc.) can be added via ProviderPlugin.
package hypervisor

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"strconv"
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

// VPSProvider manages LXC containers created by this provider instance over SSH.
type VPSProvider struct {
	name      string
	mu        sync.Mutex
	instances map[string]vpsInstance
	runSSH    func(context.Context, string, string, string) ([]byte, error)
}

type vpsInstance struct {
	host string
	key  string
}

// Bound the in-memory ownership registry, including uncertain provision attempts.
const maxVPSInstances = 1024

// NewVPSProvider creates a VPS provider.
func NewVPSProvider(name string) *VPSProvider {
	return &VPSProvider{name: name, instances: make(map[string]vpsInstance)}
}

func (p *VPSProvider) Name() string { return p.name }

func (p *VPSProvider) Provision(ctx context.Context, req ProvisionRequest) (*Instance, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	host := strings.TrimSpace(os.Getenv("VPS_SSH_HOST"))
	if host == "" {
		return nil, fmt.Errorf("VPS_SSH_HOST not set; use LocalProvider for local execution or configure a real VPS SSH host")
	}
	if req.CPUCores < 0 || req.RAMMB < 0 || req.DiskMB < 0 {
		return nil, fmt.Errorf("VPS resource requests must be non-negative")
	}
	var token [16]byte
	if _, err := rand.Read(token[:]); err != nil {
		return nil, fmt.Errorf("generate VPS instance ID: %w", err)
	}
	slog.Info("Hypervisor provision", "hypervisor", p.name, "label", req.Label, "cores", req.CPUCores, "ram_mb", req.RAMMB)

	inst := &Instance{
		ID:        fmt.Sprintf("vps-%x", token),
		Provider:  p.name,
		Label:     req.Label,
		Status:    "provisioning",
		CPUCores:  req.CPUCores,
		RAMMB:     req.RAMMB,
		DiskMB:    req.DiskMB,
		CreatedAt: time.Now(),
	}

	name, err := vpsInstanceName(inst.ID)
	if err != nil {
		return nil, err
	}
	target := vpsInstance{host: host, key: os.Getenv("VPS_SSH_KEY")}
	p.mu.Lock()
	if len(p.instances) >= maxVPSInstances {
		p.mu.Unlock()
		return nil, fmt.Errorf("VPS managed instance limit (%d) reached", maxVPSInstances)
	}
	if p.instances == nil {
		p.instances = make(map[string]vpsInstance)
	}
	if _, exists := p.instances[inst.ID]; exists {
		p.mu.Unlock()
		return nil, fmt.Errorf("VPS instance ID collision")
	}
	p.instances[inst.ID] = target
	p.mu.Unlock()

	image := req.Image
	if image == "" {
		image = "ubuntu:24.04"
	}
	limits := ""
	if req.CPUCores > 0 {
		limits += fmt.Sprintf(" -c limits.cpu=%d", req.CPUCores)
	}
	if req.RAMMB > 0 {
		limits += fmt.Sprintf(" -c limits.memory=%dMiB", req.RAMMB)
	}
	if req.DiskMB > 0 {
		limits += fmt.Sprintf(" -d root,size=%dMiB", req.DiskMB)
	}
	script := fmt.Sprintf("sudo -n lxc launch%s -- %s %s", limits, shellEscape(image), shellEscape(name))
	if out, err := p.ssh(ctx, target, script); err != nil {
		// A failed or canceled SSH request may still have created the container.
		// Retain ownership so the ID in the error can be inspected or destroyed.
		return nil, fmt.Errorf("provision VPS %s (remote outcome may be uncertain): %w: %s", inst.ID, err, strings.TrimSpace(string(out)))
	}
	status, err := p.GetStatus(ctx, inst.ID)
	if err != nil {
		return nil, fmt.Errorf("verify provisioned VPS %s: %w", inst.ID, err)
	}
	if status != "running" {
		return nil, fmt.Errorf("provisioned VPS %s is %s, not running", inst.ID, status)
	}

	inst.Status = "running"
	return inst, nil
}

func (p *VPSProvider) Destroy(ctx context.Context, instanceID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	target, name, err := p.instance(instanceID)
	if err != nil {
		return err
	}
	slog.Info("Hypervisor destroy", "hypervisor", p.name, "instance", instanceID)

	script := "sudo -n lxc delete -f -- " + shellEscape(name)
	if out, err := p.ssh(ctx, target, script); err != nil {
		return fmt.Errorf("destroy VPS %s: %w: %s", instanceID, err, strings.TrimSpace(string(out)))
	}
	p.mu.Lock()
	delete(p.instances, instanceID)
	p.mu.Unlock()
	return nil
}

func (p *VPSProvider) GetStatus(ctx context.Context, instanceID string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "unknown", err
	}
	target, name, err := p.instance(instanceID)
	if err != nil {
		return "unknown", err
	}
	script := "sudo -n lxc list --format=json -- " + shellEscape("^"+name+"$")
	out, err := p.ssh(ctx, target, script)
	if err != nil {
		return "unknown", fmt.Errorf("get VPS %s status: %w: %s", instanceID, err, strings.TrimSpace(string(out)))
	}
	var instances []struct {
		Name   string `json:"name"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal(out, &instances); err != nil {
		return "unknown", fmt.Errorf("decode VPS %s status: %w", instanceID, err)
	}
	if len(instances) != 1 || instances[0].Name != name {
		return "unknown", fmt.Errorf("VPS %s not uniquely found on its managed host", instanceID)
	}
	switch status := strings.ToLower(instances[0].Status); status {
	case "running", "stopped":
		return status, nil
	default:
		return "unknown", fmt.Errorf("VPS %s reported unsupported status %q", instanceID, instances[0].Status)
	}
}

func (p *VPSProvider) Exec(ctx context.Context, instanceID, command string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	target, name, err := p.instance(instanceID)
	if err != nil {
		return "", err
	}
	slog.Info("Hypervisor exec", "hypervisor", p.name, "instance", instanceID, "command", command)

	script := fmt.Sprintf("sudo -n lxc exec %s -- /bin/sh -c %s", shellEscape(name), shellEscape(command))
	out, err := p.ssh(ctx, target, script)
	if err != nil {
		return string(out), fmt.Errorf("exec VPS %s: %w", instanceID, err)
	}
	return string(out), nil
}

func (p *VPSProvider) GetMetrics(ctx context.Context, instanceID string) (map[string]float64, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if _, _, err := p.instance(instanceID); err != nil {
		return nil, err
	}
	return nil, fmt.Errorf("VPS instance metrics are unsupported; SSH host telemetry does not measure the managed container")
}

func vpsInstanceName(instanceID string) (string, error) {
	if len(instanceID) != len("vps-")+32 || !strings.HasPrefix(instanceID, "vps-") {
		return "", fmt.Errorf("invalid VPS instance ID %q", instanceID)
	}
	for _, ch := range instanceID[len("vps-"):] {
		if !(ch >= '0' && ch <= '9' || ch >= 'a' && ch <= 'f') {
			return "", fmt.Errorf("invalid VPS instance ID %q", instanceID)
		}
	}
	return "fabric-" + instanceID, nil
}

func (p *VPSProvider) instance(instanceID string) (vpsInstance, string, error) {
	name, err := vpsInstanceName(instanceID)
	if err != nil {
		return vpsInstance{}, "", err
	}
	p.mu.Lock()
	target, ok := p.instances[instanceID]
	p.mu.Unlock()
	if !ok {
		return vpsInstance{}, "", fmt.Errorf("VPS instance %s is not managed by this provider", instanceID)
	}
	return target, name, nil
}

func (p *VPSProvider) ssh(ctx context.Context, target vpsInstance, script string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var out []byte
	var err error
	if p.runSSH != nil {
		out, err = p.runSSH(ctx, target.host, target.key, script)
	} else {
		out, err = buildSSHCommandContext(ctx, target.host, target.key, script).CombinedOutput()
	}
	if ctx.Err() != nil {
		return out, ctx.Err()
	}
	return out, err
}

// buildSSHCommand creates an exec.Cmd for SSH with the given host, key, and script.
func buildSSHCommand(host, key, script string) *exec.Cmd {
	return buildSSHCommandContext(context.Background(), host, key, script)
}

func buildSSHCommandContext(ctx context.Context, host, key, script string) *exec.Cmd {
	args := []string{
		"-o", "BatchMode=yes",
		"-o", "StrictHostKeyChecking=accept-new",
		"-o", "ConnectTimeout=10",
	}
	if key != "" {
		args = append(args, "-i", key)
	}
	args = append(args, "--", host, script)
	cmd := exec.CommandContext(ctx, "ssh", args...)
	cmd.WaitDelay = time.Second
	return cmd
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
	if err := ctx.Err(); err != nil {
		return nil, err
	}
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
	if err := validateLocalInstance(ctx, instanceID); err != nil {
		return err
	}
	return fmt.Errorf("destroying the local host is unsupported")
}

func (p *LocalProvider) GetStatus(ctx context.Context, instanceID string) (string, error) {
	if err := validateLocalInstance(ctx, instanceID); err != nil {
		return "unknown", err
	}
	return "running", nil
}

func (p *LocalProvider) Exec(ctx context.Context, instanceID, command string) (string, error) {
	if err := validateLocalInstance(ctx, instanceID); err != nil {
		return "", err
	}
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(ctx, "cmd", "/C", command)
	} else {
		cmd = exec.CommandContext(ctx, "sh", "-c", command)
	}
	cmd.WaitDelay = time.Second
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		return string(out), ctx.Err()
	}
	return string(out), err
}

// GetMetrics reports measured host RAM only. CPU utilization requires sampling;
// load averages are not percentages and unsupported metrics are omitted.
func (p *LocalProvider) GetMetrics(ctx context.Context, instanceID string) (map[string]float64, error) {
	if err := validateLocalInstance(ctx, instanceID); err != nil {
		return nil, err
	}
	if runtime.GOOS != "linux" {
		return nil, fmt.Errorf("local host RAM metrics are unsupported on %s", runtime.GOOS)
	}
	data, err := os.ReadFile("/proc/meminfo")
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, fmt.Errorf("local host RAM metrics unavailable: %w", err)
	}
	return parseLocalMemoryMetrics(data)
}

func validateLocalInstance(ctx context.Context, instanceID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if instanceID != "local-host" {
		return fmt.Errorf("unknown local instance %q; only local-host is supported", instanceID)
	}
	return nil
}

func parseLocalMemoryMetrics(data []byte) (map[string]float64, error) {
	values := make(map[string]uint64)
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 || fields[0] != "MemTotal:" && fields[0] != "MemAvailable:" {
			continue
		}
		if len(fields) != 3 || fields[2] != "kB" {
			return nil, fmt.Errorf("local host RAM metrics unavailable: invalid %s", fields[0])
		}
		if _, exists := values[fields[0]]; exists {
			return nil, fmt.Errorf("local host RAM metrics unavailable: duplicate %s", fields[0])
		}
		value, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil {
			return nil, fmt.Errorf("local host RAM metrics unavailable: invalid %s: %w", fields[0], err)
		}
		values[fields[0]] = value
	}
	total, hasTotal := values["MemTotal:"]
	available, hasAvailable := values["MemAvailable:"]
	if !hasTotal || !hasAvailable || total == 0 || available > total {
		return nil, fmt.Errorf("local host RAM metrics unavailable: missing or inconsistent memory totals")
	}
	return map[string]float64{
		"ram_mb":      float64(total) / 1024,
		"ram_percent": float64(total-available) / float64(total) * 100,
	}, nil
}

// ── Hypervisor ──

// Hypervisor manages multiple compute providers and instances across them.
type Hypervisor struct {
	mu        sync.RWMutex
	providers map[string]Provider
	instances map[string]*managedInstance
}

type managedInstance struct {
	instance  *Instance
	provider  Provider
	operation chan struct{}
	deleted   bool
}

func copyInstance(inst *Instance) *Instance {
	if inst == nil {
		return nil
	}
	copy := *inst
	if inst.Tags != nil {
		copy.Tags = make(map[string]string, len(inst.Tags))
		for key, value := range inst.Tags {
			copy.Tags[key] = value
		}
	}
	return &copy
}

// NewHypervisor creates the cross-provider hypervisor.
func NewHypervisor() *Hypervisor {
	h := &Hypervisor{
		providers: make(map[string]Provider),
		instances: make(map[string]*managedInstance),
	}

	// Register built-in providers
	h.RegisterProvider(NewVPSProvider("vps"))
	h.RegisterProvider(NewLocalProvider("local"))

	return h
}

// RegisterProvider adds a compute provider.
func (h *Hypervisor) RegisterProvider(p Provider) {
	if p == nil || p.Name() == "" {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.providers[p.Name()] = p
	slog.Info("Hypervisor registered provider", "name", p.Name())
}

// Provision creates an instance on the specified (or best) provider.
func (h *Hypervisor) Provision(ctx context.Context, req ProvisionRequest) (*Instance, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	h.mu.RLock()
	provider, ok := h.providers[req.Provider]
	if req.Provider == "" {
		provider = h.providers["local"]
		if provider == nil {
			var names []string
			for name := range h.providers {
				names = append(names, name)
			}
			sort.Strings(names)
			if len(names) != 0 {
				provider = h.providers[names[0]]
			}
		}
	}
	h.mu.RUnlock()
	if req.Provider != "" && !ok {
		return nil, fmt.Errorf("provider %s not found", req.Provider)
	}

	if provider == nil {
		return nil, fmt.Errorf("no providers available")
	}

	inst, err := provider.Provision(ctx, req)
	if err != nil {
		return copyInstance(inst), fmt.Errorf("provision on %s: %w", provider.Name(), err)
	}
	if inst == nil || inst.ID == "" || inst.Provider != provider.Name() {
		return copyInstance(inst), fmt.Errorf("provider %s returned an invalid instance identity", provider.Name())
	}

	h.mu.Lock()
	if _, exists := h.instances[inst.ID]; exists {
		h.mu.Unlock()
		return copyInstance(inst), fmt.Errorf("instance %s already managed; provider result requires reconciliation", inst.ID)
	}
	entry := &managedInstance{instance: copyInstance(inst), provider: provider, operation: make(chan struct{}, 1)}
	entry.operation <- struct{}{}
	h.instances[inst.ID] = entry
	h.mu.Unlock()

	slog.Info("Hypervisor provisioned", "instance", inst.ID, "provider", provider.Name())
	return copyInstance(inst), nil
}

// Destroy deallocates an instance on its provider.
func (h *Hypervisor) Destroy(ctx context.Context, instanceID string) error {
	h.mu.RLock()
	entry, ok := h.instances[instanceID]
	h.mu.RUnlock()

	if !ok {
		return fmt.Errorf("instance %s not found", instanceID)
	}

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-entry.operation:
	}
	defer func() { entry.operation <- struct{}{} }()
	if entry.deleted {
		return fmt.Errorf("instance %s not found", instanceID)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := entry.provider.Destroy(ctx, instanceID); err != nil {
		return err
	}

	h.mu.Lock()
	delete(h.instances, instanceID)
	entry.deleted = true
	h.mu.Unlock()

	return nil
}

// Exec runs a command on an instance.
func (h *Hypervisor) Exec(ctx context.Context, instanceID, command string) (string, error) {
	h.mu.RLock()
	entry, ok := h.instances[instanceID]
	h.mu.RUnlock()

	if !ok {
		return "", fmt.Errorf("instance %s not found", instanceID)
	}

	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case <-entry.operation:
	}
	defer func() { entry.operation <- struct{}{} }()
	if entry.deleted {
		return "", fmt.Errorf("instance %s not found", instanceID)
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return entry.provider.Exec(ctx, instanceID, command)
}

// ListInstances returns all managed instances.
func (h *Hypervisor) ListInstances() []*Instance {
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := make([]*Instance, 0, len(h.instances))
	for _, entry := range h.instances {
		out = append(out, copyInstance(entry.instance))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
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
	sort.Strings(out)
	return out
}
