// Package blueprint implements the Blueprint Registry — reusable YAML-based
// workflow definitions that capture intent, constraints, files, secrets, and
// expected outputs.
//
// A blueprint is a self-contained description of work to be done. Users compose
// blueprints and submit them to the Core, which compiles them into execution plans.
//
// Example blueprint YAML:
//
//	```yaml
//	name: llama-finetune
//	version: "1.0"
//	description: Fine-tune Llama model on custom dataset
//	entry: train.py
//	constraints:
//	  budget_usd: 8
//	  deadline: "2026-07-07T08:00:00"
//	  gpu: preferred
//	  min_vram_gb: 16
//	  min_ram_gb: 32
//	  min_cpu: 8
//	inputs:
//	  - path: ./dataset
//	    type: directory
//	  - path: ./config.yaml
//	    type: file
//	secrets:
//	  - HUGGINGFACE_TOKEN
//	  - WANDB_API_KEY
//	outputs:
//	  - path: ./runs/latest
//	    type: directory
//	  - path: ./logs
//	    type: directory
//	env:
//	  PYTHONUNBUFFERED: "1"
//	  CUDA_VISIBLE_DEVICES: "0"
//	timeout: "2h"
//	retry_policy:
//	  max_retries: 2
//	  backoff: exponential
//	```
package blueprint

import (
	"fmt"
	"log/slog"
	"sync"
	"time"

	"gopkg.in/yaml.v3"
)

// ── Blueprint Types ──

// Blueprint is a reusable work definition.
type Blueprint struct {
	ID          string            `json:"id" yaml:"-"`
	Name        string            `json:"name" yaml:"name"`
	Version     string            `json:"version" yaml:"version"`
	Description string            `json:"description" yaml:"description"`
	Entry       string            `json:"entry" yaml:"entry"`
	Constraints *Constraints      `json:"constraints,omitempty" yaml:"constraints,omitempty"`
	Inputs      []Artifact        `json:"inputs,omitempty" yaml:"inputs,omitempty"`
	Secrets     []string          `json:"secrets,omitempty" yaml:"secrets,omitempty"`
	Outputs     []Artifact        `json:"outputs,omitempty" yaml:"outputs,omitempty"`
	Env         map[string]string `json:"env,omitempty" yaml:"env,omitempty"`
	Timeout     string            `json:"timeout,omitempty" yaml:"timeout,omitempty"`
	RetryPolicy *RetryPolicy      `json:"retry_policy,omitempty" yaml:"retry_policy,omitempty"`
	Tags        map[string]string `json:"tags,omitempty" yaml:"tags,omitempty"`
	Owner       string            `json:"owner" yaml:"-"`
	CreatedAt   time.Time         `json:"created_at" yaml:"-"`
	UpdatedAt   time.Time         `json:"updated_at" yaml:"-"`
	Executions  int               `json:"executions" yaml:"-"` // times deployed
	Status      string            `json:"status" yaml:"-"`     // "active", "archived", "draft"
}

// Constraints define resource requirements for a blueprint.
type Constraints struct {
	BudgetUSD float64 `json:"budget_usd,omitempty" yaml:"budget_usd,omitempty"`
	Deadline  string  `json:"deadline,omitempty" yaml:"deadline,omitempty"`
	GPU       string  `json:"gpu,omitempty" yaml:"gpu,omitempty"` // "required", "preferred", "none"
	MinVRAMGB float64 `json:"min_vram_gb,omitempty" yaml:"min_vram_gb,omitempty"`
	MinRAMGB  float64 `json:"min_ram_gb,omitempty" yaml:"min_ram_gb,omitempty"`
	MinCPU    int     `json:"min_cpu,omitempty" yaml:"min_cpu,omitempty"`
	MinDiskGB int     `json:"min_disk_gb,omitempty" yaml:"min_disk_gb,omitempty"`
	MaxNodes  int     `json:"max_nodes,omitempty" yaml:"max_nodes,omitempty"`
	Region    string  `json:"region,omitempty" yaml:"region,omitempty"`
	Provider  string  `json:"provider,omitempty" yaml:"provider,omitempty"`
}

// Artifact describes an input or output file/directory.
type Artifact struct {
	Path     string `json:"path" yaml:"path"`
	Type     string `json:"type" yaml:"type"` // "file", "directory", "glob"
	Optional bool   `json:"optional,omitempty" yaml:"optional,omitempty"`
	SizeHint string `json:"size_hint,omitempty" yaml:"size_hint,omitempty"`
}

