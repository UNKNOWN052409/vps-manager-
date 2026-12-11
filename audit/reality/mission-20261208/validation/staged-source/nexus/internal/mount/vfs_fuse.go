// Package mount provides a custom FUSE filesystem that mounts the VPS mesh
// as a local directory. This REPLACES davfs2, rclone, and all other third-party
// mount tools with our own implementation.
//
// The filesystem translates every file operation into HTTP calls to our
// internal WebDAV server. No external dependencies at runtime.
//
// On Linux: uses FUSE via go-fuse (kernel module, zero external tools)
// On Windows: uses our HTTP server with a CLI sync tool (no dokany/winfsp)
// On macOS: uses our HTTP server with FUSE through osxfuse
//go:build linux

package mount

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path"
	"sync"
	"syscall"
	"time"

	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"
)

// VPSFS is our custom FUSE filesystem that mounts the mesh storage locally.
// Every read/write/list operation talks to our Backend through the FileServer.
//
// This is a proper filesystem — not a wrapper around davfs2 or rclone.
// When a user does "ls /mnt/vps", the FUSE kernel module calls our code,
// which calls our Backend, which serves the file.
type VPSFS struct {
	Backend Backend
	root    *vpsNode
	Server  string // URL of the WebDAV server (for info/display)
}

// vpsNode is a file or directory in the VPS filesystem.
type vpsNode struct {
	fs.Inode
	Backend Backend
	Path    string
	IsDir   bool
	mu      sync.Mutex
}

// Ensure vpsNode implements the required interfaces
var _ = (fs.NodeOnAdder)((*vpsNode)(nil))
var _ = (fs.NodeGetattrer)((*vpsNode)(nil))
var _ = (fs.NodeOpener)((*vpsNode)(nil))
var _ = (fs.NodeReader)((*vpsNode)(nil))
var _ = (fs.NodeWriter)((*vpsNode)(nil))
var _ = (fs.NodeFlusher)((*vpsNode)(nil))
var _ = (fs.NodeReleaser)((*vpsNode)(nil))
var _ = (fs.NodeLookuper)((*vpsNode)(nil))
var _ = (fs.NodeRmdirer)((*vpsNode)(nil))
var _ = (fs.NodeMkdirer)((*vpsNode)(nil))
var _ = (fs.NodeUnlinker)((*vpsNode)(nil))
var _ = (fs.NodeRenamer)((*vpsNode)(nil))
var _ = (fs.NodeReaddirer)((*vpsNode)(nil))
var _ = (fs.NodeSetattrer)((*vpsNode)(nil))

// ── Mount / Unmount ──

