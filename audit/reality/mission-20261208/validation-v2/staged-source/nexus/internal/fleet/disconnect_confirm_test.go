package fleet

import (
	"testing"
	"time"
)

func TestHandleDisconnect_SetsConfirmedAndEscalate(t *testing.T) {
	mgr, err := NewManager(t.TempDir() + "/fleet-disc.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { mgr.Stop() })

	mgr.UpdateHeartbeat("n1", "g", "linux", "u", "amd64",
		1, 1, 100, 1, 1, 0, 0, 0, 0, 0, "10.0.0.1")
	mgr.HandleDisconnect("n1")
	n := mgr.GetNode("n1")
	if n == nil || n.Status != StatusRecovering {
		t.Fatalf("status=%v", n)
	}
	if n.ConfirmedDisconnectAt.IsZero() {
		t.Fatal("ConfirmedDisconnectAt not set")
	}
	time.Sleep(3 * time.Millisecond)
	var cb []string
	out := mgr.EscalateConfirmedDisconnects(time.Millisecond, func(id string) { cb = append(cb, id) })
	if len(out) != 1 || out[0] != "n1" {
		t.Fatalf("out=%v", out)
	}
	if len(cb) != 1 || cb[0] != "n1" {
		t.Fatalf("cb=%v", cb)
	}
	n = mgr.GetNode("n1")
	if n.Status != StatusRecovering {
		t.Fatalf("status=%s want RECOVERING", n.Status)
	}
}

func TestUpdateHeartbeat_ClearsConfirmedDisconnect(t *testing.T) {
	mgr, err := NewManager(t.TempDir() + "/fleet-disc2.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { mgr.Stop() })
	mgr.UpdateHeartbeat("n1", "g", "linux", "u", "amd64",
		1, 1, 100, 1, 1, 0, 0, 0, 0, 0, "10.0.0.1")
	mgr.HandleDisconnect("n1")
	mgr.UpdateHeartbeat("n1", "g", "linux", "u", "amd64",
		1, 1, 100, 1, 1, 0, 0, 0, 0, 0, "10.0.0.1")
	n := mgr.GetNode("n1")
	if n.Status != StatusAlive {
		t.Fatalf("status=%s", n.Status)
	}
	if !n.ConfirmedDisconnectAt.IsZero() {
		t.Fatal("ConfirmedDisconnectAt should clear on heartbeat")
	}
	out := mgr.EscalateConfirmedDisconnects(time.Millisecond, nil)
	if len(out) != 0 {
		t.Fatalf("should not escalate after reconnect: %v", out)
	}
}
