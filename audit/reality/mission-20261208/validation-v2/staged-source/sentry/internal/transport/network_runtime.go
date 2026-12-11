// Package transport — Network Runtime (Phase 2, Module 5).
//
// Extends the Phase 1 transport layer with connection pools, socket
// management, port management, DNS caching, interface discovery,
// bandwidth accounting, and traffic monitoring.
package transport

import (
	"context"
	"fmt"
	"net"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

// ─────────────────────────────────────────────────────────────────────
// ConnectionPool — reusable connection pool with max-idle and TTL
// ─────────────────────────────────────────────────────────────────────

// PoolConn wraps a net.Conn with pool metadata.
type PoolConn struct {
	net.Conn
	pool       *ConnectionPool
	createdAt  time.Time
	lastUsedAt time.Time
	closed     bool
}

// PoolConfig configures the connection pool.
type PoolConfig struct {
	MaxIdle     int           // max idle connections (default 10)
	MaxActive   int           // max active connections (default 100)
	IdleTimeout time.Duration // close idle connections after this (default 5min)
	TTL         time.Duration // max connection lifetime (default 30min)
	WaitTimeout time.Duration // how long to wait for a connection (default 1s)
}

// DefaultPoolConfig returns a sensible default.
func DefaultPoolConfig() PoolConfig {
	return PoolConfig{
		MaxIdle:     10,
		MaxActive:   100,
		IdleTimeout: 5 * time.Minute,
		TTL:         30 * time.Minute,
		WaitTimeout: 1 * time.Second,
	}
}

// ConnectionPool manages a pool of reusable network connections.
type ConnectionPool struct {
	cfg    PoolConfig
	dialFn func(ctx context.Context) (net.Conn, error)

	mu       sync.Mutex
	idle     []*PoolConn
	active   int
	created  atomic.Int64
	acquired atomic.Int64
	released atomic.Int64
	closed   bool
	stopCh   chan struct{}
}

// NewConnectionPool creates a connection pool.
func NewConnectionPool(cfg PoolConfig, dialFn func(ctx context.Context) (net.Conn, error)) *ConnectionPool {
	if cfg.MaxIdle <= 0 {
		cfg.MaxIdle = 10
	}
	if cfg.MaxActive <= 0 {
		cfg.MaxActive = 100
	}
	if cfg.IdleTimeout <= 0 {
		cfg.IdleTimeout = 5 * time.Minute
	}
	if cfg.TTL <= 0 {
		cfg.TTL = 30 * time.Minute
	}
	if cfg.WaitTimeout <= 0 {
		cfg.WaitTimeout = 1 * time.Second
	}

	cp := &ConnectionPool{
		cfg:    cfg,
		dialFn: dialFn,
		idle:   make([]*PoolConn, 0, cfg.MaxIdle),
		stopCh: make(chan struct{}),
	}

	// Start idle reaper
	go cp.reapLoop()

	return cp
}

// Acquire gets a connection from the pool, or creates a new one.
func (cp *ConnectionPool) Acquire(ctx context.Context) (net.Conn, error) {
	cp.mu.Lock()

	if cp.closed {
		cp.mu.Unlock()
		return nil, fmt.Errorf("transport: pool closed")
	}

	// Try idle connections
	for len(cp.idle) > 0 {
		pc := cp.idle[len(cp.idle)-1]
		cp.idle = cp.idle[:len(cp.idle)-1]

		// Check if connection is stale
		if time.Since(pc.createdAt) > cp.cfg.TTL {
			pc.Conn.Close()
			cp.mu.Unlock()
			continue
		}
		if time.Since(pc.lastUsedAt) > cp.cfg.IdleTimeout {
			pc.Conn.Close()
			cp.mu.Unlock()
			continue
		}

		cp.active++
		cp.acquired.Add(1)
		cp.mu.Unlock()
		return pc, nil
	}

	// Check active limit
	if cp.active >= cp.cfg.MaxActive {
		cp.mu.Unlock()
		return nil, fmt.Errorf("transport: pool max active connections (%d) reached", cp.cfg.MaxActive)
	}

	cp.active++
	cp.mu.Unlock()

	// Dial new connection
	conn, err := cp.dialFn(ctx)
	if err != nil {
		cp.mu.Lock()
		cp.active--
		cp.mu.Unlock()
		return nil, fmt.Errorf("transport: pool dial: %w", err)
	}

	cp.created.Add(1)
	cp.acquired.Add(1)
	return &PoolConn{
		Conn:      conn,
		pool:      cp,
		createdAt: time.Now(),
		lastUsedAt: time.Now(),
	}, nil
}

// Release returns a connection to the pool.
func (cp *ConnectionPool) Release(conn net.Conn) {
	pc, ok := conn.(*PoolConn)
	if !ok {
		conn.Close()
		return
	}

	pc.lastUsedAt = time.Now()

	cp.mu.Lock()
	defer cp.mu.Unlock()

	cp.active--
	cp.released.Add(1)

	if cp.closed {
		pc.Conn.Close()
		return
	}

	// Return to idle if under limit and not stale
	if len(cp.idle) < cp.cfg.MaxIdle &&
		time.Since(pc.createdAt) <= cp.cfg.TTL &&
		time.Since(pc.lastUsedAt) <= cp.cfg.IdleTimeout {
		cp.idle = append(cp.idle, pc)
	} else {
		pc.Conn.Close()
	}
}

// Close closes all connections and shuts down the pool.
func (cp *ConnectionPool) Close() {
	cp.mu.Lock()
	if cp.closed {
		cp.mu.Unlock()
		return
	}
	cp.closed = true
	idle := cp.idle
	cp.idle = nil
	cp.mu.Unlock()

	close(cp.stopCh)
	for _, pc := range idle {
		pc.Conn.Close()
	}
}

// Stats returns pool statistics.
func (cp *ConnectionPool) Stats() PoolStats {
	cp.mu.Lock()
	defer cp.mu.Unlock()

	return PoolStats{
		Idle:        len(cp.idle),
		Active:      cp.active,
		Created:     cp.created.Load(),
		Acquired:    cp.acquired.Load(),
		Released:    cp.released.Load(),
		MaxIdle:     cp.cfg.MaxIdle,
		MaxActive:   cp.cfg.MaxActive,
	}
}

func (cp *ConnectionPool) reapLoop() {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-cp.stopCh:
			return
		case <-ticker.C:
			cp.reap()
		}
	}
}