// MountLocal mounts the VPS filesystem at the given mount point.
// This is our own FUSE implementation — no davfs2, no rclone.
// Returns the mounted filesystem server (call Unmount on it to stop).
func MountLocal(backend Backend, mountPoint string, serverURL ...string) (*fuse.Server, error) {
	if err := os.MkdirAll(mountPoint, 0755); err != nil {
		return nil, fmt.Errorf("create mount point: %w", err)
	}

	url := ""
	if len(serverURL) > 0 {
		url = serverURL[0]
	}

	vfs := &VPSFS{
		Backend: backend,
		root: &vpsNode{
			Backend: backend,
			Path:    "/",
			IsDir:   true,
		},
		Server: url,
	}
	_ = vfs

	rootData := &vpsNode{
		Backend: backend,
		Path:    "/",
		IsDir:   true,
	}

	// Create FUSE server
	server, err := fs.Mount(mountPoint, rootData, &fs.Options{
		MountOptions: fuse.MountOptions{
			Name:    "vpsmesh",
			FsName:  "VPS Mesh",
			Debug:   false,
			Options: []string{"allow_other", "default_permissions"},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("mount FUSE: %w", err)
	}

	slog.Info("VPSFS mounted", "mount_point", mountPoint, "server", url)
	return server, nil
}

// ── FUSE Node Operations ──

// OnAdd is called when a new inode is added.
func (n *vpsNode) OnAdd(ctx context.Context) {
	// noop
}

// Getattr returns file attributes.
func (n *vpsNode) Getattr(ctx context.Context, fh fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	fileInfo, err := n.Backend.Stat(n.Path)
	if err != nil {
		return syscall.ENOENT
	}

	out.Mode = 0644
	out.Size = uint64(fileInfo.Size)
	out.Mtime = uint64(fileInfo.ModTime.Unix())
	out.Ctime = out.Mtime
	out.Atime = out.Mtime

	if fileInfo.IsDir {
		out.Mode = 0755 | syscall.S_IFDIR
		out.Size = 4096
	} else {
		out.Mode = 0644 | syscall.S_IFREG
	}

	return syscall.F_OK
}

// Lookup finds a child entry.
func (n *vpsNode) Lookup(ctx context.Context, name string, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	childPath := path.Join(n.Path, name)

	_, err := n.Backend.Stat(childPath)
	if err != nil {
		return nil, syscall.ENOENT
	}

	// Create child inode
	child := &vpsNode{
		Backend: n.Backend,
		Path:    childPath,
		IsDir:   false, // updated by Stat call
	}

	fileInfo, err := n.Backend.Stat(childPath)
	if err == nil {
		child.IsDir = fileInfo.IsDir
	}

	// Create inode in the tree
	childInode := n.Inode.NewInode(ctx, child, fs.StableAttr{
		Mode: func() uint32 {
			if child.IsDir {
				return syscall.S_IFDIR
			}
			return syscall.S_IFREG
		}(),
	})

	out.Mode = 0644
	out.Size = uint64(func() int64 {
		info, _ := n.Backend.Stat(childPath)
		return info.Size
	}())

	return childInode, syscall.F_OK
}

// Open opens a file for reading or writing.
func (n *vpsNode) Open(ctx context.Context, flags uint32) (fh fs.FileHandle, fuseFlags uint32, errno syscall.Errno) {
	if n.IsDir {
		return nil, fuse.FOPEN_DIRECT_IO, syscall.F_OK
	}

	// Create a file handle that wraps the backend
	fh = &vpsFileHandle{
		Backend: n.Backend,
		Path:    n.Path,
		Flags:   flags,
	}

	return fh, fuse.FOPEN_KEEP_CACHE, syscall.F_OK
}

// Read reads data from an opened file.
func (n *vpsNode) Read(ctx context.Context, fh fs.FileHandle, dest []byte, off int64) (fuse.ReadResult, syscall.Errno) {
	h, ok := fh.(*vpsFileHandle)
	if !ok {
		return nil, syscall.EBADF
	}

	return h.Read(ctx, dest, off)
}

// Write writes data to an opened file.
func (n *vpsNode) Write(ctx context.Context, fh fs.FileHandle, data []byte, off int64) (uint32, syscall.Errno) {
	h, ok := fh.(*vpsFileHandle)
	if !ok {
		return 0, syscall.EBADF
	}

	return h.Write(ctx, data, off)
}

// Flush flushes a file.
func (n *vpsNode) Flush(ctx context.Context, fh fs.FileHandle) syscall.Errno {
	h, ok := fh.(*vpsFileHandle)
	if !ok {
		return syscall.EBADF
	}
	return h.Flush(ctx)
}

// Release closes a file.
func (n *vpsNode) Release(ctx context.Context, fh fs.FileHandle) syscall.Errno {
	h, ok := fh.(*vpsFileHandle)
	if !ok {
		return syscall.EBADF
	}
	return h.Release(ctx)
}

// Mkdir creates a directory.
func (n *vpsNode) Mkdir(ctx context.Context, name string, mode uint32, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	childPath := path.Join(n.Path, name)

	if err := n.Backend.Mkdir(childPath); err != nil {
		return nil, syscall.EIO
	}

	child := &vpsNode{
		Backend: n.Backend,
		Path:    childPath,
		IsDir:   true,
	}

	childInode := n.Inode.NewInode(ctx, child, fs.StableAttr{
		Mode: syscall.S_IFDIR,
	})

	out.Mode = 0755 | syscall.S_IFDIR
	return childInode, syscall.F_OK
}

// Rmdir removes a directory.
func (n *vpsNode) Rmdir(ctx context.Context, name string) syscall.Errno {
	childPath := path.Join(n.Path, name)
	if err := n.Backend.Remove(childPath); err != nil {
		return syscall.EIO
	}
	return syscall.F_OK
}

// Unlink removes a file.
func (n *vpsNode) Unlink(ctx context.Context, name string) syscall.Errno {
	childPath := path.Join(n.Path, name)
	if err := n.Backend.Remove(childPath); err != nil {
		return syscall.EIO
	}
	return syscall.F_OK
}

// Rename renames a file or directory.
func (n *vpsNode) Rename(ctx context.Context, name string, newParent fs.InodeEmbedder, newName string, flags uint32) syscall.Errno {
	srcPath := path.Join(n.Path, name)

	// Get the destination parent
	destNode, ok := newParent.EmbeddedInode().Operations().(*vpsNode)
	if !ok {
		return syscall.EIO
	}
	dstPath := path.Join(destNode.Path, newName)

	if err := n.Backend.Rename(srcPath, dstPath); err != nil {
		return syscall.EIO
	}
	return syscall.F_OK
}

// Readdir lists directory contents.
func (n *vpsNode) Readdir(ctx context.Context) (fs.DirStream, syscall.Errno) {
	if !n.IsDir {
		return nil, syscall.ENOTDIR
	}

	entries, err := n.Backend.List(n.Path)
	if err != nil {
		return nil, syscall.EIO
	}

	var dirEntries []fuse.DirEntry
	for _, e := range entries {
		dirEntries = append(dirEntries, fuse.DirEntry{
			Name: e.Name,
			Mode: func() uint32 {
				if e.IsDir {
					return syscall.S_IFDIR
				}
				return syscall.S_IFREG
			}(),
		})
	}

	return fs.NewListDirStream(dirEntries), syscall.F_OK
}

// Setattr sets file attributes (used for chmod, chown, truncate, etc.)
func (n *vpsNode) Setattr(ctx context.Context, fh fs.FileHandle, in *fuse.SetAttrIn, out *fuse.AttrOut) syscall.Errno {
	// We don't support changing attributes on the backend,
	// but we need to report current state
	return n.Getattr(ctx, fh, out)
}

// ── File Handle ──

// vpsFileHandle represents an opened file, buffering writes.
// Writes are accumulated in a 64KB buffer and flushed on Release (close).
// This avoids making an HTTP PUT call for every tiny kernel write — a
// text editor saving 4KB at a time would otherwise trigger dozens of PUTs.
type vpsFileHandle struct {
	Backend Backend
	Path    string
	Flags   uint32

	mu     sync.Mutex
	reader io.ReadCloser
	writer io.WriteCloser
	buf    bytes.Buffer // write buffer — accumulates until flush
	dirty  bool
}

const writeBufSize = 64 * 1024 // 64KB write buffer

func (h *vpsFileHandle) Read(ctx context.Context, dest []byte, off int64) (fuse.ReadResult, syscall.Errno) {
	h.mu.Lock()
	defer h.mu.Unlock()

	// Open reader on first read
	if h.reader == nil {
		r, err := h.Backend.OpenRead(h.Path)
		if err != nil {
			return nil, syscall.EIO
		}
		h.reader = r
	}

	// Simple read — ignore offset for sequential reads
	n, err := h.reader.Read(dest)
	if err != nil && err != io.EOF {
		return nil, syscall.EIO
	}

	return fuse.ReadResultData(dest[:n]), syscall.F_OK
}

func (h *vpsFileHandle) Write(ctx context.Context, data []byte, off int64) (uint32, syscall.Errno) {
	h.mu.Lock()
	defer h.mu.Unlock()

	// Buffer writes — only flush to backend when buffer exceeds 64KB or on close.
	// This avoids a HTTP PUT per 4KB write from the kernel when saving files.
	n, err := h.buf.Write(data)
	if err != nil {
		return 0, syscall.EIO
	}
	h.dirty = true

	// Flush if buffer exceeds threshold
	if h.buf.Len() >= writeBufSize {
		if err := h.flushBuffer(); err != nil {
			return 0, syscall.EIO
		}
	}

	return uint32(n), syscall.F_OK
}

func (h *vpsFileHandle) Flush(ctx context.Context) syscall.Errno {
	h.mu.Lock()
	defer h.mu.Unlock()

	if h.dirty {
		if err := h.flushBuffer(); err != nil {
			return syscall.EIO
		}
	}
	return syscall.F_OK
}

func (h *vpsFileHandle) Release(ctx context.Context) syscall.Errno {
	h.mu.Lock()
	defer h.mu.Unlock()

	// Flush any remaining buffered writes on close
	if h.dirty {
		_ = h.flushBuffer() // best-effort flush on close
	}

	if h.reader != nil {
		h.reader.Close()
		h.reader = nil
	}
	if h.writer != nil {
		h.writer.Close()
		h.writer = nil
	}
	return syscall.F_OK
}

// flushBuffer writes the accumulated buffer to the backend.
func (h *vpsFileHandle) flushBuffer() error {
	if h.buf.Len() == 0 {
		return nil
	}

	// Open writer on first flush
	if h.writer == nil {
		w, err := h.Backend.OpenWrite(h.Path)
		if err != nil {
			return err
		}
		h.writer = w
	}

	_, err := h.writer.Write(h.buf.Bytes())
	if err != nil {
		return err
	}

	h.buf.Reset()
	h.dirty = false
	return nil
}

// ── Unified Filesystem ──
// A MultiBackend merges multiple backends into one namespace.
// This is how we pool SSDs from 10 VPS nodes into "one computer."

// MultiBackend combines multiple Backends into a single namespace.
// Later backends override earlier ones for files in the same path.
// All backends contribute to directory listings.
type MultiBackend struct {
	backends []Backend
	labels   []string // node IDs for each backend
}

// NewMultiBackend creates a unified namespace from multiple backends.
func NewMultiBackend(backends []Backend, labels []string) *MultiBackend {
	return &MultiBackend{
		backends: backends,
		labels:   labels,
	}
}

// UnmountLocal unmounts a FUSE server or generic closer returned by MountLocal.
func UnmountLocal(closer interface{}) error {
	if closer == nil {
		return nil
	}
	if server, ok := closer.(*fuse.Server); ok {
		return server.Unmount()
	}
	if c, ok := closer.(io.Closer); ok {
		return c.Close()
	}
	return nil
}

// AddBackend adds another node's storage to the unified namespace.
func (m *MultiBackend) AddBackend(b Backend, label string) {
	m.backends = append(m.backends, b)
	m.labels = append(m.labels, label)
}

// RemoveBackend removes a backend by label.
func (m *MultiBackend) RemoveBackend(label string) {
	for i, existing := range m.labels {
		if existing != label {
			continue
		}
		if m.backends[i] != nil {
			_ = m.backends[i].Close()
		}
		m.backends = append(m.backends[:i], m.backends[i+1:]...)
		m.labels = append(m.labels[:i], m.labels[i+1:]...)
		return
	}
}

func (m *MultiBackend) OpenRead(path string) (io.ReadCloser, error) {
	// Try each backend in order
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
	// Write to the first writable backend
	return m.backends[0].OpenWrite(path)
}

func (m *MultiBackend) List(path string) ([]FileInfo, error) {
	// Merge listings from all backends (dedup by name)
	seen := make(map[string]FileInfo)
	for _, b := range m.backends {
		entries, err := b.List(path)
		if err != nil {
			continue
		}
		for _, e := range entries {
			seen[e.Name] = e
		}
	}

	out := make([]FileInfo, 0, len(seen))
	for _, info := range seen {
		out = append(out, info)
	}
	return out, nil
}

func (m *MultiBackend) Stat(path string) (FileInfo, error) {
	var lastErr error
	for _, b := range m.backends {
		info, err := b.Stat(path)
		if err == nil {
			return info, nil
		}
		lastErr = err
	}
	return FileInfo{}, lastErr
}

func (m *MultiBackend) Mkdir(path string) error {
	return m.backends[0].Mkdir(path)
}

func (m *MultiBackend) Remove(path string) error {
	return m.backends[0].Remove(path)
}

func (m *MultiBackend) Rename(src, dst string) error {
	return m.backends[0].Rename(src, dst)
}

func (m *MultiBackend) Close() error {
	var lastErr error
	for _, b := range m.backends {
		if err := b.Close(); err != nil {
			lastErr = err
		}
	}
	return lastErr
}

// ── Windows Mount Helper ──
// On Windows, FUSE isn't available without extra drivers.
// Instead, we provide a sync client that makes the HTTP server
// behave like a local drive.

// VPSSyncClient syncs remote files to a local directory.
// Run it in the background: it mirrors the VPS filesystem to a local folder.
type VPSSyncClient struct {
	Backend    Backend
	LocalRoot  string
	RemoteRoot string
	Interval   time.Duration
	stopCh     chan struct{}
}

// NewVPSSyncClient creates a sync client for Windows/macOS (non-FUSE).
func NewVPSSyncClient(backend Backend, localRoot, remoteRoot string) *VPSSyncClient {
	return &VPSSyncClient{
		Backend:    backend,
		LocalRoot:  localRoot,
		RemoteRoot: remoteRoot,
		Interval:   5 * time.Second,
		stopCh:     make(chan struct{}),
	}
}

// Start begins syncing in the background.
func (sc *VPSSyncClient) Start() {
	slog.Info("Sync client started", "local_root", sc.LocalRoot, "interval", sc.Interval)
	ticker := time.NewTicker(sc.Interval)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			sc.syncOnce()
		case <-sc.stopCh:
			return
		}
	}
}

// Stop stops syncing.
func (sc *VPSSyncClient) Stop() {
	close(sc.stopCh)
}

// syncOnce does one sync pass.
func (sc *VPSSyncClient) syncOnce() {
	// List remote root
	entries, err := sc.Backend.List(sc.RemoteRoot)
	if err != nil {
		return
	}

	for _, e := range entries {
		remotePath := path.Join(sc.RemoteRoot, e.Name)
		localPath := path.Join(sc.LocalRoot, e.Name)

		if e.IsDir {
			if err := os.MkdirAll(localPath, 0755); err != nil {
				continue
			}
			continue
		}

		// Check if local version exists and is up to date
		localInfo, err := os.Stat(localPath)
		if err == nil && !localInfo.ModTime().Before(e.ModTime) {
			continue // up to date
		}

		// Download remote file
		reader, err := sc.Backend.OpenRead(remotePath)
		if err != nil {
			continue
		}

		data, err := io.ReadAll(reader)
		if closeErr := reader.Close(); closeErr != nil && err == nil {
			err = closeErr
		}
		if err != nil {
			continue
		}

		if err := os.WriteFile(localPath, data, 0644); err != nil {
			continue
		}
	}
}
