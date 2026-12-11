//go:build !linux

package mount

import (
	"fmt"
	"io"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// ── Unified Filesystem (MultiBackend) ──
// Merges multiple VPS nodes' storage into one namespace.
// This is how 10 separate VPS accounts become "one computer" — their SSDs
// are aggregated into a single filesystem tree.

// MultiBackend combines multiple Backends into a single namespace.
// Later backends override earlier ones for files in the same path.
// All backends contribute to directory listings.
// This is the core of the "distributed single computer" storage layer.
type MultiBackend struct {
	backends []Backend
	labels   []string // node IDs for each backend
	mu       sync.RWMutex
}

// NewMultiBackend creates a unified namespace from multiple backends.
func NewMultiBackend(backends []Backend, labels []string) *MultiBackend {
	return &MultiBackend{
		backends: backends,
		labels:   labels,
	}
}

// AddBackend adds another node's storage to the unified namespace.
func (m *MultiBackend) AddBackend(b Backend, label string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.backends = append(m.backends, b)
	m.labels = append(m.labels, label)
	slog.Info("Added backend to unified namespace", "backend", label, "total", len(m.backends))
}

// RemoveBackend removes a backend by label.
func (m *MultiBackend) RemoveBackend(label string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, l := range m.labels {
		if l == label {
			m.backends[i].Close()
			m.backends = append(m.backends[:i], m.backends[i+1:]...)
			m.labels = append(m.labels[:i], m.labels[i+1:]...)
			return
		}
	}
}

func (m *MultiBackend) OpenRead(path string) (io.ReadCloser, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var lastErr error
	for _, b := range m.backends {
		r, err := b.OpenRead(path)
		if err == nil {
			return r, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

func (m *MultiBackend) OpenWrite(path string) (io.WriteCloser, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if len(m.backends) == 0 {
		return nil, fmt.Errorf("no backends available")
	}
	return m.backends[0].OpenWrite(path)
}

// List queries all backends in PARALLEL and merges results.
// Each backend runs in its own goroutine — total latency = slowest backend, not sum of all.
// With 10 nodes: 10 sequential HTTP calls → 1 parallel batch (all complete in ~same time).
func (m *MultiBackend) List(path string) ([]FileInfo, error) {
	m.mu.RLock()
	n := len(m.backends)
	m.mu.RUnlock()
	if n == 0 {
		return nil, fmt.Errorf("no backends available")
	}

	type result struct {
		entries []FileInfo
		err     error
	}
	ch := make(chan result, n)

	// Fire all backend List calls in parallel
	for i := 0; i < n; i++ {
		go func(idx int) {
			m.mu.RLock()
			b := m.backends[idx]
			m.mu.RUnlock()
			entries, err := b.List(path)
			ch <- result{entries, err}
		}(i)
	}

	// Collect results (first backends finish first)
	seen := make(map[string]FileInfo)
	for i := 0; i < n; i++ {
		r := <-ch
		if r.err != nil {
			continue
		}
		for _, e := range r.entries {
			seen[e.Name] = e
		}
	}

	out := make([]FileInfo, 0, len(seen))
	for _, info := range seen {
		out = append(out, info)
	}
	return out, nil
}

// Stat tries backends in parallel. First successful response wins.
// If no backend has the file, returns os.ErrNotExist after checking all.
func (m *MultiBackend) Stat(path string) (FileInfo, error) {
	m.mu.RLock()
	n := len(m.backends)
	m.mu.RUnlock()
	if n == 0 {
		return FileInfo{}, fmt.Errorf("no backends available")
	}

	type statResult struct {
		info FileInfo
		err  error
	}
	ch := make(chan statResult, n)

	// Fire all Stat calls in parallel
	for i := 0; i < n; i++ {
		go func(idx int) {
			m.mu.RLock()
			b := m.backends[idx]
			m.mu.RUnlock()
			info, err := b.Stat(path)
			ch <- statResult{info, err}
		}(i)
	}

	// Wait for first success, or collect all failures
	var lastErr error = os.ErrNotExist
	for i := 0; i < n; i++ {
		r := <-ch
		if r.err == nil {
			return r.info, nil // first success wins
		}
		lastErr = r.err
	}
	return FileInfo{}, lastErr
}

func (m *MultiBackend) Mkdir(path string) error {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if len(m.backends) == 0 {
		return fmt.Errorf("no backends available")
	}
	return m.backends[0].Mkdir(path)
}

func (m *MultiBackend) Remove(path string) error {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if len(m.backends) == 0 {
		return fmt.Errorf("no backends available")
	}
	return m.backends[0].Remove(path)
}

func (m *MultiBackend) Rename(src, dst string) error {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if len(m.backends) == 0 {
		return fmt.Errorf("no backends available")
	}
	return m.backends[0].Rename(src, dst)
}

func (m *MultiBackend) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	var lastErr error
	for _, b := range m.backends {
		if err := b.Close(); err != nil {
			lastErr = err
		}
	}
	m.backends = nil
	return lastErr
}

// ── Sync Client (Cross-Platform Mount) ──
// Keeps a local folder in sync with the VPS mesh.
// Works on Windows, macOS, and Linux (no FUSE kernel module needed).

// VPSSyncClient mirrors remote VPS files to a local directory with delta tracking.
// Instead of re-scanning every file on every sync cycle, it keeps an in-memory map
// of known remote files and their modification times. Only new/changed files are
// downloaded. This reduces sync overhead from O(n) to O(changed) per cycle.
// Use this when FUSE isn't available (Windows, macOS without osxfuse).
type VPSSyncClient struct {
	Backend    Backend
	LocalRoot  string
	RemoteRoot string
	Interval   time.Duration
	stopCh     chan struct{}
	active     sync.WaitGroup

	// Delta tracking: remotePath → last known modification time
	mu         sync.RWMutex
	knownFiles map[string]time.Time // tracks remote file mod times for delta sync
}

// NewVPSSyncClient creates a sync client for non-FUSE platforms.
func NewVPSSyncClient(backend Backend, localRoot, remoteRoot string) *VPSSyncClient {
	absLocal, _ := filepath.Abs(localRoot)
	return &VPSSyncClient{
		Backend:    backend,
		LocalRoot:  absLocal,
		RemoteRoot: remoteRoot,
		Interval:   3 * time.Second, // 3s for near-real-time sync
		stopCh:     make(chan struct{}),
		knownFiles: make(map[string]time.Time),
	}
}

// Start begins syncing in the background.
func (sc *VPSSyncClient) Start() {
	os.MkdirAll(sc.LocalRoot, 0755)
	slog.Info("Sync client started", "local_root", sc.LocalRoot, "interval", sc.Interval)

	ticker := time.NewTicker(sc.Interval)
	defer ticker.Stop()

	// Initial sync
	sc.syncOnce()

	for {
		select {
		case <-ticker.C:
			sc.syncOnce()
		case <-sc.stopCh:
			return
		}
	}
}

// Stop stops syncing gracefully.
func (sc *VPSSyncClient) Stop() {
	close(sc.stopCh)
	sc.active.Wait()
}

// syncOnce does one delta sync pass: only pulls files that have changed
// since the last sync. Uses an in-memory knownFiles map to skip
// files whose remote modification time hasn't changed.
func (sc *VPSSyncClient) syncOnce() {
	sc.active.Add(1)
	defer sc.active.Done()

	entries, err := sc.Backend.List(sc.RemoteRoot)
	if err != nil {
		// Remote might be temporarily unavailable
		return
	}

	// Build set of seen remote paths for cleanup detection
	seenRemote := make(map[string]bool, len(entries))

	for _, e := range entries {
		if e.Name == "." || e.Name == ".." {
			continue
		}

		remotePath := path.Join(sc.RemoteRoot, e.Name)
		localPath := filepath.Join(sc.LocalRoot, e.Name)
		seenRemote[remotePath] = true

		if e.IsDir {
			os.MkdirAll(localPath, 0755)
			continue
		}

		// Delta check: skip if remote mod time hasn't changed
		sc.mu.RLock()
		knownMod, known := sc.knownFiles[remotePath]
		sc.mu.RUnlock()

		if known && !e.ModTime.After(knownMod) {
			// Remote file is unchanged since last sync — skip download
			// But still need local file to exist (might have been deleted externally)
			if _, err := os.Stat(localPath); err == nil {
				continue
			}
			// Local file missing — fall through to re-download
		}

		// Check if local version is up to date (direct comparison as safety net)
		localInfo, err := os.Stat(localPath)
		if err == nil {
			localMod := localInfo.ModTime().Unix()
			remoteMod := e.ModTime.Unix()
			if localMod >= remoteMod {
				// Update knownFiles to reflect current state
				sc.mu.Lock()
				sc.knownFiles[remotePath] = e.ModTime
				sc.mu.Unlock()
				continue // up to date
			}
		}

		// Download remote file (streamed to disk, not loaded entirely into memory)
		func() {
			reader, err := sc.Backend.OpenRead(remotePath)
			if err != nil {
				return
			}
			defer reader.Close()

			// Stream write to disk instead of io.ReadAll (avoids OOM on large files)
			tmpPath := localPath + ".synctmp"
			f, err := os.Create(tmpPath)
			if err != nil {
				slog.Error("Sync create temp failed", "path", tmpPath, "err", err)
				return
			}

			written, err := io.Copy(f, reader)
			f.Close()
			if err != nil {
				os.Remove(tmpPath)
				slog.Error("Sync download failed", "path", remotePath, "err", err, "bytes_before_fail", written)
				return
			}

			// Atomic replace: rename temp to final path
			if err := os.Rename(tmpPath, localPath); err != nil {
				os.Remove(tmpPath)
				slog.Error("Sync rename failed", "path", localPath, "err", err)
				return
			}

			// Preserve modification time
			os.Chtimes(localPath, time.Now(), e.ModTime)

			// Update delta tracker
			sc.mu.Lock()
			sc.knownFiles[remotePath] = e.ModTime
			sc.mu.Unlock()

			if written > 1024*1024 {
				slog.Info("File synced", "file", e.Name, "size_mb", float64(written)/1024/1024)
			}
		}()
	}

	// Clean up: remove local files that no longer exist remotely
	// Only runs if we got a full listing (entries > 0)
	if len(entries) > 0 {
		sc.mu.RLock()
		knownPaths := make([]string, 0, len(sc.knownFiles))
		for p := range sc.knownFiles {
			knownPaths = append(knownPaths, p)
		}
		sc.mu.RUnlock()

		for _, remotePath := range knownPaths {
			if !seenRemote[remotePath] {
				// File was deleted remotely — remove local copy
				relPath := strings.TrimPrefix(remotePath, sc.RemoteRoot)
				relPath = strings.TrimPrefix(relPath, "/")
				localPath := filepath.Join(sc.LocalRoot, relPath)
				os.Remove(localPath)
				sc.mu.Lock()
				delete(sc.knownFiles, remotePath)
				sc.mu.Unlock()
				slog.Info("Removed stale local file (deleted remotely)", "path", relPath)
			}
		}
	}
}

// ── Mount Entry Point ──
// MountLocal is the cross-platform entry point for mounting the VPS mesh.
// On Linux, it uses FUSE. On Windows/macOS, it starts the sync client.

// MountFunc is the type of the platform-specific mount function.
type MountFunc func(backend Backend, mountPoint string, serverURL ...string) (interface{}, error)

// mountImplementation is set by init() in platform-specific files.
var mountImplementation MountFunc

// MountLocal mounts the VPS mesh at the given mount point.
// Returns a closer to unmount.
// This is the function CLI tools should call.
func MountLocal(backend Backend, mountPoint string, serverURL ...string) (interface{}, error) {
	if mountImplementation != nil {
		return mountImplementation(backend, mountPoint, serverURL...)
	}

	// Fallback: start sync client
	absPath, _ := filepath.Abs(mountPoint)
	sc := NewVPSSyncClient(backend, absPath, "/")
	sc.Interval = 2 * time.Second
	go sc.Start()

	slog.Info("Fallback mount: syncing without FUSE", "path", absPath)
	return sc, nil
}

// UnmountLocal unmounts or stops syncing.
func UnmountLocal(closer interface{}) error {
	switch c := closer.(type) {
	case *VPSSyncClient:
		c.Stop()
	case io.Closer:
		return c.Close()
	default:
		// Try to unmount via FUSE if it has a method
		if um, ok := closer.(interface{ Unmount() error }); ok {
			return um.Unmount()
		}
	}
	return nil
}

// ── Helper ──

// SanitizePath cleans a filesystem path for safe use on any OS.
func SanitizePath(p string) string {
	p = path.Clean(p)
	p = strings.ReplaceAll(p, "\\", "/")
	p = strings.TrimPrefix(p, "/")
	return p
}

// WriteMountScript writes a platform-specific mount script.
func WriteMountScript(serverURL, mountPoint, authToken, outputPath string) error {
	ext := ".sh"
	if strings.HasPrefix(strings.ToLower(filepath.Ext(outputPath)), ".bat") {
		ext = ".bat"
	} else if outputPath == "" {
		if isWindows() {
			ext = ".bat"
		}
		outputPath = "vps-mount" + ext
	}

	// Generate script content
	var script string
	if ext == ".bat" {
		script = fmt.Sprintf(`@echo off
REM VPS Mesh Mount — our own mount client
REM No davfs2, no rclone, no FUSE needed
set SERVER=%s
set MOUNT=%s
set AUTH=%s
echo Mounting VPS Mesh at %%MOUNT%%...
echo Server: %%SERVER%%
echo.
echo Starting VPS Mount Client...
vpsmount-client --server "%%SERVER%%" --mount "%%MOUNT%%" --auth "%%AUTH%%"
if %%ERRORLEVEL%% equ 0 (
    echo ✅ Mounted!
) else (
    echo ❌ Mount failed
    exit /b 1
)
`, serverURL, mountPoint, authToken)
	} else {
		script = fmt.Sprintf(`#!/bin/bash
# VPS Mesh Mount — our own mount client
# No davfs2, no rclone, no FUSE needed
SERVER="%s"
MOUNT="%s"
AUTH="%s"
echo "Mounting VPS Mesh at $MOUNT..."
echo "Server: $SERVER"
mkdir -p "$MOUNT"
# Use our built-in FUSE filesystem (Linux) or sync client (other)
vpsmount-client --server "$SERVER" --mount "$MOUNT" --auth "$AUTH"
if [ $? -eq 0 ]; then
    echo "✅ Mounted!"
else
    echo "❌ Mount failed. Try: vpsmount-client --server $SERVER --mount $MOUNT"
    exit 1
fi
`, serverURL, mountPoint, authToken)
	}

	fullPath, err := filepath.Abs(outputPath)
	if err != nil {
		return err
	}
	return os.WriteFile(fullPath, []byte(script), 0755)
}

func isWindows() bool {
	return len(os.Getenv("windir")) > 0 || len(os.Getenv("SystemRoot")) > 0
}