func (cp *ConnectionPool) reap() {
	cp.mu.Lock()
	defer cp.mu.Unlock()

	now := time.Now()
	kept := cp.idle[:0]
	for _, pc := range cp.idle {
		if now.After(pc.createdAt.Add(cp.cfg.TTL)) ||
			now.After(pc.lastUsedAt.Add(cp.cfg.IdleTimeout)) {
			pc.Conn.Close()
		} else {
			kept = append(kept, pc)
		}
	}
	cp.idle = kept
}

// PoolStats exposes pool metrics.
type PoolStats struct {
	Idle      int   `json:"idle"`
	Active    int   `json:"active"`
	Created   int64 `json:"created"`
	Acquired  int64 `json:"acquired"`
	Released  int64 `json:"released"`
	MaxIdle   int   `json:"max_idle"`
	MaxActive int   `json:"max_active"`
}

// ─────────────────────────────────────────────────────────────────────
// SocketManager — Unix/TCP socket lifecycle
// ─────────────────────────────────────────────────────────────────────

// SocketInfo describes a managed socket.
type SocketInfo struct {
	Network     string    `json:"network"` // "tcp", "unix", "tcp4", "tcp6"
	Address     string    `json:"address"`
	PID         int       `json:"pid"`          // owning PID
	CreatedAt   time.Time `json:"created_at"`
	IsListening bool      `json:"is_listening"`
	RefCount    int       `json:"ref_count"`
}

