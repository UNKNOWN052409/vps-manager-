// Package state provides a real state manager with JSON file persistence.
package state

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// StoreImpl implements Store with JSON file backend.
type StoreImpl struct {
	mu       sync.RWMutex
	dir      string
	data     map[string]*Entry
	modified bool
}

// NewStore creates a file-backed state store.
func NewStore(dir string) *StoreImpl {
	return &StoreImpl{
		dir:  dir,
		data: make(map[string]*Entry),
	}
}

// Get retrieves a state entry.
func (s *StoreImpl) Get(ctx context.Context, key string) (*Entry, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	entry, ok := s.data[key]
	if !ok {
		return nil, fmt.Errorf("state: key %q not found", key)
	}

	// Check expiry
	if !entry.ExpiresAt.IsZero() && time.Now().After(entry.ExpiresAt) {
		return nil, fmt.Errorf("state: key %q expired", key)
	}

	return entry, nil
}

// Set stores a state entry.
func (s *StoreImpl) Set(ctx context.Context, key string, value []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	existing, ok := s.data[key]
	version := int64(1)
	if ok {
		version = existing.Version + 1
	}

	s.data[key] = &Entry{
		Key:       key,
		Value:     value,
		Version:   version,
		UpdatedAt: time.Now(),
	}
	s.modified = true

	return s.persist()
}

// SetWithExpiry stores with a TTL.
func (s *StoreImpl) SetWithExpiry(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	existing, ok := s.data[key]
	version := int64(1)
	if ok {
		version = existing.Version + 1
	}

	s.data[key] = &Entry{
		Key:       key,
		Value:     value,
		Version:   version,
		UpdatedAt: time.Now(),
		ExpiresAt: time.Now().Add(ttl),
	}
	s.modified = true

	return s.persist()
}

// Delete removes a state entry.
func (s *StoreImpl) Delete(ctx context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.data, key)
	s.modified = true
	return s.persist()
}

// List returns all keys with the given prefix.
func (s *StoreImpl) List(ctx context.Context, prefix string) ([]string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var keys []string
	for k := range s.data {
		if strings.HasPrefix(k, prefix) {
			keys = append(keys, k)
		}
	}

	sort.Strings(keys)
	return keys, nil
}

// PurgeExpired removes expired entries.
func (s *StoreImpl) PurgeExpired(ctx context.Context) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now()
	count := 0
	for k, v := range s.data {
		if !v.ExpiresAt.IsZero() && now.After(v.ExpiresAt) {
			delete(s.data, k)
			count++
		}
	}

	if count > 0 {
		s.modified = true
		if err := s.persist(); err != nil {
			return count, err
		}
	}

	return count, nil
}

// Load reads the state file from disk.
func (s *StoreImpl) Load() error {
	path := filepath.Join(s.dir, "agent_state.json")

	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("state: read: %w", err)
	}

	var entries map[string]*Entry
	if err := json.Unmarshal(data, &entries); err != nil {
		return fmt.Errorf("state: parse: %w", err)
	}

	s.mu.Lock()
	s.data = entries
	s.mu.Unlock()

	return nil
}

// Close saves state and shuts down.
func (s *StoreImpl) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.persist()
}

func (s *StoreImpl) persist() error {
	if !s.modified {
		return nil
	}

	path := filepath.Join(s.dir, "agent_state.json")
	tmpPath := path + ".tmp." + fmt.Sprintf("%d", os.Getpid())

	if err := os.MkdirAll(s.dir, 0700); err != nil {
		return fmt.Errorf("state: mkdir: %w", err)
	}

	data, err := json.MarshalIndent(s.data, "", "  ")
	if err != nil {
		return fmt.Errorf("state: marshal: %w", err)
	}

	if err := os.WriteFile(tmpPath, data, 0600); err != nil {
		return fmt.Errorf("state: write tmp: %w", err)
	}

	if err := os.Rename(tmpPath, path); err != nil {
		os.Remove(tmpPath)
		return fmt.Errorf("state: rename: %w", err)
	}

	return nil
}
