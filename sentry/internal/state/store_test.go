package state

import (
	"context"
	"testing"
)

// TestCompileCheck ensures the state package compiles.
func TestCompileCheck(t *testing.T) {
	s := NewStore(t.TempDir())
	if s == nil {
		t.Fatal("expected non-nil store")
	}
}

func TestStore_SetGet(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)
	ctx := context.Background()

	err := s.Set(ctx, "test-key", []byte("test-value"))
	if err != nil {
		t.Fatalf("Set failed: %v", err)
	}

	entry, err := s.Get(ctx, "test-key")
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}
	if string(entry.Value) != "test-value" {
		t.Errorf("expected 'test-value', got %q", string(entry.Value))
	}
}

func TestStore_GetNonExistent(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)
	ctx := context.Background()

	_, err := s.Get(ctx, "nonexistent")
	if err == nil {
		t.Error("expected error for non-existent key")
	}
}

func TestStore_Delete(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)
	ctx := context.Background()

	s.Set(ctx, "delete-me", []byte("value"))
	err := s.Delete(ctx, "delete-me")
	if err != nil {
		t.Fatalf("Delete failed: %v", err)
	}

	_, err = s.Get(ctx, "delete-me")
	if err == nil {
		t.Error("expected key to be deleted")
	}
}

func TestStore_List(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)
	ctx := context.Background()

	s.Set(ctx, "a", []byte("1"))
	s.Set(ctx, "b", []byte("2"))
	s.Set(ctx, "c", []byte("3"))

	keys, err := s.List(ctx, "")
	if err != nil {
		t.Fatalf("List failed: %v", err)
	}
	if len(keys) != 3 {
		t.Errorf("expected 3 keys, got %d", len(keys))
	}
}
