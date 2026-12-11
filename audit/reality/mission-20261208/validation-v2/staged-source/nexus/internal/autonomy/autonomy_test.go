package autonomy

import (
	"context"
	"testing"
	"time"

	"github.com/omega-vps/nexus/internal/inference"
)

func TestObserveRecoveringDoesNotRestart(t *testing.T) {
	e := New(inference.NewDefaultManager())
	decisions := e.Observe(context.Background(), []NodeSignal{{NodeID: "n1", Status: "RECOVERING", LastSeen: time.Now().Add(-45 * time.Second)}})
	if len(decisions) != 1 {
		t.Fatalf("decisions=%d", len(decisions))
	}
	if decisions[0].Action != "connection_healing_wait" || !decisions[0].AutoSafe {
		t.Fatalf("bad decision=%+v", decisions[0])
	}
}

func TestObserveCrashedEscalatesRepair(t *testing.T) {
	e := New(inference.NewDefaultManager())
	decisions := e.Observe(context.Background(), []NodeSignal{{NodeID: "n1", Status: "CRASHED", LastSeen: time.Now().Add(-5 * time.Minute)}})
	if len(decisions) != 1 {
		t.Fatalf("decisions=%d", len(decisions))
	}
	if decisions[0].Stage != StageRepair || decisions[0].Severity != "critical" || decisions[0].AutoSafe {
		t.Fatalf("bad decision=%+v", decisions[0])
	}
}

func TestObservePressurePreventsBeforeCrash(t *testing.T) {
	e := New(inference.NewDefaultManager())
	decisions := e.Observe(context.Background(), []NodeSignal{{NodeID: "n1", Status: "ALIVE", DiskPercent: 95, LastSeen: time.Now()}})
	if len(decisions) != 1 {
		t.Fatalf("decisions=%d", len(decisions))
	}
	if decisions[0].Stage != StagePrevent || decisions[0].Action != "cleanup_disk" {
		t.Fatalf("bad decision=%+v", decisions[0])
	}
	s := e.Snapshot()
	if s.NodesObserved != 1 || s.Warnings != 1 || s.AutoSafeActions != 1 {
		t.Fatalf("bad snapshot=%+v", s)
	}
}

func TestObserveHistoricalCrashIsNotActiveCritical(t *testing.T) {
	e := New(inference.NewDefaultManager())
	decisions := e.Observe(context.Background(), []NodeSignal{{NodeID: "old", Status: "CRASHED", LastSeen: time.Now().Add(-25 * time.Hour)}})
	if len(decisions) != 1 {
		t.Fatalf("decisions=%d", len(decisions))
	}
	if decisions[0].Stage != StageLearn || decisions[0].Action != "archive_historical_crash" || decisions[0].Severity != "info" || !decisions[0].AutoSafe {
		t.Fatalf("bad decision=%+v", decisions[0])
	}
	if s := e.Snapshot(); s.Critical != 0 {
		t.Fatalf("historical crash counted critical: %+v", s)
	}
}

func TestSnapshotCountsCurrentDecisionsOnly(t *testing.T) {
	e := New(inference.NewDefaultManager())
	e.Observe(context.Background(), []NodeSignal{{NodeID: "n1", Status: "ALIVE", DiskPercent: 95, LastSeen: time.Now()}})
	if s := e.Snapshot(); s.Warnings != 1 || len(s.Decisions) != 1 {
		t.Fatalf("expected active warning: %+v", s)
	}
	e.Observe(context.Background(), []NodeSignal{{NodeID: "n1", Status: "ALIVE", DiskPercent: 10, LastSeen: time.Now()}})
	if s := e.Snapshot(); s.Warnings != 0 || len(s.Decisions) != 0 {
		t.Fatalf("stale decision should have cleared: %+v", s)
	}
}
