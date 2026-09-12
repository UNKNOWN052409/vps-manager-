package identity

import (
	"os"
	"path/filepath"
	"testing"
)

func TestGenerate(t *testing.T) {
	store := NewFileStore(t.TempDir())
	m := NewManager(store)

	id, err := m.Generate()
	if err != nil {
		t.Fatalf("Generate failed: %v", err)
	}
	if id.NodeID == "" {
		t.Error("expected non-empty NodeID")
	}
	if id.PublicKey == nil {
		t.Error("expected non-nil PublicKey")
	}
	if id.CreatedAt.IsZero() {
		t.Error("expected non-zero CreatedAt")
	}
}

func TestLoadSave(t *testing.T) {
	dir := t.TempDir()
	store := NewFileStore(dir)
	m := NewManager(store)

	original, err := m.Generate()
	if err != nil {
		t.Fatalf("Generate failed: %v", err)
	}

	// Create new manager with same store and load
	m2 := NewManager(store)
	loaded, err := m2.Load()
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if loaded.NodeID != original.NodeID {
		t.Errorf("NodeID mismatch: %s != %s", loaded.NodeID, original.NodeID)
	}
}

func TestSignVerify(t *testing.T) {
	m := NewManager(NewFileStore(t.TempDir()))
	_, err := m.Generate()
	if err != nil {
		t.Fatalf("Generate failed: %v", err)
	}

	data := []byte("hello fabric runtime")
	sig, err := m.Sign(data)
	if err != nil {
		t.Fatalf("Sign failed: %v", err)
	}
	if len(sig) != 64 {
		t.Errorf("expected 64-byte signature, got %d", len(sig))
	}

	if !m.Verify(data, sig) {
		t.Error("Verify should succeed")
	}

	if m.Verify([]byte("tampered data"), sig) {
		t.Error("Verify should fail for tampered data")
	}

	if m.Verify(data, []byte("invalid")) {
		t.Error("Verify should fail for invalid sig")
	}
}

func TestRotate(t *testing.T) {
	m := NewManager(NewFileStore(t.TempDir()))
	original, err := m.Generate()
	if err != nil {
		t.Fatalf("Generate failed: %v", err)
	}

	if err := m.Rotate(); err != nil {
		t.Fatalf("Rotate failed: %v", err)
	}

	newID := m.Identity()
	if newID.NodeID == original.NodeID {
		t.Error("NodeID should change after rotation")
	}
}

func TestNoStoreGenerates(t *testing.T) {
	m := NewManager(nil)
	id, err := m.Generate()
	if err != nil {
		t.Fatalf("Generate (no store) failed: %v", err)
	}
	if id.NodeID == "" {
		t.Error("expected NodeID even without store")
	}
}

func TestLoadWithoutStore(t *testing.T) {
	m := NewManager(nil)
	_, err := m.Load()
	if err == nil {
		t.Error("expected error when loading without store")
	}
}

func TestFileStore(t *testing.T) {
	dir := t.TempDir()
	store := NewFileStore(dir)

	// Write and read identity
	id := &Identity{NodeID: "test-node"}
	if err := store.WriteIdentity(id); err != nil {
		t.Fatalf("WriteIdentity failed: %v", err)
	}

	loaded, err := store.ReadIdentity()
	if err != nil {
		t.Fatalf("ReadIdentity failed: %v", err)
	}
	if loaded.NodeID != "test-node" {
		t.Errorf("NodeID mismatch: %s != test-node", loaded.NodeID)
	}

	// Write and read key
	keyData := []byte("test-key-data")
	if err := store.WriteKey(keyData); err != nil {
		t.Fatalf("WriteKey failed: %v", err)
	}

	readKey, err := store.ReadKey()
	if err != nil {
		t.Fatalf("ReadKey failed: %v", err)
	}
	if string(readKey) != string(keyData) {
		t.Error("key data mismatch")
	}

	// Check file permissions (best-effort on Windows)
	info, err := os.Stat(filepath.Join(dir, "identity.json"))
	if err == nil {
		perm := info.Mode().Perm()
		if perm != 0600 && perm != 0666 {
			t.Errorf("expected 0600 or 0666 permissions, got %o", perm)
		}
	}
}