// SocketManager manages socket lifecycle and prevents conflicts.
type SocketManager struct {
	mu        sync.Mutex
	sockets   map[string]*SocketInfo // "network:address" -> info
}

// NewSocketManager creates a socket manager.
func NewSocketManager() *SocketManager {
	return &SocketManager{
		sockets: make(map[string]*SocketInfo),
	}
}

// Reserve marks an address as reserved to prevent conflicts.
func (sm *SocketManager) Reserve(network, address string, pid int) bool {
	key := network + ":" + address
	sm.mu.Lock()
	defer sm.mu.Unlock()

	if existing, ok := sm.sockets[key]; ok && existing.RefCount > 0 {
		return false // already in use
	}

	sm.sockets[key] = &SocketInfo{
		Network:     network,
		Address:     address,
		PID:         pid,
		CreatedAt:   time.Now(),
		IsListening: true,
		RefCount:    1,
	}
	return true
}

// Release removes a reservation.
func (sm *SocketManager) Release(network, address string) {
	key := network + ":" + address
	sm.mu.Lock()
	defer sm.mu.Unlock()

	if info, ok := sm.sockets[key]; ok {
		info.RefCount--
		if info.RefCount <= 0 {
			delete(sm.sockets, key)
		}
	}
}

// List returns all managed sockets.
func (sm *SocketManager) List() []SocketInfo {
	sm.mu.Lock()
	defer sm.mu.Unlock()

	out := make([]SocketInfo, 0, len(sm.sockets))
	for _, info := range sm.sockets {
		out = append(out, *info)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Address < out[j].Address
	})
	return out
}

// ─────────────────────────────────────────────────────────────────────
// PortManager — port allocation and reservation
// ─────────────────────────────────────────────────────────────────────

// PortManager manages TCP/UDP port allocation.
type PortManager struct {
	mu          sync.Mutex
	reserved    map[int]string // port -> description
	used        map[int]bool   // ports currently in use
	minPort     int
	maxPort     int
	allowSystem bool // allow ports below 1024
}

// NewPortManager creates a port manager.
func NewPortManager(minPort, maxPort int, allowSystem bool) *PortManager {
	if minPort <= 0 {
		minPort = 1024
	}
	if maxPort <= 0 || maxPort > 65535 {
		maxPort = 65535
	}
	return &PortManager{
		reserved:    make(map[int]string),
		used:        make(map[int]bool),
		minPort:     minPort,
		maxPort:     maxPort,
		allowSystem: allowSystem,
	}
}

// Reserve allocates a specific port. Returns error if already taken.
func (pm *PortManager) Reserve(port int, description string) error {
	if port < 0 || port > 65535 {
		return fmt.Errorf("transport: invalid port %d", port)
	}
	if port < 1024 && !pm.allowSystem {
		return fmt.Errorf("transport: port %d is privileged", port)
	}

	pm.mu.Lock()
	defer pm.mu.Unlock()

	if _, taken := pm.reserved[port]; taken {
		return fmt.Errorf("transport: port %d already reserved (%s)", port, pm.reserved[port])
	}
	if pm.used[port] {
		return fmt.Errorf("transport: port %d already in use", port)
	}

	pm.reserved[port] = description
	return nil
}

// Allocate finds and reserves the next available port.
func (pm *PortManager) Allocate(description string) (int, error) {
	pm.mu.Lock()
	defer pm.mu.Unlock()

	for port := pm.minPort; port <= pm.maxPort; port++ {
		if _, taken := pm.reserved[port]; taken {
			continue
		}
		if pm.used[port] {
			continue
		}
		if port < 1024 && !pm.allowSystem {
			continue
		}
		pm.reserved[port] = description
		return port, nil
	}
	return 0, fmt.Errorf("transport: no available ports in range %d-%d", pm.minPort, pm.maxPort)
}

