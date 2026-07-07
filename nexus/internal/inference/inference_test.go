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
	if len(st) != 1 {
		t.Fatalf("status len=%d", len(st))
	}
	if !st[0].Available || !st[0].Default || st[0].Kind != "offline_rules" {
		t.Fatalf("bad status=%+v", st[0])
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
