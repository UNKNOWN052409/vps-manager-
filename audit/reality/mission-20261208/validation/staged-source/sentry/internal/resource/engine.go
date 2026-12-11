// Package resource provides the resource engine (Phase 2, Module 3) and
// resource policies (Module 7). It manages CPU, memory, storage resources
// with quota, reservation, priority, limit enforcement, and admission
// control. Uses internal/linux/ when available, degrades gracefully.
package resource

import (
	"context"
	"fmt"
	"maps"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/omega-vps/protocol"
	"github.com/omega-vps/sentry/internal/linux"
	"github.com/shirou/gopsutil/v3/cpu"
	"github.com/shirou/gopsutil/v3/disk"
	"github.com/shirou/gopsutil/v3/mem"
)

// ─────────────────────────────────────────────────────────────────────
// Resource types
// ─────────────────────────────────────────────────────────────────────

// ResourceType identifies a type of system resource.
type ResourceType int

const (
	ResourceCPU ResourceType = iota
	ResourceMemory
	ResourceDisk
	ResourceNetwork
	ResourceFD
	ResourceThread
	ResourceProcess
)

func (r ResourceType) String() string {
	switch r {
	case ResourceCPU:
		return "cpu"
	case ResourceMemory:
		return "memory"
	case ResourceDisk:
		return "disk"
	case ResourceNetwork:
		return "network"
	case ResourceFD:
		return "fd"
	case ResourceThread:
		return "thread"
	case ResourceProcess:
		return "process"
	default:
		return "unknown"
	}
}

// ResourceQuantity is a scalar resource amount.
type ResourceQuantity struct {
	Type  ResourceType `json:"type"`
	Value int64        `json:"value"` // absolute value (bytes for memory, per-mill for CPU, etc.)
	Unit  string       `json:"unit"`  // "bytes", "millicores", "percent", "count"
}

// ─────────────────────────────────────────────────────────────────────
// Resource inventory — discover available resources
// ─────────────────────────────────────────────────────────────────────

// Inventory contains a resource snapshot. CPUCount is the whole-core floor of
// Effective.CPUMillicores; memory fields use measured effective bounds. These
// legacy fields are zero when effective capacity is unknown (and CPUCount may
// also be zero for a measured sub-core quota). Use Effective for provenance and
// fractional CPU capacity. Observed fields retain the old raw observations.
type Inventory struct {
	CPUCount              int                `json:"cpu_count"`
	CPUMHz                float64            `json:"cpu_mhz"`
	MemTotalBytes         int64              `json:"mem_total_bytes"`
	MemAvailBytes         int64              `json:"mem_avail_bytes"`
	SwapTotalBytes        int64              `json:"swap_total_bytes"`
	SwapFreeBytes         int64              `json:"swap_free_bytes"`
	DiskTotal             map[string]int64   `json:"disk_total"`   // mount -> bytes
	DiskFree              map[string]int64   `json:"disk_free"`    // mount -> bytes
	DiskFSType            map[string]string  `json:"disk_fs_type"` // mount -> fs type
	NUMA                  bool               `json:"numa"`
	NUMANodes             int                `json:"numa_nodes"`
	ObservedCPUCount      int                `json:"observed_cpu_count"`
	ObservedMemTotalBytes int64              `json:"observed_mem_total_bytes"`
	ObservedMemAvailBytes int64              `json:"observed_mem_avail_bytes"`
	Effective             EffectiveResources `json:"effective"`
	AtUnixMS              int64              `json:"at_unix_ms"`
}

// ResourceInventory discovers system resources.
type ResourceInventory struct {
	detector linux.KernelDetector
	mu       sync.RWMutex
	cached   *Inventory
	lastRead time.Time
	cacheTTL time.Duration
}

// NewResourceInventory creates a resource inventory.
func NewResourceInventory() *ResourceInventory {
	return &ResourceInventory{
		detector: linux.Detector(),
		cacheTTL: 30 * time.Second,
	}
}