// Release frees a reserved port.
func (pm *PortManager) Release(port int) {
	pm.mu.Lock()
	delete(pm.reserved, port)
	delete(pm.used, port)
	pm.mu.Unlock()
}

// MarkUsed marks a port as in-use (detected externally).
func (pm *PortManager) MarkUsed(port int) {
	pm.mu.Lock()
	pm.used[port] = true
	pm.mu.Unlock()
}

// ListReserved returns all reserved ports.
func (pm *PortManager) ListReserved() map[int]string {
	pm.mu.Lock()
	defer pm.mu.Unlock()
	cp := make(map[int]string, len(pm.reserved))
	for k, v := range pm.reserved {
		cp[k] = v
	}
	return cp
}

// AvailableCount returns number of unreserved ports in range.
func (pm *PortManager) AvailableCount() int {
	pm.mu.Lock()
	defer pm.mu.Unlock()

	count := 0
	for port := pm.minPort; port <= pm.maxPort; port++ {
		if _, taken := pm.reserved[port]; !taken && !pm.used[port] {
			count++
		}
	}
	return count
}

// ─────────────────────────────────────────────────────────────────────
// DNSManager — caching DNS resolver
// ─────────────────────────────────────────────────────────────────────

// DNSCacheEntry holds a resolved address and TTL.
type DNSCacheEntry struct {
	Addresses  []string
	ResolvedAt time.Time
	TTL        time.Duration
}

// DNSManager provides cached DNS resolution.
type DNSManager struct {
	mu      sync.Mutex
	cache   map[string]*DNSCacheEntry
	ttl     time.Duration
}

// NewDNSManager creates a caching DNS resolver.
func NewDNSManager(ttl time.Duration) *DNSManager {
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	return &DNSManager{
		cache: make(map[string]*DNSCacheEntry),
		ttl:   ttl,
	}
}

// Resolve resolves a hostname, using cache if available.
func (dm *DNSManager) Resolve(ctx context.Context, hostname string) ([]string, error) {
	// Check cache first
	dm.mu.Lock()
	if entry, ok := dm.cache[hostname]; ok && time.Since(entry.ResolvedAt) < entry.TTL {
		dm.mu.Unlock()
		return entry.Addresses, nil
	}
	dm.mu.Unlock()

	// Do actual resolution
	addrs, err := net.DefaultResolver.LookupHost(ctx, hostname)
	if err != nil {
		return nil, fmt.Errorf("transport: dns resolve %s: %w", hostname, err)
	}

	dm.mu.Lock()
	dm.cache[hostname] = &DNSCacheEntry{
		Addresses:  addrs,
		ResolvedAt: time.Now(),
		TTL:        dm.ttl,
	}
	dm.mu.Unlock()

	return addrs, nil
}

// Invalidate removes a cached entry.
func (dm *DNSManager) Invalidate(hostname string) {
	dm.mu.Lock()
	delete(dm.cache, hostname)
	dm.mu.Unlock()
}

// Clear empties the DNS cache.
func (dm *DNSManager) Clear() {
	dm.mu.Lock()
	dm.cache = make(map[string]*DNSCacheEntry)
	dm.mu.Unlock()
}

// Stats returns DNS cache statistics.
func (dm *DNSManager) Stats() DNSStats {
	dm.mu.Lock()
	defer dm.mu.Unlock()

	var total, expired int
	now := time.Now()
	for _, e := range dm.cache {
		total++
		if now.After(e.ResolvedAt.Add(e.TTL)) {
			expired++
		}
	}
	return DNSStats{
		CacheSize: total,
		Expired:   expired,
	}
}

// DNSStats contains DNS cache statistics.
type DNSStats struct {
	CacheSize int `json:"cache_size"`
	Expired   int `json:"expired"`
}

// ─────────────────────────────────────────────────────────────────────
// NetworkInterface discovery
// ─────────────────────────────────────────────────────────────────────

