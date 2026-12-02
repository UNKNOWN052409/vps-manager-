// Package platform implements the Platform Abstraction Layer (Part 10 narrowest wedge).
//
// Architecture per roadmap:
//
//	Application → Runtime Core → PAL → OS APIs → Hardware
//
// Design rules (per roadmap):
//   - Protocol logic must be identical across all platforms.
//   - Only adapters know the OS.
//   - Feature detect everything, always provide fallback.
//   - Keep adapters small.
package platform

import (
	"fmt"
	"runtime"
	"sync"
	"time"
)

// ── Platform Detection ──

// PlatformName represents a target operating system.
type PlatformName string

const (
	PlatformLinux   PlatformName = "linux"
	PlatformWindows PlatformName = "windows"
	PlatformDarwin  PlatformName = "darwin"
	PlatformAndroid PlatformName = "android"
	PlatformIOS     PlatformName = "ios"
	PlatformUnknown PlatformName = "unknown"
)

// detectPlatformFor returns the platform name for a GOOS string (pure, no runtime dependency).
func detectPlatformFor(goos string) PlatformName {
	switch goos {
	case "linux":
		return PlatformLinux
	case "windows":
		return PlatformWindows
	case "darwin":
		return PlatformDarwin
	default:
		return PlatformUnknown
	}
}

// DetectPlatform returns the current platform name from runtime.GOOS.
func DetectPlatform() PlatformName {
	return detectPlatformFor(runtime.GOOS)
}

// Arch returns the CPU architecture.
func Arch() string {
	return runtime.GOARCH
}

// ── Feature Detection ──
// Per roadmap §5: Never assume platform capability. Always detect.

// Features represents detected platform capabilities.
type Features struct {
	HasAESHardware  bool `json:"has_aes_hardware"`
	SupportsECN     bool `json:"supports_ecn"`
	SupportsGSO     bool `json:"supports_gso"`
	SupportsGRO     bool `json:"supports_gro"`
	SupportsZeroCopy bool `json:"supports_zero_copy"`
	SupportsResume  bool `json:"supports_resume"`
	SupportsIouring bool `json:"supports_iouring"` // Linux-specific
	SupportsIOCP    bool `json:"supports_iocp"`    // Windows-specific
}

// detectFeaturesForPlatform returns features for a given platform (pure, testable).
func detectFeaturesForPlatform(p PlatformName) Features {
	f := Features{}

	switch p {
	case PlatformLinux:
		f.SupportsECN = true
		f.SupportsGSO = true
		f.SupportsGRO = true
		f.SupportsZeroCopy = false
		f.SupportsResume = true
		f.SupportsIouring = false
	case PlatformWindows:
		f.SupportsECN = false
		f.SupportsGSO = false
		f.SupportsGRO = false
		f.SupportsZeroCopy = false
		f.SupportsResume = true
		f.SupportsIOCP = true
	case PlatformDarwin:
		f.SupportsECN = true
		f.SupportsGSO = false
		f.SupportsGRO = false
		f.SupportsZeroCopy = false
		f.SupportsResume = true
	default:
		// Unknown platform — safe defaults (everything off).
	}

	return f
}

// DetectFeatures performs runtime feature detection.
// Falls back to safe defaults when detection is unavailable.
func DetectFeatures() Features {
	f := detectFeaturesForPlatform(DetectPlatform())
	f.HasAESHardware = hasAESHardware()
	return f
}

// hasAESHardwareForArch returns true if the CPU architecture supports AES-NI or equivalent.
func hasAESHardwareForArch(arch string) bool {
	switch arch {
	case "amd64", "arm64":
		return true
	default:
		return false
	}
}

// hasAESHardware returns true if the CPU supports AES-NI or equivalent.
// Cross-platform heuristic based on architecture.
func hasAESHardware() bool {
	return hasAESHardwareForArch(runtime.GOARCH)
}

// ── PAL Interface ──
// Per roadmap §12: PAL exposes Socket, Read, Write, Timer, Mutex, Thread, Storage, Metrics.
// The Runtime Core never calls OS APIs directly.

// Socket represents a platform-specific network socket.
type Socket interface {
	// Read reads data from the socket.
	Read(buf []byte) (int, error)
	// Write writes data to the socket.
	Write(buf []byte) (int, error)
	// Close closes the socket.
	Close() error
	// SetReadDeadline sets the read deadline.
	SetReadDeadline(t time.Time) error
}

// Timer provides platform timing operations.
type Timer interface {
	// Now returns the current time.
	Now() time.Time
	// After returns a channel that fires after duration d.
	After(d time.Duration) <-chan time.Time
	// NewTicker creates a ticker that fires every interval.
	NewTicker(interval time.Duration) *time.Ticker
}

// PlatformTimer is the standard implementation using time package.
type PlatformTimer struct{}

func (PlatformTimer) Now() time.Time                          { return time.Now() }
func (PlatformTimer) After(d time.Duration) <-chan time.Time  { return time.After(d) }
func (PlatformTimer) NewTicker(interval time.Duration) *time.Ticker {
	return time.NewTicker(interval)
}

// Storage provides platform-specific file/checkpoint storage.
type Storage interface {
	// WriteFile writes data to a named storage location.
	WriteFile(name string, data []byte) error
	// ReadFile reads data from a named storage location.
	ReadFile(name string) ([]byte, error)
	// Delete removes a stored file.
	Delete(name string) error
}

