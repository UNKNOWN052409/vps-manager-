// Package fabrickernel is the coordination layer for Fabric's Universal Compute OS.
//
// The kernel does not execute workloads directly. It models global state,
// coordinates specialized engines, propagates events, and exposes readiness so
// operators and higher-level automation can reason about the whole system.
package fabrickernel

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

// Pillar names the architectural pillar that owns an engine.
type Pillar string

const (
	PillarKernel             Pillar = "cognitive_fabric_kernel"
	PillarExecutionCognition Pillar = "execution_cognition_engine"
	PillarAdaptiveTransport  Pillar = "adaptive_transport_engine"
	PillarDistributedMemory  Pillar = "distributed_memory_engine"
	PillarKnowledgeFabric    Pillar = "knowledge_fabric"
	PillarEvolution          Pillar = "evolution_engine"
	PillarUniversalCompute   Pillar = "universal_compute_fabric"
)

// ComponentHealth is the health/readiness contract every engine exposes to the kernel.
type ComponentHealth struct {
	Name        string                 `json:"name"`
	Pillar      Pillar                 `json:"pillar"`
	Ready       bool                   `json:"ready"`
	Degraded    bool                   `json:"degraded"`
	State       string                 `json:"state"`
	Blockers    []string               `json:"blockers,omitempty"`
	Signals     map[string]interface{} `json:"signals,omitempty"`
	LastUpdated time.Time              `json:"last_updated"`
}

// HealthFunc is called when the kernel builds a snapshot.
type HealthFunc func(context.Context) ComponentHealth

// PillarHealth aggregates all engines that belong to one architectural pillar.
type PillarHealth struct {
	Pillar     Pillar   `json:"pillar"`
	Ready      bool     `json:"ready"`
	Degraded   bool     `json:"degraded"`
	Components int      `json:"components"`
	ReadyCount int      `json:"ready_count"`
	Blockers   []string `json:"blockers,omitempty"`
}

// Event is a bounded kernel event for cross-engine coordination and observability.
type Event struct {
	ID        string                 `json:"id"`
	Type      string                 `json:"type"`
	Source    string                 `json:"source"`
	Pillar    Pillar                 `json:"pillar"`
	Message   string                 `json:"message"`
	Data      map[string]interface{} `json:"data,omitempty"`
	Timestamp time.Time              `json:"timestamp"`
}

// Snapshot is a point-in-time kernel view.
type Snapshot struct {
	KernelID     string            `json:"kernel_id"`
	StartedAt    time.Time         `json:"started_at"`
	Uptime       string            `json:"uptime"`
	Ready        bool              `json:"ready"`
	Degraded     bool              `json:"degraded"`
	Persisted    bool              `json:"persisted"`
	PersistPath  string            `json:"persist_path,omitempty"`
	Pillars      []PillarHealth    `json:"pillars"`
	Components   []ComponentHealth `json:"components"`
	RecentEvents []Event           `json:"recent_events"`
}

type registeredEngine struct {
	name   string
	pillar Pillar
	health HealthFunc
}

// Kernel coordinates Fabric engines without embedding workload-specific logic.
type Kernel struct {
	id           string
	startedAt    time.Time
	mu           sync.RWMutex
	engines      map[string]registeredEngine
	events       []Event
	maxEvents    int
	persistDir   string
	eventLog     string
	snapshotFile string
}

// New creates a kernel with bounded event memory.
func New(id string) *Kernel {
	if id == "" {
		id = "fabric-core"
	}
	return &Kernel{
		id:        id,
		startedAt: time.Now(),
		engines:   make(map[string]registeredEngine),
		events:    make([]Event, 0, 256),
		maxEvents: 256,
	}
}

