package filesystem

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAtomicWriter_WriteFile(t *testing.T) {
	dir := t.TempDir()
	aw := NewAtomicWriter()
	path := filepath.Join(dir, "test.txt")

	err := aw.WriteFile(path, []byte("hello atomic"))
	if err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if string(data) != "hello atomic" {
		t.Errorf("expected 'hello atomic', got %q", string(data))
	}
}

func TestAtomicWriter_WriteFile_Overwrite(t *testing.T) {
	dir := t.TempDir()
	aw := NewAtomicWriter()
	path := filepath.Join(dir, "test.txt")

	if err := aw.WriteFile(path, []byte("first")); err != nil {
		t.Fatal(err)
	}
	if err := aw.WriteFile(path, []byte("second")); err != nil {
		t.Fatal(err)
	}

	data, _ := os.ReadFile(path)
	if string(data) != "second" {
		t.Errorf("expected 'second', got %q", string(data))
	}
}

func TestAtomicWriter_WriteFile_ParentDir(t *testing.T) {
	dir := t.TempDir()
	aw := NewAtomicWriter()
	path := filepath.Join(dir, "sub", "nested", "file.txt")

	err := aw.WriteFile(path, []byte("nested"))
	if err != nil {
		t.Fatalf("WriteFile nested: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("expected file to exist: %v", err)
	}
}

func TestAtomicWriter_WriteStream(t *testing.T) {
	dir := t.TempDir()
	aw := NewAtomicWriter()
	path := filepath.Join(dir, "stream.bin")

	r := strings.NewReader("streaming data")
	err := aw.WriteStream(path, r)
	if err != nil {
		t.Fatalf("WriteStream: %v", err)
	}

	data, _ := os.ReadFile(path)
	if string(data) != "streaming data" {
		t.Errorf("expected 'streaming data', got %q", string(data))
	}
}

func TestStreamCopier_Copy(t *testing.T) {
	sc := NewStreamCopier()
	var buf bytes.Buffer
	src := strings.NewReader("hello world")

	n, sum, err := sc.Copy(&buf, src, true)
	if err != nil {
		t.Fatalf("Copy: %v", err)
	}
	if n != 11 {
		t.Errorf("expected 11 bytes, got %d", n)
	}
	if sum == "" {
		t.Error("expected non-empty checksum")
	}
	if buf.String() != "hello world" {
		t.Errorf("expected 'hello world', got %q", buf.String())
	}
}

func TestStreamCopier_Copy_NoChecksum(t *testing.T) {
	sc := NewStreamCopier()
	var buf bytes.Buffer
	src := strings.NewReader("data")

	n, sum, err := sc.Copy(&buf, src, false)
	if err != nil {
		t.Fatalf("Copy: %v", err)
	}
	if n != 4 {
		t.Errorf("expected 4 bytes, got %d", n)
	}
	if sum != "" {
		t.Error("expected empty checksum when computeChecksum=false")
	}
}

func TestRecursiveCopier_CopyFile(t *testing.T) {
	srcDir := t.TempDir()
	dstDir := t.TempDir()
	srcFile := filepath.Join(srcDir, "source.txt")
	if err := os.WriteFile(srcFile, []byte("file content"), 0644); err != nil {
		t.Fatal(err)
	}

	rc := NewRecursiveCopier()
	dstFile := filepath.Join(dstDir, "copied.txt")
	err := rc.Copy(srcFile, dstFile, false)
	if err != nil {
		t.Fatalf("Copy: %v", err)
	}

	data, _ := os.ReadFile(dstFile)
	if string(data) != "file content" {
		t.Errorf("expected 'file content', got %q", string(data))
	}
}

func TestRecursiveCopier_CopyDir(t *testing.T) {
	srcDir := t.TempDir()
	dstDir := t.TempDir()

	// Create source structure
	if err := os.MkdirAll(filepath.Join(srcDir, "sub"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "a.txt"), []byte("A"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "sub", "b.txt"), []byte("B"), 0644); err != nil {
		t.Fatal(err)
	}

	rc := NewRecursiveCopier()
	dstCopy := filepath.Join(dstDir, "copied")
	err := rc.Copy(srcDir, dstCopy, false)
	if err != nil {
		t.Fatalf("Copy: %v", err)
	}

	// Verify
	if _, err := os.Stat(filepath.Join(dstCopy, "a.txt")); err != nil {
		t.Errorf("expected a.txt to exist: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dstCopy, "sub", "b.txt")); err != nil {
		t.Errorf("expected sub/b.txt to exist: %v", err)
	}
}

func TestIntegrityVerifier_SHA256(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "checksum.bin")
	content := []byte("verify me")
	if err := os.WriteFile(path, content, 0644); err != nil {
		t.Fatal(err)
	}

	iv := NewIntegrityVerifier()
	sum, err := iv.SHA256(path)
	if err != nil {
		t.Fatalf("SHA256: %v", err)
	}
	if sum == "" {
		t.Error("expected non-empty checksum")
	}

	// Verify manually
	h := sha256.Sum256(content)
	expected := hex.EncodeToString(h[:])
	if sum != expected {
		t.Errorf("checksum mismatch: got %s, want %s", sum, expected)
	}
}

func TestIntegrityVerifier_Verify(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "verify.bin")
	content := []byte("verify content")
	if err := os.WriteFile(path, content, 0644); err != nil {
		t.Fatal(err)
	}

	iv := NewIntegrityVerifier()
	sum, _ := iv.SHA256(path)

	ok, err := iv.Verify(path, sum)
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if !ok {
		t.Error("expected verification to pass")
	}

	// Tampered file
	if err := os.WriteFile(path, []byte("tampered"), 0644); err != nil {
		t.Fatal(err)
	}
	ok, err = iv.Verify(path, sum)
	if err != nil {
		t.Fatalf("Verify tampered: %v", err)
	}
	if ok {
		t.Error("expected verification to fail for tampered file")
	}
}

