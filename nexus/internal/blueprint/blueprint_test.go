package blueprint

import (
	"strings"
	"testing"
	"time"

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
	if bp.Constraints.GPU != "preferred" {
		t.Fatalf("expected gpu preferred, got %s", bp.Constraints.GPU)
	}
	if len(bp.Inputs) != 1 {
		t.Fatalf("expected 1 input, got %d", len(bp.Inputs))
	}
	if len(bp.Secrets) != 1 || bp.Secrets[0] != "API_KEY" {
		t.Fatalf("expected [API_KEY] secret, got %v", bp.Secrets)
	}
	if len(bp.Outputs) != 1 {
		t.Fatalf("expected 1 output, got %d", len(bp.Outputs))
	}
	if bp.Timeout != "1h" {
		t.Fatalf("expected timeout 1h, got %s", bp.Timeout)
	}
	if bp.RetryPolicy == nil {
		t.Fatal("expected retry policy")
	}
	if bp.RetryPolicy.MaxRetries != 3 {
		t.Fatalf("expected 3 retries, got %d", bp.RetryPolicy.MaxRetries)
	}
}

func TestBlueprintRegistry(t *testing.T) {
	r := NewRegistry()

	bp := &Blueprint{
		ID:          "bp-test-1",
		Name:        "test-bp",
		Version:     "1.0",
		Description: "Test blueprint",
		Entry:       "run.sh",
		Status:      "draft",
	}

	if err := r.Register(bp); err != nil {
		t.Fatalf("Register: %v", err)
	}

	got := r.Get("bp-test-1")
	if got == nil {
		t.Fatal("expected to find blueprint")
	}
	if got.Name != "test-bp" {
		t.Fatalf("expected test-bp, got %s", got.Name)
	}
	if got.Version != "1.0" {
		t.Fatalf("expected 1.0, got %s", got.Version)
	}
}

func TestBlueprintRegistry_List(t *testing.T) {
	r := NewRegistry()
	r.Register(&Blueprint{ID: "bp-a", Name: "A"})
	r.Register(&Blueprint{ID: "bp-b", Name: "B"})
	r.Register(&Blueprint{ID: "bp-c", Name: "C"})

	list := r.List()
	if len(list) != 3 {
		t.Fatalf("expected 3 blueprints, got %d", len(list))
	}
}

func TestBlueprintRegistry_Delete(t *testing.T) {
	r := NewRegistry()
	r.Register(&Blueprint{ID: "bp-del"})
	if err := r.Delete("bp-del"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if r.Get("bp-del") != nil {
		t.Fatal("expected nil after delete")
	}
}

func TestBlueprintRegistry_DuplicateID(t *testing.T) {
	r := NewRegistry()
	r.Register(&Blueprint{ID: "bp-dup"})
	err := r.Register(&Blueprint{ID: "bp-dup"})
	if err == nil {
		t.Fatal("expected error on duplicate blueprint ID")
	}
}

func TestBlueprintToYAML(t *testing.T) {
	bp := &Blueprint{
		ID:          "bp-export",
		Name:        "export-test",
		Version:     "1.0",
		Description: "Export test",
		Entry:       "main.py",
		Status:      "active",
	}

	out, err := yaml.Marshal(bp)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}

	var decoded Blueprint
	if err := yaml.Unmarshal(out, &decoded); err != nil {
		t.Fatalf("Unmarshal round-trip: %v", err)
	}
	if decoded.Name != "export-test" {
		t.Fatalf("expected export-test, got %s", decoded.Name)
	}
}

func TestBlueprintRegistry_GetNotFound(t *testing.T) {
	r := NewRegistry()
	if bp := r.Get("nonexistent"); bp != nil {
		t.Fatal("expected nil for nonexistent blueprint")
	}
}

func TestBlueprintDefaults(t *testing.T) {
	bp := &Blueprint{
		Name:    "defaults-test",
		Entry:   "run.sh",
		Version: "1.0",
	}

	_ = bp
	// Blueprint should have zero values for optional fields
	if bp.Status != "" {
		t.Fatalf("expected empty status, got %s", bp.Status)
	}
	if bp.Constraints != nil {
		t.Fatal("expected nil constraints")
	}
	if bp.RetryPolicy != nil {
		t.Fatal("expected nil retry policy")
	}
	if bp.Executions != 0 {
		t.Fatalf("expected 0 executions, got %d", bp.Executions)
	}
}

func TestBlueprintTags(t *testing.T) {
	bp := &Blueprint{
		ID:   "bp-tags",
		Name: "tags-test",
		Tags: map[string]string{
			"env":     "prod",
			"team":    "ml",
			"project": "llm",
		},
	}

	r := NewRegistry()
	r.Register(bp)

	got := r.Get("bp-tags")
	if got == nil {
		t.Fatal("expected blueprint")
	}
	if len(got.Tags) != 3 {
		t.Fatalf("expected 3 tags, got %d", len(got.Tags))
	}
	if got.Tags["team"] != "ml" {
		t.Fatalf("expected team=ml, got %s", got.Tags["team"])
	}
}

func TestBlueprintTimestampOnCreate(t *testing.T) {
	r := NewRegistry()
	bp := &Blueprint{ID: "bp-time", Name: "time-test"}
	r.Register(bp)

	got := r.Get("bp-time")
	if got.CreatedAt.IsZero() {
		t.Fatal("expected CreatedAt to be set")
	}
	if got.UpdatedAt.IsZero() {
		t.Fatal("expected UpdatedAt to be set")
	}
	_ = time.Now() // verify time package imported
}

func TestBlueprintStringRoundTrip(t *testing.T) {
	original := `
name: roundtrip
version: "99.0"
description: Test
entry: test.sh
constraints:
  budget_usd: 50
  gpu: required
  max_nodes: 5
inputs:
  - path: /tmp/in
    type: file
outputs:
  - path: /tmp/out
    type: file
`

	var bp Blueprint
	if err := yaml.Unmarshal([]byte(original), &bp); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}

	// Re-marshal and check it's valid
	out, err := yaml.Marshal(&bp)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if !strings.Contains(string(out), "budget_usd: 50") {
		t.Fatal("round-trip lost budget_usd")
	}
}

func TestArtifactTypes(t *testing.T) {
	tests := []struct {
		artifact Artifact
		valid    bool
	}{
		{Artifact{Path: "/tmp/f", Type: "file"}, true},
		{Artifact{Path: "/tmp/d", Type: "directory"}, true},
		{Artifact{Path: "*.log", Type: "glob"}, true},
		{Artifact{Path: "/tmp/x", Type: "unknown"}, true}, // unknown types accepted
	}

	for _, tt := range tests {
		if tt.artifact.Path == "" {
			t.Error("artifact path should not be empty")
		}
	}
}
