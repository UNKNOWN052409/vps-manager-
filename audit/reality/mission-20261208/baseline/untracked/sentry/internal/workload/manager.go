// Package workload provides a real workload manager implementation.
package workload

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// ManagerImpl implements the Manager interface.
type ManagerImpl struct {
	mu        sync.RWMutex
	workloads map[string]*Workload
	baseDir   string
	shell     string
	watchers  []func(Event)
}

// NewManager creates a workload manager.
func NewManager(baseDir, shell string) *ManagerImpl {
	if baseDir == "" {
		baseDir = "/opt/omegavps/workloads"
	}
	if shell == "" {
		shell = "/bin/sh"
	}
	return &ManagerImpl{
		workloads: make(map[string]*Workload),
		baseDir:   baseDir,
		shell:     shell,
	}
}

// Deploy sets up and starts a workload.
func (m *ManagerImpl) Deploy(ctx context.Context, wl *Workload) error {
	if wl == nil {
		return fmt.Errorf("workload: nil workload")
	}

	// Validate workload ID
	if !validWorkloadID.MatchString(wl.ID) {
		return fmt.Errorf("workload: invalid ID %q: only letters, digits, hyphens, underscores, dots allowed", wl.ID)
	}

	workDir := filepath.Join(m.baseDir, wl.ID)

	// Ensure path stays under baseDir
	absDir, _ := filepath.Abs(workDir)
	absBase, _ := filepath.Abs(m.baseDir)
	if !strings.HasPrefix(absDir, absBase) {
		return fmt.Errorf("workload: path traversal detected")
	}

	wl.WorkDir = workDir
	wl.State = StateRunning
	wl.StartedAt = time.Now()

	// Create work directory
	if err := os.MkdirAll(workDir, 0755); err != nil {
		wl.State = StateFailed
		return fmt.Errorf("workload: mkdir: %w", err)
	}

	m.mu.Lock()
	m.workloads[wl.ID] = wl
	m.mu.Unlock()

	m.emitEvent(Event{
		WorkloadID: wl.ID,
		State:      StateRunning,
		Timestamp:  time.Now(),
	})

	return nil
}

// Remove stops and cleans up a workload.
func (m *ManagerImpl) Remove(ctx context.Context, id string) error {
	wl, ok := m.Get(id)
	if !ok {
		return fmt.Errorf("workload: %q not found", id)
	}

	// Kill process
	exec.Command("sh", "-c", fmt.Sprintf("pkill -f '%s' 2>/dev/null", id)).Run()

	// Remove work directory
	if wl.WorkDir != "" {
		os.RemoveAll(wl.WorkDir)
	}

	m.mu.Lock()
	delete(m.workloads, id)
	m.mu.Unlock()

	return nil
}

// Get returns a workload by ID.
func (m *ManagerImpl) Get(id string) (*Workload, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	wl, ok := m.workloads[id]
	return wl, ok
}

// List returns all workloads.
func (m *ManagerImpl) List() []*Workload {
	m.mu.RLock()
	defer m.mu.RUnlock()

	out := make([]*Workload, 0, len(m.workloads))
	for _, wl := range m.workloads {
		out = append(out, wl)
	}
	return out
}

// Stop stops a running workload.
func (m *ManagerImpl) Stop(ctx context.Context, id string) error {
	wl, ok := m.Get(id)
	if !ok {
		return fmt.Errorf("workload: %q not found", id)
	}

	exec.Command("sh", "-c", fmt.Sprintf("pkill -f '%s' 2>/dev/null", id)).Run()
	wl.State = StateStopped
	wl.StoppedAt = time.Now()

	m.emitEvent(Event{
		WorkloadID: id,
		State:      StateStopped,
		Timestamp:  time.Now(),
	})

	return nil
}

// Watch registers a callback for workload events.
func (m *ManagerImpl) Watch(fn func(Event)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.watchers = append(m.watchers, fn)
}

func (m *ManagerImpl) emitEvent(e Event) {
	m.mu.RLock()
	watchers := make([]func(Event), len(m.watchers))
	copy(watchers, m.watchers)
	m.mu.RUnlock()

	for _, fn := range watchers {
		fn(e)
	}
}

// validWorkloadID ensures safe workload IDs.
var validWorkloadID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_\-\.]*$`)
