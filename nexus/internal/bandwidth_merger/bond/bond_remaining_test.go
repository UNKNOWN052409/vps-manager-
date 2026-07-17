package bond

import (
	"context"
	"net"
	"os"
	"testing"
	"time"
)

func TestInitFromEnv_EmptyServerVar(t *testing.T) {
	// Cover: server == "" → return nil
	// InitFromEnv calls DefaultConfig which reads environment
	os.Unsetenv("BOND_SERVER")
	result := InitFromEnv()
	if result != nil {
		t.Fatal("expected nil when BOND_SERVER is empty")
	}
}

func TestNewBondServer_ZeroPort(t *testing.T) {
	bs, err := NewBondServer(0, nil, nil)
	if err != nil {
		t.Fatalf("NewBondServer failed: %v", err)
	}
	if bs.port != DefaultPort {
		t.Fatalf("expected port %d for zero input, got %d", DefaultPort, bs.port)
	}
}

func TestNewBondServer_NegativePortNum(t *testing.T) {
	bs, err := NewBondServer(-5, nil, nil)
	if err != nil {
		t.Fatalf("NewBondServer failed: %v", err)
	}
	if bs.port != DefaultPort {
		t.Fatalf("expected port %d for negative input, got %d", DefaultPort, bs.port)
	}
}

func TestNewBondServer_NilAuthCreatesAcceptAll(t *testing.T) {
	bs, err := NewBondServer(37920, nil, nil)
	if err != nil {
		t.Fatalf("NewBondServer failed: %v", err)
	}
	if bs.auth == nil {
		t.Fatal("auth should not be nil")
	}
}

func TestBondServer_StartBlockedPort(t *testing.T) {
	// Bind the port first to cause conflict
	ln, err := net.ListenUDP("udp", &net.UDPAddr{Port: 37921, IP: net.IPv4zero})
	if err != nil {
		t.Skipf("cannot bind: %v", err)
	}
	defer ln.Close()

	bs, err := NewBondServer(37921, nil, nil)
	if err != nil {
		t.Fatalf("NewBondServer failed: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	err = bs.Start(ctx)
	if err == nil {
		t.Fatal("expected error for port in use")
	}
}

func TestBondServer_StatsWithClientEntries(t *testing.T) {
	bs, err := NewBondServer(37922, nil, nil)
	if err != nil {
		t.Fatalf("NewBondServer failed: %v", err)
	}
	client := &bondClient{
		addr:      &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 50000},
		token:     "test",
		connected: true,
		lastSeen:  time.Now(),
	}
	bs.mu.Lock()
	bs.clients["127.0.0.1:50000"] = client
	bs.mu.Unlock()
	stats := bs.Stats()
	if stats == nil {
		t.Fatal("expected non-nil stats")
	}
}

func TestProbeLoop_DoneChannelCloses(t *testing.T) {
	bond := New(37923)
	err := bond.Start()
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	time.Sleep(50 * time.Millisecond)
	bond.Stop()
	// probeLoop should have returned via <-b.done
}

func TestGenerateToken_HexLength(t *testing.T) {
	token, err := GenerateToken()
	if err != nil {
		t.Fatalf("GenerateToken failed: %v", err)
	}
	// 32 bytes → 64 hex chars
	if len(token) != 64 {
		t.Fatalf("expected 64 hex chars, got %d", len(token))
	}
}

func TestConnect_UnresolvableAddress(t *testing.T) {
	_, err := Connect("nonexistent.invalid:37893", "test-token")
	if err == nil {
		t.Fatal("expected error for unresolvable address")
	}
}
