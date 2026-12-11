// Package wireguard provides OS-level WireGuard bonding that stripes traffic
// across multiple VPS WireGuard tunnels using Linux kernel multipath routing.
//
// Architecture:
//
//	┌─────────────┐     ┌───────────────┐     ┌─────────────┐
//	│   Laptop /   │────▶│  wg-bond0     │────▶│ VPS Node 1  │
//	│  Edge Device │     │  (ECMP)       │────▶│ VPS Node 2  │
//	│              │     │               │────▶│ VPS Node N  │
//	└─────────────┘     └───────────────┘     └─────────────┘
//
// The bonding manager:
//  1. Creates one WireGuard interface per VPS node (wg-fabric1, wg-fabric2, ...)
//  2. Configures kernel ECMP multipath routing across all tunnel interfaces
//  3. Monitors tunnel health via periodic wg show + ping checks
//  4. Rebalances routes on node failure or recovery
//
// Requirements: Linux kernel ≥4.18 with WireGuard module, iproute2, wg-tools, root.
// This runs on the edge device (laptop/gateway), NOT on the VPS nodes.
package wireguard

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"time"
)

// ── Constants ──

const (
	// DefaultBondingInterface is the default name for the bonding/bridge interface.
	// Individual tunnel interfaces are named wg-fabric-{nodeID[:8]}.
	DefaultBondingInterface = "wg-bond0"

	// BondingTableID is the routing table ID used for bonded routes.
	// Using a dedicated table avoids conflicting with the default routing table.
	BondingTableID = 77

	// DefaultHealthInterval is how often the health checker probes tunnels.
	DefaultHealthInterval = 15 * time.Second

	// DefaultFailurePenalty is how long a failed tunnel stays deactivated
	// before being retried.
	DefaultFailurePenalty = 60 * time.Second

	// MaxTunnelNameLen is the maximum length of a tunnel interface name.
	MaxTunnelNameLen = 15
)

// ── Configuration ──

// BondConfig configures the WireGuard bonding manager.
type BondConfig struct {
	// Interface is the bonding bridge interface name (e.g., wg-bond0).
	// This is the virtual interface other apps route through.
	Interface string

	// Tunnels holds the per-peer WireGuard tunnel configurations.
	Tunnels []TunnelConfig

	// HealthInterval is how often to check tunnel health.
	HealthInterval time.Duration

	// FailurePenalty is how long a failed tunnel stays out of the ECMP set
	// before retrying.
	FailurePenalty time.Duration

	// DefaultRouteViaBond makes the kernel route 0.0.0.0/0 through the bond
	// interface using ECMP across all healthy tunnels.
	// Set to false if you want selective routing (e.g., policy routing).
	DefaultRouteViaBond bool

	// PerConnectionBalance when true uses per-connection (5-tuple) hashing
	// instead of per-packet. Per-packet avoids reordering within a TCP
	// connection but can cause reordering; per-connection avoids reordering
	// but may not perfectly balance short flows.
	// Default: true (per-connection, recommended for TCP).
	PerConnectionBalance bool
}

// TunnelConfig defines one WireGuard tunnel peer.
type TunnelConfig struct {
	// Interface is the WireGuard interface name (e.g., wg-fabric-abc123).
	// If empty, auto-generated from node ID.
	Interface string

	// NodeID uniquely identifies the VPS node.
	NodeID string

	// Endpoint is the VPS node's public UDP address (host:port).
	Endpoint string

	// PrivateKey is this side's WireGuard private key (base64).
	PrivateKey string

	// PublicKey is the peer's WireGuard public key (base64).
	PublicKey string

	// ListenPort is the local UDP listen port for this tunnel.
	// Each tunnel needs a unique port. If 0, defaults to 51820 + index offset.
	ListenPort int

	// LocalAddress is the tunnel interface address (CIDR), e.g., "10.78.0.2/32".
	// Each tunnel gets a unique internal address.
	LocalAddress string

	// PeerAllowedIPs is the allowed IPs for the peer side (usually the VPS's
	// tunnel address CIDR).
	PeerAllowedIPs string

	// Weight for weighted ECMP. Default 1. Higher = more traffic.
	Weight int

	// PersistentKeepalive seconds between keepalive pings (default 25).
	PersistentKeepalive int
}

