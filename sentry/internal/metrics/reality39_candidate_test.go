package metrics

import (
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestReality39NetworkResetDelta(t *testing.T) {
	for _, tc := range [][3]uint64{{20, 10, 10}, {2, 100, 2}, {0, 100, 0}, {100, 100, 0}} {
		if got := counterDelta(tc[0], tc[1]); got != tc[2] {
			t.Fatalf("delta(%d,%d)=%d want %d", tc[0], tc[1], got, tc[2])
		}
	}
}

func TestReality39ProcObservationUnavailable(t *testing.T) {
	if !math.IsNaN(procCount(filepath.Join(t.TempDir(), "absent"))) {
		t.Fatal("unreadable observation became successful zero")
	}
	dir := t.TempDir()
	for _, name := range []string{"one", "two", "three"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if got := procCount(dir); got != 3 {
		t.Fatalf("observed %g entries want 3", got)
	}
}

func TestReality39MonitorUsesExpiringSamples(t *testing.T) {
	r := NewRegistry()
	sm := NewSystemMonitor(r, time.Millisecond)
	sm.collectRuntime()
	time.Sleep(10 * time.Millisecond)
	entry := r.Snapshot()[MetricRuntimeGoroutines].(map[string]any)
	if entry["status"] != "stale" || entry["scope"] != "agent process" {
		t.Fatalf("system samples did not expire: %#v", entry)
	}
}
