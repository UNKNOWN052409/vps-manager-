package fabrickernel

import (
	"context"
	"testing"
)

func TestKernelSnapshotAggregatesPillars(t *testing.T) {
	k := New("test-core")
	k.RegisterEngine("ok", PillarExecutionCognition, func(context.Context) ComponentHealth {
		return ComponentHealth{Ready: true, State: "ready"}
	})
	k.RegisterEngine("blocked", PillarAdaptiveTransport, func(context.Context) ComponentHealth {
		return ComponentHealth{Ready: false, State: "blocked", Blockers: []string{"no paths"}}
	})

	snap := k.Snapshot(context.Background())
	if snap.KernelID != "test-core" {
		t.Fatalf("kernel id mismatch: %s", snap.KernelID)
	}
	if snap.Ready {
		t.Fatalf("snapshot should not be globally ready with blocked pillar")
	}
	if len(snap.Components) != 2 {
		t.Fatalf("components=%d", len(snap.Components))
	}
	var sawBlocked bool
	for _, p := range snap.Pillars {
		if p.Pillar == PillarAdaptiveTransport {
			sawBlocked = true
			if p.Ready || len(p.Blockers) != 1 {
				t.Fatalf("bad blocked pillar: %+v", p)
			}
		}
	}
	if !sawBlocked {
		t.Fatalf("blocked pillar missing: %+v", snap.Pillars)
	}
}

func TestKernelEventBounded(t *testing.T) {
	k := New("test")
	k.maxEvents = 3
	for i := 0; i < 5; i++ {
		k.Publish(Event{Type: "tick"})
	}
	snap := k.Snapshot(context.Background())
	if len(snap.RecentEvents) != 3 {
		t.Fatalf("events=%d", len(snap.RecentEvents))
	}
}