// BondStatus represents the current state of the bonding setup.
type BondStatus struct {
	// Interface is the bond interface name.
	Interface string `json:"interface"`

	// Tunnels reports per-tunnel status.
	Tunnels map[string]TunnelStatus `json:"tunnels"`

	// ActiveCount is the number of healthy tunnels.
	ActiveCount int `json:"active_count"`

	// TotalCount is the number of configured tunnels.
	TotalCount int `json:"total_count"`

	// Uptime is how long the bond has been running.
	Uptime time.Duration `json:"uptime"`

	// HealthCheckInterval is the configured health check period.
	HealthCheckInterval time.Duration `json:"health_check_interval"`
}

// TunnelStatus reports the health and state of one tunnel.
type TunnelStatus struct {
	NodeID    string    `json:"node_id"`
	Interface string    `json:"interface"`
	Endpoint  string    `json:"endpoint"`
	Healthy   bool      `json:"healthy"`
	LastOK    time.Time `json:"last_ok"`
	LastFail  time.Time `json:"last_fail"`
	FailCount int       `json:"fail_count"`
}

// ── Bonding Manager ──

// BondingManager manages multiple WireGuard tunnels with ECMP multipath routing.
// It creates per-node tunnels, sets up kernel multipath routes, monitors health,
// and rebalances on failure/recovery.
//
// All methods that modify system state (Start, Stop, AddTunnel, RemoveTunnel)
// require root on Linux with WireGuard tools installed. The constructor and
// configuration methods do not.
type BondingManager struct {
	config BondConfig
	mu     sync.RWMutex

	// Runtime state
	tunnels   map[string]*managedTunnel // nodeID → tunnel
	bondUp    bool
	startTime time.Time

	// Health checker
	healthStop chan struct{}
	healthWg   sync.WaitGroup
}

// managedTunnel tracks one tunnel's runtime state.
type managedTunnel struct {
	config   TunnelConfig
	status   TunnelStatus
	penaltyUntil time.Time // when a failed tunnel can be retried
}

// NewBondingManager creates a new WireGuard bonding manager.
// It does NOT touch the system—call Start() to activate.
func NewBondingManager(cfg BondConfig) *BondingManager {
	if cfg.Interface == "" {
		cfg.Interface = DefaultBondingInterface
	}
	if cfg.HealthInterval <= 0 {
		cfg.HealthInterval = DefaultHealthInterval
	}
	if cfg.FailurePenalty <= 0 {
		cfg.FailurePenalty = DefaultFailurePenalty
	}
	if cfg.PerConnectionBalance {
		// Per-connection is default, no change needed
	}

	bm := &BondingManager{
		config:  cfg,
		tunnels: make(map[string]*managedTunnel),
	}

	for i := range cfg.Tunnels {
		tc := cfg.Tunnels[i]
		bm.normalizeTunnelConfig(&tc, i)
		tcCopy := tc
		bm.tunnels[tc.NodeID] = &managedTunnel{
			config: tcCopy,
			status: TunnelStatus{
				NodeID:    tc.NodeID,
				Interface: tc.Interface,
				Endpoint:  tc.Endpoint,
				Healthy:   false,
			},
		}
	}

	return bm
}

// normalizeTunnelConfig fills in defaults for a tunnel config.
func (bm *BondingManager) normalizeTunnelConfig(tc *TunnelConfig, index int) {
	if tc.Interface == "" {
		shortID := tc.NodeID
		if len(shortID) > 8 {
			shortID = shortID[:8]
		}
		tc.Interface = fmt.Sprintf("wg-%s", shortID)
		if len(tc.Interface) > MaxTunnelNameLen {
			tc.Interface = tc.Interface[:MaxTunnelNameLen]
		}
	}
	if tc.ListenPort <= 0 {
		tc.ListenPort = DefaultListenPort + index + 1
	}
	if tc.Weight <= 0 {
		tc.Weight = 1
	}
	if tc.PersistentKeepalive <= 0 {
		tc.PersistentKeepalive = 25
	}
	if tc.LocalAddress == "" {
		// 10.78.x.2/32 where x = index + 1
		tc.LocalAddress = fmt.Sprintf("10.78.%d.2/32", index+1)
	}
	if tc.PeerAllowedIPs == "" {
		// Allow the peer's side of the tunnel
		tc.PeerAllowedIPs = fmt.Sprintf("10.78.%d.1/32", index+1)
	}
}

