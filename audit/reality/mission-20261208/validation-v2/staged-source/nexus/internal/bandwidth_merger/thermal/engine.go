// Package thermal implements the Thermal & CPU Budget Engine (Roadmap Part 6).
//
// Architecture:
//
//		CPU Monitor → Thermal Monitor → Battery Monitor → Memory Monitor → Storage Monitor
//		    ↓              ↓                ↓                ↓                ↓
//		                           Budget Engine
//	                               ↓
//	                     Progressive Degradation
//	                               ↓
//	                     Progressive Recovery
//
// Design rules:
//   - Never chase peak speed, chase sustainable speed.
//   - One bad sample never triggers action (hysteresis).
//   - Recovery must be slower than degradation.
//   - Never consume 100% CPU — leave resources for applications.
//   - Transfer never stops — only degrades gracefully.
package thermal

import (
	"fmt"
	"math"
	"sort"
	"sync"
	"time"
)

// ── Constants ──

const (
	// EWMAAlpha is the smoothing factor for metric sampling.
	EWMAAlpha = 0.125

	// CPUWarningThreshold is the CPU usage % above which we begin reducing.
	CPUWarningThreshold = 35.0 // max allowed CPU

	// CPUCriticalThreshold is the CPU usage % for emergency mode.
	CPUCriticalThreshold = 80.0

	// Thermal thresholds in °C (example values, platform-dependent).
	ThermalCoolThreshold     = 35.0
	ThermalNormalThreshold   = 42.0
	ThermalWarmThreshold     = 55.0
	ThermalHotThreshold      = 65.0
	ThermalCriticalThreshold = 75.0

	// Hysteresis gap in °C — prevents oscillation between zones.
	ThermalHysteresisGap = 3.0

	// CheckInterval is how often the engine samples system metrics.
	CheckInterval = 2 * time.Second

	// MinStableSamples is how many consecutive samples confirm a zone transition.
	MinStableSamples = 3

	// BudgetMax is the maximum budget (100%).
	BudgetMax = 100.0

	// BudgetMin is the minimum budget (emergency mode).
	BudgetMin = 5.0

	// DefaultRecoverySteps is the number of steps for progressive recovery.
	DefaultRecoverySteps = 6
)

// ── Capability Levels ──

// CapLevel represents device capability.
type CapLevel int

const (
	CapUltraLow CapLevel = 0
	CapLow      CapLevel = 1
	CapMedium   CapLevel = 2
	CapHigh     CapLevel = 3
	CapExtreme  CapLevel = 4
)

func (c CapLevel) String() string {
	switch c {
	case CapUltraLow:
		return "ultra_low"
	case CapLow:
		return "low"
	case CapMedium:
		return "medium"
	case CapHigh:
		return "high"
	case CapExtreme:
		return "extreme"
	default:
		return "unknown"
	}
}

// ── Device Capability Profile ──

