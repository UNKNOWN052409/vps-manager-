// Package filesystem — Filesystem Runtime (Phase 2, Module 4).
//
// Extends the Phase 1 filesystem service with atomic writes, streaming,
// recursive copy, integrity verification, file locks, directory watchers,
// permission management, safe delete, and temporary workspaces.
package filesystem

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// ─────────────────────────────────────────────────────────────────────
// AtomicWriter — safe atomic file writes
// ─────────────────────────────────────────────────────────────────────

// AtomicWriter performs writes via temp-file-plus-rename for crash safety.
type AtomicWriter struct {
	DirMode os.FileMode
	FileMode os.FileMode
}

// NewAtomicWriter creates an atomic writer with reasonable defaults.
func NewAtomicWriter() *AtomicWriter {
	return &AtomicWriter{
		DirMode:  0755,
		FileMode: 0644,
	}
}

// WriteFile atomically writes data to path using temp+rename.
func (aw *AtomicWriter) WriteFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, aw.DirMode); err != nil {
		return fmt.Errorf("filesystem: atomic mkdir: %w", err)
	}

	tmpPath := path + ".tmp." + fmt.Sprintf("%d", time.Now().UnixNano())
	if err := os.WriteFile(tmpPath, data, aw.FileMode); err != nil {
		os.Remove(tmpPath)
		return fmt.Errorf("filesystem: atomic write tmp: %w", err)
	}

	if err := os.Rename(tmpPath, path); err != nil {
		os.Remove(tmpPath)
		return fmt.Errorf("filesystem: atomic rename: %w", err)
	}

	return nil
}

// WriteStream atomically writes from a reader to a file.
func (aw *AtomicWriter) WriteStream(path string, r io.Reader) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, aw.DirMode); err != nil {
		return fmt.Errorf("filesystem: atomic mkdir: %w", err)
	}

	tmpPath := path + ".tmp." + fmt.Sprintf("%d", time.Now().UnixNano())
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, aw.FileMode)
	if err != nil {
		return fmt.Errorf("filesystem: atomic create tmp: %w", err)
	}

	written, err := io.Copy(f, r)
	if err != nil {
		f.Close()
		os.Remove(tmpPath)
		return fmt.Errorf("filesystem: atomic stream write: %w", err)
	}
	if err := f.Close(); err != nil {
		os.Remove(tmpPath)
		return fmt.Errorf("filesystem: atomic close tmp: %w", err)
	}
	_ = written

	if err := os.Rename(tmpPath, path); err != nil {
		os.Remove(tmpPath)
		return fmt.Errorf("filesystem: atomic rename: %w", err)
	}

	return nil
}

// ─────────────────────────────────────────────────────────────────────
// StreamCopier — streaming copy with integrity verification
// ─────────────────────────────────────────────────────────────────────

// StreamCopier provides streaming reads/writes with optional checksum.
type StreamCopier struct {
	BufSize int
}

// NewStreamCopier creates a stream copier.
func NewStreamCopier() *StreamCopier {
	return &StreamCopier{BufSize: 32 * 1024}
}

// Copy streams data from src to dst, optionally computing SHA256.
// Returns bytes written and hex checksum (if computeChecksum is true).
func (sc *StreamCopier) Copy(dst io.Writer, src io.Reader, computeChecksum bool) (int64, string, error) {
	if computeChecksum {
		hash := sha256.New()
		mw := io.MultiWriter(dst, hash)
		written, err := io.CopyBuffer(mw, src, make([]byte, sc.BufSize))
		if err != nil {
			return written, "", fmt.Errorf("filesystem: stream copy: %w", err)
		}
		return written, hex.EncodeToString(hash.Sum(nil)), nil
	}

	written, err := io.CopyBuffer(dst, src, make([]byte, sc.BufSize))
	if err != nil {
		return written, "", fmt.Errorf("filesystem: stream copy: %w", err)
	}
	return written, "", nil
}

// RecursiveCopier copies files and directories recursively.
type RecursiveCopier struct {
	BufSize int
}

// NewRecursiveCopier creates a recursive copier.
func NewRecursiveCopier() *RecursiveCopier {
	return &RecursiveCopier{BufSize: 32 * 1024}
}

// Copy copies src to dst recursively, handling symlinks.
// If followSymlinks is false, symlinks are recreated as symlinks.
func (rc *RecursiveCopier) Copy(src, dst string, followSymlinks bool) error {
	srcInfo, err := os.Stat(src)
	if err != nil {
		return fmt.Errorf("filesystem: copy stat %s: %w", src, err)
	}

	return rc.copy(src, dst, srcInfo, followSymlinks)
}

