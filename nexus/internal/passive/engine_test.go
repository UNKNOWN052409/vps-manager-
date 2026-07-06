package passive

import (
	"path/filepath"
	"testing"
	"time"
)

func TestSaveLoadRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "passive.json")
	e := NewEngine()
	e.ObserveBandwidth("cell-a", 10*1024*1024, time.Second, true, "")
	e.ObserveLatency("cell-a", 25*time.Millisecond)
	if err := e.Save(path); err != nil {
		t.Fatalf("save: %v", err)
	}

	loaded := NewEngine()
	if err := loaded.Load(path); err != nil {
		t.Fatalf("load: %v", err)
	}
	snap := loaded.Snapshot()
	if len(snap.Nodes) != 1 {
		t.Fatalf("nodes=%d want 1", len(snap.Nodes))
	}
	if snap.Nodes[0].NodeID != "cell-a" || snap.Nodes[0].Successes != 1 || snap.Nodes[0].EWMAThroughputMB <= 0 {
		t.Fatalf("bad loaded stats: %+v", snap.Nodes[0])
	}
}

func TestLoadMissingIsOK(t *testing.T) {
	e := NewEngine()
	if err := e.Load(filepath.Join(t.TempDir(), "missing.json")); err != nil {
		t.Fatalf("missing load should be ok: %v", err)
	}
}