// EnablePersistence stores kernel events and the latest snapshot on disk, and
// restores recent events from previous Core runs. Persistence is local and
// best-effort; errors are returned to the caller for logging but do not make the
// kernel unusable.
func (k *Kernel) EnablePersistence(dir string) error {
	if dir == "" {
		return nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	eventLog := filepath.Join(dir, "kernel-events.jsonl")
	snapshotFile := filepath.Join(dir, "kernel-snapshot.json")
	loaded, err := loadEvents(eventLog, k.maxEvents)
	if err != nil {
		return err
	}
	k.mu.Lock()
	k.persistDir = dir
	k.eventLog = eventLog
	k.snapshotFile = snapshotFile
	if len(loaded) > 0 {
		k.events = loaded
	}
	k.mu.Unlock()
	return nil
}

// PersistenceEnabled reports whether durable kernel state is active.
func (k *Kernel) PersistenceEnabled() bool {
	k.mu.RLock()
	defer k.mu.RUnlock()
	return k.persistDir != ""
}

// RegisterEngine registers an engine with a health contract.
func (k *Kernel) RegisterEngine(name string, pillar Pillar, health HealthFunc) {
	if name == "" || health == nil {
		return
	}
	k.mu.Lock()
	k.engines[name] = registeredEngine{name: name, pillar: pillar, health: health}
	k.mu.Unlock()
	k.Publish(Event{Type: "engine.registered", Source: name, Pillar: pillar, Message: "engine registered with Cognitive Fabric Kernel"})
}

// Publish appends a bounded event. It is intentionally best-effort and local.
func (k *Kernel) Publish(evt Event) {
	if evt.Timestamp.IsZero() {
		evt.Timestamp = time.Now()
	}
	if evt.ID == "" {
		evt.ID = "ke-" + evt.Timestamp.Format("20060102150405.000000000")
	}
	k.mu.Lock()
	k.events = append(k.events, evt)
	if len(k.events) > k.maxEvents {
		copy(k.events, k.events[len(k.events)-k.maxEvents:])
		k.events = k.events[:k.maxEvents]
	}
	eventLog := k.eventLog
	k.mu.Unlock()
	if eventLog != "" {
		_ = appendEvent(eventLog, evt)
	}
}

// Snapshot gathers engine health and aggregates pillar readiness.
func (k *Kernel) Snapshot(ctx context.Context) Snapshot {
	k.mu.RLock()
	engines := make([]registeredEngine, 0, len(k.engines))
	for _, e := range k.engines {
		engines = append(engines, e)
	}
	events := append([]Event(nil), k.events...)
	k.mu.RUnlock()

	sort.Slice(engines, func(i, j int) bool {
		if engines[i].pillar == engines[j].pillar {
			return engines[i].name < engines[j].name
		}
		return engines[i].pillar < engines[j].pillar
	})

	components := make([]ComponentHealth, 0, len(engines))
	pillars := map[Pillar]*PillarHealth{}
	for _, e := range engines {
		h := e.health(ctx)
		if h.Name == "" {
			h.Name = e.name
		}
		if h.Pillar == "" {
			h.Pillar = e.pillar
		}
		if h.State == "" {
			if h.Ready {
				h.State = "ready"
			} else {
				h.State = "blocked"
			}
		}
		if h.LastUpdated.IsZero() {
			h.LastUpdated = time.Now()
		}
		components = append(components, h)

		ph := pillars[h.Pillar]
		if ph == nil {
			ph = &PillarHealth{Pillar: h.Pillar, Ready: true}
			pillars[h.Pillar] = ph
		}
		ph.Components++
		if h.Ready {
			ph.ReadyCount++
		} else {
			ph.Ready = false
			ph.Blockers = append(ph.Blockers, h.Blockers...)
		}
		if h.Degraded {
			ph.Degraded = true
		}
	}

	pillarList := make([]PillarHealth, 0, len(pillars))
	ready := true
	degraded := false
	for _, ph := range pillars {
		if ph.Components == 0 || ph.ReadyCount == 0 {
			ph.Ready = false
		}
		if !ph.Ready {
			ready = false
		}
		if ph.Degraded {
			degraded = true
		}
		pillarList = append(pillarList, *ph)
	}
	sort.Slice(pillarList, func(i, j int) bool { return pillarList[i].Pillar < pillarList[j].Pillar })

	k.mu.RLock()
	persistDir := k.persistDir
	snapshotFile := k.snapshotFile
	k.mu.RUnlock()

	snap := Snapshot{
		KernelID:     k.id,
		StartedAt:    k.startedAt,
		Uptime:       time.Since(k.startedAt).Round(time.Second).String(),
		Ready:        ready,
		Degraded:     degraded,
		Persisted:    persistDir != "",
		PersistPath:  persistDir,
		Pillars:      pillarList,
		Components:   components,
		RecentEvents: events,
	}
	if snapshotFile != "" {
		_ = writeSnapshot(snapshotFile, snap)
	}
	return snap
}

func appendEvent(path string, evt Event) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	b, err := json.Marshal(evt)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(b, '\n')); err != nil {
		return err
	}
	return nil
}

func loadEvents(path string, max int) ([]Event, error) {
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	events := make([]Event, 0, max)
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		var evt Event
		if err := json.Unmarshal(scanner.Bytes(), &evt); err != nil {
			continue
		}
		if evt.ID == "" || evt.Type == "" {
			continue
		}
		events = append(events, evt)
		if len(events) > max {
			copy(events, events[len(events)-max:])
			events = events[:max]
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return events, nil
}

func writeSnapshot(path string, snap Snapshot) error {
	b, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
