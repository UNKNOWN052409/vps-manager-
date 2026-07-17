package bond

import (
	"context"
	"testing"
	"time"
)

// ── NewBondServer with nil auth creates acceptAll verifier ──

func TestNewBondServerNilAuth(t *testing.T) {
	srv, err := NewBondServer(37910, nil, nil)
	if err != nil {
		t.Fatalf("NewBondServer with nil auth failed: %v", err)
	}
	if srv == nil {
		t.Fatal("expected non-nil server")
	}
	// Start and stop quickly
	ctx, cancel := context.WithCancel(context.Background())
	ch := make(chan error, 1)
	go func() {
		ch <- srv.Start(ctx)
	}()
	time.Sleep(50 * time.Millisecond)
	cancel()
	err = <-ch
	// We expect either ctx.Canceled or no error (clean stop)
	if err != nil && err.Error() != "bond server stopped" && err.Error() != "context canceled" {
		t.Errorf("unexpected start error: %v", err)
	}
}

// ── probeAll with nil conn (should not panic) ──

func TestProbeAllNoConn(t *testing.T) {
	b := New(37900)
	// Don't start — conn is nil
	b.probeAll()
	// Verify bond is in initial state after calling probeAll on nil conn
	if b.Running() {
		t.Error("bond should not be running without Start")
	}
	if len(b.Peers()) != 0 {
		t.Errorf("expected 0 peers, got %d", len(b.Peers()))
	}
}

// ── InitFromEnv with BOND_SERVER set to empty string ──

func TestInitFromEnvEmptyServer(t *testing.T) {
	t.Setenv("BOND_PORT", "37893")
	t.Setenv("BOND_SERVER", "")
	cfg := InitFromEnv()
	if cfg != nil {
		t.Error("InitFromEnv with empty BOND_SERVER should return nil")
	}
}