// Discover returns an independent snapshot, using the private cache if fresh.
// Callers may mutate the result without changing subsequent discoveries.
func (ri *ResourceInventory) Discover(ctx context.Context) (*Inventory, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ri.mu.RLock()
	if ri.cached != nil && time.Since(ri.lastRead) < ri.cacheTTL {
		inv := cloneInventory(ri.cached)
		ri.mu.RUnlock()
		return inv, nil
	}
	ri.mu.RUnlock()

	return ri.refresh(ctx)
}

func (ri *ResourceInventory) refresh(ctx context.Context) (*Inventory, error) {
	ri.mu.Lock()
	defer ri.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	// CPU
	observedAt := time.Now().UnixMilli()
	cpuInfo, err := cpu.Info()
	cpuCount := runtime.NumCPU()
	cpuMHz := 0.0
	if err == nil && len(cpuInfo) > 0 {
		cpuMHz = cpuInfo[0].Mhz
	}

	// Memory
	memStat, err := mem.VirtualMemory()
	hostTotal := unknownCapacity("gopsutil/mem.VirtualMemory.Total", "host memory total unavailable")
	hostAvailable := unknownCapacity("gopsutil/mem.VirtualMemory.Available", "host memory availability unavailable")
	if err != nil {
		hostTotal.unknown(err.Error())
		hostAvailable.unknown(err.Error())
	} else if memStat != nil {
		if memStat.Total > 0 {
			hostTotal = memoryObservation(memStat.Total, "gopsutil/mem.VirtualMemory.Total")
		}
		if memStat.Total > 0 && memStat.Available <= memStat.Total {
			hostAvailable = memoryObservation(memStat.Available, "gopsutil/mem.VirtualMemory.Available")
		}
	}
	effective := readEffectiveResources(runtime.GOOS, os.ReadFile, cpuCount, hostTotal, hostAvailable)

	swapStat, _ := mem.SwapMemory()
	swapTotal := int64(0)
	swapFree := int64(0)
	if swapStat != nil {
		swapTotal = int64(swapStat.Total)
		swapFree = int64(swapStat.Free)
	}

	// Disk
	diskParts, err := disk.Partitions(false)
	diskTotal := make(map[string]int64)
	diskFree := make(map[string]int64)
	diskFSType := make(map[string]string)
	if err == nil {
		for _, p := range diskParts {
			usage, err := disk.Usage(p.Mountpoint)
			if err != nil {
				continue
			}
			diskTotal[p.Mountpoint] = int64(usage.Total)
			diskFree[p.Mountpoint] = int64(usage.Free)
			diskFSType[p.Mountpoint] = p.Fstype
		}
	}

	// NUMA
	isNUMA := false
	numaNodes := 0
	if ri.detector != nil && ri.detector.IsLinux() {
		if features := ri.detector.AllFeatures(); features[linux.FeatureNUMA] {
			isNUMA = true
			if sysfs := linux.NewSysFS(); sysfs != nil {
				if nodes, err := sysfs.NUMAInfo(); err == nil {
					numaNodes = len(nodes)
				}
			}
		}
	}

	inv := &Inventory{
		AtUnixMS:              observedAt,
		CPUCount:              int(measuredValue(effective.CPUMillicores) / 1000),
		CPUMHz:                cpuMHz,
		MemTotalBytes:         measuredValue(effective.MemoryTotalBytes),
		MemAvailBytes:         measuredValue(effective.MemoryAvailableBytes),
		SwapTotalBytes:        swapTotal,
		SwapFreeBytes:         swapFree,
		DiskTotal:             diskTotal,
		DiskFree:              diskFree,
		DiskFSType:            diskFSType,
		NUMA:                  isNUMA,
		NUMANodes:             numaNodes,
		ObservedCPUCount:      cpuCount,
		ObservedMemTotalBytes: measuredValue(hostTotal),
		ObservedMemAvailBytes: measuredValue(hostAvailable),
		Effective:             effective,
	}

	ri.cached = inv
	ri.lastRead = time.Now()
	return cloneInventory(inv), nil
}

// Capacity returns a typed snapshot for offering producers. Unknown effective
// legacy fields stay zero; consumers explicitly choose visible best-effort bounds.
func (ri *ResourceInventory) Capacity(ctx context.Context) (*protocol.CapacityEnvelope, error) {
	inv, err := ri.Discover(ctx)
	if err != nil {
		return nil, err
	}
	return inv.CapacityEnvelope(), nil
}

