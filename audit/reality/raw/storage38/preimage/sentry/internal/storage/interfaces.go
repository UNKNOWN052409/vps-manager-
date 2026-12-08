// Package storage provides storage abstraction — a unified interface for
// different storage backends. Supports local filesystem today with future:
// WebDAV, S3, NFS, distributed object store, memory-mapped storage.
package storage

import (
	"context"
	"io"
	"time"
)

// DriverType identifies the storage backend.
type DriverType string

const (
	DriverLocal   DriverType = "local"    // local filesystem
	DriverWebDAV  DriverType = "webdav"   // WebDAV server
	DriverMemory  DriverType = "memory"   // in-memory (testing)
	DriverS3      DriverType = "s3"       // S3-compatible (future)
	DriverNFS     DriverType = "nfs"      // NFS mount (future)
	DriverDistrib DriverType = "distributed" // distributed object store (future)
)

// Backend is a storage backend.
type Backend interface {
	// Driver returns the driver type.
	Driver() DriverType

	// Get retrieves a stored object.
	Get(ctx context.Context, key string) ([]byte, error)

	// GetStream retrieves an object as a reader.
	GetStream(ctx context.Context, key string) (io.ReadCloser, error)

	// Put stores an object.
	Put(ctx context.Context, key string, data []byte) error

	// PutStream stores an object from a reader.
	PutStream(ctx context.Context, key string, reader io.Reader) error

	// Delete removes an object.
	Delete(ctx context.Context, key string) error

	// Exists checks if an object exists.
	Exists(ctx context.Context, key string) (bool, error)

	// List returns objects under a prefix.
	List(ctx context.Context, prefix string) ([]ObjectInfo, error)

	// Close shuts down the backend.
	Close() error
}

// ObjectInfo describes a stored object.
type ObjectInfo struct {
	Key       string    `json:"key"`
	Size      int64     `json:"size"`
	ModTime   time.Time `json:"mod_time"`
	IsDir     bool      `json:"is_dir"`
	ETag      string    `json:"etag,omitempty"`
}

// Manager controls multiple storage backends.
type Manager interface {
	// Mount adds a storage backend at the given mount point.
	Mount(mountPoint string, backend Backend) error

	// Unmount removes a storage backend.
	Unmount(mountPoint string) error

	// Backend returns the backend for a given path.
	Backend(path string) (Backend, string, error)

	// Get retrieves data from the appropriate backend.
	Get(ctx context.Context, path string) ([]byte, error)

	// Put stores data to the appropriate backend.
	Put(ctx context.Context, path string, data []byte) error

	// List returns all mounted backends.
	List() []MountInfo
}

// MountInfo describes a mounted storage backend.
type MountInfo struct {
	MountPoint string    `json:"mount_point"`
	Driver     DriverType `json:"driver"`
	Backend    Backend    `json:"-"`
}

// Server provides an HTTP server exposing storage backends (WebDAV-compatible).
type Server interface {
	// Start begins serving HTTP requests.
	Start(ctx context.Context, addr string, tlsEnabled bool) error

	// Stop gracefully shuts down the server.
	Stop(ctx context.Context) error

	// Addr returns the server's listen address.
	Addr() string

	// MountHandler registers a storage backend at a URL path.
	MountHandler(path string, backend Backend)
}