func TestIntegrityVerifier_VerifyReader(t *testing.T) {
	iv := NewIntegrityVerifier()
	content := []byte("reader content")
	h := sha256.Sum256(content)
	expected := hex.EncodeToString(h[:])

	ok, err := iv.VerifyReader(bytes.NewReader(content), expected)
	if err != nil {
		t.Fatalf("VerifyReader: %v", err)
	}
	if !ok {
		t.Error("expected verification to pass")
	}

	// Wrong checksum
	ok, err = iv.VerifyReader(bytes.NewReader(content), "badchecksum")
	if err != nil {
		t.Fatalf("VerifyReader bad: %v", err)
	}
	if ok {
		t.Error("expected verification to fail with wrong checksum")
	}
}

func TestFileLocker_LockUnlock(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "lockfile.lock")
	fl := NewFileLocker()

	unlock, err := fl.Lock(path, 0)
	if err != nil {
		t.Fatalf("Lock: %v", err)
	}
	if !fl.IsLocked(path) {
		t.Error("expected path to be locked")
	}
	unlock()
	if fl.IsLocked(path) {
		t.Error("expected path to be unlocked after release")
	}
}

func TestFileLocker_DoubleLock(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "double.lock")
	fl := NewFileLocker()

	unlock, err := fl.Lock(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()

	_, err = fl.Lock(path, 0)
	if err == nil {
		t.Error("expected error on double lock")
	}
}

func TestFileLocker_LockTimeout(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "timeout.lock")
	fl := NewFileLocker()

	unlock, err := fl.Lock(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()

	// This should timeout because the lock is held
	_, err = fl.LockSame(path, 10*time.Millisecond)
	if err == nil {
		t.Error("expected timeout error")
	}
}

func TestPermissionManager_ValidateMode(t *testing.T) {
	pm := NewPermissionManager()
	if err := pm.ValidateMode(0644); err != nil {
		t.Errorf("0644 should be valid: %v", err)
	}
	if err := pm.ValidateMode(0600); err != nil {
		t.Errorf("0600 should be valid: %v", err)
	}
	if err := pm.ValidateMode(0777); err != nil {
		t.Errorf("0777 should be valid: %v", err)
	}
	if err := pm.ValidateMode(0000); err == nil {
		t.Error("0000 should be invalid")
	}
	if err := pm.ValidateMode(01000); err == nil {
		t.Error("01000 should exceed max")
	}
}

func TestPermissionManager_SafeMode(t *testing.T) {
	pm := NewPermissionManager()
	if mode := pm.SafeMode(0000); mode != 0600 {
		t.Errorf("expected 0600, got %o", mode)
	}
	if mode := pm.SafeMode(0777); mode != 0777 {
		t.Errorf("expected 0777, got %o", mode)
	}
	if mode := pm.SafeMode(01000); mode != 0777 {
		t.Errorf("expected 0777, got %o", mode)
	}
}

func TestSafeDeleter_Delete(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "todelete.txt")
	if err := os.WriteFile(path, []byte("delete me"), 0644); err != nil {
		t.Fatal(err)
	}

	sd := NewSafeDeleter("")
	if err := sd.Delete(path); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("expected file to be deleted")
	}
}

func TestSafeDeleter_Trash(t *testing.T) {
	dir := t.TempDir()
	trashDir := filepath.Join(dir, "trash")
	src := filepath.Join(dir, "totrash.txt")
	if err := os.WriteFile(src, []byte("trash me"), 0644); err != nil {
		t.Fatal(err)
	}

	sd := NewSafeDeleter(trashDir)
	if err := sd.Delete(src); err != nil {
		t.Fatalf("Delete with trash: %v", err)
	}

	// File should be in trash
	trashFile := filepath.Join(trashDir, "totrash.txt")
	if _, err := os.Stat(trashFile); err != nil {
		t.Errorf("expected file in trash: %v", err)
	}
}