// CapacityEnvelope derives independently owned visible ceilings. An unknown
// partial sample retains diagnostics but cannot pass the best-effort getters.
func (inv *Inventory) CapacityEnvelope() *protocol.CapacityEnvelope {
	if inv == nil {
		return nil
	}
	return &protocol.CapacityEnvelope{
		AtUnixMS:             inv.AtUnixMS,
		Scope:                protocol.CapacityScopeVisible,
		CPUMillicores:        envelopeBound(inv.Effective.CPUMillicores),
		MemoryTotalBytes:     envelopeBound(inv.Effective.MemoryTotalBytes),
		MemoryAvailableBytes: envelopeBound(inv.Effective.MemoryAvailableBytes),
		Limitations:          append([]string(nil), inv.Effective.Limitations...),
	}
}

func envelopeBound(sample CapacitySample) protocol.CapacityBound {
	sample = cloneCapacitySample(sample)
	state := protocol.CapacityUnknown
	if sample.State == CapacityMeasured {
		state = protocol.CapacityMeasured
	} else if sample.State != CapacityUnknown || len(sample.Uncertainty) == 0 {
		sample.Uncertainty = append(sample.Uncertainty, protocol.CapacityIncompleteSample)
	}
	if len(sample.Issues) > 0 && len(sample.Uncertainty) == 0 {
		sample.Uncertainty = append(sample.Uncertainty, protocol.CapacityIncompleteSample)
	}
	return protocol.CapacityBound{
		State:       state,
		UpperBound:  sample.Value,
		Sources:     sample.Sources,
		Uncertainty: sample.Uncertainty,
	}
}

func cloneInventory(inv *Inventory) *Inventory {
	copy := *inv
	copy.DiskTotal = maps.Clone(inv.DiskTotal)
	copy.DiskFree = maps.Clone(inv.DiskFree)
	copy.DiskFSType = maps.Clone(inv.DiskFSType)
	copy.Effective = cloneEffectiveResources(inv.Effective)
	return &copy
}

// ─────────────────────────────────────────────────────────────────────
// CPU Manager
// ─────────────────────────────────────────────────────────────────────

// CPUManager controls CPU resources via cgroups (Linux) or process priority.
type CPUManager struct {
	cgroupMgr linux.CgroupManager
	detector  linux.KernelDetector
	mu        sync.Mutex
	quotas    map[string]cpuQuota // path -> quota
}

type cpuQuota struct {
	quotaUS  int64
	periodUS int64
	affinity []int
}

// NewCPUManager creates a CPU manager. When cgroups are available on Linux,
// it provides fine-grained CPU control; otherwise falls back to process priority.
func NewCPUManager() *CPUManager {
	return &CPUManager{
		cgroupMgr: linux.NewCgroupManager(),
		detector:  linux.Detector(),
		quotas:    make(map[string]cpuQuota),
	}
}

// Available returns true if CPU resource control is supported.
func (cm *CPUManager) Available() bool {
	return cm.detector.IsLinux() && cm.cgroupMgr != nil && cm.cgroupMgr.Available()
}

// SetQuota sets the CPU quota in microseconds per period.
// e.g., 100000us per 200000us period = 50% of one core.
func (cm *CPUManager) SetQuota(cgroupPath string, quotaUS, periodUS int64) error {
	if !cm.Available() {
		return fmt.Errorf("resource: cgroups not available — use SetAffinity instead")
	}
	ctrl, err := cm.cgroupMgr.CPU(cgroupPath)
	if err != nil {
		return err
	}
	if err := ctrl.SetQuota(quotaUS, periodUS); err != nil {
		return err
	}

	cm.mu.Lock()
	cm.quotas[cgroupPath] = cpuQuota{quotaUS: quotaUS, periodUS: periodUS}
	cm.mu.Unlock()
	return nil
}

// SetAffinity sets CPU affinity mask.
func (cm *CPUManager) SetAffinity(cgroupPath string, cpus []int) error {
	if !cm.Available() {
		return fmt.Errorf("resource: cgroups not available")
	}
	ctrl, err := cm.cgroupMgr.CPU(cgroupPath)
	if err != nil {
		return err
	}
	return ctrl.SetAffinity(cpus)
}

