package storage

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

const storageTempPrefix = ".storage38-"

// ErrDurability means a write was published, but persistence of its directory
// entries could not be confirmed. The caller must not assume the old object
// survived or retry as though the write had no effect.
var ErrDurability = errors.New("storage: directory durability not confirmed")

// LocalBackendOptions configures the local filesystem's durability contract.
type LocalBackendOptions struct {
	// UnsafeSkipDirectorySync explicitly allows writes without syncing directory
	// entries. Use only when the filesystem does not support directory Sync and
	// the caller accepts losing acknowledged writes after a crash. File Sync,
	// copy errors, cancellation and containment checks still apply.
	UnsafeSkipDirectorySync bool
}

// NewLocalBackendWithOptions creates a backend with explicit durability options.
// The zero options value requires directory sync and fails closed on errors,
// including unsupported directory sync on some operating systems/filesystems.
// New files/directories use 0600/0700; replacement preserves object permissions.
// Names starting with .storage38- are reserved in every path component.
func NewLocalBackendWithOptions(rootPath string, options LocalBackendOptions) *LocalBackend {
	return &LocalBackend{
		rootPath:          rootPath,
		skipDirectorySync: options.UnsafeSkipDirectorySync,
	}
}

// syncParents persists the publication and any newly created directory entries
// inside the root. It uses the already opened parent for the commit directory,
// and root capabilities for ancestors, never an unchecked absolute path.
func (b *LocalBackend) syncParents(root, parent *os.Root, dir string) error {
	if b.skipDirectorySync {
		return nil
	}
	syncDirectory := b.syncDirectory
	if syncDirectory == nil {
		syncDirectory = syncStorageDirectory
	}
	if err := syncDirectory(parent); err != nil {
		return fmt.Errorf("sync directory %q: %w", dir, err)
	}
	for dir != "." {
		dir = filepath.Dir(dir)
		ancestor, err := root.OpenRoot(dir)
		if err != nil {
			return fmt.Errorf("open ancestor %q: %w", dir, err)
		}
		syncErr := syncDirectory(ancestor)
		closeErr := ancestor.Close()
		if syncErr != nil {
			return fmt.Errorf("sync ancestor %q: %w", dir, syncErr)
		}
		if closeErr != nil {
			return fmt.Errorf("close ancestor %q: %w", dir, closeErr)
		}
	}
	return nil
}

// syncStoragePathAncestors persists newly created configured-root entries. The
// configured root path is trusted configuration; object keys never reach this
// path-based helper.
func syncStoragePathAncestors(rootPath string) error {
	path, err := filepath.Abs(rootPath)
	if err != nil {
		return err
	}
	for path = filepath.Dir(path); ; path = filepath.Dir(path) {
		if err := syncStorageDirectoryPath(path); err != nil {
			return fmt.Errorf("sync %q: %w", path, err)
		}
		parent := filepath.Dir(path)
		if parent == path {
			return nil
		}
	}
}