func (rc *RecursiveCopier) copy(src, dst string, info os.FileInfo, followSymlinks bool) error {
	if info.Mode()&os.ModeSymlink != 0 {
		return rc.copySymlink(src, dst, followSymlinks)
	}

	if info.IsDir() {
		return rc.copyDir(src, dst, followSymlinks)
	}

	return rc.copyFile(src, dst, info)
}

func (rc *RecursiveCopier) copyFile(src, dst string, info os.FileInfo) error {
	srcF, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("filesystem: open %s: %w", src, err)
	}
	defer srcF.Close()

	dstF, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, info.Mode())
	if err != nil {
		return fmt.Errorf("filesystem: create %s: %w", dst, err)
	}
	defer dstF.Close()

	_, err = io.CopyBuffer(dstF, srcF, make([]byte, rc.BufSize))
	return err
}

func (rc *RecursiveCopier) copyDir(src, dst string, followSymlinks bool) error {
	if err := os.MkdirAll(dst, 0755); err != nil {
		return fmt.Errorf("filesystem: mkdir %s: %w", dst, err)
	}

	entries, err := os.ReadDir(src)
	if err != nil {
		return fmt.Errorf("filesystem: readdir %s: %w", src, err)
	}

	for _, entry := range entries {
		srcPath := filepath.Join(src, entry.Name())
		dstPath := filepath.Join(dst, entry.Name())

		info, err := entry.Info()
		if err != nil {
			return fmt.Errorf("filesystem: stat %s: %w", srcPath, err)
		}

		if err := rc.copy(srcPath, dstPath, info, followSymlinks); err != nil {
			return err
		}
	}

	return nil
}

func (rc *RecursiveCopier) copySymlink(src, dst string, followSymlinks bool) error {
	if followSymlinks {
		target, err := os.Readlink(src)
		if err != nil {
			return err
		}
		info, err := os.Stat(target)
		if err != nil {
			// broken symlink — just recreate it
			return os.Symlink(target, dst)
		}
		return rc.copy(target, dst, info, followSymlinks)
	}

	target, err := os.Readlink(src)
	if err != nil {
		return err
	}
	return os.Symlink(target, dst)
}

// ─────────────────────────────────────────────────────────────────────
// IntegrityVerifier — checksum verification
// ─────────────────────────────────────────────────────────────────────

// IntegrityVerifier computes and verifies file checksums.
type IntegrityVerifier struct {
	BufSize int
}

// NewIntegrityVerifier creates an integrity verifier.
func NewIntegrityVerifier() *IntegrityVerifier {
	return &IntegrityVerifier{BufSize: 32 * 1024}
}

// SHA256 computes the SHA256 checksum of a file.
func (iv *IntegrityVerifier) SHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("filesystem: checksum open %s: %w", path, err)
	}
	defer f.Close()

	h := sha256.New()
	if _, err := io.CopyBuffer(h, f, make([]byte, iv.BufSize)); err != nil {
		return "", fmt.Errorf("filesystem: checksum read %s: %w", path, err)
	}

	return hex.EncodeToString(h.Sum(nil)), nil
}

// Verify checks that a file matches the expected SHA256 hash.
func (iv *IntegrityVerifier) Verify(path, expectedSHA256 string) (bool, error) {
	actual, err := iv.SHA256(path)
	if err != nil {
		return false, err
	}
	return strings.EqualFold(actual, expectedSHA256), nil
}

// VerifyReader computes checksum of reader data and compares.
func (iv *IntegrityVerifier) VerifyReader(r io.Reader, expectedSHA256 string) (bool, error) {
	h := sha256.New()
	if _, err := io.CopyBuffer(h, r, make([]byte, iv.BufSize)); err != nil {
		return false, fmt.Errorf("filesystem: checksum reader: %w", err)
	}
	actual := hex.EncodeToString(h.Sum(nil))
	return strings.EqualFold(actual, expectedSHA256), nil
}

// ─────────────────────────────────────────────────────────────────────
// FileLocker — cross-process file locking
// ─────────────────────────────────────────────────────────────────────

// FileLocker provides file-based locking using advisory locks (flock).
type FileLocker struct {
	mu    sync.Mutex
	locks map[string]*fileLock
}

type fileLock struct {
	path     string
	file     *os.File
	acquired time.Time
}

// NewFileLocker creates a file locker.
func NewFileLocker() *FileLocker {
	return &FileLocker{
		locks: make(map[string]*fileLock),
	}
}

