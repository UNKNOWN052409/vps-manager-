package inference

import (
	"context"
	"testing"
)

func TestDefaultManagerPredictsOffline(t *testing.T) {
	m := NewDefaultManager()
	pred, err := m.Predict(context.Background(), TaskFailureRisk, Input{
		"cpu_percent":             90,
		"ram_percent":             80,
		"disk_percent":            20,
		"heartbeat_stale_seconds": 30,
	})
	if err != nil {
		t.Fatal(err)
	}
	if pred.Backend != "heuristic-local" {
		t.Fatalf("backend=%s", pred.Backend)
	}
	if pred.Score <= 0 || pred.Score > 1 {
		t.Fatalf("bad score=%f", pred.Score)
	}
	if pred.Confidence <= 0 || pred.Confidence > 1 {
		t.Fatalf("bad confidence=%f", pred.Confidence)
	}
}

func TestStatusShowsDefaultBackend(t *testing.T) {
	m := NewDefaultManager()
	st := m.Status(context.Background())
	// Default manager now has 2 backends: heuristic (default) + treeml (registered non-default)
	if len(st) < 1 || len(st) > 3 {
		t.Fatalf("unexpected status len=%d", len(st))
	}
	// First entry should be the heuristic default
	if !st[0].Available || !st[0].Default || st[0].Kind != "offline_rules" {
		t.Fatalf("bad first status=%+v", st[0])
	}
	// There should be a treeml backend as second entry
	if len(st) >= 2 && st[1].Name != "treeml-ensemble" {
		t.Fatalf("expected treeml-ensemble as second backend, got %s", st[1].Name)
	}
}

func TestPlacementScoreClamped(t *testing.T) {
	m := NewDefaultManager()
	pred, err := m.Predict(context.Background(), TaskPlacementScore, Input{
		"cpu_percent":     -100,
		"ram_percent":     -100,
		"reliability":     10,
		"cache_affinity":  10,
		"transport_score": 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	if pred.Score != 1 {
		t.Fatalf("expected clamped score 1, got %f", pred.Score)
	}
}
