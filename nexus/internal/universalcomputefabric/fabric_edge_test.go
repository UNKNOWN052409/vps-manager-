package universalcomputefabric

import (
	"testing"
)

// ── parseInt edge cases ──

func TestParseIntNegative(t *testing.T) {
	v := parseInt("-5", 10)
	if v != -5 {
		t.Errorf("parseInt(-5)=%d, want -5", v)
	}
}

func TestParseIntEmpty(t *testing.T) {
	v := parseInt("", 10)
	if v != 10 {
		t.Errorf("parseInt('')=%d, want default 10", v)
	}
}

func TestParseIntInvalid(t *testing.T) {
	v := parseInt("abc", 10)
	if v != 10 {
		t.Errorf("parseInt('abc')=%d, want default 10", v)
	}
}

func TestParseIntOverflow(t *testing.T) {
	// parseInt doesn't overflow check; large values are parsed as-is
	v := parseInt("999999999", 10)
	if v != 999999999 {
		t.Errorf("parseInt(999999999)=%d, want 999999999", v)
	}
}

// ── List with aliveOnly ──

func TestListAliveOnlyFalse(t *testing.T) {
	cp := NewCellPool()
	cp.AddOrUpdate("c1", "vps", "us-east", "", 2, 4, 50, 60, 0.5)
	cp.AddOrUpdate("c2", "vps", "us-west", "", 4, 8, 0, 10, 0.9)
	cells := cp.List("", "", "", false)
	if len(cells) < 2 {
		t.Errorf("expected >=2 cells with aliveOnly=false, got %d", len(cells))
	}
}

// ── Pool Stats with mixed pool ──

func TestPoolStatsMixed(t *testing.T) {
	cp := NewCellPool()
	cp.AddOrUpdate("c1", "vps", "us-east", "", 2, 4, 50, 80, 0.5)
	stats := cp.Stats()
	if stats == nil {
		t.Fatal("Stats returned nil")
	}
	total, ok := stats["total_cells"].(int)
	if !ok || total < 1 {
		t.Errorf("expected >=1 total_cells, got %v (ok=%v)", stats["total_cells"], ok)
	}
}

// ── Pool Stats on empty pool ──

func TestPoolStatsEmptyPool(t *testing.T) {
	cp := NewCellPool()
	stats := cp.Stats()
	if stats == nil {
		t.Fatal("Stats returned nil")
	}
	total, ok := stats["total_cells"].(int)
	if !ok || total != 0 {
		t.Errorf("expected 0 total_cells, got %v (ok=%v)", stats["total_cells"], ok)
	}
}
