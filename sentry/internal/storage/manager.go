// Package storage provides a real filesystem-backed storage manager.
package storage

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"os"
	pathpkg "path"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
)

// LocalBackend implements Backend for the local filesystem.
type LocalBackend struct {
	mu                sync.RWMutex
	rootPath          string
	skipDirectorySync bool
	syncDirectory     func(*os.Root) error
}

// NewLocalBackend creates a local filesystem storage backend.
// rootPath is the sandbox root — all paths are relative to this.
func NewLocalBackend(rootPath string) *LocalBackend {
	return NewLocalBackendWithOptions(rootPath, LocalBackendOptions{})
}

// Driver returns the driver type.
func (b *LocalBackend) Driver() DriverType { return DriverLocal }

// Get retrieves a stored object, observing cancellation during reads.
func (b *LocalBackend) Get(ctx context.Context, key string) ([]byte, error) {
	r, err := b.GetStream(ctx, key)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return data, nil
}

// GetStream returns a reader that checks cancellation on each Read.
// Cancellation cannot preempt an already blocked operating-system read.
func (b *LocalBackend) GetStream(ctx context.Context, key string) (io.ReadCloser, error) {
	rel, err := b.relativeKey(key)
	if err != nil {
		return nil, err
	}
	root, err := b.openRoot(ctx, false)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	f, err := root.Open(rel)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		f.Close()
		return nil, err
	}
	return &storageReadCloser{contextReader: contextReader{ctx: ctx, reader: f}, closer: f}, nil
}

// Put commits a complete object by the same atomic path as PutStream.
func (b *LocalBackend) Put(ctx context.Context, key string, data []byte) error {
	return b.PutStream(ctx, key, bytes.NewReader(data))
}

// PutStream publishes only after copying, syncing and closing a private temporary
// file, then syncs its directory and ancestors within the storage root. A directory
// sync failure after publication returns ErrDurability; the new object is visible
// and must not be treated as rolled back. A newly created configured root also has
// its path ancestors synced before object creation continues.
// An arbitrary caller Reader can block inside Read; cancellation is checked at
// read boundaries and immediately before commit, without spawning leaked workers.
func (b *LocalBackend) PutStream(ctx context.Context, key string, reader io.Reader) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if reader == nil {
		return fmt.Errorf("storage: nil reader")
	}
	rel, err := b.relativeKey(key)
	if err != nil {
		return err
	}
	root, err := b.openRoot(ctx, true)
	if err != nil {
		return err
	}
	defer root.Close()
	// Stat follows links under the root capability, rejecting external targets.
	mode := os.FileMode(0600)
	if info, err := root.Stat(rel); err == nil {
		mode = info.Mode().Perm()
	} else if !os.IsNotExist(err) {
		return err
	}
	dir := filepath.Dir(rel)
	if err := root.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("storage: mkdir: %w", err)
	}
	parent, err := root.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer parent.Close()
	temp := storageTempPrefix + rand.Text()
	f, err := parent.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	// Removing by the opened parent also remains safe if that directory is renamed.
	defer parent.Remove(temp)
	_, copyErr := io.Copy(f, &contextReader{ctx: ctx, reader: reader})
	if copyErr == nil {
		copyErr = ctx.Err()
	}
	// Keep staging data private until the entire source has been read. Existing
	// object permissions are restored on the completed file before publication.
	if copyErr == nil && mode != 0600 {
		copyErr = f.Chmod(mode)
	}
	if copyErr == nil {
		copyErr = f.Sync()
	}
	closeErr := f.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := parent.Rename(temp, filepath.Base(rel)); err != nil {
		return fmt.Errorf("storage: commit: %w", err)
	}
	if err := b.syncParents(root, parent, dir); err != nil {
		return fmt.Errorf("%w: object published: %w", ErrDurability, err)
	}
	return nil
}

func (b *LocalBackend) Delete(ctx context.Context, key string) error {
	rel, err := b.relativeKey(key)
	if err != nil {
		return err
	}
	root, err := b.openRoot(ctx, false)
	if err != nil {
		return err
	}
	defer root.Close()
	// Refuse an escaping final symlink too; Remove alone would unlink it safely.
	if _, err := root.Stat(rel); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return root.Remove(rel)
}

func (b *LocalBackend) Exists(ctx context.Context, key string) (bool, error) {
	rel, err := b.relativeKey(key)
	if err != nil {
		return false, err
	}
	root, err := b.openRoot(ctx, false)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	defer root.Close()
	_, err = root.Stat(rel)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	return true, nil
}

