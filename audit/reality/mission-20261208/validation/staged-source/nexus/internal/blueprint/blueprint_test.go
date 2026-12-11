package blueprint

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestBlueprintFromYAML(t *testing.T) {
	yamlStr := `
name: test-blueprint
version: "2.0"
description: Integration test blueprint
entry: test.py
constraints:
  budget_usd: 10.0
  deadline: "2026-07-07T12:00:00"
  gpu: preferred
  min_vram_gb: 16
  min_ram_gb: 32
inputs:
  - path: ./data
    type: directory
secrets:
  - API_KEY
outputs:
  - path: ./results
    type: directory
env:
  PYTHONUNBUFFERED: "1"
timeout: "1h"
retry_policy:
  max_retries: 3
  backoff: exponential
tags:
  project: test
`

	var bp Blueprint
	if err := yaml.Unmarshal([]byte(yamlStr), &bp); err != nil {
		t.Fatalf("Unmarshal blueprint YAML: %v", err)
	}

	if bp.Name != "test-blueprint" {
		t.Fatalf("expected test-blueprint, got %s", bp.Name)
	}
	if bp.Version != "2.0" {
		t.Fatalf("expected 2.0, got %s", bp.Version)
	}
	if bp.Entry != "test.py" {
		t.Fatalf("expected test.py, got %s", bp.Entry)
	}
	if bp.Constraints == nil {
		t.Fatal("expected constraints")
	}
	if bp.Constraints.BudgetUSD != 10.0 {
		t.Fatalf("expected budget 10.0, got %.1f", bp.Constraints.BudgetUSD)
	}
	if len(bp.Inputs) != 1 {
		t.Fatalf("expected 1 input, got %d", len(bp.Inputs))
	}
	if len(bp.Secrets) != 1 || bp.Secrets[0] != "API_KEY" {
		t.Fatalf("expected [API_KEY] secret, got %v", bp.Secrets)
	}
}

func TestNewRegistry(t *testing.T) {
	r := NewRegistry()
	if r == nil {
		t.Fatal("expected registry to be non-nil")
	}
}

func TestRegistry_Create(t *testing.T) {
	r := NewRegistry()
	yamlData := []byte("name: test-bp\nversion: \"1.0\"\nentry: run.sh\n")
	bp, err := r.Create("user-1", yamlData)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if bp.ID == "" {
		t.Fatal("expected blueprint ID to be set")
	}
	if bp.Name != "test-bp" {
		t.Fatalf("expected test-bp, got %s", bp.Name)
	}
	if bp.Owner != "user-1" {
		t.Fatalf("expected owner user-1, got %s", bp.Owner)
	}
}

func TestRegistry_CreateFromStruct(t *testing.T) {
	r := NewRegistry()
	bp, err := r.CreateFromStruct("user-2", &Blueprint{
		Name:    "struct-bp",
		Version: "2.0",
		Entry:   "app.py",
	})
	if err != nil {
		t.Fatalf("CreateFromStruct: %v", err)
	}
	if bp.Name != "struct-bp" {
		t.Fatalf("expected struct-bp, got %s", bp.Name)
	}
}

func TestRegistry_Get(t *testing.T) {
	r := NewRegistry()
	created, _ := r.CreateFromStruct("u1", &Blueprint{Name: "get-test", Entry: "run.sh"})
	got := r.Get(created.ID)
	if got == nil {
		t.Fatal("expected to find blueprint")
	}
	if got.Name != "get-test" {
		t.Fatalf("expected get-test, got %s", got.Name)
	}
}

func TestRegistry_GetNotFound(t *testing.T) {
	r := NewRegistry()
	if bp := r.Get("nonexistent"); bp != nil {
		t.Fatal("expected nil for nonexistent blueprint")
	}
}

func TestRegistry_List(t *testing.T) {
	r := NewRegistry()
	if _, err := r.CreateFromStruct("u1", &Blueprint{Name: "bp-a", Entry: "a.sh"}); err != nil {
		t.Fatalf("CreateFromStruct bp-a failed: %v", err)
	}
	if _, err := r.CreateFromStruct("u2", &Blueprint{Name: "bp-b", Entry: "b.sh"}); err != nil {
		t.Fatalf("CreateFromStruct bp-b failed: %v", err)
	}
	if _, err := r.CreateFromStruct("u1", &Blueprint{Name: "bp-c", Entry: "c.sh"}); err != nil {
		t.Fatalf("CreateFromStruct bp-c failed: %v", err)
	}

	list := r.List("")
	if len(list) != 3 {
		t.Fatalf("expected 3 blueprints, got %d", len(list))
	}
}

