package transport

import (
	"context"
	"net"
	"sync"
	"testing"
	"time"
)

func TestConnectionPool_Basic(t *testing.T) {
	cp := NewConnectionPool(DefaultPoolConfig(), func(ctx context.Context) (net.Conn, error) {
		return net.DialTimeout("tcp", "127.0.0.1:1", time.Millisecond) // will fail but tests pool internals
	})
	defer cp.Close()

	stats := cp.Stats()
	if stats.MaxIdle != 10 {
		t.Errorf("expected MaxIdle 10, got %d", stats.MaxIdle)
	}
	if stats.MaxActive != 100 {
		t.Errorf("expected MaxActive 100, got %d", stats.MaxActive)
	}
}

func TestConnectionPool_AcquireLimit(t *testing.T) {
	dialFn := func(ctx context.Context) (net.Conn, error) {
		return &mockConn{}, nil
	}
	cfg := DefaultPoolConfig()
	cfg.MaxActive = 5
	cp := NewConnectionPool(cfg, dialFn)
	defer cp.Close()

	ctx := context.Background()
	conns := make([]net.Conn, 5)
	for i := 0; i < 5; i++ {
		conn, err := cp.Acquire(ctx)
		if err != nil {
			t.Fatalf("Acquire %d: %v", i, err)
		}
		conns[i] = conn
	}

	// Next acquire should fail (max active reached)
	_, err := cp.Acquire(ctx)
	if err == nil {
		t.Error("expected error when max active reached")
	}

	// Release one
	cp.Release(conns[0])

	// Now should succeed
	conn, err := cp.Acquire(ctx)
	if err != nil {
		t.Fatalf("Acquire after release: %v", err)
	}
	cp.Release(conn)
}

func TestConnectionPool_IdleReuse(t *testing.T) {
	var dialCount int
	dialFn := func(ctx context.Context) (net.Conn, error) {
		dialCount++
		return &mockConn{}, nil
	}
	cfg := DefaultPoolConfig()
	cp := NewConnectionPool(cfg, dialFn)
	defer cp.Close()

	ctx := context.Background()
	conn1, _ := cp.Acquire(ctx)
	conn2, _ := cp.Acquire(ctx)

	cp.Release(conn1)
	cp.Release(conn2)

	// Re-acquire — should reuse idle, not dial
	cp.Acquire(ctx)
	cp.Acquire(ctx)

	if dialCount > 2 {
		t.Errorf("expected at most 2 dials, got %d", dialCount)
	}
}

func TestConnectionPool_Close(t *testing.T) {
	dialFn := func(ctx context.Context) (net.Conn, error) {
		return &mockConn{}, nil
	}
	cp := NewConnectionPool(DefaultPoolConfig(), dialFn)
	cp.Close()
	// Double close should not panic
	cp.Close()
}

func TestConnectionPool_Concurrent(t *testing.T) {
	dialFn := func(ctx context.Context) (net.Conn, error) {
		return &mockConn{}, nil
	}
	cfg := DefaultPoolConfig()
	cfg.MaxActive = 50
	cp := NewConnectionPool(cfg, dialFn)
	defer cp.Close()

	var wg sync.WaitGroup
	ctx := context.Background()
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			conn, err := cp.Acquire(ctx)
			if err != nil {
				return
			}
			time.Sleep(time.Microsecond)
			cp.Release(conn)
		}()
	}
	wg.Wait()
}

func TestSocketManager_ReserveRelease(t *testing.T) {
	sm := NewSocketManager()
	if !sm.Reserve("tcp", "127.0.0.1:8080", 100) {
		t.Error("expected Reserve to succeed")
	}
	if sm.Reserve("tcp", "127.0.0.1:8080", 200) {
		t.Error("expected Reserve to fail for same address")
	}

	sockets := sm.List()
	if len(sockets) != 1 {
		t.Errorf("expected 1 socket, got %d", len(sockets))
	}

	sm.Release("tcp", "127.0.0.1:8080")
	sockets = sm.List()
	if len(sockets) != 0 {
		t.Errorf("expected 0 sockets after release, got %d", len(sockets))
	}
}

func TestPortManager_Reserve(t *testing.T) {
	pm := NewPortManager(1024, 65535, false)
	if err := pm.Reserve(8080, "http"); err != nil {
		t.Fatalf("Reserve 8080: %v", err)
	}
	if err := pm.Reserve(8080, "duplicate"); err == nil {
		t.Error("expected error for duplicate port")
	}
}

