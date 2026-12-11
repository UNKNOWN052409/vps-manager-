package storage

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestPutStreamReportsPublishedObjectWhenDirectorySyncFails(t *testing.T) {
	root := t.TempDir()
	b := NewLocalBackend(root)
	syncFailure := errors.New("directory sync failed")
	b.syncDirectory = func(*os.Root) error { return syncFailure }

	err := b.Put(context.Background(), "object", []byte("published"))
	if !errors.Is(err, ErrDurability) || !errors.Is(err, syncFailure) {
		t.Fatalf("Put error = %v, want durability and sync errors", err)
	}
	got, readErr := os.ReadFile(filepath.Join(root, "object"))
	if readErr != nil || string(got) != "published" {
		t.Fatalf("published object = %q, read error = %v", got, readErr)
	}
}

func TestPutStreamSyncsPublicationAndAncestors(t *testing.T) {
	root := t.TempDir()
	b := NewLocalBackend(root)
	var synced int
	b.syncDirectory = func(dir *os.Root) error {
		synced++
		return nil
	}

	if err := b.Put(context.Background(), "first/second/object", []byte("data")); err != nil {
		t.Fatal(err)
	}
	if synced != 3 {
		t.Fatalf("synced %d directories, want containing directory and two ancestors", synced)
	}
}

func TestPutStreamRejectsAndHidesReservedStagingNames(t *testing.T) {
	root := t.TempDir()
	b := NewLocalBackend(root)
	for _, key := range []string{".storage38-forged", "nested/.STORAGE38-forged"} {
		if err := b.Put(context.Background(), key, []byte("data")); err == nil {
			t.Errorf("Put(%q) accepted a reserved staging name", key)
		}
	}
	if err := os.WriteFile(filepath.Join(root, storageTempPrefix+"in-progress"), []byte("partial"), 0600); err != nil {
		t.Fatal(err)
	}
	objects, err := b.List(context.Background(), ".")
	if err != nil {
		t.Fatal(err)
	}
	for _, object := range objects {
		if strings.HasPrefix(strings.ToLower(filepath.Base(object.Key)), storageTempPrefix) {
			t.Fatalf("list exposed an internal staging file: %q", object.Key)
		}
	}
}

func TestNewObjectsUsePrivatePermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission bits are not enforced consistently on Windows")
	}
	root := filepath.Join(t.TempDir(), "private-root")
	b := NewLocalBackend(root)
	if err := b.Put(context.Background(), "private/object", []byte("data")); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]os.FileMode{
		root:                                     0700,
		filepath.Join(root, "private"):           0700,
		filepath.Join(root, "private", "object"): 0600,
	} {
		info, err := os.Stat(name)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != want {
			t.Errorf("permissions for %q = %#o, want %#o", name, got, want)
		}
	}
}

func TestUnsafeSkipDirectorySyncIsExplicit(t *testing.T) {
	root := t.TempDir()
	b := NewLocalBackendWithOptions(root, LocalBackendOptions{UnsafeSkipDirectorySync: true})
	b.syncDirectory = func(*os.Root) error {
		t.Fatal("directory sync called despite explicit unsafe option")
		return nil
	}
	if err := b.Put(context.Background(), "object", []byte("data")); err != nil {
		t.Fatal(err)
	}
}