// InterfaceInfo describes a network interface.
type InterfaceInfo struct {
	Name         string   `json:"name"`
	Index        int      `json:"index"`
	MTU          int      `json:"mtu"`
	MAC          string   `json:"mac"`
	Flags        string   `json:"flags"`
	Addresses    []string `json:"addresses"` // IP addresses
	Speed        int64    `json:"speed"`     // Mbps (0 if unknown)
	IsLoopback   bool     `json:"is_loopback"`
	IsUp         bool     `json:"is_up"`
}

// InterfaceDiscoverer discovers network interfaces and their properties.
type InterfaceDiscoverer struct{}

// NewInterfaceDiscoverer creates an interface discoverer.
func NewInterfaceDiscoverer() *InterfaceDiscoverer {
	return &InterfaceDiscoverer{}
}

// List returns all network interfaces with their properties.
func (id *InterfaceDiscoverer) List() ([]InterfaceInfo, error) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return nil, fmt.Errorf("transport: interface list: %w", err)
	}

	result := make([]InterfaceInfo, 0, len(interfaces))
	for _, iface := range interfaces {
		info := InterfaceInfo{
			Name:       iface.Name,
			Index:      iface.Index,
			MTU:        iface.MTU,
			MAC:        iface.HardwareAddr.String(),
			Flags:      iface.Flags.String(),
			IsLoopback: iface.Flags&net.FlagLoopback != 0,
			IsUp:       iface.Flags&net.FlagUp != 0,
		}

		addrs, err := iface.Addrs()
		if err == nil {
			for _, addr := range addrs {
				info.Addresses = append(info.Addresses, addr.String())
			}
		}

		result = append(result, info)
	}

	return result, nil
}

// ByName returns an interface by name.
func (id *InterfaceDiscoverer) ByName(name string) (*InterfaceInfo, error) {
	iface, err := net.InterfaceByName(name)
	if err != nil {
		return nil, fmt.Errorf("transport: interface %s: %w", name, err)
	}

	info := InterfaceInfo{
		Name:       iface.Name,
		Index:      iface.Index,
		MTU:        iface.MTU,
		MAC:        iface.HardwareAddr.String(),
		Flags:      iface.Flags.String(),
		IsLoopback: iface.Flags&net.FlagLoopback != 0,
		IsUp:       iface.Flags&net.FlagUp != 0,
	}

	addrs, err := iface.Addrs()
	if err == nil {
		for _, addr := range addrs {
			info.Addresses = append(info.Addresses, addr.String())
		}
	}

	return &info, nil
}

// ─────────────────────────────────────────────────────────────────────
// Bandwidth accounting — per-connection byte counters
// ─────────────────────────────────────────────────────────────────────

// ConnAccount tracks bytes in/out for a connection.
type ConnAccount struct {
	RXBytes       atomic.Int64
	TXBytes       atomic.Int64
	RXPackets     atomic.Int64
	TXPackets     atomic.Int64
	StartTime     time.Time
	mu            sync.Mutex
	labels        map[string]string
}

// NewConnAccount creates a bandwidth account for a connection.
func NewConnAccount() *ConnAccount {
	return &ConnAccount{
		StartTime: time.Now(),
		labels:    make(map[string]string),
	}
}

// RecordRX records received bytes.
func (ca *ConnAccount) RecordRX(n int64) { ca.RXBytes.Add(n); ca.RXPackets.Add(1) }

// RecordTX records transmitted bytes.
func (ca *ConnAccount) RecordTX(n int64) { ca.TXBytes.Add(n); ca.TXPackets.Add(1) }

// SetLabel sets a metadata label.
func (ca *ConnAccount) SetLabel(key, value string) { ca.mu.Lock(); ca.labels[key] = value; ca.mu.Unlock() }