func TestPortManager_Allocate(t *testing.T) {
	pm := NewPortManager(20000, 20010, false)
	port, err := pm.Allocate("test")
	if err != nil {
		t.Fatalf("Allocate: %v", err)
	}
	if port < 20000 || port > 20010 {
		t.Errorf("expected port in range 20000-20010, got %d", port)
	}

	// Allocate all remaining
	count := pm.AvailableCount()
	for i := 0; i < count; i++ {
		pm.Allocate("test")
	}

	// Should be full now
	_, err = pm.Allocate("test")
	if err == nil {
		t.Error("expected error when no ports available")
	}
}

func TestPortManager_MarkUsed(t *testing.T) {
	pm := NewPortManager(1024, 65535, false)
	pm.MarkUsed(9090)
	if err := pm.Reserve(9090, "used"); err == nil {
		t.Error("expected error for used port")
	}
}

func TestPortManager_ListReserved(t *testing.T) {
	pm := NewPortManager(1024, 65535, false)
	pm.Reserve(3000, "svc1")
	pm.Reserve(3001, "svc2")

	reserved := pm.ListReserved()
	if len(reserved) != 2 {
		t.Errorf("expected 2 reserved, got %d", len(reserved))
	}
	if reserved[3000] != "svc1" {
		t.Errorf("expected svc1, got %q", reserved[3000])
	}
}

func TestPortManager_Release(t *testing.T) {
	pm := NewPortManager(1024, 65535, false)
	pm.Reserve(4000, "temp")
	pm.Release(4000)
	if err := pm.Reserve(4000, "reassigned"); err != nil {
		t.Errorf("expected release to free port: %v", err)
	}
}

func TestPortManager_PrivilegedPort(t *testing.T) {
	pm := NewPortManager(1024, 65535, false)
	if err := pm.Reserve(80, "http"); err == nil {
		t.Error("expected error for privileged port without allowSystem")
	}

	pm2 := NewPortManager(1024, 65535, true)
	if err := pm2.Reserve(80, "http"); err != nil {
		t.Errorf("expected OK with allowSystem: %v", err)
	}
}

func TestDNSManager_Resolve(t *testing.T) {
	dm := NewDNSManager(100 * time.Millisecond)
	ctx := context.Background()

	addrs, err := dm.Resolve(ctx, "localhost")
	if err != nil {
		t.Fatalf("Resolve localhost: %v", err)
	}
	if len(addrs) == 0 {
		t.Error("expected at least one address for localhost")
	}

	// Should be cached
	stats := dm.Stats()
	if stats.CacheSize != 1 {
		t.Errorf("expected cache size 1, got %d", stats.CacheSize)
	}
}

func TestDNSManager_Invalidate(t *testing.T) {
	dm := NewDNSManager(time.Hour)
	ctx := context.Background()
	dm.Resolve(ctx, "localhost")

	dm.Invalidate("localhost")
	stats := dm.Stats()
	if stats.CacheSize != 0 {
		t.Errorf("expected cache size 0 after invalidate, got %d", stats.CacheSize)
	}
}

func TestDNSManager_Clear(t *testing.T) {
	dm := NewDNSManager(time.Hour)
	ctx := context.Background()
	dm.Resolve(ctx, "localhost")
	dm.Resolve(ctx, "127.0.0.1")

	dm.Clear()
	stats := dm.Stats()
	if stats.CacheSize != 0 {
		t.Errorf("expected cache size 0 after clear, got %d", stats.CacheSize)
	}
}

func TestDNSManager_Concurrent(t *testing.T) {
	dm := NewDNSManager(time.Minute)
	ctx := context.Background()
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			dm.Resolve(ctx, "localhost")
			dm.Stats()
		}()
	}
	wg.Wait()
}

func TestInterfaceDiscoverer_List(t *testing.T) {
	id := NewInterfaceDiscoverer()
	ifaces, err := id.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(ifaces) == 0 {
		t.Log("no interfaces found (container?)")
	} else {
		t.Logf("found %d interfaces", len(ifaces))
	}
}

func TestInterfaceDiscoverer_ByName(t *testing.T) {
	id := NewInterfaceDiscoverer()
	iface, err := id.ByName("lo")
	if err != nil {
		t.Logf("ByName lo: %v (may not exist on all platforms)", err)
	} else {
		if iface.IsLoopback != true {
			t.Errorf("expected lo to be loopback")
		}
	}
}