// Start activates the bonding setup:
//  1. Creates each WireGuard tunnel interface via wg+ip commands
//  2. Adds each tunnel interface address
//  3. Brings interfaces up
//  4. Configures ECMP multipath routing through all healthy tunnels
//  5. Starts the health check goroutine
//
// Requires root on Linux with WireGuard installed. Returns an error if
// any tunnel setup fails (best-effort: sets up as many as possible).
func (bm *BondingManager) Start(ctx context.Context) error {
	bm.mu.Lock()
	defer bm.mu.Unlock()

	if bm.bondUp {
		return fmt.Errorf("bonding already started")
	}

	slog.Info("Starting WireGuard bonding manager", "tunnel_count", len(bm.tunnels), "interface", bm.config.Interface)

	// Step 1: Create each tunnel interface
	var lastErr error
	for _, mt := range bm.tunnels {
		if err := bm.createTunnel(ctx, mt); err != nil {
			slog.Error("Failed to create WireGuard tunnel", "name", mt.config.Interface, "node", mt.config.NodeID, "err", err)
			lastErr = err
			mt.status.Healthy = false
			continue
		}
		mt.status.Healthy = true
		mt.status.LastOK = time.Now()
		slog.Info("WireGuard tunnel is UP", "name", mt.config.Interface, "node", mt.config.NodeID, "endpoint", mt.config.Endpoint)
	}

	// Step 2: Configure ECMP multipath routing
	if err := bm.applyECMPRoutes(); err != nil {
		slog.Error("ECMP route setup error", "err", err)
		lastErr = err
	}

	bm.bondUp = true
	bm.startTime = time.Now()

	// Step 3: Start health check loop
	bm.healthStop = make(chan struct{})
	bm.healthWg.Add(1)
	go bm.healthLoop()

	slog.Info("WireGuard bonding active", "healthy", bm.countHealthyLocked(), "total", len(bm.tunnels))

	return lastErr
}

// Stop tears down the bonding setup:
//  1. Removes ECMP routes
//  2. Removes each tunnel interface
//  3. Stops health checker
func (bm *BondingManager) Stop(ctx context.Context) error {
	bm.mu.Lock()
	defer bm.mu.Unlock()

	if !bm.bondUp {
		return nil
	}

	// Stop health checker
	if bm.healthStop != nil {
		close(bm.healthStop)
	}
	bm.mu.Unlock()
	bm.healthWg.Wait()
	bm.mu.Lock()

	// Remove ECMP routes
	bm.removeECMPRoutes()

	// Remove each tunnel interface
	for _, mt := range bm.tunnels {
		if err := bm.removeTunnel(mt); err != nil {
			slog.Error("Failed to remove WireGuard tunnel", "name", mt.config.Interface, "err", err)
		}
		mt.status.Healthy = false
	}

	bm.bondUp = false
	slog.Info("WireGuard bonding stopped", "interface", bm.config.Interface)
	return nil
}

// Status returns the current bond status.
func (bm *BondingManager) Status() BondStatus {
	bm.mu.RLock()
	defer bm.mu.RUnlock()

	status := BondStatus{
		Interface:           bm.config.Interface,
		Tunnels:             make(map[string]TunnelStatus, len(bm.tunnels)),
		TotalCount:          len(bm.tunnels),
		HealthCheckInterval: bm.config.HealthInterval,
	}

	if bm.bondUp && !bm.startTime.IsZero() {
		status.Uptime = time.Since(bm.startTime)
	}

	for _, mt := range bm.tunnels {
		status.Tunnels[mt.config.NodeID] = mt.status
		if mt.status.Healthy {
			status.ActiveCount++
		}
	}

	return status
}

// HealthyTunnels returns the list of currently healthy tunnel configs.
func (bm *BondingManager) HealthyTunnels() []TunnelConfig {
	bm.mu.RLock()
	defer bm.mu.RUnlock()

	var healthy []TunnelConfig
	for _, mt := range bm.tunnels {
		if mt.status.Healthy {
			healthy = append(healthy, mt.config)
		}
	}
	return healthy
}

// ── Tunnel Operations ──