// SetWeight sets the CPU shares weight (1-10000).
func (cm *CPUManager) SetWeight(cgroupPath string, weight uint64) error {
	if !cm.Available() {
		return fmt.Errorf("resource: cgroups not available")
	}
	ctrl, err := cm.cgroupMgr.CPU(cgroupPath)
	if err != nil {
		return err
	}
	return ctrl.SetWeight(weight)
}

// Stat returns CPU usage statistics for a cgroup.
func (cm *CPUManager) Stat(cgroupPath string) (*linux.CPUStat, error) {
	if !cm.Available() {
		return nil, fmt.Errorf("resource: cgroups not available")
	}
	ctrl, err := cm.cgroupMgr.CPU(cgroupPath)
	if err != nil {
		return nil, err
	}
	st, err := ctrl.Stat()
	if err != nil {
		return nil, err
	}
	return &st, nil
}

// UsagePercent returns the current CPU usage percentage (0-100 * core count).
func (cm *CPUManager) UsagePercent(ctx context.Context) ([]float64, error) {
	return cpu.Percent(0, false)
}

// ─────────────────────────────────────────────────────────────────────
// Memory Manager
// ─────────────────────────────────────────────────────────────────────

// MemoryManager controls memory resources.
type MemoryManager struct {
	cgroupMgr linux.CgroupManager
	detector  linux.KernelDetector
}

// NewMemoryManager creates a memory manager.
func NewMemoryManager() *MemoryManager {
	return &MemoryManager{
		cgroupMgr: linux.NewCgroupManager(),
		detector:  linux.Detector(),
	}
}

// Available returns true if memory resource control is supported.
func (mm *MemoryManager) Available() bool {
	return mm.detector.IsLinux() && mm.cgroupMgr != nil && mm.cgroupMgr.Available()
}

// SetLimit sets the memory usage limit in bytes for a cgroup.
func (mm *MemoryManager) SetLimit(cgroupPath string, bytes int64) error {
	if !mm.Available() {
		return fmt.Errorf("resource: cgroups not available")
	}
	ctrl, err := mm.cgroupMgr.Memory(cgroupPath)
	if err != nil {
		return err
	}
	return ctrl.SetMax(bytes)
}

// SetSwapLimit sets the swap limit in bytes for a cgroup.
func (mm *MemoryManager) SetSwapLimit(cgroupPath string, bytes int64) error {
	if !mm.Available() {
		return fmt.Errorf("resource: cgroups not available")
	}
	ctrl, err := mm.cgroupMgr.Memory(cgroupPath)
	if err != nil {
		return err
	}
	return ctrl.SetSwapMax(bytes)
}

// Usage returns current memory usage in bytes.
func (mm *MemoryManager) Usage(cgroupPath string) (int64, error) {
	if !mm.Available() {
		memStat, err := mem.VirtualMemory()
		if err != nil {
			return 0, err
		}
		return int64(memStat.Used), nil
	}
	ctrl, err := mm.cgroupMgr.Memory(cgroupPath)
	if err != nil {
		return 0, err
	}
	return ctrl.Current()
}

// Pressure returns the memory pressure level for a cgroup.
func (mm *MemoryManager) Pressure(cgroupPath string) (linux.MemoryPressure, error) {
	if !mm.Available() {
		return linux.MemoryPressureNone, nil
	}
	ctrl, err := mm.cgroupMgr.Memory(cgroupPath)
	if err != nil {
		return linux.MemoryPressureNone, err
	}
	return ctrl.Pressure()
}

// UsagePercent returns the system memory usage percentage.
func (mm *MemoryManager) UsagePercent() (float64, error) {
	memStat, err := mem.VirtualMemory()
	if err != nil {
		return 0, err
	}
	return memStat.UsedPercent, nil
}

// ─────────────────────────────────────────────────────────────────────
// Storage Manager
// ─────────────────────────────────────────────────────────────────────

// StorageManager manages storage resources.
type StorageManager struct {
	detector  linux.KernelDetector
	cgroupMgr linux.CgroupManager
}

// NewStorageManager creates a storage manager.
func NewStorageManager() *StorageManager {
	return &StorageManager{
		detector:  linux.Detector(),
		cgroupMgr: linux.NewCgroupManager(),
	}
}

