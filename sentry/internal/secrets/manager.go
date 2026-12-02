// Package secrets provides a real secret manager implementation.
package secrets

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log/slog"
	"os"
	"runtime"
	"sort"
	"sync"
	"time"
)

// Default cache TTL for secret eviction.
const DefaultCacheTTL = 5 * time.Minute

// ManagerImpl implements Manager with env + file backends.
type ManagerImpl struct {
	mu       sync.RWMutex
	backends []priorityBackend
	cache    map[string]cacheEntry
	cacheTTL time.Duration
	closeCh  chan struct{}
	wg       sync.WaitGroup
	stopOnce sync.Once
}

type cacheEntry struct {
	secret    *Secret
	createdAt time.Time
}

type priorityBackend struct {
	priority int
	backend  Backend
}

// NewManager creates a secret manager with TTL-based cache eviction.
func NewManager() *ManagerImpl {
	return NewManagerWithTTL(DefaultCacheTTL)
}

// NewManagerWithTTL creates a secret manager with a custom cache TTL.
func NewManagerWithTTL(cacheTTL time.Duration) *ManagerImpl {
	if cacheTTL <= 0 {
		cacheTTL = DefaultCacheTTL
	}
	m := &ManagerImpl{
		cache:    make(map[string]cacheEntry),
		cacheTTL: cacheTTL,
		closeCh:  make(chan struct{}),
	}
	m.wg.Add(1)
	go m.evictionLoop()
	return m
}

// Get retrieves a secret value from the highest-priority backend.
func (m *ManagerImpl) Get(ctx context.Context, key string) ([]byte, error) {
	// Check cache first (expired entries are treated as cache miss)
	m.mu.RLock()
	if e, ok := m.cache[key]; ok && time.Since(e.createdAt) < m.cacheTTL {
		m.mu.RUnlock()
		return e.secret.Value, nil
	}
	m.mu.RUnlock()

	m.mu.RLock()
	backends := make([]priorityBackend, len(m.backends))
	copy(backends, m.backends)
	m.mu.RUnlock()

	// Sort by priority descending
	sort.Slice(backends, func(i, j int) bool {
		return backends[i].priority > backends[j].priority
	})

	var lastErr error
	for _, pb := range backends {
		secret, err := pb.backend.Get(ctx, key)
		if err == nil && secret != nil {
			m.mu.Lock()
			m.cache[key] = cacheEntry{secret: secret, createdAt: time.Now()}
			m.mu.Unlock()
			return secret.Value, nil
		}
		lastErr = err
	}

	if lastErr != nil {
		return nil, lastErr
	}
	return nil, fmt.Errorf("secrets: key %q not found", key)
}

// GetString retrieves a secret as a string.
func (m *ManagerImpl) GetString(ctx context.Context, key string) (string, error) {
	data, err := m.Get(ctx, key)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// Set stores a secret in all backends.
func (m *ManagerImpl) Set(ctx context.Context, key string, value []byte) error {
	m.mu.RLock()
	backends := make([]priorityBackend, len(m.backends))
	copy(backends, m.backends)
	m.mu.RUnlock()

	secret := &Secret{
		ID:        key,
		Value:     value,
		CreatedAt: time.Now(),
		Version:   1,
	}

	for _, pb := range backends {
		if err := pb.backend.Set(ctx, key, value); err != nil {
			return fmt.Errorf("secrets: set %q on %T: %w", key, pb.backend, err)
		}
	}

	m.mu.Lock()
	m.cache[key] = cacheEntry{secret: secret, createdAt: time.Now()}
	m.mu.Unlock()

	return nil
}

// Delete removes a secret from all backends.
func (m *ManagerImpl) Delete(ctx context.Context, key string) error {
	m.mu.RLock()
	backends := make([]priorityBackend, len(m.backends))
	copy(backends, m.backends)
	m.mu.RUnlock()

	for _, pb := range backends {
		_ = pb.backend.Delete(ctx, key)
	}

	m.mu.Lock()
	delete(m.cache, key)
	m.mu.Unlock()

	return nil
}

// RegisterBackend adds a secret backend with priority.
func (m *ManagerImpl) RegisterBackend(priority int, backend Backend) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.backends = append(m.backends, priorityBackend{
		priority: priority,
		backend:  backend,
	})
}

// Rotate replaces a secret with a new random value.
func (m *ManagerImpl) Rotate(ctx context.Context, key string) ([]byte, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return nil, fmt.Errorf("secrets: rotate: %w", err)
	}
	newVal := []byte(hex.EncodeToString(buf))

	if err := m.Set(ctx, key, newVal); err != nil {
		return nil, err
	}
	return newVal, nil
}

// Stop shuts down the background eviction loop.
func (m *ManagerImpl) Stop() {
	m.stopOnce.Do(func() {
		close(m.closeCh)
	})
	m.wg.Wait()
}

// evictionLoop periodically purges expired cache entries with memory zeroing.
func (m *ManagerImpl) evictionLoop() {
	defer m.wg.Done()
	defer func() {
		if r := recover(); r != nil {
			slog.Error("[Secrets] Panic in eviction loop", "panic", r)
		}
	}()
	ticker := time.NewTicker(m.cacheTTL / 5)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			m.purgeExpired()
		case <-m.closeCh:
			return
		}
	}
}

func (m *ManagerImpl) purgeExpired() {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	for key, e := range m.cache {
		if now.Sub(e.createdAt) >= m.cacheTTL {
			// Zero out secret value in memory before eviction
			if e.secret != nil {
				zeroBytes(e.secret.Value)
			}
			delete(m.cache, key)
		}
	}
}

// zeroBytes securely zeroes a byte slice using runtime.KeepAlive
// to prevent the compiler from optimizing away the zeroing.
func zeroBytes(b []byte) {
	for i := range b {
		b[i] = 0
	}
	runtime.KeepAlive(b)
}

// ── Env Backend ──

// EnvBackend reads secrets from environment variables.
type EnvBackend struct{}

func (e *EnvBackend) Get(ctx context.Context, key string) (*Secret, error) {
	// Map well-known secret keys to env vars
	envVar := keyToEnv(key)
	if envVar == "" {
		return nil, fmt.Errorf("secrets: no env mapping for %q", key)
	}
	val := os.Getenv(envVar)
	if val == "" {
		return nil, fmt.Errorf("secrets: env %q not set", envVar)
	}
	return &Secret{
		ID:        key,
		Value:     []byte(val),
		CreatedAt: time.Now(),
		Version:   1,
	}, nil
}

func (e *EnvBackend) Set(ctx context.Context, key string, value []byte) error {
	return fmt.Errorf("secrets: env backend is read-only")
}

func (e *EnvBackend) Delete(ctx context.Context, key string) error {
	return fmt.Errorf("secrets: env backend is read-only")
}

func (e *EnvBackend) List(ctx context.Context) ([]string, error) {
	return nil, nil
}

func keyToEnv(key string) string {
	m := map[string]string{
		KeyAuthToken:      "NEXUS_AUTH_TOKEN",
		KeyLightningToken: "LIGHTNING_TOKEN",
		KeyColabAPIKey:    "COLAB_API_KEY",
	}
	if v, ok := m[key]; ok {
		return v
	}
	return "FABRIC_SECRET_" + key
}