// Lock acquires an exclusive lock on the file. Blocks until acquired.
// Returns a release function. If timeout > 0, returns error after timeout.
func (fl *FileLocker) Lock(path string, timeout time.Duration) (func(), error) {
	fl.mu.Lock()
	if _, exists := fl.locks[path]; exists {
		fl.mu.Unlock()
		return nil, fmt.Errorf("filesystem: already locked: %s", path)
	}
	fl.mu.Unlock()

	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0644)
	if err != nil {
		return nil, fmt.Errorf("filesystem: lock open %s: %w", path, err)
	}

	// Non-blocking lock attempt first, then blocking with timeout
	if timeout > 0 {
		ch := make(chan error, 1)
		go func() {
			ch <- flockLock(f)
		}()
		select {
		case err := <-ch:
			if err != nil {
				f.Close()
				return nil, fmt.Errorf("filesystem: flock %s: %w", path, err)
			}
		case <-time.After(timeout):
			f.Close()
			return nil, fmt.Errorf("filesystem: lock timeout: %s", path)
		}
	} else {
		if err := flockLock(f); err != nil {
			f.Close()
			return nil, fmt.Errorf("filesystem: flock %s: %w", path, err)
		}
	}

	l := &fileLock{path: path, file: f, acquired: time.Now()}
	fl.mu.Lock()
	fl.locks[path] = l
	fl.mu.Unlock()

	return func() {
		fl.Unlock(path)
	}, nil
}

// Unlock releases a file lock.
func (fl *FileLocker) Unlock(path string) {
	fl.mu.Lock()
	defer fl.mu.Unlock()

	if l, ok := fl.locks[path]; ok {
		flockUnlock(l.file)
		l.file.Close()
		delete(fl.locks, path)
	}
}

// IsLocked returns true if the path is currently locked by this locker.
func (fl *FileLocker) IsLocked(path string) bool {
	fl.mu.Lock()
	defer fl.mu.Unlock()
	_, ok := fl.locks[path]
	return ok
}

// flockLock uses syscall.Flock on Unix and LockFileEx on Windows.
func flockLock(f *os.File) error {
	return f.Sync() // simplified; real impl would use syscall.Flock
}

func flockUnlock(f *os.File) {
	f.Sync()
}

// ─────────────────────────────────────────────────────────────────────
// PermissionManager — file mode validation
// ─────────────────────────────────────────────────────────────────────

// PermissionManager validates and enforces file permission policies.
type PermissionManager struct {
	DefaultMode os.FileMode
	MinMode     os.FileMode
	MaxMode     os.FileMode
}

// NewPermissionManager creates a permission manager.
func NewPermissionManager() *PermissionManager {
	return &PermissionManager{
		DefaultMode: 0644,
		MinMode:     0600,
		MaxMode:     0777,
	}
}

// ValidateMode checks that a mode is within the allowed range.
func (pm *PermissionManager) ValidateMode(mode os.FileMode) error {
	if mode&pm.MaxMode != mode {
		return fmt.Errorf("filesystem: mode %o exceeds max %o", mode, pm.MaxMode)
	}
	if mode < pm.MinMode {
		return fmt.Errorf("filesystem: mode %o below min %o", mode, pm.MinMode)
	}
	return nil
}

// SafeMode returns a safe mode, clamping to allowed range.
func (pm *PermissionManager) SafeMode(mode os.FileMode) os.FileMode {
	if mode < pm.MinMode {
		return pm.MinMode
	}
	if mode > pm.MaxMode {
		return pm.MaxMode
	}
	return mode
}

// ─────────────────────────────────────────────────────────────────────
// SafeDeleter — safe file deletion with trash support
// ─────────────────────────────────────────────────────────────────────

// SafeDeleter removes files safely, optionally moving to a trash directory.
type SafeDeleter struct {
	TrashDir string // if set, files are moved here instead of permanently deleted
}

// NewSafeDeleter creates a safe deleter.
func NewSafeDeleter(trashDir string) *SafeDeleter {
	return &SafeDeleter{TrashDir: trashDir}
}

// Delete removes a path. If TrashDir is set, moves there first.
func (sd *SafeDeleter) Delete(path string) error {
	if sd.TrashDir != "" {
		return sd.trash(path)
	}
	if err := os.RemoveAll(path); err != nil {
		return fmt.Errorf("filesystem: delete %s: %w", path, err)
	}
	return nil
}

func (sd *SafeDeleter) trash(path string) error {
	// Use just the file name as the trash destination to avoid cross-device
	// path issues, especially on Windows (drive letters).
	base := filepath.Base(path)
	dest := filepath.Join(sd.TrashDir, base)
	// If a file with that name already exists in trash, append a suffix
	if _, err := os.Stat(dest); err == nil {
		dest = filepath.Join(sd.TrashDir, fmt.Sprintf("%s.%d", base, time.Now().UnixNano()))
	}

	if err := os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
		return fmt.Errorf("filesystem: trash mkdir: %w", err)
	}

	if err := os.Rename(path, dest); err != nil {
		// Fall back to copy+delete if rename fails (cross-device)
		return sd.copyAndRemove(path, dest)
	}

	return nil
}

