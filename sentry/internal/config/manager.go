// Package config provides a unified configuration manager.
// Supports: local config file, environment variables, profiles, hot reload.
// All existing SENTRY_*, NEXUS_*, FABRIC_* env vars are read as overrides.
package config

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ManagerImpl implements the Manager interface.
type ManagerImpl struct {
	mu       sync.RWMutex
	sources  []Source
	overrides map[string]string
	profile  string
	watchers []func(old, new map[string]string)
	cache    map[string]string
}

// NewManager creates a new configuration manager.
func NewManager() *ManagerImpl {
	m := &ManagerImpl{
		sources:   make([]Source, 0),
		overrides: make(map[string]string),
		cache:     make(map[string]string),
		profile:   "default",
	}
	// Register env var source at high priority
	m.RegisterSource(&envSource{})
	return m
}

// Get resolves a configuration value from all sources.
func (m *ManagerImpl) Get(key string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()

	// 1. Overrides (highest priority)
	if v, ok := m.overrides[key]; ok {
		return v
	}

	// 2. Sources (sorted by priority)
	if v := m.resolveFromSources(key); v != "" {
		return v
	}

	return ""
}

func (m *ManagerImpl) resolveFromSources(key string) string {
	for _, s := range m.sources {
		vals, err := s.Load()
		if err != nil {
			continue
		}
		if v, ok := vals[key]; ok {
			return v
		}
	}
	return ""
}

// GetInt returns an int configuration value.
func (m *ManagerImpl) GetInt(key string) int {
	v := m.Get(key)
	if v == "" {
		return 0
	}
	i, err := strconv.Atoi(v)
	if err != nil {
		return 0
	}
	return i
}

// GetDuration returns a duration configuration value.
func (m *ManagerImpl) GetDuration(key string) time.Duration {
	v := m.Get(key)
	if v == "" {
		return 0
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return 0
	}
	return d
}

// GetBool returns a boolean configuration value.
func (m *ManagerImpl) GetBool(key string) bool {
	v := strings.ToLower(m.Get(key))
	return v == "true" || v == "1" || v == "yes"
}

// GetWithDefault returns value or fallback.
func (m *ManagerImpl) GetWithDefault(key, fallback string) string {
	if v := m.Get(key); v != "" {
		return v
	}
	return fallback
}

// Set sets an override value (highest priority).
func (m *ManagerImpl) Set(key, value string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.overrides[key] = value
}

// Profile returns the active profile name.
func (m *ManagerImpl) Profile() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.profile
}

// SetProfile switches to a different profile.
func (m *ManagerImpl) SetProfile(name string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.profile = name
}

// RegisterSource adds a configuration source.
func (m *ManagerImpl) RegisterSource(s Source) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sources = append(m.sources, s)
	// Sort by priority descending
	for i := len(m.sources) - 1; i > 0; i-- {
		if m.sources[i].Priority() > m.sources[i-1].Priority() {
			m.sources[i], m.sources[i-1] = m.sources[i-1], m.sources[i]
		}
	}
}

// OnChange registers a callback for config changes.
func (m *ManagerImpl) OnChange(fn func(old, new map[string]string)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.watchers = append(m.watchers, fn)
}

// Snapshot returns a copy of the current config.
func (m *ManagerImpl) Snapshot() map[string]string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	snap := make(map[string]string, len(m.cache)+len(m.overrides))
	for k, v := range m.cache {
		snap[k] = v
	}
	for k, v := range m.overrides {
		snap[k] = v
	}
	return snap
}

// Reload triggers a reload of all sources.
func (m *ManagerImpl) Reload(ctx context.Context) error {
	m.mu.Lock()
	old := make(map[string]string)
	for k, v := range m.cache {
		old[k] = v
	}

	newCache := make(map[string]string)
	for _, s := range m.sources {
		vals, err := s.Load()
		if err != nil {
			slog.Warn("Config source load failed", "source", s.(interface{ Name() string }).Name(), "error", err)
			continue
		}
		for k, v := range vals {
			newCache[k] = v
		}
	}

	m.cache = newCache
	m.mu.Unlock()

	// Notify watchers
	changed := make(map[string]string)
	for k, v := range newCache {
		if oldV, ok := old[k]; !ok || oldV != v {
			changed[k] = v
		}
	}
	if len(changed) > 0 {
		for _, fn := range m.watchers {
			fn(old, newCache)
		}
	}

	return nil
}

