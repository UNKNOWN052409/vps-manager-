package turbo

import (
	"context"
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/omega-vps/nexus/internal/adaptivetransport"
	"github.com/omega-vps/nexus/internal/fleet"
)

func localTCPListener(t *testing.T) (ln net.Listener, port int) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
	_, portStr, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	port, err = strconv.Atoi(portStr)
	if err != nil {
		t.Fatal(err)
	}
	return ln, port
}

func TestProbeCellConnectRTT_Success(t *testing.T) {
	ln, port := localTCPListener(t)
	defer ln.Close()

	dur, err := ProbeCellConnectRTT(context.Background(), "127.0.0.1", port, time.Second)
	if err != nil {
		t.Fatalf("probe: %v", err)
	}
	// On localhost, RTT can be sub-microsecond (measured as 0 on fast systems).
	// Allow >= 0 — the real value is measurable on real network links.
	if dur < 0 {
		t.Fatal("negative duration")
	}
}

func TestProbeCellConnectRTT_Timeout(t *testing.T) {
	// Blackhole / unroutable with short timeout
	_, err := ProbeCellConnectRTT(context.Background(), "172.16.254.254", 3128, 50*time.Millisecond)
	if err == nil {
		t.Fatal("expected error for unreachable")
	}
}

func TestPreflightDialProbes_RecordsMeasured(t *testing.T) {
	ln, port := localTCPListener(t)
	defer ln.Close()

	mgr, err := fleet.NewManager(t.TempDir() + "/fleet.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { mgr.Stop() })
	mgr.UpdateHeartbeat("cell-local", "test", "linux", "ubuntu", "amd64",
		10, 10, 100, 1000000, 1000000, 0, 0, 0, 0, 0, "127.0.0.1")

	eng := adaptivetransport.New()
	n := PreflightDialProbes(context.Background(), mgr, eng, "core", ProbeConfig{
		MaxCells:  4,
		Timeout:   time.Second,
		ProxyPort: port,
	})
	if n < 1 {
		t.Fatalf("expected >=1 probe, got %d", n)
	}
	plan, err := eng.RecommendDial("core", "cell-local")
	if err != nil {
		t.Fatal(err)
	}
	if !plan.Measured {
		t.Fatal("expected Measured after successful connect probe")
	}
	if plan.PathType != adaptivetransport.PathProxy {
		t.Fatalf("PathType=%s want proxy", plan.PathType)
	}
}

func TestPreflightDialProbes_NilSafe(t *testing.T) {
	if n := PreflightDialProbes(context.Background(), nil, nil, "core", ProbeConfig{}); n != 0 {
		t.Fatalf("got %d", n)
	}
}