// DeviceProfile holds the capability classification for a device.
type DeviceProfile struct {
	DeviceModel  string    `json:"device_model"`
	OS           string    `json:"os"`
	Architecture string    `json:"arch"`
	CPUCores     int       `json:"cpu_cores"`
	CPUClass     CapLevel  `json:"cpu_class"`
	RAMGB        float64   `json:"ram_gb"`
	RAMClass     CapLevel  `json:"ram_class"`
	StorageClass CapLevel  `json:"storage_class"`
	ThermalClass CapLevel  `json:"thermal_class"`
	NetworkClass CapLevel  `json:"network_class"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// NewDeviceProfile creates a profile from runtime detection.
func NewDeviceProfile() *DeviceProfile {
	now := time.Now()
	return &DeviceProfile{
		CreatedAt: now,
		UpdatedAt: now,
	}
}

// ── Thermal Zones ──

// ThermalZone represents device thermal state with hysteresis.
type ThermalZone int

const (
	ZoneCool     ThermalZone = 0
	ZoneNormal   ThermalZone = 1
	ZoneWarm     ThermalZone = 2
	ZoneHot      ThermalZone = 3
	ZoneCritical ThermalZone = 4
)

func (z ThermalZone) String() string {
	switch z {
	case ZoneCool:
		return "cool"
	case ZoneNormal:
		return "normal"
	case ZoneWarm:
		return "warm"
	case ZoneHot:
		return "hot"
	case ZoneCritical:
		return "critical"
	default:
		return "unknown"
	}
}

// ── Recovery State Machine ──

// RecoveryState tracks the progressive recovery phase.
type RecoveryState int

const (
	RecoveryNormal  RecoveryState = 0
	RecoveryWarm    RecoveryState = 1
	RecoveryHot     RecoveryState = 2
	RecoveryLimited RecoveryState = 3
	RecoveryCooling RecoveryState = 4
	RecoveryRecover RecoveryState = 5
)

func (r RecoveryState) String() string {
	switch r {
	case RecoveryNormal:
		return "normal"
	case RecoveryWarm:
		return "warm"
	case RecoveryHot:
		return "hot"
	case RecoveryLimited:
		return "limited"
	case RecoveryCooling:
		return "cooling"
	case RecoveryRecover:
		return "recovery"
	default:
		return "unknown"
	}
}

// ── Metrics Snapshot ──

// SystemMetrics is a point-in-time snapshot of all monitored metrics.
type SystemMetrics struct {
	CPUUsagePercent    float64   `json:"cpu_usage_pct"`
	CPUFrequencyMHz    float64   `json:"cpu_freq_mhz"`
	CPULoad            float64   `json:"cpu_load"`
	CPUTemperatureC    float64   `json:"cpu_temp_c"`
	GPUTemperatureC    *float64  `json:"gpu_temp_c,omitempty"`
	BatteryLevelPct    float64   `json:"battery_level_pct"`
	BatteryCharging    bool      `json:"battery_charging"`
	MemoryUsagePercent float64   `json:"memory_usage_pct"`
	StorageSpeedMBps   float64   `json:"storage_speed_mbps"`
	ThermalThrottling  bool      `json:"thermal_throttling"`
	PowerSaving        bool      `json:"power_saving"`
	Timestamp          time.Time `json:"timestamp"`
}

// Valid returns false if all metrics are zero/unset (sensor missing).
func (m *SystemMetrics) Valid() bool {
	return m.Timestamp.IsZero() == false && m.Timestamp.After(time.Time{})
}

// ── Hysteresis ──

// Hysteresis prevents oscillation by requiring confirmation across samples.
type Hysteresis struct {
	mu             sync.Mutex
	threshold      float64
	gap            float64
	minSamples     int
	current        float64
	samples        []float64
	lastDirection  int // -1 down, 0 stable, 1 up
	stabilityCount int
}

// NewHysteresis creates a hysteresis tracker.
// threshold is the primary threshold, gap prevents re-crossing.
// minSamples is how many consecutive samples confirm a transition.
func NewHysteresis(threshold, gap float64, minSamples int) *Hysteresis {
	return &Hysteresis{
		threshold:  threshold,
		gap:        gap,
		minSamples: minSamples,
	}
}

// Sample records a new reading and returns true if the zone crossed the threshold.
func (h *Hysteresis) Sample(value float64) bool {
	h.mu.Lock()
	defer h.mu.Unlock()

	h.samples = append(h.samples, value)
	if len(h.samples) > 10 {
		h.samples = h.samples[1:]
	}

	direction := 0
	if value > h.threshold+h.gap {
		direction = 1
	} else if value < h.threshold-h.gap {
		direction = -1
	}

	// Check stability: N consecutive samples in same direction.
	if direction == h.lastDirection && direction != 0 {
		h.stabilityCount++
	} else {
		h.stabilityCount = 1
	}

	h.lastDirection = direction

	if h.stabilityCount >= h.minSamples {
		h.stabilityCount = 0
		h.current = value
		return true
	}
	return false
}

// ── EWMA Smoother ──

// EWMA provides exponentially-weighted moving average smoothing.
type EWMA struct {
	mu    sync.Mutex
	alpha float64
	value float64
	set   bool
}

// NewEWMA creates an EWMA with given alpha.
func NewEWMA(alpha float64) *EWMA {
	return &EWMA{alpha: alpha}
}

// Sample records a new value and returns the smoothed value.
func (e *EWMA) Sample(value float64) float64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.set {
		e.value = value
		e.set = true
		return e.value
	}
	e.value = (1-e.alpha)*e.value + e.alpha*value
	return e.value
}

// Value returns the current smoothed value.
func (e *EWMA) Value() float64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.value
}

// ── Monitor Interfaces ──

// CPUMonitor reads CPU metrics from the system.
type CPUMonitor interface {
	Usage() float64       // 0–100
	Frequency() float64   // MHz
	Load() float64        // load average
	Temperature() float64 // °C
	Name() string
}

// GPUMonitor reads GPU metrics (optional).
type GPUMonitor interface {
	Temperature() float64 // °C
	Name() string
}

// BatteryMonitor reads battery/power metrics.
type BatteryMonitor interface {
	Level() float64 // 0–100
	Charging() bool
	Name() string
}

// MemoryMonitor reads memory metrics.
type MemoryMonitor interface {
	Usage() float64 // 0–100
	Name() string
}

// StorageMonitor reads storage metrics.
type StorageMonitor interface {
	SpeedMBps() float64
	Name() string
}

// ── Default Monitors (CWEB/OS-based) ──

// nullMonitor returns zero values for all metrics — used when sensors are unavailable.
// This ensures the engine never crashes due to missing sensors per roadmap Rule 25.

type nullCPUMonitor struct{}

// Null monitors report 0 (unknown) rather than plausible-looking
// constants — a fabricated 40°C or 25% would silently poison every
// EWMA and hysteresis decision downstream.
func (n *nullCPUMonitor) Usage() float64       { return 0 }
func (n *nullCPUMonitor) Frequency() float64   { return 0 }
func (n *nullCPUMonitor) Load() float64        { return 0 }
func (n *nullCPUMonitor) Temperature() float64 { return 0 }
func (n *nullCPUMonitor) Name() string         { return "null_cpu" }

type nullBatteryMonitor struct{}

func (n *nullBatteryMonitor) Level() float64 { return 100.0 }
func (n *nullBatteryMonitor) Charging() bool { return true }
func (n *nullBatteryMonitor) Name() string   { return "null_battery" }

type nullMemoryMonitor struct{}

func (n *nullMemoryMonitor) Usage() float64 { return 30.0 }
func (n *nullMemoryMonitor) Name() string   { return "null_memory" }

type nullStorageMonitor struct{}

func (n *nullStorageMonitor) SpeedMBps() float64 { return 500.0 }
func (n *nullStorageMonitor) Name() string       { return "null_storage" }

// ── Progressive Degradation ──

// DegradationLevel represents how aggressively we've reduced resource usage.
type DegradationLevel int

const (
	DegNone        DegradationLevel = 0 // full performance
	DegCompression DegradationLevel = 1 // reduce compression level
	DegChunk       DegradationLevel = 2 // reduce chunk growth
	DegStream      DegradationLevel = 3 // reduce stream growth
	DegQueue       DegradationLevel = 4 // reduce queue aggressiveness
	DegPacing      DegradationLevel = 5 // reduce pacing expansion
	DegMinimum     DegradationLevel = 6 // minimum stable mode
)

func (d DegradationLevel) String() string {
	switch d {
	case DegNone:
		return "none"
	case DegCompression:
		return "reduce_compression"
	case DegChunk:
		return "reduce_chunk"
	case DegStream:
		return "reduce_streams"
	case DegQueue:
		return "reduce_queue"
	case DegPacing:
		return "reduce_pacing"
	case DegMinimum:
		return "minimum_stable"
	default:
		return "unknown"
	}
}

// ── Thermal Engine ──

// Engine is the central Thermal & Budget Engine (Roadmap Part 6).
// It monitors system resources, computes budgets, and drives
// progressive degradation/recovery.
type Engine struct {
	mu sync.Mutex

	cpu     CPUMonitor
	gpu     GPUMonitor
	battery BatteryMonitor
	memory  MemoryMonitor
	storage StorageMonitor

	// EWMA smoothers for each metric.
	cpuUsageEWMA *EWMA
	cpuFreqEWMA  *EWMA
	cpuTempEWMA  *EWMA
	batteryEWMA  *EWMA
	memoryEWMA   *EWMA
	storageEWMA  *EWMA

	// Hysteresis for zone transitions.
	thermalHysteresis *Hysteresis
	cpuHysteresis     *Hysteresis

	// Current state.
	thermalZone       ThermalZone
	recoveryState     RecoveryState
	degradation       DegradationLevel
	cpuBudget         float64 // 0–100
	thermalBudget     float64 // 0–100
	performanceBudget float64 // 0–100
	emergencyMode     bool

	// Smooth transitions — roadmap rule: smooth changes only.
	targetCPUUsage float64
	targetTemp     float64
	transitionStep float64

	// Session learning.
	avgCPU      float64
	peakCPU     float64
	avgTemp     float64
	peakTemp    float64
	bestBudget  float64
	sampleCount int64

	// Callbacks.
	onBudget  func(cpuBudget, thermalBudget, perfBudget float64)
	onDegrade func(level DegradationLevel)
	onRecover func(level DegradationLevel)

	stopCh  chan struct{}
	doneCh  chan struct{}
	stopped bool

	log func(format string, v ...interface{})
}

// Option configures the thermal engine.
type Option func(*Engine)

// WithLogger sets the log function.
func WithLogger(logFn func(format string, v ...interface{})) Option {
	return func(e *Engine) {
		e.log = logFn
	}
}

// OnBudgetChange registers a callback for budget changes.
func OnBudgetChange(fn func(cpuBudget, thermalBudget, perfBudget float64)) Option {
	return func(e *Engine) {
		e.onBudget = fn
	}
}

// OnDegrade registers a callback for degradation steps.
func OnDegrade(fn func(level DegradationLevel)) Option {
	return func(e *Engine) {
		e.onDegrade = fn
	}
}

// OnRecover registers a callback for recovery steps.
func OnRecover(fn func(level DegradationLevel)) Option {
	return func(e *Engine) {
		e.onRecover = fn
	}
}

// New creates a thermal engine with null monitors (safe defaults).
// Call SetMonitor to attach real system monitors.
func New(opts ...Option) *Engine {
	e := &Engine{
		// Linux: real /proc+/sys sampling; other platforms: null monitor
		// reporting 0 (unknown) — never fabricated constants.
		cpu:     newCPUMonitor(),
		battery: &nullBatteryMonitor{},
		memory:  &nullMemoryMonitor{},
		storage: &nullStorageMonitor{},

		cpuUsageEWMA: NewEWMA(EWMAAlpha),
		cpuFreqEWMA:  NewEWMA(EWMAAlpha),
		cpuTempEWMA:  NewEWMA(EWMAAlpha),
		batteryEWMA:  NewEWMA(EWMAAlpha),
		memoryEWMA:   NewEWMA(EWMAAlpha),
		storageEWMA:  NewEWMA(EWMAAlpha),

		thermalHysteresis: NewHysteresis(ThermalNormalThreshold, ThermalHysteresisGap, MinStableSamples),
		cpuHysteresis:     NewHysteresis(CPUWarningThreshold, 5.0, MinStableSamples),

		thermalZone:       ZoneNormal,
		recoveryState:     RecoveryNormal,
		degradation:       DegNone,
		cpuBudget:         BudgetMax,
		thermalBudget:     BudgetMax,
		performanceBudget: BudgetMax,
		transitionStep:    2.0, // smooth: 2% per check

		stopCh: make(chan struct{}),
		log:    func(format string, v ...interface{}) {},
	}

	for _, opt := range opts {
		opt(e)
	}

	return e
}

// SetCPUMonitor attaches a CPU monitor.
func (e *Engine) SetCPUMonitor(m CPUMonitor) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.cpu = m
}

// SetGPUMonitor attaches an optional GPU monitor.
func (e *Engine) SetGPUMonitor(m GPUMonitor) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.gpu = m
}

// SetBatteryMonitor attaches a battery monitor.
func (e *Engine) SetBatteryMonitor(m BatteryMonitor) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.battery = m
}

// SetMemoryMonitor attaches a memory monitor.
func (e *Engine) SetMemoryMonitor(m MemoryMonitor) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.memory = m
}

// SetStorageMonitor attaches a storage monitor.
func (e *Engine) SetStorageMonitor(m StorageMonitor) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.storage = m
}

// Start begins the monitoring loop. Repeated starts share one generation.
func (e *Engine) Start() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.doneCh != nil && !e.stopped {
		return
	}
	e.stopCh = make(chan struct{})
	e.doneCh = make(chan struct{})
	e.stopped = false
	go e.loop(e.stopCh, e.doneCh)
}

// Stop stops and joins the current monitoring generation.
func (e *Engine) Stop() {
	e.mu.Lock()
	if !e.stopped {
		close(e.stopCh)
		e.stopped = true
	}
	done := e.doneCh
	e.mu.Unlock()
	if done != nil {
		<-done
	}
}

// Each worker owns its channels even if Start creates a later generation.
func (e *Engine) loop(stop <-chan struct{}, done chan<- struct{}) {
	defer close(done)
	ticker := time.NewTicker(CheckInterval)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			e.tick()
		}
	}
}

// tick performs one monitoring cycle.
func (e *Engine) tick() {
	e.mu.Lock()
	metrics := e.sample()
	e.mu.Unlock()

	e.updateBudgets(metrics)
	e.updateDegradation()
	e.sessionLearn(metrics)
}

// sample reads all system metrics.
func (e *Engine) sample() SystemMetrics {
	m := SystemMetrics{Timestamp: time.Now()}

	if e.cpu != nil {
		m.CPUUsagePercent = e.cpuUsageEWMA.Sample(e.cpu.Usage())
		m.CPUFrequencyMHz = e.cpuFreqEWMA.Sample(e.cpu.Frequency())
		m.CPULoad = e.cpu.Load()
		m.CPUTemperatureC = e.cpuTempEWMA.Sample(e.cpu.Temperature())
	}
	if e.battery != nil {
		m.BatteryLevelPct = e.batteryEWMA.Sample(e.battery.Level())
		m.BatteryCharging = e.battery.Charging()
	}
	if e.memory != nil {
		m.MemoryUsagePercent = e.memoryEWMA.Sample(e.memory.Usage())
	}
	if e.storage != nil {
		m.StorageSpeedMBps = e.storageEWMA.Sample(e.storage.SpeedMBps())
	}
	if e.gpu != nil {
		temp := e.gpu.Temperature()
		m.GPUTemperatureC = &temp
	}

	return m
}

// updateBudgets computes all budgets from current metrics.
// Roadmap Part 6 §7–14: CPU Budget, Thermal Budget, Performance Budget.
func (e *Engine) updateBudgets(m SystemMetrics) {
	e.mu.Lock()
	defer e.mu.Unlock()

	// ── CPU Budget (§7) ──
	// Never consume 100% CPU. Leave resources for applications.
	var cpuBudget float64
	cpuUsage := m.CPUUsagePercent
	cpuBudget = BudgetMax

	switch {
	case cpuUsage >= CPUCriticalThreshold:
		cpuBudget = BudgetMin // emergency
	case cpuUsage >= CPUWarningThreshold:
		// Scale down linearly: 35% usage → 100% budget, 80% usage → 10% budget
		excess := (cpuUsage - CPUWarningThreshold) / (CPUCriticalThreshold - CPUWarningThreshold)
		cpuBudget = BudgetMax * (1 - excess*0.95)
	default:
		// Below warning threshold: allow expansion up to max.
		headroom := (CPUWarningThreshold - cpuUsage) / CPUWarningThreshold
		cpuBudget = BudgetMax * (0.5 + 0.5*headroom)
	}
	if cpuBudget < BudgetMin {
		cpuBudget = BudgetMin
	}
	e.cpuBudget = cpuBudget

	// ── Thermal Zone Detection (§10) with Hysteresis (§11) ──
	temp := m.CPUTemperatureC
	oldZone := e.thermalZone
	zoneChanged := e.thermalHysteresis.Sample(temp)

	if zoneChanged {
		switch {
		case temp >= ThermalCriticalThreshold:
			e.thermalZone = ZoneCritical
		case temp >= ThermalHotThreshold:
			e.thermalZone = ZoneHot
		case temp >= ThermalWarmThreshold:
			e.thermalZone = ZoneWarm
		case temp >= ThermalNormalThreshold:
			e.thermalZone = ZoneNormal
		default:
			e.thermalZone = ZoneCool
		}
	}

	// ── Thermal Budget (§9) ──
	// Thermal engine controls its own behavior, not temperature.
	var thermalBudget float64
	switch e.thermalZone {
	case ZoneCool:
		thermalBudget = BudgetMax
	case ZoneNormal:
		thermalBudget = 80.0
	case ZoneWarm:
		thermalBudget = 60.0
	case ZoneHot:
		thermalBudget = 30.0
	case ZoneCritical:
		thermalBudget = BudgetMin
		e.emergencyMode = true
	}
	if thermalBudget < e.thermalBudget && e.thermalBudget-thermalBudget > e.transitionStep*2 {
		// Smooth reduction — never drop too fast.
		thermalBudget = e.thermalBudget - e.transitionStep*2
	}
	e.thermalBudget = thermalBudget

	// ── Recovery State Machine (§23) ──
	switch e.thermalZone {
	case ZoneCool, ZoneNormal:
		if e.recoveryState != RecoveryNormal {
			e.recoveryState = RecoveryRecover
		}
	case ZoneWarm:
		e.recoveryState = RecoveryWarm
	case ZoneHot:
		e.recoveryState = RecoveryHot
	case ZoneCritical:
		e.recoveryState = RecoveryLimited
	}

	// ── Battery Budget (§15) ──
	var batteryBudget float64
	if !m.BatteryCharging && m.BatteryLevelPct < 20.0 {
		batteryBudget = 40.0 // reduce aggression on low battery
	} else if !m.BatteryCharging && m.BatteryLevelPct < 50.0 {
		batteryBudget = 70.0
	} else {
		batteryBudget = BudgetMax
	}

	// ── Memory Budget (§16) ──
	var memoryBudget float64
	if m.MemoryUsagePercent > 85.0 {
		memoryBudget = BudgetMin
	} else if m.MemoryUsagePercent > 70.0 {
		memoryBudget = 40.0
	} else {
		memoryBudget = BudgetMax
	}

	// ── Performance Budget (§14) ──
	// Performance Budget = Minimum of (CPU Budget, Thermal Budget, Battery Budget,
	// Memory Budget, Storage Budget, Receiver Budget, Bandwidth Budget)
	e.performanceBudget = min(
		cpuBudget,
		thermalBudget*0.8, // thermal has headroom factor
		batteryBudget,
		memoryBudget,
		BudgetMax, // storage budget (future: from StorageMonitor)
		BudgetMax, // receiver budget (future: from capability neg)
		BudgetMax, // bandwidth budget (future: from telemetry)
	)

	// ── Emergency Mode (§22) ──
	if cpuUsage >= CPUCriticalThreshold || e.thermalZone == ZoneCritical {
		e.emergencyMode = true
	} else {
		e.emergencyMode = false
	}
	if e.emergencyMode {
		e.performanceBudget = BudgetMin
		e.cpuBudget = BudgetMin
		e.thermalBudget = BudgetMin
	}

	// Smooth budget transitions (§8 — smooth scaling).
	if oldZone != e.thermalZone {
		e.log("[Thermal] Zone: %s → %s (temp=%.1f°C, cpu=%.1f%%, budget=%.0f%%)",
			oldZone, e.thermalZone, temp, cpuUsage, e.performanceBudget)
	}

	// ── Notify callbacks.
	if e.onBudget != nil {
		e.onBudget(e.cpuBudget, e.thermalBudget, e.performanceBudget)
	}
}

// updateDegradation drives progressive degradation/recovery.
// Roadmap §12: Progressive Degradation (priority 1–6).
// Roadmap §13: Progressive Recovery (wait → verify → increase).
func (e *Engine) updateDegradation() {
	oldDeg := e.degradation

	switch {
	case e.emergencyMode:
		e.degradation = DegMinimum
	case e.performanceBudget < 20.0:
		e.degradation = DegPacing
	case e.performanceBudget < 40.0:
		e.degradation = DegQueue
	case e.performanceBudget < 60.0:
		e.degradation = DegStream
	case e.performanceBudget < 80.0:
		e.degradation = DegChunk
	case e.recoveryState == RecoveryRecover:
		// Progressive recovery — never jump directly to maximum.
		if e.degradation > DegNone {
			e.degradation--
		}
	default:
		e.degradation = DegNone
	}

	if oldDeg != e.degradation {
		if e.degradation > oldDeg {
			e.log("[Thermal] Degrade: %s → %s (budget=%.0f%%)", oldDeg, e.degradation, e.performanceBudget)
			if e.onDegrade != nil {
				e.onDegrade(e.degradation)
			}
		} else {
			e.log("[Thermal] Recover: %s → %s", oldDeg, e.degradation)
			if e.onRecover != nil {
				e.onRecover(e.degradation)
			}
		}
	}
}

// sessionLearn records transfer session statistics.
// Roadmap §26: Save average/peak CPU, average/peak temperature, best budget.
func (e *Engine) sessionLearn(m SystemMetrics) {
	e.sampleCount++
	n := float64(e.sampleCount)

	e.avgCPU = e.avgCPU*(1-1/n) + m.CPUUsagePercent/n
	if m.CPUUsagePercent > e.peakCPU {
		e.peakCPU = m.CPUUsagePercent
	}

	e.avgTemp = e.avgTemp*(1-1/n) + m.CPUTemperatureC/n
	if m.CPUTemperatureC > e.peakTemp {
		e.peakTemp = m.CPUTemperatureC
	}

	if e.performanceBudget > e.bestBudget && e.sampleCount > 3 {
		e.bestBudget = e.performanceBudget
	}
}

// ── Public API ──

// CPUBudget returns the current CPU budget (0–100).
func (e *Engine) CPUBudget() float64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.cpuBudget
}

// ThermalBudget returns the current thermal budget (0–100).
func (e *Engine) ThermalBudget() float64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.thermalBudget
}

// PerformanceBudget returns the current performance budget (0–100).
// This is the MIN of all individual budgets.
// Roadmap §14: Adaptive Engine must obey the smallest budget.
func (e *Engine) PerformanceBudget() float64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.performanceBudget
}

// Degradation returns the current degradation level.
func (e *Engine) Degradation() DegradationLevel {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.degradation
}

// EmergencyMode returns true if emergency mode is active.
func (e *Engine) EmergencyMode() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.emergencyMode
}

// ThermalZone returns the current thermal zone.
func (e *Engine) ThermalZone() ThermalZone {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.thermalZone
}

// SessionSummary returns session learning data.
func (e *Engine) SessionSummary() map[string]float64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	return map[string]float64{
		"avg_cpu":     math.Round(e.avgCPU*10) / 10,
		"peak_cpu":    math.Round(e.peakCPU*10) / 10,
		"avg_temp":    math.Round(e.avgTemp*10) / 10,
		"peak_temp":   math.Round(e.peakTemp*10) / 10,
		"best_budget": math.Round(e.bestBudget*10) / 10,
		"samples":     float64(e.sampleCount),
	}
}

// Stats returns a snapshot of the engine state.
func (e *Engine) Stats() map[string]interface{} {
	e.mu.Lock()
	defer e.mu.Unlock()

	return map[string]interface{}{
		"cpu_budget":     math.Round(e.cpuBudget*10) / 10,
		"thermal_budget": math.Round(e.thermalBudget*10) / 10,
		"perf_budget":    math.Round(e.performanceBudget*10) / 10,
		"degradation":    e.degradation.String(),
		"thermal_zone":   e.thermalZone.String(),
		"recovery_state": e.recoveryState.String(),
		"emergency":      e.emergencyMode,
		"avg_cpu":        math.Round(e.avgCPU*10) / 10,
		"peak_cpu":       math.Round(e.peakCPU*10) / 10,
		"avg_temp":       math.Round(e.avgTemp*10) / 10,
		"peak_temp":      math.Round(e.peakTemp*10) / 10,
	}
}

// ── Helpers ──

func min(a, b, c, d, e, f, g float64) float64 {
	vals := []float64{a, b, c, d, e, f, g}
	sort.Float64s(vals)
	return vals[0]
}

// Ensure interfaces match.
var _ fmt.Stringer = (*ThermalZone)(nil)
var _ fmt.Stringer = (*RecoveryState)(nil)
var _ fmt.Stringer = (*DegradationLevel)(nil)
var _ fmt.Stringer = (*CapLevel)(nil)