// MountInfo contains information about a mounted filesystem.
type MountInfo struct {
	Path       string  `json:"path"`
	FSType     string  `json:"fs_type"`
	Device     string  `json:"device"`
	TotalBytes int64   `json:"total_bytes"`
	FreeBytes  int64   `json:"free_bytes"`
	UsedBytes  int64   `json:"used_bytes"`
	UsedPct    float64 `json:"used_pct"`
}

// Mounts returns information about all mounted filesystems.
func (sm *StorageManager) Mounts() ([]MountInfo, error) {
	parts, err := disk.Partitions(false)
	if err != nil {
		return nil, fmt.Errorf("resource: partitions: %w", err)
	}

	mounts := make([]MountInfo, 0, len(parts))
	for _, p := range parts {
		usage, err := disk.Usage(p.Mountpoint)
		if err != nil {
			continue
		}
		mounts = append(mounts, MountInfo{
			Path:       p.Mountpoint,
			FSType:     p.Fstype,
			Device:     p.Device,
			TotalBytes: int64(usage.Total),
			FreeBytes:  int64(usage.Free),
			UsedBytes:  int64(usage.Used),
			UsedPct:    usage.UsedPercent,
		})
	}
	return mounts, nil
}

// DiskUsage returns the usage of a specific path.
func (sm *StorageManager) DiskUsage(path string) (*disk.UsageStat, error) {
	return disk.Usage(path)
}

// DeviceInfo returns block device information.
func (sm *StorageManager) DeviceInfo() ([]linux.BlockDevice, error) {
	sysfs := linux.NewSysFS()
	if sysfs == nil {
		return nil, fmt.Errorf("resource: sysfs not available")
	}
	return sysfs.BlockDevices()
}

// ─────────────────────────────────────────────────────────────────────
// Policy Engine — admission control
// ─────────────────────────────────────────────────────────────────────

// Policy defines a set of resource constraints.
type Policy struct {
	Name         string            `json:"name"`
	CPUQuota     int64             `json:"cpu_quota_micros"` // per period
	CPUPeriod    int64             `json:"cpu_period_micros"`
	CPUShares    uint64            `json:"cpu_shares"`
	CPUSet       []int             `json:"cpu_set,omitempty"`
	MemMaxBytes  int64             `json:"mem_max_bytes"`
	MemSwapMax   int64             `json:"mem_swap_max"`
	DiskMaxBytes int64             `json:"disk_max_bytes"`
	PIDMax       int64             `json:"pid_max"`
	IOReadBPS    uint64            `json:"io_read_bps"`
	IOWriteBPS   uint64            `json:"io_write_bps"`
	Priority     int               `json:"priority"` // higher = more important
	Labels       map[string]string `json:"labels,omitempty"`
}

// PolicyEngine evaluates admission requests against resource policies.
type PolicyEngine struct {
	mu       sync.RWMutex
	policies []*Policy
}

// AdmissionResult describes the outcome of an admission check.
type AdmissionResult struct {
	Admitted bool   `json:"admitted"`
	Reason   string `json:"reason,omitempty"`
	Policy   string `json:"policy,omitempty"`
}

// NewPolicyEngine creates a policy engine.
func NewPolicyEngine() *PolicyEngine {
	return &PolicyEngine{}
}

// AddPolicy registers a policy.
func (pe *PolicyEngine) AddPolicy(p *Policy) {
	pe.mu.Lock()
	pe.policies = append(pe.policies, p)
	pe.mu.Unlock()
}

// RemovePolicy removes a policy by name.
func (pe *PolicyEngine) RemovePolicy(name string) {
	pe.mu.Lock()
	defer pe.mu.Unlock()
	idx := -1
	for i, p := range pe.policies {
		if p.Name == name {
			idx = i
			break
		}
	}
	if idx >= 0 {
		pe.policies = append(pe.policies[:idx], pe.policies[idx+1:]...)
	}
}

// Policies returns all registered policies.
func (pe *PolicyEngine) Policies() []*Policy {
	pe.mu.RLock()
	defer pe.mu.RUnlock()
	cp := make([]*Policy, len(pe.policies))
	copy(cp, pe.policies)
	return cp
}

