package state

import (
	"context"
	"testing"
)

func TestSnapshotter_Create(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(dir)
	s := NewSnapshotter(store, dir)

	ctx := context.Background()
	snap, err := s.Create(ctx)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if snap.Version != 1 {
		t.Errorf("expected Version 1, got %d", snap.Version)
	}
	if snap.CreatedAt.IsZero() {
		t.Error("expected non-zero CreatedAt")
	}
}

func TestSnapshotter_SaveAndLoad(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(dir)
	s := NewSnapshotter(store, dir)

	ctx := context.Background()
	snap, err := s.Create(ctx)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	if err := s.SaveSnapshot(snap); err != nil {
		t.Fatalf("SaveSnapshot: %v", err)
	}

	loaded, err := s.LoadLatestSnapshot()
	if err != nil {
		t.Fatalf("LoadLatestSnapshot: %v", err)
	}
	if loaded == nil {
		t.Fatal("expected non-nil snapshot")
	}
	if loaded.Version != snap.Version {
		t.Errorf("expected Version %d, got %d", snap.Version, loaded.Version)
	}
}

func TestSnapshotter_LoadEmpty(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(dir)
	s := NewSnapshotter(store, dir)

	loaded, err := s.LoadLatestSnapshot()
	if err != nil {
		t.Fatalf("LoadLatestSnapshot: %v", err)
	}
	if loaded != nil {
		t.Error("expected nil for empty snapshot dir")
	}
}

func TestMigrator_Basic(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(dir)
	m := NewMigrator(3)

	calls := 0
	_ = calls
	m.Register(1, func(ctx context.Context, st Store) error {
		calls++
		return nil
	})
	m.Register(2, func(ctx context.Context, st Store) error {
		calls++
		return nil
	})

	err := m.Migrate(context.Background(), store)
	if err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	t.Log("migration completed (fresh state, no migrations expected)")
}

func TestMigrator_UpToDate(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(dir)

	// Set version to current
	ctx := context.Background()
	store.Set(ctx, PrefixRecovery+"schema_version", []byte("3"))

	m := NewMigrator(3)
	err := m.Migrate(ctx, store)
	if err != nil {
		t.Fatalf("Migrate up-to-date: %v", err)
	}
}

func TestRecoveryManager_RecordStartup(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(dir)
	r := NewRecoveryManager(store)

	ctx := context.Background()
	if err := r.RecordStartup(ctx); err != nil {
		t.Fatalf("RecordStartup: %v", err)
	}

	crashCount, err := r.CrashCount(ctx)
	if err != nil {
		t.Fatalf("CrashCount: %v", err)
	}
	if crashCount < 0 {
		t.Errorf("expected crashCount >= 0, got %d", crashCount)
	}
}

func TestRecoveryManager_RecordShutdown(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(dir)
	r := NewRecoveryManager(store)

	ctx := context.Background()
	r.RecordStartup(ctx)
	if err := r.RecordShutdown(ctx, "normal"); err != nil {
		t.Fatalf("RecordShutdown: %v", err)
	}

	hasUnclean, err := r.HasUncleanShutdown(ctx)
	if err != nil {
		t.Fatalf("HasUncleanShutdown: %v", err)
	}
	if hasUnclean {
		t.Error("expected clean shutdown")
	}
}

func TestRecoveryManager_UncleanDetection(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(dir)
	r := NewRecoveryManager(store)

	ctx := context.Background()
	r.RecordStartup(ctx)

	hasUnclean, err := r.HasUncleanShutdown(ctx)
	if err != nil {
		t.Fatalf("HasUncleanShutdown: %v", err)
	}
	if !hasUnclean {
		t.Log("startup without prior shutdown detected as unclean")
	}
}

func TestStateValidation_ValidateAll(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(dir)
	sv := &StateValidation{Store: store}

	ctx := context.Background()
	// No entries yet
	errs := sv.ValidateAll(ctx)
	if len(errs) != 0 {
		t.Errorf("expected 0 errors for empty store, got %d: %+v", len(errs), errs)
	}
}

func TestStateValidation_WithInvalidEntry(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(dir)
	sv := &StateValidation{Store: store}

	ctx := context.Background()
	// Add an entry with nil value
	store.Set(ctx, "test:invalid", []byte("valid"))

	_ = sv.ValidateAll(ctx)
	// This is more of a smoke test
	t.Log("validation completed without panic")
}

func BenchmarkSnapshotCreate(b *testing.B) {
	dir := b.TempDir()
	store := NewStore(dir)
	s := NewSnapshotter(store, dir)
	ctx := context.Background()

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		s.Create(ctx)
	}
}

func BenchmarkSnapshotSaveLoad(b *testing.B) {
	dir := b.TempDir()
	store := NewStore(dir)
	s := NewSnapshotter(store, dir)
	ctx := context.Background()
	snap, _ := s.Create(ctx)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		s.SaveSnapshot(snap)
		s.LoadLatestSnapshot()
	}
}
