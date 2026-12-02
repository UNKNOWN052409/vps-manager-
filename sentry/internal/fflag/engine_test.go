package fflag

import (
	"context"
	"testing"
)

// TestCompileCheck ensures the fflag package compiles.
func TestCompileCheck(t *testing.T) {
	// Need a Store to create an Engine
	var s Store
	_ = s
}

// mockStore implements Store for testing.
type mockStore struct {
	flags map[string]*Flag
}

func newMockStore() *mockStore {
	return &mockStore{flags: make(map[string]*Flag)}
}

func (m *mockStore) GetFlag(name string) (*Flag, error) {
	f, ok := m.flags[name]
	if !ok {
		return nil, nil
	}
	return f, nil
}

func (m *mockStore) SetFlag(f *Flag) error {
	m.flags[f.Name] = f
	return nil
}

func (m *mockStore) DeleteFlag(name string) error {
	delete(m.flags, name)
	return nil
}

func (m *mockStore) ListFlags() ([]*Flag, error) {
	var out []*Flag
	for _, f := range m.flags {
		out = append(out, f)
	}
	return out, nil
}

func (m *mockStore) Watch(ctx context.Context) <-chan FlagChange {
	return make(chan FlagChange)
}

func TestEngine_NewAndEnabled(t *testing.T) {
	e := NewEngine(newMockStore())
	e.SetFlag(&Flag{Name: "test-flag", Enabled: true})

	if !e.IsEnabled(context.Background(), "test-flag", nil) {
		t.Error("expected test-flag to be enabled")
	}
}

func TestEngine_UnknownFlag(t *testing.T) {
	e := NewEngine(newMockStore())
	if e.IsEnabled(context.Background(), "unknown", nil) {
		t.Error("expected unknown flag to be disabled")
	}
}

func TestEngine_ListFlags(t *testing.T) {
	e := NewEngine(newMockStore())
	e.SetFlag(&Flag{Name: "flag-a", Enabled: true})
	e.SetFlag(&Flag{Name: "flag-b", Enabled: false})

	flags := e.ListFlags()
	if len(flags) != 2 {
		t.Errorf("expected 2 flags, got %d", len(flags))
	}
}

func TestEngine_DeleteFlag(t *testing.T) {
	e := NewEngine(newMockStore())
	e.SetFlag(&Flag{Name: "delete-me", Enabled: true})
	e.DeleteFlag("delete-me")

	if e.IsEnabled(context.Background(), "delete-me", nil) {
		t.Error("expected flag to be deleted")
	}
}
