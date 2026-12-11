package adaptivetransport

import (
	"fmt"
	"testing"
	"time"
)

func TestObserveTransfer_RecordsWSSuccess(t *testing.T) {
	e := New()
	e.ObserveTransfer("core", "cell-a", PathWebSocket, 20*time.Millisecond, 2048, true)
	plan, err := e.RecommendDial("core", "cell-a")
	if err != nil {
		t.Fatalf("RecommendDial: %v", err)
	}
	if !plan.Measured {
		t.Fatal("expected measured after ObserveTransfer")
	}
	if plan.PathType != PathWebSocket {
		t.Fatalf("PathType=%s want websocket", plan.PathType)
	}
}

func TestObserveTransfer_IgnoresUnimplemented(t *testing.T) {
	e := New()
	e.ObserveTransfer("core", "cell-a", PathTunnel, 10*time.Millisecond, 100, true)
	e.ObserveTransfer("core", "cell-a", PathWireGuard, 10*time.Millisecond, 100, true)
	for _, rec := range e.AllPathsTo("core", "cell-a") {
		if rec == nil {
			continue
		}
		switch rec.PathType {
		case PathTunnel, PathWireGuard, PathRelay:
			t.Fatalf("unimplemented path recorded: %s", rec.PathType)
		}
	}
}

func TestObserveTransfer_NilEngineSafe(t *testing.T) {
	var e *Engine
	e.ObserveTransfer("a", "b", PathProxy, time.Millisecond, 1, false) // must not panic
}

// TestObserveTransfer_FailuresDeprioritizePath proves LOOP 6 residual:
// repeated real failed transfers on path A cause RecommendDial to prefer path B.
// Uses ObserveTransfer only (production shared brain) — no Healer double-count.
func TestObserveTransfer_FailuresDeprioritizePath(t *testing.T) {
	e := New()
	// Seed both implemented backends with similar quality; proxy slightly better RTT.
	e.RecordPath("core", "cell", PathProxy, 10, 1, 0, 500)
	e.RecordPath("core", "cell", PathWebSocket, 80, 1, 0, 500)
	e.RecordSuccess("core", "cell", PathProxy)
	e.RecordSuccess("core", "cell", PathWebSocket)

	before, err := e.RecommendDial("core", "cell")
	if err != nil {
		t.Fatalf("RecommendDial before: %v", err)
	}
	if !before.Measured {
		t.Fatal("expected measured plan before failures")
	}
	if before.PathType != PathProxy {
		t.Fatalf("precondition: want proxy preferred initially, got %s", before.PathType)
	}

	// Repeated failed transfers on proxy (shared ObserveTransfer path used by turbo/stage/reverse).
	for i := 0; i < 12; i++ {
		e.ObserveTransfer("core", "cell", PathProxy, 50*time.Millisecond, 0, false)
	}

	after, err := e.RecommendDial("core", "cell")
	if err != nil {
		t.Fatalf("RecommendDial after: %v", err)
	}
	if after.PathType != PathWebSocket {
		// Dump scores for diagnosis
		paths := e.AllPathsTo("core", "cell")
		var detail []string
		for _, p := range paths {
			detail = append(detail, fmt.Sprintf("%s score=%.3f rel=%.3f loss=%.3f samples=%d",
				p.PathType, p.PathScore(), p.Reliability, p.PacketLoss, p.Samples))
		}
		// BestPath includes reliability<=0.1 paths; AllPathsTo filters >0.1
		if bp := e.BestPath("core", "cell"); bp != nil {
			detail = append(detail, fmt.Sprintf("BestPath=%s score=%.3f rel=%.3f", bp.PathType, bp.PathScore(), bp.Reliability))
		}
		t.Fatalf("after proxy failures want websocket primary, got %s (fallbacks=%v) paths=%v",
			after.PathType, after.Fallbacks, detail)
	}
	// Proxy may still appear as fallback (appendUniqueType) even if degraded — that is OK.
	// Primary must not remain proxy.
}
