package secrets

import (
	"context"
	"os"
	"testing"
)

// testBackend is a simple in-memory backend for testing.
type testBackend struct {
	data map[string][]byte
}

func newTestBackend() *testBackend {
	return &testBackend{data: make(map[string][]byte)}
}

func (b *testBackend) Get(ctx context.Context, key string) (*Secret, error) {
	v, ok := b.data[key]
	if !ok {
		return nil, os.ErrNotExist
	}
	return &Secret{ID: key, Value: v, Version: 1}, nil
}

func (b *testBackend) Set(ctx context.Context, key string, value []byte) error {
	b.data[key] = value
	return nil
}

func (b *testBackend) Delete(ctx context.Context, key string) error {
	delete(b.data, key)
	return nil
}

func (b *testBackend) List(ctx context.Context) ([]string, error) {
	var keys []string
	for k := range b.data {
		keys = append(keys, k)
	}
	return keys, nil
}

func TestNewManager(t *testing.T) {
	m := NewManager()
	if m == nil {
		t.Fatal("expected non-nil manager")
	}
}

func TestManager_GetSet(t *testing.T) {
	m := NewManager()
	b := newTestBackend()
	m.RegisterBackend(100, b)

	ctx := context.Background()

	err := m.Set(ctx, "mykey", []byte("myvalue"))
	if err != nil {
		t.Fatalf("Set failed: %v", err)
	}

	val, err := m.Get(ctx, "mykey")
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}
	if string(val) != "myvalue" {
		t.Errorf("expected 'myvalue', got %q", string(val))
	}
}

func TestManager_GetString(t *testing.T) {
	m := NewManager()
	b := newTestBackend()
	m.RegisterBackend(100, b)

	ctx := context.Background()
	m.Set(ctx, "strkey", []byte("string-value"))

	s, err := m.GetString(ctx, "strkey")
	if err != nil {
		t.Fatalf("GetString failed: %v", err)
	}
	if s != "string-value" {
		t.Errorf("expected 'string-value', got %q", s)
	}
}

func TestManager_Delete(t *testing.T) {
	m := NewManager()
	b := newTestBackend()
	m.RegisterBackend(100, b)

	ctx := context.Background()
	m.Set(ctx, "delete-key", []byte("value"))
	m.Delete(ctx, "delete-key")

	_, err := m.Get(ctx, "delete-key")
	if err == nil {
		t.Error("expected error after deleting key")
	}
}

func TestManager_MultiBackend(t *testing.T) {
	m := NewManager()
	b1 := newTestBackend()
	b2 := newTestBackend()

	m.RegisterBackend(100, b1)
	m.RegisterBackend(50, b2)

	ctx := context.Background()

	// Write to both backends
	m.Set(ctx, "multi-key", []byte("multi-value"))

	// Should resolve from b1 (higher priority)
	val, err := m.Get(ctx, "multi-key")
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}
	if string(val) != "multi-value" {
		t.Errorf("expected 'multi-value', got %q", string(val))
	}
}

func TestManager_Rotate(t *testing.T) {
	m := NewManager()
	b := newTestBackend()
	m.RegisterBackend(100, b)

	ctx := context.Background()
	m.Set(ctx, "rotate-key", []byte("old-value"))

	newVal, err := m.Rotate(ctx, "rotate-key")
	if err != nil {
		t.Fatalf("Rotate failed: %v", err)
	}
	if len(newVal) == 0 {
		t.Error("expected non-empty rotated value")
	}

	// Old value should be gone
	val, _ := m.Get(ctx, "rotate-key")
	if string(val) == "old-value" {
		t.Error("expected rotated value to differ from old value")
	}
	_ = val
}

func TestManager_BackendPriority(t *testing.T) {
	m := NewManager()
	low := newTestBackend()
	high := newTestBackend()

	m.RegisterBackend(10, low)
	m.RegisterBackend(100, high)

	ctx := context.Background()

	// Only set on the low-priority backend
	low.Set(ctx, "key1", []byte("from-low"))

	// Get should still find it
	val, err := m.Get(ctx, "key1")
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}
	if string(val) != "from-low" {
		t.Errorf("expected 'from-low', got %q", string(val))
	}
}

func TestEnvBackend_KeyToEnv(t *testing.T) {
	tests := []struct {
		key string
		env string
	}{
		{KeyAuthToken, "NEXUS_AUTH_TOKEN"},
		{"custom-key", "FABRIC_SECRET_custom-key"},
	}
	for _, tt := range tests {
		got := keyToEnv(tt.key)
		if got != tt.env {
			t.Errorf("keyToEnv(%q) = %q, want %q", tt.key, got, tt.env)
		}
	}
}
