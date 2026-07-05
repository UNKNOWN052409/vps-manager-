package deca

import (
	"fmt"
	"sync"
)

// ── Slot Limits ──
//
// Render accounts:    10 slots
// VPS ≤1 core:        10 slots
// VPS >1 core:         5 slots
// GPU same company:    2 slots
// GPU diff company:    ∞ (0 = unlimited)
// API / BYO key:      ∞ (0 = unlimited)

// DefaultSlotLimits defines the per-provider slot caps.
var DefaultSlotLimits = map[string]int{
	"render":         10,
	"vps_low":        10,  // ≤1 core
	"vps_high":        5,  // >1 core
	"gpu_same_co":     2,  // same GPU company
	"gpu_other_co":    0,  // 0 = unlimited
	"api":             0,  // 0 = unlimited
	"lightning":       2,  // Lightning AI GPU sessions
	"colab":           2,  // Google Colab runtimes
	"custom":          5,  // Custom script hosts
	"docker":          5,  // Remote Docker hosts
	"sandbox":         5,  // gVisor sandboxes
	"tunnel":         10,  // Proxy tunnels
	"ssh":            10,  // Direct SSH connections
	"wsagent":        10,  // WS agent connections
}

// SlotUsage tracks current usage for a provider category.
type SlotUsage struct {
	Category string `json:"category"`
	Used     int    `json:"used"`
	Limit    int    `json:"limit"` // 0 = unlimited
}

// SlotManager manages concurrent connection limits per category.
type SlotManager struct {
	mu      sync.RWMutex
	limits  map[string]int
	used    map[string]int
	slots   map[string]map[string]bool // category → {slotID: taken}
}

// NewSlotManager creates a slot manager with default limits.
func NewSlotManager() *SlotManager {
	limits := make(map[string]int)
	for k, v := range DefaultSlotLimits {
		limits[k] = v
	}
	return &SlotManager{
		limits: limits,
		used:   make(map[string]int),
		slots:  make(map[string]map[string]bool),
	}
}

// SetLimit overrides a category's slot limit.
func (sm *SlotManager) SetLimit(category string, limit int) {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	sm.limits[category] = limit
}

// Acquire tries to reserve a slot. Returns an error if at capacity.
func (sm *SlotManager) Acquire(engine EngineType, provider string) error {
	category := sm.resolveCategory(engine, provider)
	sm.mu.Lock()
	defer sm.mu.Unlock()

	limit := sm.limits[category]
	used := sm.used[category]

	if limit > 0 && used >= limit {
		return fmt.Errorf("%s at capacity (%d/%d slots used)", category, used, limit)
	}

	sm.used[category] = used + 1
	if sm.slots[category] == nil {
		sm.slots[category] = make(map[string]bool)
	}
	slotID := fmt.Sprintf("%s-%d", engine, used+1)
	sm.slots[category][slotID] = true
	return nil
}

// Release frees a slot in the given category.
func (sm *SlotManager) Release(engine EngineType, provider string) {
	category := sm.resolveCategory(engine, provider)
	sm.mu.Lock()
	defer sm.mu.Unlock()

	if sm.used[category] > 0 {
		sm.used[category]--
	}
}

// Usage returns current slot usage for all categories.
func (sm *SlotManager) Usage() []SlotUsage {
	sm.mu.RLock()
	defer sm.mu.RUnlock()

	out := make([]SlotUsage, 0, len(sm.limits))
	for cat, limit := range sm.limits {
		out = append(out, SlotUsage{
			Category: cat,
			Used:     sm.used[cat],
			Limit:    limit,
		})
	}
	return out
}

// Available returns how many slots remain in a category (-1 = unlimited).
func (sm *SlotManager) Available(category string) int {
	sm.mu.RLock()
	defer sm.mu.RUnlock()

	limit := sm.limits[category]
	used := sm.used[category]
	if limit == 0 {
		return -1 // unlimited
	}
	return limit - used
}

// resolveCategory maps an engine + provider to a slot category.
func (sm *SlotManager) resolveCategory(engine EngineType, provider string) string {
	switch engine {
	case EngineSSH:
		return "ssh"
	case EngineWSAgent:
		return "wsagent"
	case EngineLightning:
		return "lightning"
	case EngineColab:
		return "colab"
	case EngineRender:
		return "render"
	case EngineCustom:
		return "custom"
	case EngineAPI:
		return "api"
	case EngineDocker:
		return "docker"
	case EngineSandbox:
		return "sandbox"
	case EngineTunnel:
		return "tunnel"
	default:
		return "custom"
	}
}

// ── VPS core-based slot routing ──

// VPSSlotKey returns the slot category key for a VPS based on CPU cores.
func VPSSlotKey(cpuCores int) string {
	if cpuCores <= 1 {
		return "vps_low"
	}
	return "vps_high"
}

// GPUSlotKey returns the slot category key for a GPU provider.
// sameCo: true if the same GPU company (e.g. two Lightning AI sessions).
func GPUSlotKey(sameCo bool) string {
	if sameCo {
		return "gpu_same_co"
	}
	return "gpu_other_co"
}
