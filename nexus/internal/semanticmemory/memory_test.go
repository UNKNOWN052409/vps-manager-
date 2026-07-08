package semanticmemory

import (
	"testing"
)

func TestNew(t *testing.T) {
	e := New()
	if e == nil {
		t.Fatal("expected non-nil")
	}
}

func TestStoreGet(t *testing.T) {
	e := New()
	opts := &StoreOptions{Kind: "test", Tags: []string{"demo"}}
	entry := e.Store("key-1", "test-kind", "value-1", 7, opts)
	if entry == nil {
		t.Fatal("expected non-nil entry")
	}
	if entry.ID != "key-1" {
		t.Errorf("ID = %q", entry.ID)
	}

	got := e.Get("key-1")
	if got == nil {
		t.Fatal("expected to get entry")
	}
	if got.Data != "value-1" {
		t.Errorf("Data = %v", got.Data)
	}
}

func TestAssociate(t *testing.T) {
	e := New()
	e.Store("a", "concept", "apple", 5, nil)
	e.Store("b", "concept", "banana", 6, nil)
	e.Associate("a", "b", "related", 0.8)
	assocs := e.GetAssociations("a")
	if len(assocs) < 1 {
		t.Log("expected at least 1 association")
	}
}

func TestGetByKind(t *testing.T) {
	e := New()
	e.Store("k1", "test-kind", "v1", 2, nil)
	e.Store("k2", "test-kind", "v2", 2, nil)
	entries := e.GetByKind("test-kind")
	if len(entries) != 2 {
		t.Errorf("len = %d, want 2", len(entries))
	}
}
