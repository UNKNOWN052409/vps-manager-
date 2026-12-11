package storage

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestHTTPAccessRejectsEscapingSymlinks(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	file := filepath.Join(outside, "object")
	if err := os.WriteFile(file, []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "escape")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	b := NewLocalBackend(root)
	ctx := context.Background()
	if _, err := b.Stat(ctx, "escape/object"); err == nil {
		t.Fatal("Stat followed an escaping symlink")
	}
	if f, err := b.OpenReadFile(ctx, "escape/object"); err == nil {
		f.Close()
		t.Fatal("OpenReadFile followed an escaping symlink")
	}
	if err := b.MakeDirectory(ctx, "escape/created"); err == nil {
		t.Fatal("MakeDirectory followed an escaping symlink")
	}
	if err := b.RemoveTree(ctx, "escape/object"); err == nil {
		t.Fatal("RemoveTree followed an escaping symlink")
	}
	data, err := os.ReadFile(file)
	if err != nil || string(data) != "outside" {
		t.Fatalf("outside object changed: %q, %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(outside, "created")); !os.IsNotExist(err) {
		t.Fatalf("outside directory created: %v", err)
	}
}

func TestHTTPAccessReadsPinnedFileAfterReplacement(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "object")
	if err := os.WriteFile(file, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	b := NewLocalBackend(root)
	f, err := b.OpenReadFile(context.Background(), "object")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	// The already opened descriptor supplies the content; renaming the pathname
	// cannot make the HTTP layer reopen it as an unchecked absolute path.
	if err := os.WriteFile(filepath.Join(root, "replacement"), []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(root, "replacement"), file); err != nil {
		t.Skipf("open-file replacement unavailable: %v", err)
	}
	data, err := io.ReadAll(f)
	if err != nil || string(data) != "original" {
		t.Fatalf("open file changed after replacement: %q, %v", data, err)
	}
}

func TestHTTPAccessDirectorySyncFailureReportsAppliedMutation(t *testing.T) {
	for _, operation := range []string{"mkdir", "remove"} {
		t.Run(operation, func(t *testing.T) {
			root := t.TempDir()
			b := NewLocalBackend(root)
			b.syncDirectory = func(*os.Root) error { return errors.New("injected directory sync failure") }
			var err error
			switch operation {
			case "mkdir":
				err = b.MakeDirectory(context.Background(), "nested/directory")
				if info, statErr := os.Stat(filepath.Join(root, "nested", "directory")); statErr != nil || !info.IsDir() {
					t.Fatalf("directory was not created: %v", statErr)
				}
			case "remove":
				if writeErr := os.WriteFile(filepath.Join(root, "object"), []byte("old"), 0600); writeErr != nil {
					t.Fatal(writeErr)
				}
				err = b.RemoveTree(context.Background(), "object")
				if _, statErr := os.Stat(filepath.Join(root, "object")); !os.IsNotExist(statErr) {
					t.Fatalf("object still exists: %v", statErr)
				}
			}
			if !errors.Is(err, ErrDurability) {
				t.Fatalf("mutation durability failure lost: %v", err)
			}
		})
	}
}

func TestHTTPAccessRemoveTreeProtectsRootAndExternalChildren(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "tree"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "object"), []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "tree", "link")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	b := NewLocalBackend(root)
	b.syncDirectory = func(*os.Root) error { return nil }
	if err := b.RemoveTree(context.Background(), "."); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("storage root deletion accepted: %v", err)
	}
	if err := b.RemoveTree(context.Background(), "tree"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "tree")); !os.IsNotExist(err) {
		t.Fatalf("tree still exists: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(outside, "object"))
	if err != nil || string(data) != "outside" {
		t.Fatalf("recursive delete changed external child: %q %v", data, err)
	}
}

func TestHTTPAccessCancellationPreventsMutation(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "object"), []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	b := NewLocalBackend(root)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := b.MakeDirectory(ctx, "new"); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled mkdir: %v", err)
	}
	if err := b.RemoveTree(ctx, "object"); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled removal: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "new")); !os.IsNotExist(err) {
		t.Fatalf("canceled mkdir changed state: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(root, "object"))
	if err != nil || string(data) != "original" {
		t.Fatalf("canceled removal changed state: %q %v", data, err)
	}
}
