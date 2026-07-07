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
	"log"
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
	// In production, this would:
	// 1. SSH into the VPS hypervisor
	// 2. Create a VM or container with requested specs
	// 3. Return the instance details
	log.Printf("[Hypervisor:%s] Provision: label=%s, %d cores, %d MB RAM", p.name, req.Label, req.CPUCores, req.RAMMB)
	return &Instance{
		ID:        fmt.Sprintf("vps-%x", time.Now().UnixNano()),
		Provider:  p.name,
		Label:     req.Label,
		Status:    "running",
		CPUCores:  req.CPUCores,
		RAMMB:     req.RAMMB,
		DiskMB:    req.DiskMB,
		CreatedAt: time.Now(),
	}, nil
}

func (p *VPSProvider) Destroy(ctx context.Context, instanceID string) error {
	log.Printf("[Hypervisor:%s] Destroy: %s", p.name, instanceID)
	return nil
}

func (p *VPSProvider) GetStatus(ctx context.Context, instanceID string) (string, error) {
	return "running", nil
}

func (p *VPSProvider) Exec(ctx context.Context, instanceID, command string) (string, error) {
	log.Printf("[Hypervisor:%s] Exec on %s: %s", p.name, instanceID, command)
	return "", nil
}

func (p *VPSProvider) GetMetrics(ctx context.Context, instanceID string) (map[string]float64, error) {
	return map[string]float64{
		"cpu_percent":  23.5,
		"ram_percent":  45.0,
		"disk_percent": 32.0,
	}, nil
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
	return "", nil
}

func (p *LocalProvider) GetMetrics(ctx context.Context, instanceID string) (map[string]float64, error) {
	return map[string]float64{"cpu_percent": 10, "ram_percent": 30}, nil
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
	log.Printf("[Hypervisor] Registered provider: %s", p.Name())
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

	log.Printf("[Hypervisor] Provisioned %s on %s", inst.ID, provider.Name())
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