// Snapshot returns current bandwidth statistics.
func (ca *ConnAccount) Snapshot() BandwidthSnapshot {
	elapsed := time.Since(ca.StartTime)
	rx := ca.RXBytes.Load()
	tx := ca.TXBytes.Load()

	return BandwidthSnapshot{
		RXBytes:      rx,
		TXBytes:      tx,
		RXPackets:    ca.RXPackets.Load(),
		TXPackets:    ca.TXPackets.Load(),
		RXRate:       float64(rx) / elapsed.Seconds(),
		TXRate:       float64(tx) / elapsed.Seconds(),
		Elapsed:      elapsed,
		StartTime:    ca.StartTime,
	}
}

// BandwidthSnapshot is a point-in-time bandwidth measurement.
type BandwidthSnapshot struct {
	RXBytes      int64         `json:"rx_bytes"`
	TXBytes      int64         `json:"tx_bytes"`
	RXPackets    int64         `json:"rx_packets"`
	TXPackets    int64         `json:"tx_packets"`
	RXRate       float64       `json:"rx_rate_bps"` // bytes per second
	TXRate       float64       `json:"tx_rate_bps"`
	Elapsed      time.Duration `json:"elapsed"`
	StartTime    time.Time     `json:"start_time"`
}

// BandwidthMonitor aggregates bandwidth across multiple connections.
type BandwidthMonitor struct {
	mu         sync.Mutex
	accounts   map[string]*ConnAccount // key -> account
}

// NewBandwidthMonitor creates a bandwidth monitor.
func NewBandwidthMonitor() *BandwidthMonitor {
	return &BandwidthMonitor{
		accounts: make(map[string]*ConnAccount),
	}
}

// Register adds a connection to monitor.
func (bm *BandwidthMonitor) Register(key string, account *ConnAccount) {
	bm.mu.Lock()
	bm.accounts[key] = account
	bm.mu.Unlock()
}

// Unregister removes a connection from monitoring.
func (bm *BandwidthMonitor) Unregister(key string) {
	bm.mu.Lock()
	delete(bm.accounts, key)
	bm.mu.Unlock()
}

// TotalSnapshot returns aggregate bandwidth across all connections.
func (bm *BandwidthMonitor) TotalSnapshot() BandwidthSnapshot {
	bm.mu.Lock()
	defer bm.mu.Unlock()

	var total BandwidthSnapshot
	for _, acct := range bm.accounts {
		snap := acct.Snapshot()
		total.RXBytes += snap.RXBytes
		total.TXBytes += snap.TXBytes
		total.RXPackets += snap.RXPackets
		total.TXPackets += snap.TXPackets
		total.RXRate += snap.RXRate
		total.TXRate += snap.TXRate
	}
	return total
}

// PerConnSnapshots returns bandwidth per connection.
func (bm *BandwidthMonitor) PerConnSnapshots() map[string]BandwidthSnapshot {
	bm.mu.Lock()
	defer bm.mu.Unlock()

	result := make(map[string]BandwidthSnapshot, len(bm.accounts))
	for key, acct := range bm.accounts {
		result[key] = acct.Snapshot()
	}
	return result
}

// ─────────────────────────────────────────────────────────────────────
// Compression interfaces (future transport abstraction)
// ─────────────────────────────────────────────────────────────────────

// Compressor compresses data for transport.
type Compressor interface {
	// Compress compresses data.
	Compress(data []byte) ([]byte, error)

	// Decompress decompresses data.
	Decompress(data []byte) ([]byte, error)

	// Name returns the compression algorithm name (e.g., "gzip", "zstd").
	Name() string
}

// NoopCompressor is a pass-through compressor.
type NoopCompressor struct{}

func (c *NoopCompressor) Compress(data []byte) ([]byte, error)   { out := make([]byte, len(data)); copy(out, data); return out, nil }
func (c *NoopCompressor) Decompress(data []byte) ([]byte, error) { out := make([]byte, len(data)); copy(out, data); return out, nil }
func (c *NoopCompressor) Name() string                           { return "none" }
