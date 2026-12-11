package storage

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// Stat returns metadata through the same root capability as object operations.
func (b *LocalBackend) Stat(ctx context.Context, key string) (os.FileInfo, error) {
	rel, err := b.relativeKey(key)
	if err != nil {
		return nil, err
	}
	root, err := b.openRoot(ctx, false)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	info, err := root.Stat(rel)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return info, nil
}

// OpenReadFile opens a regular file for HTTP range reads. The caller owns the
// file. Both the open and metadata checks stay under os.Root; a checked absolute
// path must never be reopened with http.ServeFile or os.Open.
func (b *LocalBackend) OpenReadFile(ctx context.Context, key string) (*os.File, error) {
	rel, err := b.relativeKey(key)
	if err != nil {
		return nil, err
	}
	root, err := b.openRoot(ctx, false)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	info, err := root.Stat(rel)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("storage: regular file required: %w", fs.ErrInvalid)
	}
	f, err := root.Open(rel)
	if err != nil {
		return nil, err
	}
	info, err = f.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = fmt.Errorf("storage: regular file required: %w", fs.ErrInvalid)
	}
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// MakeDirectory preserves the HTTP API's recursive MKCOL behavior. A successful
// creation includes syncing the directory and its ancestors. Existing
// directories succeed without changing their permissions.
func (b *LocalBackend) MakeDirectory(ctx context.Context, key string) error {
	rel, err := b.relativeKey(key)
	if err != nil {
		return err
	}
	root, err := b.openRoot(ctx, true)
	if err != nil {
		return err
	}
	defer root.Close()
	if info, err := root.Stat(rel); err == nil {
		if !info.IsDir() {
			return fs.ErrExist
		}
		return ctx.Err()
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := root.MkdirAll(rel, 0700); err != nil {
		return err
	}
	dir, err := root.OpenRoot(rel)
	if err != nil {
		return fmt.Errorf("%w: directory created: %w", ErrDurability, err)
	}
	defer dir.Close()
	if err := b.syncParents(root, dir, rel); err != nil {
		return fmt.Errorf("%w: directory created: %w", ErrDurability, err)
	}
	return nil
}

// RemoveTree implements recursive HTTP deletion without following symlinks out
// of the root. The root itself cannot be deleted. Removing a nonexistent path
// remains an error, allowing HTTP callers to distinguish it from a deletion.
func (b *LocalBackend) RemoveTree(ctx context.Context, key string) error {
	rel, err := b.relativeKey(key)
	if err != nil {
		return err
	}
	if rel == "." {
		return fs.ErrPermission
	}
	root, err := b.openRoot(ctx, false)
	if err != nil {
		return err
	}
	defer root.Close()
	if _, err := root.Stat(rel); err != nil {
		return err
	}
	parentName := filepath.Dir(rel)
	parent, err := root.OpenRoot(parentName)
	if err != nil {
		return err
	}
	defer parent.Close()
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := parent.RemoveAll(filepath.Base(rel)); err != nil {
		return err
	}
	if err := b.syncParents(root, parent, parentName); err != nil {
		return fmt.Errorf("%w: path removed: %w", ErrDurability, err)
	}
	return nil
}