func TestConnAccount_Basic(t *testing.T) {
	ca := NewConnAccount()
	ca.RecordRX(100)
	ca.RecordTX(200)
	ca.RecordRX(50)

	snap := ca.Snapshot()
	if snap.RXBytes != 150 {
		t.Errorf("expected 150 RX bytes, got %d", snap.RXBytes)
	}
	if snap.TXBytes != 200 {
		t.Errorf("expected 200 TX bytes, got %d", snap.TXBytes)
	}
	if snap.RXPackets != 2 {
		t.Errorf("expected 2 RX packets, got %d", snap.RXPackets)
	}
	if snap.TXPackets != 1 {
		t.Errorf("expected 1 TX packet, got %d", snap.TXPackets)
	}
}

func TestConnAccount_Labels(t *testing.T) {
	ca := NewConnAccount()
	ca.SetLabel("app", "test")
	ca.SetLabel("env", "dev")
}

func TestConnAccount_ZeroStart(t *testing.T) {
	ca := NewConnAccount()
	// Sleep briefly to ensure elapsed > 0
	time.Sleep(time.Millisecond)
	snap := ca.Snapshot()
	if snap.Elapsed <= 0 {
		t.Error("expected positive elapsed time")
	}
}

func TestBandwidthMonitor_Basic(t *testing.T) {
	bm := NewBandwidthMonitor()
	ca1 := NewConnAccount()
	ca2 := NewConnAccount()

	bm.Register("conn1", ca1)
	bm.Register("conn2", ca2)

	ca1.RecordRX(1000)
	ca2.RecordTX(2000)

	perConn := bm.PerConnSnapshots()
	if len(perConn) != 2 {
		t.Errorf("expected 2 connections, got %d", len(perConn))
	}

	total := bm.TotalSnapshot()
	if total.RXBytes != 1000 || total.TXBytes != 2000 {
		t.Errorf("expected 1000/2000 bytes, got %d/%d", total.RXBytes, total.TXBytes)
	}

	bm.Unregister("conn1")
	perConn = bm.PerConnSnapshots()
	if len(perConn) != 1 {
		t.Errorf("expected 1 connection after unregister, got %d", len(perConn))
	}
}

func TestBandwidthMonitor_Concurrent(t *testing.T) {
	bm := NewBandwidthMonitor()
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			ca := NewConnAccount()
			key := string(rune('A' + id))
			bm.Register(key, ca)
			ca.RecordRX(100)
			bm.TotalSnapshot()
		}(i)
	}
	wg.Wait()
}

func TestCompressor_Noop(t *testing.T) {
	c := &NoopCompressor{}
	if c.Name() != "none" {
		t.Errorf("expected 'none', got %q", c.Name())
	}

	data := []byte("hello world")
	compressed, err := c.Compress(data)
	if err != nil {
		t.Fatalf("Compress: %v", err)
	}
	if string(compressed) != string(data) {
		t.Errorf("expected same data, got %q", string(compressed))
	}

	decompressed, err := c.Decompress(compressed)
	if err != nil {
		t.Fatalf("Decompress: %v", err)
	}
	if string(decompressed) != string(data) {
		t.Errorf("expected same data, got %q", string(decompressed))
	}
}

// mockConn implements net.Conn for testing
type mockConn struct {
	net.Conn
}

func (m *mockConn) Read(b []byte) (n int, err error)  { return 0, nil }
func (m *mockConn) Write(b []byte) (n int, err error) { return len(b), nil }
func (m *mockConn) Close() error                       { return nil }
func (m *mockConn) LocalAddr() net.Addr               { return &mockAddr{"tcp", "127.0.0.1:0"} }
func (m *mockConn) RemoteAddr() net.Addr              { return &mockAddr{"tcp", "127.0.0.1:0"} }

type mockAddr struct {
	network string
	addr    string
}

func (a *mockAddr) Network() string { return a.network }
func (a *mockAddr) String() string  { return a.addr }

func BenchmarkConnectionPool(b *testing.B) {
	dialFn := func(ctx context.Context) (net.Conn, error) {
		return &mockConn{}, nil
	}
	cfg := DefaultPoolConfig()
	cp := NewConnectionPool(cfg, dialFn)
	defer cp.Close()

	ctx := context.Background()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		conn, _ := cp.Acquire(ctx)
		cp.Release(conn)
	}
}

func BenchmarkDNSResolve(b *testing.B) {
	dm := NewDNSManager(time.Hour)
	ctx := context.Background()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		dm.Resolve(ctx, "localhost")
	}
}
