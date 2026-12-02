package cognitive

import (
	"testing"
	"time"
)

// TestReserveCell_DoubleBookingBlocked proves a second plan cannot reserve
// the same cell while a live reservation exists — the previous
// implementation always returned true and stored nothing.
func TestReserveCell_DoubleBookingBlocked(t *testing.T) {
	s := NewScheduler()

	ok, expiry := s.ReserveCell("plan-a", "gpu-cell-1", time.Minute, "holder-a")
	if !ok {
		t.Fatal("first reservation should succeed")
	}
	if time.Until(expiry) <= 0 {
		t.Fatalf("expiry %v not in the future", expiry)
	}

	ok2, existing := s.ReserveCell("plan-b", "gpu-cell-1", time.Minute, "holder-b")
	if ok2 {
		t.Fatal("second plan must be blocked while reservation is live")
	}
	if !existing.Equal(expiry) {
		t.Fatalf("backoff expiry = %v, want original %v", existing, expiry)
	}
}

// TestReserveCell_TTLExpiry proves expired reservations free the cell.
func TestReserveCell_TTLExpiry(t *testing.T) {
	s := NewScheduler()

	if ok, _ := s.ReserveCell("plan-a", "cell-x", 30*time.Millisecond, "h"); !ok {
		t.Fatal("first reservation should succeed")
	}
	if !s.IsReserved("cell-x") {
		t.Fatal("cell should be reserved right after ReserveCell")
	}

	time.Sleep(60 * time.Millisecond)

	if s.IsReserved("cell-x") {
		t.Fatal("reservation must expire after TTL")
	}
	if ok, _ := s.ReserveCell("plan-b", "cell-x", time.Minute, "h2"); !ok {
		t.Fatal("cell must be reservable after TTL expiry")
	}
}

// TestReserveCell_ReleaseAndReReserve proves ReleaseReservation frees the
// cell for the next plan.
func TestReserveCell_ReleaseAndReReserve(t *testing.T) {
	s := NewScheduler()

	if ok, _ := s.ReserveCell("plan-a", "cell-y", time.Minute, "h"); !ok {
		t.Fatal("first reservation should succeed")
	}
	s.ReleaseReservation("plan-a")
	if s.IsReserved("cell-y") {
		t.Fatal("cell should be free after ReleaseReservation")
	}
	if ok, _ := s.ReserveCell("plan-b", "cell-y", time.Minute, "h2"); !ok {
		t.Fatal("re-reservation after release should succeed")
	}
}

// TestReserveCell_SamePlanRefresh proves a plan can extend its own hold.
func TestReserveCell_SamePlanRefresh(t *testing.T) {
	s := NewScheduler()

	if ok, _ := s.ReserveCell("plan-a", "cell-z", time.Minute, "h"); !ok {
		t.Fatal("first reservation should succeed")
	}
	ok, _ := s.ReserveCell("plan-a", "cell-z", 2*time.Minute, "h")
	if !ok {
		t.Fatal("same plan refreshing its own reservation should succeed")
	}
	if !s.IsReserved("cell-z") {
		t.Fatal("reservation should still be live after refresh")
	}
}
