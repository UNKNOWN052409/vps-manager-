package adaptivetransport

import (
	"testing"
)

func TestNew(t *testing.T) {
	e := New()
	if e == nil {
		t.Fatal("expected non-nil engine")
	}
}

func TestNewBandwidthPool(t *testing.T) {
	bp := NewBandwidthPool()
	if bp == nil {
		t.Fatal("expected non-nil")
	}
}

func TestNewHealer(t *testing.T) {
	e := New()
	h := NewHealer(e)
	if h == nil {
		t.Fatal("expected non-nil")
	}
}

func TestPathType(t *testing.T) {
	if PathDirectTCP != "direct_tcp" {
		t.Errorf("PathDirectTCP = %q", PathDirectTCP)
	}
	if PathWebSocket != "websocket" {
		t.Errorf("PathWebSocket = %q", PathWebSocket)
	}
}

func TestPathRecord(t *testing.T) {
	pr := PathRecord{FromNode: "a", ToNode: "b", PathType: PathDirectTCP, RTTMs: 10.5}
	if pr.FromNode != "a" {
		t.Errorf("FromNode = %q", pr.FromNode)
	}
	if pr.RTTMs != 10.5 {
		t.Errorf("RTTMs = %f", pr.RTTMs)
	}
	score := pr.PathScore()
	if score <= 0 {
		t.Logf("PathScore = %f", score)
	}
}

func TestCongestionPattern(t *testing.T) {
	cp := CongestionPattern{AvgLatency: 50.0, AvgJitter: 5.0, AvgLoss: 0.01}
	if cp.AvgLatency != 50.0 {
		t.Errorf("AvgLatency = %f", cp.AvgLatency)
	}
}

func TestRecordPath(t *testing.T) {
	e := New()
	e.RecordPath("a", "b", PathDirectTCP, 10, 1, 0, 100)
	bp := e.BestPath("a", "b")
	if bp != nil && bp.RTTMs != 10 {
		t.Errorf("RTTMs = %f", bp.RTTMs)
	}
}