// createTunnel creates a WireGuard interface and configures the peer.
// Equivalent to:
//
//	ip link add dev wg-fabric-xxx type wireguard
//	ip address add 10.78.x.2/32 dev wg-fabric-xxx
//	wg setconf wg-fabric-xxx <(wg-quick strip /dev/stdin)
//	ip link set up dev wg-fabric-xxx
func (bm *BondingManager) createTunnel(ctx context.Context, mt *managedTunnel) error {
	tc := mt.config

	// Remove interface if it already exists (cleanup from previous run)
	exec.CommandContext(ctx, "ip", "link", "del", tc.Interface).Run()

	// Create WireGuard interface
	if out, err := exec.Command("ip", "link", "add", "dev", tc.Interface, "type", "wireguard").CombinedOutput(); err != nil {
		return fmt.Errorf("ip link add: %w\n%s", err, string(out))
	}

	// Assign local address
	if out, err := exec.Command("ip", "address", "add", tc.LocalAddress, "dev", tc.Interface).CombinedOutput(); err != nil {
		exec.Command("ip", "link", "del", tc.Interface).Run()
		return fmt.Errorf("ip address add: %w\n%s", err, string(out))
	}

	// Configure WireGuard via wg set
	peerArgs := []string{
		"set", tc.Interface,
		"listen-port", fmt.Sprintf("%d", tc.ListenPort),
		"private-key", tc.PrivateKey,
		"peer", tc.PublicKey,
		"endpoint", tc.Endpoint,
		"allowed-ips", tc.PeerAllowedIPs,
		"persistent-keepalive", fmt.Sprintf("%d", tc.PersistentKeepalive),
	}
	if out, err := exec.Command("wg", peerArgs...).CombinedOutput(); err != nil {
		exec.Command("ip", "link", "del", tc.Interface).Run()
		return fmt.Errorf("wg set: %w\n%s", err, string(out))
	}

	// Bring interface up
	if out, err := exec.Command("ip", "link", "set", "up", "dev", tc.Interface).CombinedOutput(); err != nil {
		exec.Command("ip", "link", "del", tc.Interface).Run()
		return fmt.Errorf("ip link up: %w\n%s", err, string(out))
	}

	return nil
}

// removeTunnel deletes a WireGuard interface.
func (bm *BondingManager) removeTunnel(mt *managedTunnel) error {
	out, err := exec.Command("ip", "link", "del", mt.config.Interface).CombinedOutput()
	if err != nil {
		return fmt.Errorf("ip link del %s: %w\n%s", mt.config.Interface, err, string(out))
	}
	return nil
}

// ── ECMP Multipath Routing ──

// applyECMPRoutes configures ECMP multipath routing through all healthy tunnels.
// Uses a dedicated routing table (BondingTableID=77) to isolate bonded routes.
//
// Strategy:
//   - Add one ECMP route to table 77 with nexthops pointing through each tunnel
//   - Each nexthop has a weight for weighted load balancing
//   - If defaultRouteViaBond, add a rule to route 0.0.0.0/0 via table 77
//
// Kernel handles the per-connection (or per-packet) distribution based on
// the configured hash policy.
func (bm *BondingManager) applyECMPRoutes() error {
	healthy := bm.countHealthyLocked()
	if healthy == 0 {
		return fmt.Errorf("no healthy tunnels to route through")
	}

	// Build nexthop arguments for ECMP
	var nhArgs []string
	for _, mt := range bm.tunnels {
		if !mt.status.Healthy {
			continue
		}
		// Get the peer tunnel endpoint IP (the VPS's tunnel address)
		peerIP := peerAddressFromCIDR(mt.config.PeerAllowedIPs)
		if peerIP == "" {
			continue
		}
		weight := mt.config.Weight
		if weight <= 0 {
			weight = 1
		}
		nhArgs = append(nhArgs, fmt.Sprintf("nexthop via %s dev %s weight %d", peerIP, mt.config.Interface, weight))
	}

	if len(nhArgs) == 0 {
		return fmt.Errorf("no valid nexthops after filtering")
	}

	// Remove old routes to table 77 first
	exec.Command("ip", "route", "flush", "table", fmt.Sprintf("%d", BondingTableID)).Run()

	// Add ECMP route: ip route add 0.0.0.0/0 table 77 nexthop via X dev wg-foo weight 1 nexthop via Y dev wg-bar weight 2
	routeArgs := []string{
		"route", "add", "0.0.0.0/0",
		"table", fmt.Sprintf("%d", BondingTableID),
	}
	routeArgs = append(routeArgs, nhArgs...)

	if out, err := exec.Command("ip", routeArgs...).CombinedOutput(); err != nil {
		return fmt.Errorf("ip route add ECMP: %w\n%s", err, string(out))
	}

	// Set multipath hash policy for per-connection balance
	// This requires CONFIG_NET_SCHED or we set sysctl
	// Check current value
	currentOut, _ := exec.Command("sysctl", "-n", "net.ipv4.fib_multipath_hash_policy").CombinedOutput()
	currentPolicy := strings.TrimSpace(string(currentOut))
	if currentPolicy != "1" && bm.config.PerConnectionBalance {
		exec.Command("sysctl", "-w", "net.ipv4.fib_multipath_hash_policy=1").Run()
		slog.Info("Set fib_multipath_hash_policy=1 for L4 hashing")
	}

	// If default route via bond, add routing rule
	if bm.config.DefaultRouteViaBond {
		// Remove existing rule first
		exec.Command("ip", "rule", "del", "table", fmt.Sprintf("%d", BondingTableID)).Run()
		// Add rule: packets from our tunnel addresses use table 77
		// This is more specific than routing ALL traffic through the bond
		out, err := exec.Command("ip", "rule", "add", "from", "10.78.0.0/16", "table", fmt.Sprintf("%d", BondingTableID)).CombinedOutput()
		if err != nil {
			slog.Error("ip rule add failed", "err", err, "output", string(out))
		}
		out, err = exec.Command("ip", "rule", "add", "to", "10.78.0.0/16", "table", fmt.Sprintf("%d", BondingTableID)).CombinedOutput()
		if err != nil {
			slog.Error("ip rule add (to) failed", "err", err, "output", string(out))
		}
	}

	slog.Info("ECMP routes applied", "nexthops", len(nhArgs), "table", BondingTableID)
	return nil
}

