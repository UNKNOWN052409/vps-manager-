// Package mount provides a custom, zero-dependency file serving and mounting
// system for the VPS mesh. Instead of relying on rclone or FUSE libraries,
// it implements a lightweight HTTP/WebDAV server that any OS can mount.
//
// Architecture:
//
//	Backend (storage driver)  →  FileServer (HTTP/WebDAV)  →  OS mount (davfs2/SMB)
//	                              ↕
//	                          MountManager (lifecycle)
//
// Backends:
//   - LocalDir:  serve a local directory (VPS SSD aggregation)
//   - DriveBridge: proxy to Google Drive / S3 / etc.
//   - DBProxy:    expose database tables as virtual files
//   - MemFS:     in-memory filesystem (for testing)
package mount

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// FileInfo represents a file or directory entry in the mount.
type FileInfo struct {
	Name    string      `json:"name"`
	IsDir   bool        `json:"is_dir"`
	Size    int64       `json:"size"`
	ModTime time.Time   `json:"mod_time"`
	Mode    os.FileMode `json:"mode"`
}

// Backend is the storage interface every mount driver must implement.
// All paths are POSIX-style (/foo/bar) regardless of OS.
type Backend interface {
	// OpenRead returns a reader for a file. Returns os.ErrNotExist if not found.
	OpenRead(path string) (io.ReadCloser, error)

	// OpenWrite returns a writer for a file (creates or truncates).
	OpenWrite(path string) (io.WriteCloser, error)

	// List returns directory entries at the given path.
	List(path string) ([]FileInfo, error)

	// Stat returns metadata for a single path.
	Stat(path string) (FileInfo, error)

	// Mkdir creates a directory (including parents if needed).
	Mkdir(path string) error

	// Remove deletes a file or empty directory.
	Remove(path string) error

	// Rename moves a file from src to dst.
	Rename(src, dst string) error

	// Close cleans up backend resources.
	Close() error
}

// ── LocalDir Backend ──
// Serves a real local directory. Used for VPS SSD aggregation.

type LocalDirBackend struct {
	Root string
}

func NewLocalDirBackend(root string) *LocalDirBackend {
	abs, _ := filepath.Abs(root)
	return &LocalDirBackend{Root: abs}
}

func (b *LocalDirBackend) realPath(path string) string {
	clean := filepath.Clean(strings.TrimPrefix(path, "/"))
	return filepath.Join(b.Root, clean)
}

func (b *LocalDirBackend) OpenRead(path string) (io.ReadCloser, error) {
	return os.Open(b.realPath(path))
}

func (b *LocalDirBackend) OpenWrite(path string) (io.WriteCloser, error) {
	full := b.realPath(path)
	if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
		return nil, err
	}
	return os.Create(full)
}

func (b *LocalDirBackend) List(path string) ([]FileInfo, error) {
	full := b.realPath(path)
	entries, err := os.ReadDir(full)
	if err != nil {
		return nil, err
	}
	var out []FileInfo
	for _, e := range entries {
		info, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, FileInfo{
			Name:    e.Name(),
			IsDir:   e.IsDir(),
			Size:    info.Size(),
			ModTime: info.ModTime(),
			Mode:    info.Mode(),
		})
	}
	return out, nil
}

func (b *LocalDirBackend) Stat(path string) (FileInfo, error) {
	full := b.realPath(path)
	info, err := os.Stat(full)
	if err != nil {
		return FileInfo{}, err
	}
	return FileInfo{
		Name:    info.Name(),
		IsDir:   info.IsDir(),
		Size:    info.Size(),
		ModTime: info.ModTime(),
		Mode:    info.Mode(),
	}, nil
}

func (b *LocalDirBackend) Mkdir(path string) error {
	return os.MkdirAll(b.realPath(path), 0755)
}

func (b *LocalDirBackend) Remove(path string) error {
	return os.RemoveAll(b.realPath(path))
}

func (b *LocalDirBackend) Rename(src, dst string) error {
	return os.Rename(b.realPath(src), b.realPath(dst))
}

func (b *LocalDirBackend) Close() error { return nil }

// ── MemFS Backend ──
// In-memory filesystem, useful for testing or caching.

