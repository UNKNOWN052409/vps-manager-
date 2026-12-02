// Package filesystem provides file management operations: read, write,
// delete, mkdir, listing, and streaming transfers. All file operations
// go through this service for consistent security validation.
package filesystem

import (
	"context"
	"io"
	"os"
	"time"
)

// Service is the central filesystem interface.
type Service interface {
	// Read reads a file and returns its contents.
	Read(ctx context.Context, path string, opts ReadOptions) (*File, error)

	// Write writes data to a file.
	Write(ctx context.Context, path string, data []byte, opts WriteOptions) (*WriteResult, error)

	// WriteStream writes data from a reader to a file.
	WriteStream(ctx context.Context, path string, reader io.Reader, opts WriteOptions) (*WriteResult, error)

	// Delete removes a file.
	Delete(ctx context.Context, path string) error

	// Mkdir creates a directory.
	Mkdir(ctx context.Context, path string, opts MkdirOptions) error

	// Stat returns file metadata.
	Stat(ctx context.Context, path string) (*FileInfo, error)

	// List returns directory contents.
	List(ctx context.Context, dir string) ([]FileInfo, error)

	// Exists checks if a path exists.
	Exists(ctx context.Context, path string) (bool, error)
}

// File holds file content and metadata.
type File struct {
	Data     []byte    `json:"data,omitempty"`
	Info     FileInfo  `json:"info"`
	Encoding string    `json:"encoding,omitempty"` // "base64" if binary
}

// FileInfo holds file metadata.
type FileInfo struct {
	Name    string    `json:"name"`
	Size    int64     `json:"size"`
	IsDir   bool      `json:"is_dir"`
	Mode    os.FileMode `json:"mode"`
	ModTime time.Time `json:"mod_time"`
	Owner   string    `json:"owner,omitempty"`
	Group   string    `json:"group,omitempty"`
}

// WriteResult describes the outcome of a write operation.
type WriteResult struct {
	Path      string `json:"path"`
	BytesWritten int64 `json:"bytes_written"`
	SHA256    string `json:"sha256,omitempty"`
}

// ReadOptions configures file reads.
type ReadOptions struct {
	Offset   int64  // read from offset
	Limit    int64  // max bytes to read (0 = no limit)
	MaxBytes int64  // absolute max (0 = use default)
	SHA256   string // verify checksum if set
}

// WriteOptions configures file writes.
type WriteOptions struct {
	Mode   os.FileMode // file mode (default 0644)
	Mkdir  bool        // create parent directories
	Atomic bool        // atomic write via temp + rename
	SHA256 string      // expected checksum (verify before write)
}

// MkdirOptions configures directory creation.
type MkdirOptions struct {
	Mode os.FileMode // directory mode (default 0755)
	All  bool        // create all parents (mkdir -p)
}

// PathValidator validates file paths for security.
type PathValidator interface {
	// IsAbsolute checks that a path is absolute.
	IsAbsolute(path string) bool

	// IsSafe checks that a path doesn't contain traversal or injection.
	IsSafe(path string) bool

	// Clean returns a cleaned version of the path.
	Clean(path string) string

	// IsUnderRoot checks that a path is under the given root.
	IsUnderRoot(path, root string) bool
}

// ChunkWriter handles chunked file writes (large file transfers).
type ChunkWriter interface {
	// WriteChunk writes a chunk of data.
	WriteChunk(ctx context.Context, path, transferID string, index, total int, data []byte, opts WriteOptions) (*WriteResult, error)

	// ChunkSize returns the recommended chunk size.
	ChunkSize() int

	// MaxFileSize returns the maximum file size allowed.
	MaxFileSize() int64
}
