// Package state — State Engine (Phase 2, Module 8).
//
// Extends the Phase 1 state store with snapshots, version migration,
// crash recovery, state validation, and recovery metadata.
package state

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

// ─────────────────────────────────────────────────────────────────────
// Snapshot — point-in-time state capture
// ─────────────────────────────────────────────────────────────────────

// Snapshot captures the complete runtime state at a point in time.
// It is metadata-only (no binary blobs) and can be serialized.
type Snapshot struct {
	Version   int                `json:"version"`   // schema version
	CreatedAt time.Time          `json:"created_at"`
	Data      map[string]SnapshotEntry `json:"data"`
}

// SnapshotEntry is a serializable state snapshot entry.
type SnapshotEntry struct {
	Key       string    `json:"key"`
	ValueType string    `json:"value_type"` // e.g., "workload", "session", "plugin"
	Meta      string    `json:"meta,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Snapshotter manages state snapshots.
type Snapshotter struct {
	store   Store
	dir     string
	mu      sync.RWMutex
	version int // current schema version
}

// NewSnapshotter creates a snapshot manager backed by the given store.
func NewSnapshotter(store Store, dir string) *Snapshotter {
	return &Snapshotter{
		store:   store,
		dir:     dir,
		version: 1,
	}
}

// Create builds a snapshot from the current state store.
func (s *Snapshotter) Create(ctx context.Context) (*Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	keys, err := s.store.List(ctx, "")
	if err != nil {
		return nil, fmt.Errorf("state: snapshot list: %w", err)
	}

	snap := &Snapshot{
		Version:   s.version,
		CreatedAt: time.Now(),
		Data:      make(map[string]SnapshotEntry, len(keys)),
	}

	for _, key := range keys {
		entry, err := s.store.Get(ctx, key)
		if err != nil {
			continue // skip expired/missing
		}
		snap.Data[key] = SnapshotEntry{
			Key:       key,
			ValueType: inferType(key),
			UpdatedAt: entry.UpdatedAt,
		}
	}

	return snap, nil
}

func inferType(key string) string {
	for prefix, t := range map[string]string{
		PrefixWorkload: "workload",
		PrefixSession:  "session",
		PrefixIdentity: "identity",
		PrefixMetrics:  "metrics",
		PrefixConfig:   "config",
		PrefixPlugin:   "plugin",
		PrefixRecovery: "recovery",
		PrefixSecret:   "secret",
	} {
		if len(key) >= len(prefix) && key[:len(prefix)] == prefix {
			return t
		}
	}
	return "unknown"
}

// SaveSnapshot persists a snapshot to disk.
func (s *Snapshotter) SaveSnapshot(snap *Snapshot) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return fmt.Errorf("state: snapshot marshal: %w", err)
	}

	path := filepath.Join(s.dir, fmt.Sprintf("snapshot_v%d_%d.json",
		snap.Version, snap.CreatedAt.Unix()))
	if err := os.MkdirAll(s.dir, 0700); err != nil {
		return fmt.Errorf("state: snapshot mkdir: %w", err)
	}

	return os.WriteFile(path, data, 0600)
}

// LoadLatestSnapshot loads the most recent snapshot from disk.
func (s *Snapshotter) LoadLatestSnapshot() (*Snapshot, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	entries, err := os.ReadDir(s.dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("state: snapshot readdir: %w", err)
	}

	var snapFiles []string
	for _, e := range entries {
		name := e.Name()
		if len(name) > 10 && name[:10] == "snapshot_v" {
			snapFiles = append(snapFiles, name)
		}
	}
	if len(snapFiles) == 0 {
		return nil, nil
	}

	sort.Sort(sort.Reverse(sort.StringSlice(snapFiles)))
	latest := snapFiles[0]

	data, err := os.ReadFile(filepath.Join(s.dir, latest))
	if err != nil {
		return nil, fmt.Errorf("state: snapshot read %s: %w", latest, err)
	}

	var snap Snapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return nil, fmt.Errorf("state: snapshot parse: %w", err)
	}

	return &snap, nil
}

// ─────────────────────────────────────────────────────────────────────
// State Migration — upgrade state between schema versions
// ─────────────────────────────────────────────────────────────────────

// Migrator handles state schema version upgrades.
type Migrator struct {
	mu         sync.RWMutex
	currentVer int
	migrations map[int]MigrationFunc // fromVersion -> migration
}

// MigrationFunc upgrades state from one version to the next.
type MigrationFunc func(ctx context.Context, store Store) error

// NewMigrator creates a state migrator.
func NewMigrator(currentVersion int) *Migrator {
	return &Migrator{
		currentVer: currentVersion,
		migrations: make(map[int]MigrationFunc),
	}
}

// Register adds a migration step.
func (m *Migrator) Register(fromVersion int, fn MigrationFunc) {
	m.mu.Lock()
	m.migrations[fromVersion] = fn
	m.mu.Unlock()
}

// Migrate runs all pending migrations in order.
func (m *Migrator) Migrate(ctx context.Context, store Store) error {
	m.mu.RLock()
	current := m.currentVer
	m.mu.RUnlock()

	// Determine the stored version from a metadata key
	storedVer, err := m.getStoredVersion(ctx, store)
	if err != nil {
		// Fresh state — set current version
		return m.setStoredVersion(ctx, store, current)
	}

	if storedVer >= current {
		return nil // already up to date
	}

	// Run migrations sequentially
	for v := storedVer; v < current; v++ {
		m.mu.RLock()
		fn, ok := m.migrations[v]
		m.mu.RUnlock()
		if ok {
			if err := fn(ctx, store); err != nil {
				return fmt.Errorf("state: migration v%d→v%d: %w", v, v+1, err)
			}
		}
		// Update stored version after each step
		if err := m.setStoredVersion(ctx, store, v+1); err != nil {
			return err
		}
	}

	return nil
}

func (m *Migrator) getStoredVersion(ctx context.Context, store Store) (int, error) {
	entry, err := store.Get(ctx, PrefixRecovery+"schema_version")
	if err != nil {
		return 0, err
	}
	var v int
	if err := json.Unmarshal(entry.Value, &v); err != nil {
		return 0, fmt.Errorf("state: parse schema version: %w", err)
	}
	return v, nil
}

func (m *Migrator) setStoredVersion(ctx context.Context, store Store, version int) error {
	data, err := json.Marshal(version)
	if err != nil {
		return err
	}
	return store.Set(ctx, PrefixRecovery+"schema_version", data)
}

// ─────────────────────────────────────────────────────────────────────
// Crash Recovery — detect and recover from unclean shutdown
// ─────────────────────────────────────────────────────────────────────

// RecoveryMetadata captures recovery-relevant state.
type RecoveryMetadata struct {
	LastStartup    time.Time `json:"last_startup"`
	LastShutdown   time.Time `json:"last_shutdown,omitempty"`
	CrashCount     int       `json:"crash_count"`
	LastCrashTime  time.Time `json:"last_crash_time,omitempty"`
	CrashReason    string    `json:"crash_reason,omitempty"`
	StateVersion   int       `json:"state_version"`
}

// RecoveryManager detects crashes and manages recovery state.
type RecoveryManager struct {
	store     Store
	mu        sync.Mutex
	startTime time.Time
}

// NewRecoveryManager creates a crash recovery manager.
func NewRecoveryManager(store Store) *RecoveryManager {
	return &RecoveryManager{
		store:     store,
		startTime: time.Now(),
	}
}

// RecordStartup persists startup metadata. If a previous shutdown was
// not recorded, it increments the crash counter.
func (r *RecoveryManager) RecordStartup(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	prev, err := r.loadMetadata(ctx)
	if err != nil {
		prev = &RecoveryMetadata{}
	}

	// Detect crash: no shutdown recorded within the last 5 minutes
	if prev.LastShutdown.IsZero() || time.Since(prev.LastShutdown) > 5*time.Minute {
		prev.CrashCount++
		prev.LastCrashTime = r.startTime
		prev.CrashReason = "unclean shutdown"
	} else {
		prev.CrashCount = 0 // reset on clean startup
	}

	prev.LastStartup = r.startTime
	prev.StateVersion++

	return r.saveMetadata(ctx, prev)
}

// RecordShutdown persists shutdown metadata.
func (r *RecoveryManager) RecordShutdown(ctx context.Context, reason string) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	meta, err := r.loadMetadata(ctx)
	if err != nil {
		meta = &RecoveryMetadata{}
	}

	meta.LastShutdown = time.Now()
	meta.CrashReason = reason

	return r.saveMetadata(ctx, meta)
}

// CrashCount returns the consecutive crash count.
func (r *RecoveryManager) CrashCount(ctx context.Context) (int, error) {
	meta, err := r.loadMetadata(ctx)
	if err != nil {
		return 0, nil
	}
	return meta.CrashCount, nil
}

// HasUncleanShutdown returns true if the last shutdown was not recorded.
func (r *RecoveryManager) HasUncleanShutdown(ctx context.Context) (bool, error) {
	meta, err := r.loadMetadata(ctx)
	if err != nil {
		return false, nil
	}
	return meta.LastShutdown.IsZero() || time.Since(meta.LastShutdown) > 5*time.Minute, nil
}

func (r *RecoveryManager) loadMetadata(ctx context.Context) (*RecoveryMetadata, error) {
	entry, err := r.store.Get(ctx, PrefixRecovery+"recovery_meta")
	if err != nil {
		return nil, err
	}
	var meta RecoveryMetadata
	if err := json.Unmarshal(entry.Value, &meta); err != nil {
		return nil, fmt.Errorf("state: parse recovery meta: %w", err)
	}
	return &meta, nil
}

func (r *RecoveryManager) saveMetadata(ctx context.Context, meta *RecoveryMetadata) error {
	data, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	return r.store.Set(ctx, PrefixRecovery+"recovery_meta", data)
}

// StateValidation validates the integrity of stored state.
type StateValidation struct {
	Store     Store
}

// ValidateAll checks all entries for basic integrity.
func (sv *StateValidation) ValidateAll(ctx context.Context) []error {
	var errs []error

	keys, err := sv.Store.List(ctx, "")
	if err != nil {
		return []error{fmt.Errorf("state: validate list: %w", err)}
	}

	for _, key := range keys {
		entry, err := sv.Store.Get(ctx, key)
		if err != nil {
			errs = append(errs, fmt.Errorf("state: invalid entry %q: %w", key, err))
			continue
		}
		if entry.Value == nil {
			errs = append(errs, fmt.Errorf("state: entry %q has nil value", key))
		}
		if entry.UpdatedAt.IsZero() {
			errs = append(errs, fmt.Errorf("state: entry %q has zero timestamp", key))
		}
	}

	return errs
}