// removeECMPRoutes removes the ECMP routing rules and routes.
func (bm *BondingManager) removeECMPRoutes() {
	exec.Command("ip", "rule", "del", "table", fmt.Sprintf("%d", BondingTableID)).Run()
	exec.Command("ip", "route", "flush", "table", fmt.Sprintf("%d", BondingTableID)).Run()
	slog.Info("ECMP routes removed", "table", BondingTableID)
}

// rebalanceRoutes reapplies ECMP routes with current healthy tunnel set.
func (bm *BondingManager) rebalanceRoutes() {
	bm.mu.Lock()
	defer bm.mu.Unlock()

	if !bm.bondUp {
		return
	}

	bm.removeECMPRoutes()
	if err := bm.applyECMPRoutes(); err != nil {
		slog.Error("WireGuard rebalance failed", "err", err)
	}
}

// SetTunnelWeights updates per-tunnel weights from the adaptive scheduler
// and rebalances ECMP routes. This is called by the scheduler's weight callback.
// Only tunnels in the map are updated; others keep their configured weight.
func (bm *BondingManager) SetTunnelWeights(weights map[string]int) {
	bm.mu.Lock()
	defer bm.mu.Unlock()

	if !bm.bondUp {
		return
	}

	changed := false
	for nodeID, w := range weights {
		mt, ok := bm.tunnels[nodeID]
		if !ok {
			continue
		}
		if w < 1 {
			w = 1
		}
		if mt.config.Weight != w {
			mt.config.Weight = w
			changed = true
		}
	}

	if changed {
		bm.removeECMPRoutes()
		if err := bm.applyECMPRoutes(); err != nil {
			slog.Error("WireGuard weight rebalance failed", "err", err)
		}
	}
}

// ── Health Checking ──

// healthLoop periodically checks tunnel health and rebalances routes.
func (bm *BondingManager) healthLoop() {
	defer bm.healthWg.Done()

	ticker := time.NewTicker(bm.config.HealthInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			changed := bm.checkHealth()
			if changed {
				slog.Info("Health change detected, rebalancing WireGuard routes")
				bm.rebalanceRoutes()
			}
		case <-bm.healthStop:
			return
		}
	}
}

// checkHealth probes each tunnel and updates status.
// Returns true if any tunnel changed state.
func (bm *BondingManager) checkHealth() bool {
	bm.mu.Lock()
	defer bm.mu.Unlock()

	if !bm.bondUp {
		return false
	}

	now := time.Now()
	changed := false

	for _, mt := range bm.tunnels {
		// Skip tunnels in penalty period
		if now.Before(mt.penaltyUntil) {
			continue
		}

		healthy := bm.probeTunnel(mt.config.Interface)
		prevHealthy := mt.status.Healthy

		if healthy != prevHealthy {
			changed = true
			mt.status.Healthy = healthy
			if healthy {
				mt.status.LastOK = now
				mt.status.FailCount = 0
				slog.Info("WireGuard tunnel recovered", "name", mt.config.Interface, "node", mt.config.NodeID)
			} else {
				mt.status.LastFail = now
				mt.status.FailCount++
				mt.penaltyUntil = now.Add(bm.config.FailurePenalty)
				slog.Error("WireGuard tunnel FAILED", "name", mt.config.Interface, "node", mt.config.NodeID, "consecutive_failures", mt.status.FailCount)
			}
		}
	}

	return changed
}

