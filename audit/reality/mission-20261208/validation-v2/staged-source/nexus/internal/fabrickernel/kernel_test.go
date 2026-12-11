package fabrickernel

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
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

func TestKernelSubscriptionsDeliverMatchingEvents(t *testing.T) {
	k := New("sub-test")
	sub := k.Subscribe(EventFilter{Type: "autonomy.decision", Pillar: PillarKernel}, 2, false)
	defer sub.Cancel()
	k.Publish(Event{Type: "other", Pillar: PillarKernel, Message: "ignore"})
	k.Publish(Event{Type: "autonomy.decision", Pillar: PillarKernel, Message: "deliver"})
	select {
	case evt := <-sub.Events:
		if evt.Message != "deliver" {
			t.Fatalf("wrong event delivered: %+v", evt)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for event")
	}
	if snap := k.Snapshot(context.Background()); snap.EventSubscribers != 1 {
		t.Fatalf("subscriber count=%d", snap.EventSubscribers)
	}
}

func TestKernelSubscriptionReplayAndDropAccounting(t *testing.T) {
	k := New("replay-test")
	k.Publish(Event{Type: "tick", Message: "one"})
	k.Publish(Event{Type: "tick", Message: "two"})
	sub := k.Subscribe(EventFilter{Type: "tick"}, 1, true)
	defer sub.Cancel()
	select {
	case evt := <-sub.Events:
		if evt.Message != "one" {
			t.Fatalf("expected first replayed event, got %+v", evt)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for replay")
	}
	if snap := k.Snapshot(context.Background()); snap.DroppedDeliveries == 0 {
		t.Fatalf("expected dropped replay delivery when buffer full")
	}
}

func TestKernelSubscriptionCancelClosesChannel(t *testing.T) {
	k := New("cancel-test")
	sub := k.Subscribe(EventFilter{}, 1, false)
	sub.Cancel()
	if _, ok := <-sub.Events; ok {
		t.Fatal("subscription channel should be closed")
	}
	if snap := k.Snapshot(context.Background()); snap.EventSubscribers != 0 {
		t.Fatalf("subscriber count=%d", snap.EventSubscribers)
	}
}

func TestKernelPersistenceRestoresEventsAndWritesSnapshot(t *testing.T) {
	dir := t.TempDir()
	k := New("persist-test")
	k.maxEvents = 4
	if err := k.EnablePersistence(dir); err != nil {
		t.Fatal(err)
	}
	k.Publish(Event{Type: "autonomy.decision", Source: "test", Pillar: PillarKernel, Message: "persist me"})
	k.RegisterEngine("ok", PillarKernel, func(context.Context) ComponentHealth { return ComponentHealth{Ready: true} })
	snap := k.Snapshot(context.Background())
	if !snap.Persisted || snap.PersistPath != dir {
		t.Fatalf("not persisted: %+v", snap)
	}
	if _, err := os.Stat(filepath.Join(dir, "kernel-events.jsonl")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "kernel-snapshot.json")); err != nil {
		t.Fatal(err)
	}

	restarted := New("persist-test")
	restarted.maxEvents = 4
	if err := restarted.EnablePersistence(dir); err != nil {
		t.Fatal(err)
	}
	restored := restarted.Snapshot(context.Background())
	if len(restored.RecentEvents) == 0 {
		t.Fatalf("expected restored events")
	}
	var saw bool
	for _, evt := range restored.RecentEvents {
		if evt.Type == "autonomy.decision" && evt.Message == "persist me" {
			saw = true
		}
	}
	if !saw {
		t.Fatalf("persisted event missing: %+v", restored.RecentEvents)
	}
}