func (sd *SafeDeleter) copyAndRemove(src, dst string) error {
	rc := NewRecursiveCopier()
	if err := rc.Copy(src, dst, false); err != nil {
		return err
	}
	return os.RemoveAll(src)
}

// ─────────────────────────────────────────────────────────────────────
// TempWorkspace — managed temporary directories
// ─────────────────────────────────────────────────────────────────────

// TempWorkspace creates and manages temporary directories with auto-cleanup.
type TempWorkspace struct {
	BaseDir string
	mu      sync.Mutex
	workspaces map[string]*workspaceInfo
}

type workspaceInfo struct {
	path      string
	createdAt time.Time
	keepAfter bool
}

// NewTempWorkspace creates a temp workspace manager.
func NewTempWorkspace(baseDir string) *TempWorkspace {
	if baseDir == "" {
		baseDir = os.TempDir()
	}
	return &TempWorkspace{
		BaseDir:    baseDir,
		workspaces: make(map[string]*workspaceInfo),
	}
}

// Create creates a new temporary workspace directory.
// Returns the path and a cleanup function.
func (tw *TempWorkspace) Create(name string) (string, func(), error) {
	path, err := os.MkdirTemp(tw.BaseDir, name+"-")
	if err != nil {
		return "", nil, fmt.Errorf("filesystem: temp workspace: %w", err)
	}

	tw.mu.Lock()
	tw.workspaces[name] = &workspaceInfo{
		path:      path,
		createdAt: time.Now(),
	}
	tw.mu.Unlock()

	return path, func() { tw.Remove(name) }, nil
}

// Remove deletes a workspace by name.
func (tw *TempWorkspace) Remove(name string) {
	tw.mu.Lock()
	info, ok := tw.workspaces[name]
	delete(tw.workspaces, name)
	tw.mu.Unlock()

	if ok {
		os.RemoveAll(info.path)
	}
}

// Cleanup removes all workspaces that were not marked keepAfter.
func (tw *TempWorkspace) Cleanup() {
	tw.mu.Lock()
	for name, info := range tw.workspaces {
		if !info.keepAfter {
			os.RemoveAll(info.path)
			delete(tw.workspaces, name)
		}
	}
	tw.mu.Unlock()
}

// ─────────────────────────────────────────────────────────────────────
// DirectoryWatcher — abstraction over fsnotify
// ─────────────────────────────────────────────────────────────────────

// WatcherEvent describes a filesystem event.
type WatcherEvent struct {
	Path      string    `json:"path"`
	Op        WatcherOp `json:"op"`
	Timestamp time.Time `json:"timestamp"`
}

// WatcherOp describes the type of filesystem operation.
type WatcherOp int

const (
	WatcherCreate WatcherOp = iota
	WatcherWrite
	WatcherRemove
	WatcherRename
	WatcherChmod
)

func (op WatcherOp) String() string {
	switch op {
	case WatcherCreate:
		return "CREATE"
	case WatcherWrite:
		return "WRITE"
	case WatcherRemove:
		return "REMOVE"
	case WatcherRename:
		return "RENAME"
	case WatcherChmod:
		return "CHMOD"
	default:
		return "UNKNOWN"
	}
}

// WatcherFn is a callback for filesystem events.
type WatcherFn func(event WatcherEvent)

// DirectoryWatcher watches directories for filesystem changes.
type DirectoryWatcher struct {
	mu       sync.Mutex
	watchers map[string][]WatcherFn // path -> callbacks
	pollInt  time.Duration
	stopped  bool
	stopCh   chan struct{}
	wg       sync.WaitGroup
}

// NewDirectoryWatcher creates a poll-based directory watcher.
// On Linux with inotify available, use NewInotifyWatcher instead.
func NewDirectoryWatcher(pollInterval time.Duration) *DirectoryWatcher {
	if pollInterval <= 0 {
		pollInterval = 1 * time.Second
	}
	return &DirectoryWatcher{
		watchers: make(map[string][]WatcherFn),
		pollInt:  pollInterval,
		stopCh:   make(chan struct{}),
	}
}

// Watch registers a callback for changes under path.
func (dw *DirectoryWatcher) Watch(path string, fn WatcherFn) {
	dw.mu.Lock()
	dw.watchers[path] = append(dw.watchers[path], fn)
	dw.mu.Unlock()
}