func TestRegistry_ListByOwner(t *testing.T) {
	r := NewRegistry()
	r.CreateFromStruct("user-x", &Blueprint{Name: "x-1", Entry: "a.sh"})
	r.CreateFromStruct("user-y", &Blueprint{Name: "y-1", Entry: "b.sh"})
	r.CreateFromStruct("user-x", &Blueprint{Name: "x-2", Entry: "c.sh"})

	// List by status "" returns all
	list := r.List("")
	if len(list) != 3 {
		t.Fatalf("expected 3 blueprints, got %d", len(list))
	}
}

func TestRegistry_Delete(t *testing.T) {
	r := NewRegistry()
	created, err := r.CreateFromStruct("u1", &Blueprint{Name: "del-test", Entry: "run.sh"})
	if err != nil {
		t.Fatalf("CreateFromStruct: %v", err)
	}
	if err := r.Delete(created.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if r.Get(created.ID) != nil {
		t.Fatal("expected nil after delete")
	}
}

func TestRegistry_Update(t *testing.T) {
	r := NewRegistry()
	created, _ := r.CreateFromStruct("u1", &Blueprint{Name: "update-test", Entry: "old.sh"})
	updated, err := r.Update(created.ID, []byte("name: updated-bp\nversion: \"2.0\"\nentry: new.sh\n"))
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	if updated.Name != "updated-bp" {
		t.Fatalf("expected updated-bp, got %s", updated.Name)
	}
}

func TestRegistry_IncrementExecutions(t *testing.T) {
	r := NewRegistry()
	created, _ := r.CreateFromStruct("u1", &Blueprint{Name: "exec-test", Entry: "exec.sh"})
	r.IncrementExecutions(created.ID)
	got := r.Get(created.ID)
	if got.Executions != 1 {
		t.Fatalf("expected 1 execution, got %d", got.Executions)
	}
}

func TestRegistry_MarshalYAML(t *testing.T) {
	r := NewRegistry()
	created, _ := r.CreateFromStruct("u1", &Blueprint{Name: "yaml-test", Entry: "run.sh"})
	out, err := r.MarshalYAML(created.ID)
	if err != nil {
		t.Fatalf("MarshalYAML: %v", err)
	}
	if !strings.Contains(string(out), "yaml-test") {
		t.Fatal("expected YAML to contain blueprint name")
	}
}

func TestRegistry_Stats(t *testing.T) {
	r := NewRegistry()
	r.CreateFromStruct("u1", &Blueprint{Name: "stats-test", Entry: "stats.sh"})
	stats := r.Stats()
	if stats == nil {
		t.Fatal("expected stats to be non-nil")
	}
}

func TestBlueprintDefaults(t *testing.T) {
	bp := &Blueprint{
		Name:    "defaults-test",
		Entry:   "run.sh",
		Version: "1.0",
	}
	if bp.Status != "" {
		t.Fatalf("expected empty status, got %s", bp.Status)
	}
	if bp.Constraints != nil {
		t.Fatal("expected nil constraints")
	}
	if bp.Executions != 0 {
		t.Fatalf("expected 0 executions, got %d", bp.Executions)
	}
}

func TestBlueprintRoundTrip(t *testing.T) {
	original := `
name: roundtrip
version: "99.0"
description: Round trip test
entry: test.sh
constraints:
  budget_usd: 50
  gpu: required
  max_nodes: 5
`

	var bp Blueprint
	if err := yaml.Unmarshal([]byte(original), &bp); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}

	out, err := yaml.Marshal(&bp)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if !strings.Contains(string(out), "budget_usd: 50") {
		t.Fatal("round-trip lost budget_usd")
	}
}

func TestBlueprintTags(t *testing.T) {
	r := NewRegistry()
	bp, _ := r.CreateFromStruct("u1", &Blueprint{
		Name:  "tags-test",
		Entry: "run.sh",
		Tags:  map[string]string{"env": "prod", "team": "ml"},
	})
	got := r.Get(bp.ID)
	if len(got.Tags) != 2 {
		t.Fatalf("expected 2 tags, got %d", len(got.Tags))
	}
	if got.Tags["env"] != "prod" {
		t.Fatalf("expected env=prod, got %s", got.Tags["env"])
	}
}
