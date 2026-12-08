// Package storage provides a real filesystem-backed storage manager.
package storage

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// LocalBackend implements Backend for the local filesystem.
type LocalBackend struct {
	mu       sync.RWMutex
	rootPath string
}

// NewLocalBackend creates a local filesystem storage backend.
// rootPath is the sandbox root — all paths are relative to this.
func NewLocalBackend(rootPath string) *LocalBackend {
	return &LocalBackend{rootPath: rootPath}
}

// Driver returns the driver type.
func (b *LocalBackend) Driver() DriverType { return DriverLocal }

// Get retrieves a stored object.
func (b *LocalBackend) Get(ctx context.Context, key string) ([]byte, error) {
	cleanPath, err := b.safePath(key)
	if err != nil {
		return nil, err
	}
	return os.ReadFile(cleanPath)
}

// GetStream retrieves an object as a reader.
func (b *LocalBackend) GetStream(ctx context.Context, key string) (io.ReadCloser, error) {
	cleanPath, err := b.safePath(key)
	if err != nil {
		return nil, err
	}
	return os.Open(cleanPath)
}

// Put stores an object.
func (b *LocalBackend) Put(ctx context.Context, key string, data []byte) error {
	cleanPath, err := b.safePath(key)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(cleanPath), 0755); err != nil {
		return fmt.Errorf("storage: mkdir: %w", err)
	}
	return os.WriteFile(cleanPath, data, 0644)
}

// PutStream stores an object from a reader.
func (b *LocalBackend) PutStream(ctx context.Context, key string, reader io.Reader) error {
	cleanPath, err := b.safePath(key)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(cleanPath), 0755); err != nil {
		return fmt.Errorf("storage: mkdir: %w", err)
	}

	f, err := os.Create(cleanPath)
	if err != nil {
		return fmt.Errorf("storage: create: %w", err)
	}
	defer f.Close()

	_, err = io.Copy(f, reader)
	return err
}

// Delete removes an object.
func (b *LocalBackend) Delete(ctx context.Context, key string) error {
	cleanPath, err := b.safePath(key)
	if err != nil {
		return err
	}
	return os.Remove(cleanPath)
}

// Exists checks if an object exists.
func (b *LocalBackend) Exists(ctx context.Context, key string) (bool, error) {
	cleanPath, err := b.safePath(key)
	if err != nil {
		return false, err
	}
	_, err = os.Stat(cleanPath)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// List returns objects under a prefix.
func (b *LocalBackend) List(ctx context.Context, prefix string) ([]ObjectInfo, error) {
	cleanPrefix, err := b.safePath(prefix)
	if err != nil {
		return nil, err
	}

	entries, err := os.ReadDir(cleanPrefix)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("storage: list: %w", err)
	}

	var objects []ObjectInfo
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			continue
		}
		relPath := filepath.Join(prefix, entry.Name())
		objects = append(objects, ObjectInfo{
			Key:     relPath,
			Size:    info.Size(),
			ModTime: info.ModTime(),
			IsDir:   entry.IsDir(),
		})
	}

	sort.Slice(objects, func(i, j int) bool {
		return objects[i].Key < objects[j].Key
	})

	return objects, nil
}

// Close shuts down the backend.
func (b *LocalBackend) Close() error { return nil }

func (b *LocalBackend) safePath(key string) (string, error) {
	if key == "" {
		return "", fmt.Errorf("storage: empty key")
	}
	if strings.Contains(key, "\x00") {
		return "", fmt.Errorf("storage: key contains NUL byte")
	}
	clean := filepath.Clean(key)
	// Remove leading slash to make relative
	clean = strings.TrimPrefix(clean, "/")
	fullPath := filepath.Join(b.rootPath, clean)

	// Verify path is under rootPath (sandbox)
	absRoot, _ := filepath.Abs(b.rootPath)
	absPath, _ := filepath.Abs(fullPath)
	if !strings.HasPrefix(absPath, absRoot) {
		return "", fmt.Errorf("storage: path %q escapes sandbox %q", key, b.rootPath)
	}

	return fullPath, nil
}

// ── ManagerImpl ──

// ManagerImpl implements Manager with mount-based routing.
type ManagerImpl struct {
	mu      sync.RWMutex
	mounts  []MountInfo
}

// NewManager creates a storage manager.
func NewManager() *ManagerImpl {
	return &ManagerImpl{}
}

// Mount adds a storage backend at the given mount point.
func (m *ManagerImpl) Mount(mountPoint string, backend Backend) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	// Check for existing mount at same point
	for _, mi := range m.mounts {
		if mi.MountPoint == mountPoint {
			return fmt.Errorf("storage: mount point %q already exists", mountPoint)
		}
	}

	m.mounts = append(m.mounts, MountInfo{
		MountPoint: mountPoint,
		Driver:     backend.Driver(),
		Backend:    backend,
	})

	return nil
}

// Unmount removes a storage backend.
func (m *ManagerImpl) Unmount(mountPoint string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, mi := range m.mounts {
		if mi.MountPoint == mountPoint {
			m.mounts = append(m.mounts[:i], m.mounts[i+1:]...)
			return nil
		}
	}
	return fmt.Errorf("storage: mount point %q not found", mountPoint)
}

// Backend returns the backend for a given path.
func (m *ManagerImpl) Backend(path string) (Backend, string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	// Find the deepest matching mount
	var best MountInfo
	bestDepth := -1
	for _, mi := range m.mounts {
		if strings.HasPrefix(path, mi.MountPoint) && len(mi.MountPoint) > bestDepth {
			best = mi
			bestDepth = len(mi.MountPoint)
		}
	}

	if best.Backend == nil {
		return nil, "", fmt.Errorf("storage: no backend for path %q", path)
	}

	// Strip mount point prefix to get relative key
	relKey := strings.TrimPrefix(path, best.MountPoint)
	relKey = strings.TrimPrefix(relKey, "/")

	return best.Backend, relKey, nil
}

// Get retrieves data from the appropriate backend.
func (m *ManagerImpl) Get(ctx context.Context, path string) ([]byte, error) {
	backend, key, err := m.Backend(path)
	if err != nil {
		return nil, err
	}
	return backend.Get(ctx, key)
}

// Put stores data to the appropriate backend.
func (m *ManagerImpl) Put(ctx context.Context, path string, data []byte) error {
	backend, key, err := m.Backend(path)
	if err != nil {
		return err
	}
	return backend.Put(ctx, key, data)
}

// List returns all mounted backends.
func (m *ManagerImpl) List() []MountInfo {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]MountInfo, len(m.mounts))
	copy(out, m.mounts)
	return out
}