// Admit checks whether a request with the given resource quantities
// would be allowed under current policy.
func (pe *PolicyEngine) Admit(resources []ResourceQuantity) *AdmissionResult {
	pe.mu.RLock()
	defer pe.mu.RUnlock()

	if len(pe.policies) == 0 {
		return &AdmissionResult{Admitted: true}
	}

	// Aggregate resource usage
	usage := make(map[ResourceType]int64)
	for _, r := range resources {
		usage[r.Type] += r.Value
	}

	// Check against each policy
	for _, p := range pe.policies {
		if p.MemMaxBytes > 0 && usage[ResourceMemory] > p.MemMaxBytes {
			return &AdmissionResult{
				Admitted: false,
				Reason:   fmt.Sprintf("memory request %d exceeds policy max %d", usage[ResourceMemory], p.MemMaxBytes),
				Policy:   p.Name,
			}
		}
		if p.DiskMaxBytes > 0 && usage[ResourceDisk] > p.DiskMaxBytes {
			return &AdmissionResult{
				Admitted: false,
				Reason:   fmt.Sprintf("disk request %d exceeds policy max %d", usage[ResourceDisk], p.DiskMaxBytes),
				Policy:   p.Name,
			}
		}
	}

	return &AdmissionResult{Admitted: true}
}

// ─────────────────────────────────────────────────────────────────────
// Integration — combine all managers into a single ResourceManager
// ─────────────────────────────────────────────────────────────────────

// Manager provides unified access to resource management.
type Manager struct {
	CPU       *CPUManager
	Memory    *MemoryManager
	Storage   *StorageManager
	Policy    *PolicyEngine
	Inventory *ResourceInventory
}

// NewManager creates a unified resource manager.
func NewManager() *Manager {
	return &Manager{
		CPU:       NewCPUManager(),
		Memory:    NewMemoryManager(),
		Storage:   NewStorageManager(),
		Policy:    NewPolicyEngine(),
		Inventory: NewResourceInventory(),
	}
}

// Available returns true if cgroups-based resource control is available.
func (rm *Manager) Available() bool {
	return rm.CPU.Available()
}

// ─────────────────────────────────────────────────────────────────────
// Helpers
// ─────────────────────────────────────────────────────────────────────

// FormatBytes formats bytes to a human-readable string.
func FormatBytes(bytes int64) string {
	if bytes <= 0 {
		return "0 B"
	}
	units := []string{"B", "KB", "MB", "GB", "TB", "PB", "EB"}
	idx := 0
	size := float64(bytes)
	for size >= 1024 && idx < len(units)-1 {
		size /= 1024
		idx++
	}
	return fmt.Sprintf("%.1f %s", size, units[idx])
}

// ParseBytes parses a human-readable byte string.
func ParseBytes(s string) (int64, error) {
	if s == "" || s == "0" {
		return 0, nil
	}
	s = strings.TrimSpace(s)
	// Split into numeric part and unit part manually
	// Handles "1P" (no space) and "1 PB" (with space)
	i := 0
	for i < len(s) && (s[i] == '-' || s[i] == '+' || s[i] == '.' || (s[i] >= '0' && s[i] <= '9')) {
		i++
	}
	if i == 0 {
		return 0, fmt.Errorf("resource: invalid size %q", s)
	}
	valStr := s[:i]
	unit := strings.TrimSpace(s[i:])
	var val float64
	if _, err := fmt.Sscanf(valStr, "%f", &val); err != nil {
		return 0, fmt.Errorf("resource: invalid size %q", s)
	}
	if val == 0 {
		return 0, nil
	}
	mult := int64(1)
	switch strings.ToUpper(unit) {
	case "KB", "K":
		mult = 1024
	case "MB", "M":
		mult = 1024 * 1024
	case "GB", "G":
		mult = 1024 * 1024 * 1024
	case "TB", "T":
		mult = 1024 * 1024 * 1024 * 1024
	case "PB", "P":
		mult = 1024 * 1024 * 1024 * 1024 * 1024
	case "B", "":
		mult = 1
	default:
		return 0, fmt.Errorf("resource: unknown unit %q", unit)
	}
	return int64(val * float64(mult)), nil
}