type memFile struct {
	name     string
	isDir    bool
	content  []byte
	modTime  time.Time
	children map[string]*memFile
}

type MemFSBackend struct {
	root *memFile
}

func NewMemFSBackend() *MemFSBackend {
	return &MemFSBackend{
		root: &memFile{name: "/", isDir: true, children: make(map[string]*memFile)},
	}
}

func (b *MemFSBackend) resolve(path string) (*memFile, error) {
	if path == "/" || path == "" {
		return b.root, nil
	}
	clean := strings.TrimPrefix(path, "/")
	parts := strings.Split(clean, "/")
	current := b.root
	for _, part := range parts {
		if part == "" {
			continue
		}
		if child, ok := current.children[part]; ok {
			current = child
		} else {
			return nil, os.ErrNotExist
		}
	}
	return current, nil
}

func (b *MemFSBackend) OpenRead(path string) (io.ReadCloser, error) {
	f, err := b.resolve(path)
	if err != nil {
		return nil, err
	}
	if f.isDir {
		return nil, os.ErrInvalid
	}
	return io.NopCloser(strings.NewReader(string(f.content))), nil
}

func (b *MemFSBackend) OpenWrite(path string) (io.WriteCloser, error) {
	clean := strings.TrimPrefix(path, "/")
	dir := filepath.Dir(clean)
	name := filepath.Base(clean)

	parent, err := b.resolve(dir)
	if err != nil {
		// Auto-create parent dirs
		if err := b.Mkdir(dir); err != nil {
			return nil, err
		}
		parent, _ = b.resolve(dir)
	}

	f := &memFile{
		name:     name,
		modTime:  time.Now(),
		children: make(map[string]*memFile),
	}
	parent.children[name] = f

	// Return a writer that captures content
	pr, pw := io.Pipe()
	go func() {
		data, _ := io.ReadAll(pr)
		f.content = data
		f.modTime = time.Now()
	}()
	return &memWriteCloser{f: f, pw: pw}, nil
}

type memWriteCloser struct {
	f  *memFile
	pw *io.PipeWriter
}

func (w *memWriteCloser) Write(p []byte) (int, error) { return w.pw.Write(p) }
func (w *memWriteCloser) Close() error {
	w.f.content = []byte("")
	w.pw.Close()
	return nil
}

func (b *MemFSBackend) List(path string) ([]FileInfo, error) {
	f, err := b.resolve(path)
	if err != nil {
		return nil, err
	}
	if !f.isDir {
		return nil, os.ErrInvalid
	}
	var out []FileInfo
	for _, child := range f.children {
		out = append(out, FileInfo{
			Name:    child.name,
			IsDir:   child.isDir,
			Size:    int64(len(child.content)),
			ModTime: child.modTime,
		})
	}
	return out, nil
}

func (b *MemFSBackend) Stat(path string) (FileInfo, error) {
	f, err := b.resolve(path)
	if err != nil {
		return FileInfo{}, err
	}
	return FileInfo{
		Name:    f.name,
		IsDir:   f.isDir,
		Size:    int64(len(f.content)),
		ModTime: f.modTime,
	}, nil
}

func (b *MemFSBackend) Mkdir(path string) error {
	clean := strings.TrimPrefix(path, "/")
	parts := strings.Split(clean, "/")
	current := b.root
	for _, part := range parts {
		if part == "" {
			continue
		}
		if child, ok := current.children[part]; ok {
			if !child.isDir {
				return os.ErrExist
			}
			current = child
		} else {
			newDir := &memFile{name: part, isDir: true, children: make(map[string]*memFile)}
			current.children[part] = newDir
			current = newDir
		}
	}
	return nil
}

func (b *MemFSBackend) Remove(path string) error {
	clean := strings.TrimPrefix(path, "/")
	dir := filepath.Dir(clean)
	name := filepath.Base(clean)
	parent, err := b.resolve(dir)
	if err != nil {
		return err
	}
	delete(parent.children, name)
	return nil
}