// Metrics provides platform-specific metric collection.
type Metrics interface {
	// CPULoad returns current CPU usage as percentage (0-100).
	CPULoad() float64
	// MemoryUsage returns current memory usage as percentage (0-100).
	MemoryUsage() float64
	// Platform returns the platform name.
	Platform() PlatformName
}

// ── Platform Adapter ──
// Per roadmap §3: Runtime Core = 100% protocol logic. Platform Adapter = OS-specific code only.

// Adapter bundles all platform-specific operations.
type Adapter struct {
	Platform PlatformName
	Arch     string
	Features Features
	Timer    Timer
	// Metrics interface — concrete implementation depends on platform.
	Metrics Metrics
	mu      sync.Mutex
}

// NewAdapter creates a platform adapter with auto-detected capabilities.
func NewAdapter() *Adapter {
	return &Adapter{
		Platform: DetectPlatform(),
		Arch:     Arch(),
		Features: DetectFeatures(),
		Timer:    PlatformTimer{},
	}
}

// String returns a human-readable platform description.
func (a *Adapter) String() string {
	return fmt.Sprintf("%s/%s [AES=%v ECN=%v GSO=%v RESUME=%v]",
		a.Platform, a.Arch,
		a.Features.HasAESHardware,
		a.Features.SupportsECN,
		a.Features.SupportsGSO,
		a.Features.SupportsResume,
	)
}

// ── Configuration System ──
// Per roadmap §18: Static → Platform → Device → Runtime → Live.
// Priority: Live > Runtime > Device > Platform > Static.

// ConfigLevel indicates where a config value came from.
type ConfigLevel int

const (
	ConfigLevelStatic  ConfigLevel = 0
	ConfigLevelPlatform ConfigLevel = 1
	ConfigLevelDevice  ConfigLevel = 2
	ConfigLevelRuntime ConfigLevel = 3
	ConfigLevelLive    ConfigLevel = 4
)

func (cl ConfigLevel) String() string {
	switch cl {
	case ConfigLevelStatic:
		return "static"
	case ConfigLevelPlatform:
		return "platform"
	case ConfigLevelDevice:
		return "device"
	case ConfigLevelRuntime:
		return "runtime"
	case ConfigLevelLive:
		return "live"
	default:
		return "unknown"
	}
}

// ConfigEntry stores a configuration value with its source level.
type ConfigEntry struct {
	Value   interface{} `json:"value"`
	Level   ConfigLevel `json:"level"`
	Updated time.Time   `json:"updated"`
}

// ConfigChain implements the priority-based configuration chain.
// Higher levels override lower levels.
type ConfigChain struct {
	mu     sync.Mutex
	store  map[string]*ConfigEntry
	levels []ConfigLevel
}

// NewConfigChain creates a configuration chain with proper priority ordering.
func NewConfigChain() *ConfigChain {
	return &ConfigChain{
		store:  make(map[string]*ConfigEntry),
		levels: []ConfigLevel{ConfigLevelLive, ConfigLevelRuntime, ConfigLevelDevice, ConfigLevelPlatform, ConfigLevelStatic},
	}
}

// Set stores a configuration value at the given level.
func (cc *ConfigChain) Set(key string, value interface{}, level ConfigLevel) {
	cc.mu.Lock()
	defer cc.mu.Unlock()

	existing, exists := cc.store[key]
	if exists && existing.Level > level {
		return // existing has higher priority — don't override
	}

	cc.store[key] = &ConfigEntry{
		Value:   value,
		Level:   level,
		Updated: time.Now(),
	}
}

// Get retrieves the highest-priority value for a key.
func (cc *ConfigChain) Get(key string) (interface{}, bool) {
	cc.mu.Lock()
	defer cc.mu.Unlock()

	entry, ok := cc.store[key]
	if !ok {
		return nil, false
	}
	return entry.Value, true
}

// GetInt retrieves an int configuration value.
func (cc *ConfigChain) GetInt(key string, defaultVal int) int {
	v, ok := cc.Get(key)
	if !ok {
		return defaultVal
	}
	switch val := v.(type) {
	case int:
		return val
	case float64:
		return int(val)
	default:
		return defaultVal
	}
}

// GetFloat retrieves a float64 configuration value.
func (cc *ConfigChain) GetFloat(key string, defaultVal float64) float64 {
	v, ok := cc.Get(key)
	if !ok {
		return defaultVal
	}
	switch val := v.(type) {
	case float64:
		return val
	case int:
		return float64(val)
	default:
		return defaultVal
	}
}

// GetString retrieves a string configuration value.
func (cc *ConfigChain) GetString(key string, defaultVal string) string {
	v, ok := cc.Get(key)
	if !ok {
		return defaultVal
	}
	s, ok := v.(string)
	if !ok {
		return defaultVal
	}
	return s
}

// GetAll returns all configuration entries.
func (cc *ConfigChain) GetAll() map[string]*ConfigEntry {
	cc.mu.Lock()
	defer cc.mu.Unlock()

	result := make(map[string]*ConfigEntry, len(cc.store))
	for k, v := range cc.store {
		result[k] = v
	}
	return result
}

// Reset clears all configuration.
func (cc *ConfigChain) Reset() {
	cc.mu.Lock()
	defer cc.mu.Unlock()
	cc.store = make(map[string]*ConfigEntry)
}

// GetLevel returns the level at which a key is currently set.
func (cc *ConfigChain) GetLevel(key string) (ConfigLevel, bool) {
	cc.mu.Lock()
	defer cc.mu.Unlock()

	entry, ok := cc.store[key]
	if !ok {
		return ConfigLevelStatic, false
	}
	return entry.Level, true
}