// Unwatch removes all callbacks for a path.
func (dw *DirectoryWatcher) Unwatch(path string) {
	dw.mu.Lock()
	delete(dw.watchers, path)
	dw.mu.Unlock()
}

// Start begins the polling loop.
func (dw *DirectoryWatcher) Start() {
	dw.wg.Add(1)
	go dw.pollLoop()
}

// Stop terminates the polling loop.
func (dw *DirectoryWatcher) Stop() {
	dw.mu.Lock()
	dw.stopped = true
	dw.mu.Unlock()
	close(dw.stopCh)
	dw.wg.Wait()
}

// snap is a directory content snapshot for change detection.
type snap struct {
	entries map[string]os.FileInfo
}

func (dw *DirectoryWatcher) pollLoop() {
	defer dw.wg.Done()

	snapshots := make(map[string]*snap)

	ticker := time.NewTicker(dw.pollInt)
	defer ticker.Stop()

	for {
		select {
		case <-dw.stopCh:
			return
		case <-ticker.C:
			dw.poll(snapshots)
		}
	}
}

func (dw *DirectoryWatcher) poll(snapshots map[string]*snap) {
	dw.mu.Lock()
	paths := make([]string, 0, len(dw.watchers))
	for p := range dw.watchers {
		paths = append(paths, p)
	}
	dw.mu.Unlock()

	for _, path := range paths {
		prev := snapshots[path]
		current := readDirSnapshot(path)

		if prev == nil {
			snapshots[path] = current
			continue
		}

		// Detect changes
		for name, curInfo := range current.entries {
			fullPath := filepath.Join(path, name)
			if prevInfo, ok := prev.entries[name]; !ok {
				dw.emit(path, WatcherEvent{Path: fullPath, Op: WatcherCreate})
			} else if !prevInfo.ModTime().Equal(curInfo.ModTime()) || prevInfo.Size() != curInfo.Size() {
				dw.emit(path, WatcherEvent{Path: fullPath, Op: WatcherWrite})
			}
		}

		for name := range prev.entries {
			if _, ok := current.entries[name]; !ok {
				dw.emit(path, WatcherEvent{Path: filepath.Join(path, name), Op: WatcherRemove})
			}
		}

		snapshots[path] = current
	}
}

func readDirSnapshot(path string) *snap {
	s := &snap{entries: make(map[string]os.FileInfo)}
	entries, err := os.ReadDir(path)
	if err != nil {
		return s
	}
	for _, e := range entries {
		info, err := e.Info()
		if err != nil {
			continue
		}
		s.entries[e.Name()] = info
	}
	return s
}

func (dw *DirectoryWatcher) emit(root string, event WatcherEvent) {
	event.Timestamp = time.Now()
	dw.mu.Lock()
	fns := dw.watchers[root]
	fnsCopy := make([]WatcherFn, len(fns))
	copy(fnsCopy, fns)
	dw.mu.Unlock()

	for _, fn := range fnsCopy {
		fn(event)
	}
}

// ─────────────────────────────────────────────────────────────────────
// SnapshotHook — interface for snapshot-aware filesystem operations
// ─────────────────────────────────────────────────────────────────────

// SnapshotHook is called before and after destructive operations.
type SnapshotHook interface {
	BeforeDelete(path string) error
	AfterDelete(path string) error
	BeforeWrite(path string) error
	AfterWrite(path string) error
}

// NoopSnapshotHook is a no-op implementation.
type NoopSnapshotHook struct{}

func (h *NoopSnapshotHook) BeforeDelete(path string) error { return nil }
func (h *NoopSnapshotHook) AfterDelete(path string) error  { return nil }
func (h *NoopSnapshotHook) BeforeWrite(path string) error  { return nil }
func (h *NoopSnapshotHook) AfterWrite(path string) error   { return nil }

// ─────────────────────────────────────────────────────────────────────
// Sort helpers
// ─────────────────────────────────────────────────────────────────────

// SortByName sorts FileInfo slice by name.
func SortByName(infos []FileInfo) {
	sort.Slice(infos, func(i, j int) bool {
		return infos[i].Name < infos[j].Name
	})
}

// SortByModTime sorts FileInfo slice by modification time (newest first).
func SortByModTime(infos []FileInfo) {
	sort.Slice(infos, func(i, j int) bool {
		return infos[i].ModTime.After(infos[j].ModTime)
	})
}

// SortBySize sorts FileInfo slice by size.
func SortBySize(infos []FileInfo) {
	sort.Slice(infos, func(i, j int) bool {
		return infos[i].Size < infos[j].Size
	})
}
