package main

import "testing"

func TestInitialHeartbeatUnavailableTelemetryFailsClosed(t *testing.T) {
	defer func() {
		if recovered := recover(); recovered != nil {
			t.Fatalf("initial heartbeat panicked instead of rejecting unavailable telemetry: %v", recovered)
		}
	}()
	a := &agent{}
	if err := a.sendHeartbeatTo(nil); err == nil {
		t.Fatal("uninitialized telemetry must reject initial registration")
	}
	a.connMu.RLock()
	defer a.connMu.RUnlock()
	if a.conn != nil {
		t.Fatal("failed initial heartbeat published a connection")
	}
}