func (b *LocalBackend) List(ctx context.Context, prefix string) ([]ObjectInfo, error) {
	rel, err := b.relativeKey(prefix)
	if err != nil {
		return nil, err
	}
	root, err := b.openRoot(ctx, false)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer root.Close()
	dir, err := root.OpenRoot(rel)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer dir.Close()
	f, err := dir.Open(".")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	entries, err := f.ReadDir(-1)
	if err != nil {
		return nil, err
	}
	objects := make([]ObjectInfo, 0, len(entries))
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if strings.HasPrefix(strings.ToLower(entry.Name()), storageTempPrefix) {
			continue
		}
		info, err := dir.Lstat(entry.Name())
		if err != nil {
			return nil, fmt.Errorf("storage: list %s: %w", entry.Name(), err)
		}
		objects = append(objects, ObjectInfo{Key: filepath.Join(prefix, entry.Name()), Size: info.Size(), ModTime: info.ModTime(), IsDir: info.IsDir()})
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	sort.Slice(objects, func(i, j int) bool { return objects[i].Key < objects[j].Key })
	return objects, nil
}

func (b *LocalBackend) Close() error { return nil }

func (b *LocalBackend) relativeKey(key string) (string, error) {
	if key == "" || strings.ContainsRune(key, 0) {
		return "", fmt.Errorf("storage: invalid key")
	}
	// Preserve slash-prefixed object keys while rejecting drive/UNC and parent escapes.
	clean := filepath.Clean(strings.TrimPrefix(key, "/"))
	if !filepath.IsLocal(clean) {
		return "", fmt.Errorf("storage: key %q escapes sandbox", key)
	}
	for _, part := range strings.Split(filepath.ToSlash(clean), "/") {
		if strings.HasPrefix(strings.ToLower(part), storageTempPrefix) {
			return "", fmt.Errorf("storage: reserved staging key")
		}
	}
	return clean, nil
}

func (b *LocalBackend) openRoot(ctx context.Context, create bool) (*os.Root, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	name := b.rootPath
	if name == "" {
		name = "."
	}
	createdRoot := false
	if create {
		if _, err := os.Stat(name); err != nil {
			if !os.IsNotExist(err) {
				return nil, err
			}
			createdRoot = true
		}
		if err := os.MkdirAll(name, 0700); err != nil {
			return nil, err
		}
	}
	root, err := os.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	if createdRoot && !b.skipDirectorySync {
		if err := syncStoragePathAncestors(name); err != nil {
			root.Close()
			return nil, fmt.Errorf("storage: sync newly created root path: %w", err)
		}
	}
	if err := ctx.Err(); err != nil {
		root.Close()
		return nil, err
	}
	return root, nil
}

type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r *contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := r.reader.Read(p)
	if canceled := r.ctx.Err(); canceled != nil {
		return n, canceled
	}
	return n, err
}

type storageReadCloser struct {
	contextReader
	closer io.Closer
}

func (r *storageReadCloser) Close() error { return r.closer.Close() }

// ── ManagerImpl ──

// ManagerImpl implements Manager with mount-based routing.
type ManagerImpl struct {
	mu     sync.RWMutex
	mounts []MountInfo
}

// NewManager creates a storage manager.
func NewManager() *ManagerImpl {
	return &ManagerImpl{}
}

// Mount adds a storage backend at the given mount point.
func (m *ManagerImpl) Mount(mountPoint string, backend Backend) error {
	var err error
	mountPoint, err = storageRoute(mountPoint)
	if err != nil {
		return err
	}
	if backend == nil || (reflect.ValueOf(backend).Kind() == reflect.Pointer && reflect.ValueOf(backend).IsNil()) {
		return fmt.Errorf("storage: nil backend")
	}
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
	var err error
	mountPoint, err = storageRoute(mountPoint)
	if err != nil {
		return err
	}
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
	var err error
	path, err = storageRoute(path)
	if err != nil {
		return nil, "", err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()

	// Find the deepest matching mount
	var best MountInfo
	bestDepth := -1
	for _, mi := range m.mounts {
		if (path == mi.MountPoint || strings.HasPrefix(path, strings.TrimSuffix(mi.MountPoint, "/")+"/")) && len(mi.MountPoint) > bestDepth {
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

// storageRoute keeps absolute and relative namespaces distinct and disallows traversal.
func storageRoute(value string) (string, error) {
	if value == "" || strings.ContainsRune(value, 0) || strings.Contains(value, "\\") {
		return "", fmt.Errorf("storage: invalid route %q", value)
	}
	for _, part := range strings.Split(value, "/") {
		if part == ".." {
			return "", fmt.Errorf("storage: parent traversal in route %q", value)
		}
	}
	return pathpkg.Clean(value), nil
}