func (b *MemFSBackend) Rename(src, dst string) error {
	// Read content
	r, err := b.OpenRead(src)
	if err != nil {
		return err
	}
	data, err := io.ReadAll(r)
	if closeErr := r.Close(); closeErr != nil && err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}

	// Write to dst
	w, err := b.OpenWrite(dst)
	if err != nil {
		return err
	}
	if _, err := w.Write(data); err != nil {
		_ = w.Close()
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}

	// Remove src
	return b.Remove(src)
}

func (b *MemFSBackend) Close() error { return nil }

// ── CachedBackend ──
// Wraps a Backend with TTL-based caching for Stat and List results.
// Eliminates redundant backend calls during operations like "ls -la" or "find"
// where the same paths are stat'd repeatedly within a short window.
//
// Cache TTL defaults to 5 seconds for directory entries and 2 seconds for attributes.
// Writes (OpenWrite, Mkdir, Remove, Rename) invalidate affected cache entries.

type cacheEntry struct {
	info    FileInfo
	entries []FileInfo
	expires time.Time
}

type CachedBackend struct {
	Backend   Backend
	dirTTL    time.Duration // TTL for directory listings (default 5s)
	statTTL   time.Duration // TTL for stat results (default 2s)
	mu        sync.RWMutex
	statCache map[string]cacheEntry // path → stat cache entry
	listCache map[string]cacheEntry // path → directory listing cache entry
}

// NewCachedBackend wraps a Backend with attribute/directory caching.
func NewCachedBackend(inner Backend) *CachedBackend {
	return &CachedBackend{
		Backend:   inner,
		dirTTL:    5 * time.Second,
		statTTL:   2 * time.Second,
		statCache: make(map[string]cacheEntry),
		listCache: make(map[string]cacheEntry),
	}
}

func (c *CachedBackend) OpenRead(path string) (io.ReadCloser, error) {
	return c.Backend.OpenRead(path)
}

func (c *CachedBackend) OpenWrite(path string) (io.WriteCloser, error) {
	c.invalidate(path)
	return c.Backend.OpenWrite(path)
}

func (c *CachedBackend) List(path string) ([]FileInfo, error) {
	c.mu.RLock()
	e, ok := c.listCache[path]
	c.mu.RUnlock()
	if ok && time.Now().Before(e.expires) {
		return e.entries, nil
	}

	entries, err := c.Backend.List(path)
	if err != nil {
		return nil, err
	}

	c.mu.Lock()
	c.listCache[path] = cacheEntry{
		entries: entries,
		expires: time.Now().Add(c.dirTTL),
	}
	c.mu.Unlock()
	return entries, nil
}

func (c *CachedBackend) Stat(path string) (FileInfo, error) {
	c.mu.RLock()
	e, ok := c.statCache[path]
	c.mu.RUnlock()
	if ok && time.Now().Before(e.expires) {
		return e.info, nil
	}

	info, err := c.Backend.Stat(path)
	if err != nil {
		return FileInfo{}, err
	}

	c.mu.Lock()
	c.statCache[path] = cacheEntry{
		info:    info,
		expires: time.Now().Add(c.statTTL),
	}
	c.mu.Unlock()
	return info, nil
}

func (c *CachedBackend) Mkdir(path string) error {
	c.invalidate(path)
	return c.Backend.Mkdir(path)
}

func (c *CachedBackend) Remove(path string) error {
	c.invalidate(path)
	return c.Backend.Remove(path)
}

func (c *CachedBackend) Rename(src, dst string) error {
	c.invalidate(src)
	c.invalidate(dst)
	return c.Backend.Rename(src, dst)
}

func (c *CachedBackend) Close() error {
	c.mu.Lock()
	c.statCache = nil
	c.listCache = nil
	c.mu.Unlock()
	return c.Backend.Close()
}

// invalidate removes cache entries for a path and its parent directory.
func (c *CachedBackend) invalidate(path string) {
	c.mu.Lock()
	delete(c.statCache, path)
	delete(c.listCache, path)
	// Also invalidate parent directory listing
	parent := path
	if idx := strings.LastIndex(path, "/"); idx > 0 {
		parent = path[:idx]
	} else if idx == 0 && len(path) > 1 {
		parent = "/"
	}
	delete(c.listCache, parent)
	c.mu.Unlock()
}