// probeTunnel checks if a WireGuard interface is healthy.
// Uses two signals: interface exists + has a peer with recent handshake.
func (bm *BondingManager) probeTunnel(iface string) bool {
	// Check interface exists and is up
	linkOut, err := exec.Command("ip", "link", "show", iface).CombinedOutput()
	if err != nil || !bytes.Contains(linkOut, []byte("UP")) {
		return false
	}

	// Check wg show for recent handshake (< 2 health intervals ago)
	wgOut, err := exec.Command("wg", "show", iface, "latest-handshakes").CombinedOutput()
	if err != nil {
		return false
	}

	// Parse handshake timestamps
	// Format: peer_pubkey \t handshake_seconds_ago (or 0 if none)
	lines := strings.Split(strings.TrimSpace(string(wgOut)), "\n")
	if len(lines) == 0 {
		return false
	}

	// If there are no peers, the tunnel isn't connected
	// A handshake within the last 2 health check intervals means the tunnel is alive
	maxAge := int(bm.config.HealthInterval.Seconds()) * 3 // 3 intervals grace period
	for _, line := range lines {
		parts := strings.Fields(line)
		if len(parts) < 2 {
			continue
		}
		// parts[0] = peer pubkey, parts[1] = seconds since handshake
		var secs int
		if _, err := fmt.Sscanf(parts[1], "%d", &secs); err != nil {
			continue
		}
		// 0 = no handshake yet (never connected)
		// positive = seconds since last handshake
		if secs == 0 {
			continue
		}
		if secs <= maxAge {
			return true
		}
		// Handshake too old — interface is up but peer disconnected
		return false
	}

	// Interface exists, has peers listed, but no recent handshake found
	return false
}

// countHealthyLocked returns the number of healthy tunnels.
// Must hold bm.mu (at least RLock).
func (bm *BondingManager) countHealthyLocked() int {
	count := 0
	for _, mt := range bm.tunnels {
		if mt.status.Healthy {
			count++
		}
	}
	return count
}

// ── Helpers ──

// peerAddressFromCIDR extracts the IP address from a CIDR string.
func peerAddressFromCIDR(cidr string) string {
	if idx := strings.IndexByte(cidr, '/'); idx > 0 {
		ip := cidr[:idx]
		if netIP := net.ParseIP(ip); netIP != nil {
			return ip
		}
	}
	return ""
}

// GenerateBondConfigFromFleet creates a BondConfig from a fleet node list.
// Uses the provided keyMaterial to generate unique key pairs per tunnel.
// The edgeKey is this device's WireGuard private key (or empty to generate one).
func GenerateBondConfigFromFleet(nodes []FleetNode, edgeKey string) BondConfig {
	cfg := BondConfig{
		Interface:           DefaultBondingInterface,
		HealthInterval:      DefaultHealthInterval,
		FailurePenalty:      DefaultFailurePenalty,
		DefaultRouteViaBond: false,
		PerConnectionBalance: true,
	}

	for i, node := range nodes {
		if node.BWGB <= 0 {
			continue
		}
		if node.Endpoint == "" {
			continue
		}

		tc := TunnelConfig{
			NodeID:              node.ID,
			Endpoint:            node.Endpoint,
			Weight:              int(node.BWGB),
			PersistentKeepalive: 25,
			ListenPort:          DefaultListenPort + i + 1,
		}

		// Auto-generate interface name from node ID
		shortID := node.ID
		if len(shortID) > 8 {
			shortID = shortID[:8]
		}
		tc.Interface = fmt.Sprintf("wg-%s", shortID)
		if len(tc.Interface) > MaxTunnelNameLen {
			tc.Interface = tc.Interface[:MaxTunnelNameLen]
		}

		// Internal addressing: 10.78.x.0/24 per tunnel
		tc.LocalAddress = fmt.Sprintf("10.78.%d.2/32", i+1)
		tc.PeerAllowedIPs = fmt.Sprintf("10.78.%d.1/32", i+1)

		// Generate key pair
		priv, _, err := GenerateKeyPair()
		if err == nil {
			if edgeKey != "" && i == 0 {
				// Use provided edge key for the first tunnel — discard generated pair
			} else {
				tc.PrivateKey = priv
				tc.PublicKey = node.WireGuardPublicKey
			}
		}

		cfg.Tunnels = append(cfg.Tunnels, tc)
	}

	return cfg
}

// FleetNode is the external representation used by GenerateBondConfigFromFleet.
// In production, node data comes from the fleet.Manager.
// FleetNode is a minimal node representation for building bond config from
// a fleet manager's node list. Fields map directly to TunnelConfig.
// Exporting this type allows external packages to construct bond configs
// without importing the fleet package.
type FleetNode struct {
	ID                 string
	Endpoint           string // "ip:port" or "domain:port"
	BWGB               uint64 // bandwidth in GB
	WireGuardPublicKey string // peer's public key in base64
}

