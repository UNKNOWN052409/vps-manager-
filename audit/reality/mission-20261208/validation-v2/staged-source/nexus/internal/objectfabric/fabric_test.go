package objectfabric

import (
	"testing"
)

func TestNewFabric(t *testing.T) {
	f := NewFabric()
	if f == nil {
		t.Fatal("expected non-nil")
	}
}

func TestNewMemoryBackend(t *testing.T) {
	b := NewMemoryBackend()
	if b == nil {
		t.Fatal("expected non-nil")
	}
}

func TestMemoryBackendStoreLoad(t *testing.T) {
	b := NewMemoryBackend()
	err := b.Store("key-1", []byte("value-1"))
	if err != nil {
		t.Fatalf("Store: %v", err)
	}
	data, err := b.Load("key-1")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if string(data) != "value-1" {
		t.Errorf("data = %q", string(data))
	}
}

func TestMemoryBackendDelete(t *testing.T) {
	b := NewMemoryBackend()
	if err := b.Store("key-2", []byte("v2")); err != nil {
		t.Fatalf("Store: %v", err)
	}
	err := b.Delete("key-2")
	if err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if b.Exists("key-2") {
		t.Error("expected key to be deleted")
	}
}

func TestStoredObject(t *testing.T) {
	obj := StoredObject{Key: "obj-1", State: "active"}
	if obj.Key != "obj-1" {
		t.Errorf("Key = %q", obj.Key)
	}
}