func TestTempWorkspace_Basic(t *testing.T) {
	dir := t.TempDir()
	tw := NewTempWorkspace(dir)

	path, cleanup, err := tw.Create("testws")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if path == "" {
		t.Error("expected non-empty path")
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("expected workspace dir to exist: %v", err)
	}

	if err := os.WriteFile(filepath.Join(path, "work.txt"), []byte("work"), 0644); err != nil {
		t.Fatal(err)
	}

	cleanup()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("expected workspace to be cleaned up")
	}
}

func TestTempWorkspace_Cleanup(t *testing.T) {
	dir := t.TempDir()
	tw := NewTempWorkspace(dir)

	_, cleanup1, _ := tw.Create("ws1")
	_, _, _ = tw.Create("ws2")
	cleanup1()

	tw.Cleanup()
}

func TestDirectoryWatcher_Basic(t *testing.T) {
	dir := t.TempDir()
	dw := NewDirectoryWatcher(50 * time.Millisecond)

	events := make(chan WatcherEvent, 10)
	dw.Watch(dir, func(event WatcherEvent) {
		events <- event
	})
	dw.Start()
	defer dw.Stop()

	// Wait for first poll to complete before creating file
	time.Sleep(100 * time.Millisecond)

	// Create a file
	testFile := filepath.Join(dir, "newfile.txt")
	if err := os.WriteFile(testFile, []byte("hello"), 0644); err != nil {
		t.Fatal(err)
	}

	select {
	case evt := <-events:
		if evt.Op != WatcherCreate && evt.Op != WatcherWrite {
			t.Errorf("expected CREATE or WRITE event, got %v", evt.Op)
		}
	case <-time.After(2 * time.Second):
		t.Error("timeout waiting for create event")
	}

	// Modify the file
	if err := os.WriteFile(testFile, []byte("modified"), 0644); err != nil {
		t.Fatal(err)
	}

	select {
	case evt := <-events:
		if evt.Op != WatcherWrite {
			t.Errorf("expected WRITE event, got %v", evt.Op)
		}
	case <-time.After(2 * time.Second):
		t.Error("timeout waiting for write event")
	}

	// Delete the file
	if err := os.Remove(testFile); err != nil {
		t.Fatal(err)
	}

	select {
	case evt := <-events:
		if evt.Op != WatcherRemove {
			t.Errorf("expected REMOVE event, got %v", evt.Op)
		}
	case <-time.After(time.Second):
		t.Error("timeout waiting for remove event")
	}
}

func TestDirectoryWatcher_Unwatch(t *testing.T) {
	dir := t.TempDir()
	dw := NewDirectoryWatcher(10 * time.Millisecond)
	dw.Watch(dir, func(event WatcherEvent) {})
	dw.Unwatch(dir)

	// Should not crash
	if err := os.WriteFile(filepath.Join(dir, "test.txt"), []byte("test"), 0644); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
}

func TestNoopSnapshotHook(t *testing.T) {
	h := NoopSnapshotHook{}
	if err := h.BeforeDelete("/test"); err != nil {
		t.Errorf("BeforeDelete: %v", err)
	}
	if err := h.AfterDelete("/test"); err != nil {
		t.Errorf("AfterDelete: %v", err)
	}
	if err := h.BeforeWrite("/test"); err != nil {
		t.Errorf("BeforeWrite: %v", err)
	}
	if err := h.AfterWrite("/test"); err != nil {
		t.Errorf("AfterWrite: %v", err)
	}
}

func TestSortHelpers(t *testing.T) {
	infos := []FileInfo{
		{Name: "z", Size: 100, ModTime: time.Now()},
		{Name: "a", Size: 50, ModTime: time.Now().Add(-time.Hour)},
		{Name: "m", Size: 200, ModTime: time.Now().Add(-time.Minute)},
	}

	SortByName(infos)
	if infos[0].Name != "a" || infos[1].Name != "m" || infos[2].Name != "z" {
		t.Errorf("unexpected sort order: %+v", infos)
	}

	_ = SortBySize
	_ = SortByModTime
}

func BenchmarkStreamCopier(b *testing.B) {
	sc := NewStreamCopier()
	data := bytes.Repeat([]byte("A"), 1<<20) // 1MB
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		var buf bytes.Buffer
		sc.Copy(&buf, bytes.NewReader(data), false)
	}
}

func BenchmarkIntegrityVerifier(b *testing.B) {
	dir := b.TempDir()
	path := filepath.Join(dir, "bench.bin")
	content := bytes.Repeat([]byte("B"), 1<<20)
	if err := os.WriteFile(path, content, 0644); err != nil {
		b.Fatal(err)
	}
	iv := NewIntegrityVerifier()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		iv.SHA256(path)
	}
}

func BenchmarkAtomicWriter(b *testing.B) {
	dir := b.TempDir()
	aw := NewAtomicWriter()
	data := []byte("benchmark data")
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		path := filepath.Join(dir, "bench.txt")
		aw.WriteFile(path, data)
	}
}

// Helper: write the lock file first to test Lock timeout
func (fl *FileLocker) LockSame(path string, timeout time.Duration) (func(), error) {
	return fl.Lock(path, timeout)
}