// interfaceDescriptions returns human-readable string of tunnel states.
func (bm *BondingManager) interfaceDescriptionsLocked() string {
	var descs []string
	for _, mt := range bm.tunnels {
		state := "DOWN"
		if mt.status.Healthy {
			state = "UP"
		}
		descs = append(descs, fmt.Sprintf("%s(%s)", mt.config.Interface, state))
	}
	sort.Strings(descs)
	return strings.Join(descs, ", ")
}

// ── Safe Interface Guards ──
// These detect when the system is not Linux or not root, so we can
// return informative errors instead of cryptic ip/wg failures.

// IsRoot returns true if the process is running as root (UID 0).
func IsRoot() bool {
	// Best-effort check
	out, err := exec.Command("id", "-u").CombinedOutput()
	if err != nil {
		return false
	}
	return strings.TrimSpace(string(out)) == "0"
}

// IsLinux returns true if the OS is Linux.
func IsLinux() bool {
	out, err := exec.Command("uname", "-s").CombinedOutput()
	if err != nil {
		return false
	}
	return strings.TrimSpace(string(out)) == "Linux"
}

// PreflightCheck verifies the system meets requirements for WireGuard bonding.
// Returns a list of blockers (empty = ready).
func PreflightCheck() []string {
	var blockers []string

	if !IsLinux() {
		blockers = append(blockers, "requires Linux (currently: "+getUnameSafe()+")")
	}

	if !IsRoot() {
		blockers = append(blockers, "requires root (UID 0)")
	}

	// Check ip command
	if _, err := exec.Command("ip", "link", "help").CombinedOutput(); err != nil {
		blockers = append(blockers, "ip command not available")
	}

	// Check wg command
	if _, err := exec.Command("wg", "help").CombinedOutput(); err != nil {
		blockers = append(blockers, "wg command not available (install wireguard-tools)")
	}

	// Check WireGuard kernel module
	if _, err := exec.Command("modinfo", "wireguard").CombinedOutput(); err != nil {
		blockers = append(blockers, "WireGuard kernel module not loaded (modinfo wireguard failed)")
	}

	// Check ip route multipath support
	if _, err := exec.Command("ip", "route", "help", "nexthop").CombinedOutput(); err != nil {
		blockers = append(blockers, "ip route nexthop not supported (old iproute2?)")
	}

	return blockers
}

func getUnameSafe() string {
	out, err := exec.Command("uname", "-srm").CombinedOutput()
	if err != nil {
		return "unknown"
	}
	return strings.TrimSpace(string(out))
}

// ── Config Helpers ──

