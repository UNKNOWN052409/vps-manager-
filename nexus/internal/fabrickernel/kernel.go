// Package fabrickernel is the coordination layer for Fabric's Universal Compute OS.
//
// The kernel does not execute workloads directly. It models global state,
// coordinates specialized engines, propagates events, and exposes readiness so
// operators and higher-level automation can reason about the whole system.
package fabrickernel

import (
	"context"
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
	id        string
	startedAt time.Time
	mu        sync.RWMutex
	engines   map[string]registeredEngine
	events    []Event
	maxEvents int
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
	defer k.mu.Unlock()
	k.events = append(k.events, evt)
	if len(k.events) > k.maxEvents {
		copy(k.events, k.events[len(k.events)-k.maxEvents:])
		k.events = k.events[:k.maxEvents]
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

	return Snapshot{
		KernelID:     k.id,
		StartedAt:    k.startedAt,
		Uptime:       time.Since(k.startedAt).Round(time.Second).String(),
		Ready:        ready,
		Degraded:     degraded,
		Pillars:      pillarList,
		Components:   components,
		RecentEvents: events,
	}
}