// ── Env Source ──

// envSource reads configuration from environment variables.
type envSource struct{}

func (e *envSource) Load() (map[string]string, error) {
	vals := make(map[string]string)
	// Map env vars to config keys
	mappings := map[string]string{
		EnvNodeID:        KeyNodeID,
		EnvAuthToken:     KeyAuthToken,
		EnvNexusAddr:     KeyNexusAddr,
		EnvNodeGroup:     KeyNodeGroup,
		EnvOffering:      KeyOffering,
		EnvServices:      KeyServices,
		EnvProxyPort:     KeyProxyPort,
		EnvStoragePort:   KeyStoragePort,
		EnvStorageDir:    KeyStorageDir,
		EnvProbePort:     KeyProbePort,
		EnvTLSInsecure:   KeyTLSInsecure,
		EnvFabricTLSInsecure: KeyTLSInsecure,
		EnvTLSCert:       KeyTLSCert,
		EnvTLSKey:        KeyTLSKey,
		EnvDisableProxy:  KeyDisableProxy,
		EnvDisableStorage: KeyDisableStorage,
		EnvExecWhitelist: KeyExecWhitelist,
		EnvTrustedExec:   KeyTrustedExec,
	}
	for envKey, cfgKey := range mappings {
		if v := os.Getenv(envKey); v != "" {
			vals[cfgKey] = v
		}
	}
	return vals, nil
}

func (e *envSource) Watch(ctx context.Context) <-chan struct{} {
	// Env vars don't support watching; return closed channel.
	ch := make(chan struct{})
	close(ch)
	return ch
}

func (e *envSource) Priority() int { return 100 }

func (e *envSource) Name() string { return "env" }

// ── File Source ──

// FileSource reads configuration from a JSON file.
type FileSource struct {
	path     string
	priority int
	wg       sync.WaitGroup
}

// NewFileSource creates a file-based config source.
func NewFileSource(path string, priority int) *FileSource {
	return &FileSource{path: path, priority: priority}
}

func (f *FileSource) Load() (map[string]string, error) {
	data, err := os.ReadFile(f.path)
	if err != nil {
		if os.IsNotExist(err) {
			return make(map[string]string), nil
		}
		return nil, err
	}
	var vals map[string]string
	if err := json.Unmarshal(data, &vals); err != nil {
		return nil, fmt.Errorf("config file %s: %w", f.path, err)
	}
	return vals, nil
}

func (f *FileSource) Watch(ctx context.Context) <-chan struct{} {
	ch := make(chan struct{})
	f.wg.Add(1)
	go func() {
		defer f.wg.Done()
		defer func() {
			if r := recover(); r != nil {
				slog.Error("[Config] Panic in file watch", "panic", r)
			}
		}()
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		lastMod := time.Time{}
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				info, err := os.Stat(f.path)
				if err != nil {
					continue
				}
				if info.ModTime().After(lastMod) {
					lastMod = info.ModTime()
					select {
					case ch <- struct{}{}:
					default:
					}
				}
			}
		}
	}()
	return ch
}

func (f *FileSource) Priority() int { return f.priority }

func (f *FileSource) Name() string { return "file:" + filepath.Base(f.path) }

// ── Profile Source ──

// ProfileSource applies profile-specific overrides.
type ProfileSource struct {
	profiles map[string]map[string]string
	active   string
	priority int
}

// NewProfileSource creates a profile-based config source.
func NewProfileSource(profiles map[string]map[string]string, active string, priority int) *ProfileSource {
	return &ProfileSource{
		profiles: profiles,
		active:   active,
		priority: priority,
	}
}

func (p *ProfileSource) Load() (map[string]string, error) {
	if cfg, ok := p.profiles[p.active]; ok {
		return cfg, nil
	}
	return make(map[string]string), nil
}

func (p *ProfileSource) Watch(ctx context.Context) <-chan struct{} {
	ch := make(chan struct{})
	close(ch)
	return ch
}

func (p *ProfileSource) Priority() int { return p.priority }

func (p *ProfileSource) Name() string { return "profile:" + p.active }