// RetryPolicy defines how to retry when a blueprint execution fails.
type RetryPolicy struct {
	MaxRetries int    `json:"max_retries" yaml:"max_retries"`
	Backoff    string `json:"backoff" yaml:"backoff"` // "exponential", "linear", "fixed"
}

// ── Registry ──

// Registry manages the catalog of blueprints.
type Registry struct {
	mu         sync.RWMutex
	blueprints map[string]*Blueprint // ID → Blueprint
	nextID     int
}

// NewRegistry creates a blueprint registry.
func NewRegistry() *Registry {
	return &Registry{
		blueprints: make(map[string]*Blueprint),
		nextID:     100,
	}
}

// ── CRUD ──

// Create registers a new blueprint from parsed YAML data.
func (r *Registry) Create(owner string, data []byte) (*Blueprint, error) {
	var bp Blueprint
	if err := yaml.Unmarshal(data, &bp); err != nil {
		return nil, fmt.Errorf("parse blueprint: %w", err)
	}

	return r.CreateFromStruct(owner, &bp)
}

// CreateFromStruct registers a blueprint from a struct.
func (r *Registry) CreateFromStruct(owner string, bp *Blueprint) (*Blueprint, error) {
	if bp.Name == "" {
		return nil, fmt.Errorf("blueprint name is required")
	}
	if bp.Entry == "" {
		return nil, fmt.Errorf("blueprint entry point is required")
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	r.nextID++
	bp.ID = fmt.Sprintf("bp-%d", r.nextID)
	bp.Owner = owner
	bp.CreatedAt = time.Now()
	bp.UpdatedAt = time.Now()
	bp.Executions = 0
	if bp.Status == "" {
		bp.Status = "active"
	}

	r.blueprints[bp.ID] = bp
	slog.Info("Blueprint created", "id", bp.ID, "name", bp.Name, "owner", owner)
	return bp, nil
}

// Get returns a blueprint by ID.
func (r *Registry) Get(id string) *Blueprint {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.blueprints[id]
}

// List returns all blueprints, optionally filtered by status.
func (r *Registry) List(status string) []*Blueprint {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]*Blueprint, 0, len(r.blueprints))
	for _, bp := range r.blueprints {
		if status == "" || bp.Status == status {
			out = append(out, bp)
		}
	}
	return out
}

// Update replaces an existing blueprint.
func (r *Registry) Update(id string, data []byte) (*Blueprint, error) {
	var bp Blueprint
	if err := yaml.Unmarshal(data, &bp); err != nil {
		return nil, fmt.Errorf("parse blueprint: %w", err)
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	existing, ok := r.blueprints[id]
	if !ok {
		return nil, fmt.Errorf("blueprint %s not found", id)
	}

	bp.ID = id
	bp.Owner = existing.Owner
	bp.CreatedAt = existing.CreatedAt
	bp.UpdatedAt = time.Now()
	bp.Executions = existing.Executions
	if bp.Status == "" {
		bp.Status = existing.Status
	}

	r.blueprints[id] = &bp
	slog.Info("Blueprint updated", "id", id, "name", bp.Name)
	return &bp, nil
}

// Delete removes a blueprint.
func (r *Registry) Delete(id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.blueprints[id]; !ok {
		return fmt.Errorf("blueprint %s not found", id)
	}
	delete(r.blueprints, id)
	slog.Info("Blueprint deleted", "id", id)
	return nil
}

// IncrementExecutions bumps the execution counter for a blueprint.
func (r *Registry) IncrementExecutions(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if bp, ok := r.blueprints[id]; ok {
		bp.Executions++
		bp.UpdatedAt = time.Now()
	}
}

// MarshalYAML serializes a blueprint to YAML bytes.
func (r *Registry) MarshalYAML(id string) ([]byte, error) {
	r.mu.RLock()
	bp, ok := r.blueprints[id]
	r.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("blueprint %s not found", id)
	}
	return yaml.Marshal(bp)
}

// Stats returns registry statistics.
func (r *Registry) Stats() map[string]interface{} {
	r.mu.RLock()
	defer r.mu.RUnlock()
	total := len(r.blueprints)
	active := 0
	archived := 0
	totalExecs := 0
	for _, bp := range r.blueprints {
		if bp.Status == "active" {
			active++
		} else if bp.Status == "archived" {
			archived++
		}
		totalExecs += bp.Executions
	}
	return map[string]interface{}{
		"total_blueprints": total,
		"active":           active,
		"archived":         archived,
		"total_executions": totalExecs,
	}

}