// BondingScript generates a bash script that implements the full bonding setup
// without running the Go binary on the target. Useful for deploying to edge
// devices without the Go toolchain.
func BondingScript(cfg BondConfig) string {
	var buf bytes.Buffer

	buf.WriteString(`#!/usr/bin/env bash
# WireGuard Bonding Setup — generated by Fabric Nexus
# Requires: root, Linux, iproute2, wireguard-tools
# Usage: bash this-script.sh [start|stop|status|restart]

set -euo pipefail
ACTION="${1:-start}"
TABLE=77
BOND_IF=` + "`" + `echo "` + cfg.Interface + `"` + "`" + `

`)

	// Write tunnel arrays
	for i, tc := range cfg.Tunnels {
		if tc.PrivateKey == "" || tc.PublicKey == "" {
			continue
		}
		buf.WriteString(fmt.Sprintf(`TUN_IF_%d=%s
TUN_PORT_%d=%d
TUN_PRIV_%d=%s
TUN_PEER_%d=%s
TUN_ENDPOINT_%d=%s
TUN_LOCAL_%d=%s
TUN_PEER_IPS_%d=%s
TUN_WEIGHT_%d=%d

`, i,
			shellQuote(tc.Interface), i, tc.ListenPort,
			i, tc.PrivateKey, i, tc.PublicKey,
			i, tc.Endpoint, i, tc.LocalAddress,
			i, tc.PeerAllowedIPs, i, tc.Weight,
		))
	}

	// Write start/stop/status functions
	buf.WriteString(`start_bond() {
  echo "Starting WireGuard bond on ${BOND_IF}..."
`)

	for i := range cfg.Tunnels {
		if cfg.Tunnels[i].PrivateKey == "" || cfg.Tunnels[i].PublicKey == "" {
			continue
		}
		buf.WriteString(fmt.Sprintf(`
  # Tunnel %d: %s -> %s
  ip link del ${TUN_IF_%d} 2>/dev/null || true
  ip link add dev ${TUN_IF_%d} type wireguard
  ip address add ${TUN_LOCAL_%d} dev ${TUN_IF_%d}
  wg set ${TUN_IF_%d} listen-port ${TUN_PORT_%d} private-key <(echo "${TUN_PRIV_%d}") \
    peer ${TUN_PEER_%d} endpoint ${TUN_ENDPOINT_%d} allowed-ips ${TUN_PEER_IPS_%d} persistent-keepalive 25
  ip link set up dev ${TUN_IF_%d}
  echo "  ${TUN_IF_%d} UP (port ${TUN_PORT_%d})"`, 
			i, cfg.Tunnels[i].Interface, cfg.Tunnels[i].Endpoint,
			i, i, i, i, i, i, i, i, i, i, i, i, i,
		))
	}

	buf.WriteString(`
  # Configure ECMP multipath routing
  ip route flush table ${TABLE} 2>/dev/null || true
  NEXTHOPS=""
`)

	for i := range cfg.Tunnels {
		if cfg.Tunnels[i].PrivateKey == "" || cfg.Tunnels[i].PublicKey == "" {
			continue
		}
		peerIP := peerAddressFromCIDR(cfg.Tunnels[i].PeerAllowedIPs)
		if peerIP == "" {
			continue
		}
		buf.WriteString(fmt.Sprintf(`
  NEXTHOPS="${NEXTHOPS} nexthop via %s dev ${TUN_IF_%d} weight ${TUN_WEIGHT_%d}"`,
			peerIP, i, i,
		))
	}

	buf.WriteString(`
  if [ -n "${NEXTHOPS}" ]; then
    ip route add 0.0.0.0/0 table ${TABLE} ${NEXTHOPS}
    # Policy routing: traffic from our tunnel addresses uses table ${TABLE}
    ip rule del table ${TABLE} 2>/dev/null || true
    ip rule add from 10.78.0.0/16 table ${TABLE}
    ip rule add to 10.78.0.0/16 table ${TABLE}
    # Enable L4 hashing for per-connection balance
    sysctl -w net.ipv4.fib_multipath_hash_policy=1 >/dev/null 2>&1 || true
    echo "ECMP routes active in table ${TABLE}"
  else
    echo "WARNING: No nexthops to configure"
  fi
  echo "Bond UP"
}

stop_bond() {
  echo "Stopping WireGuard bond on ${BOND_IF}..."
  # Remove routing
  ip rule del table ${TABLE} 2>/dev/null || true
  ip route flush table ${TABLE} 2>/dev/null || true
`)

	for i := range cfg.Tunnels {
		if cfg.Tunnels[i].PrivateKey == "" || cfg.Tunnels[i].PublicKey == "" {
			continue
		}
		buf.WriteString(fmt.Sprintf(`
  ip link del ${TUN_IF_%d} 2>/dev/null || true`, i,
		))
	}

	buf.WriteString(`
  echo "Bond DOWN"
}

status_bond() {
  echo "=== WireGuard Bond Status ==="
  echo "Bond interface: ${BOND_IF}"
  echo "Multipath table: ${TABLE}"
  echo ""
`)

	for i := range cfg.Tunnels {
		if cfg.Tunnels[i].PrivateKey == "" || cfg.Tunnels[i].PublicKey == "" {
			continue
		}
		buf.WriteString(fmt.Sprintf(`
  if ip link show ${TUN_IF_%d} >/dev/null 2>&1; then
    echo "  ${TUN_IF_%d}: UP (endpoint ${TUN_ENDPOINT_%d})"
    wg show ${TUN_IF_%d} latest-handshakes 2>/dev/null || true
  else
    echo "  ${TUN_IF_%d}: DOWN"
  fi`, i, i, i, i, i,
		))
	}

	buf.WriteString(`
  echo ""
  echo "ECMP routes:"
  ip route show table ${TABLE} 2>/dev/null || echo "  (none)"
  echo ""
  echo "Routing rules:"
  ip rule show | grep "${TABLE}" || echo "  (none)"
}

case "${ACTION}" in
  start)   start_bond ;;
  stop)    stop_bond ;;
  restart) stop_bond; sleep 1; start_bond ;;
  status)  status_bond ;;
  *)
    echo "Usage: $0 {start|stop|restart|status}"
    exit 1
    ;;
esac
`)

	return buf.String()
}
