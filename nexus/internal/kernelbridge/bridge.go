// Package kernelbridge provides kernel-level network operations:
// TUN/TAP creation, raw packet capture, and kernel stats collection.
// All operations work CGO_ENABLED=0 and require CAP_NET_ADMIN + CAP_NET_RAW.
//go:build linux
package kernelbridge

import (
	"errors"
	"fmt"
	"os"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

// ── TUN/TAP Device ──

// TUNDevice represents a kernel TUN/TAP virtual interface.
type TUNDevice struct {
	name   string
	mtu    int
	fd     int
	mu     sync.Mutex
	running bool
	stats  TUNStats
}

// TUNConfig describes a TUN interface to create.
type TUNConfig struct {
	Name    string // e.g., "fabric-bridge0"
	MTU     int    // default 1500
	Persist bool   // keep after bridge exits
}

// TUNStats holds runtime statistics for a TUN device.
type TUNStats struct {
	RxPackets    int64 `json:"rx_packets"`
	TxPackets    int64 `json:"tx_packets"`
	RxBytes      int64 `json:"rx_bytes"`
	TxBytes      int64 `json:"tx_bytes"`
	RxDropped    int64 `json:"rx_dropped"`
	TxDropped    int64 `json:"tx_dropped"`
	Uptime       int64 `json:"uptime_seconds"`
	StartedAt time.Time `json:"-"`
}

const (
	// ioctl TUN/TAP constants
	tunSetIff      = 0x400454ca
	tunSetPersist  = 0x400454cb
	tunGetIff      = 0x800454d2
	iffTap         = 0x0002
	iffTun         = 0x0001
	iffNoPi        = 0x1000
	iffMultiQueue  = 0x0100

	// Path to clone device
	cloneDevPath = "/dev/net/tun"
)

// CreateTUN creates a persistent TUN interface.
// Requires CAP_NET_ADMIN.
func CreateTUN(cfg TUNConfig) (*TUNDevice, error) {
	if cfg.Name == "" {
		cfg.Name = "fabric-bridge0"
	}
	if cfg.MTU <= 0 {
		cfg.MTU = 1500
	}

	// Open clone device
	fd, err := syscall.Open(cloneDevPath, syscall.O_RDWR, 0)
	if err != nil {
		return nil, fmt.Errorf("open /dev/net/tun: %w", err)
	}

	// Prepare ifreq struct
	var ifr [64]byte
	copy(ifr[:], cfg.Name)
	ifr[16] = byte(iffTun) | byte(iffNoPi>>8)
	ifr[17] = byte(iffNoPi & 0xff)

	// Create TUN
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), tunSetIff, uintptr(unsafe.Pointer(&ifr[0])))
	if errno != 0 {
		syscall.Close(fd)
		return nil, fmt.Errorf("ioctl TUNSETIFF: %w", errno)
	}

	// Get actual interface name
	devName := string(ifr[:bytesNulIndex(ifr[:])])
	if devName == "" {
		devName = cfg.Name
	}

	// Persist if requested
	if cfg.Persist {
		_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), tunSetPersist, uintptr(1))
		if errno != 0 {
			syscall.Close(fd)
			return nil, fmt.Errorf("ioctl TUNSETPERSIST: %w", errno)
		}
	}

	// Set MTU via netlink
	if err := setMTU(devName, cfg.MTU); err != nil {
		// Non-fatal — TUN still works with default MTU
		fmt.Fprintf(os.Stderr, "Warning: failed to set MTU: %v\n", err)
	}

	return &TUNDevice{
		name:    devName,
		mtu:     cfg.MTU,
		fd:      fd,
		running: true,
		stats:   TUNStats{StartedAt: time.Now()},
	}, nil
}

// Read reads a raw packet from the TUN interface.
func (t *TUNDevice) Read(buf []byte) (int, error) {
	return syscall.Read(t.fd, buf)
}

// Write writes a raw packet to the TUN interface.
func (t *TUNDevice) Write(buf []byte) (int, error) {
	return syscall.Write(t.fd, buf)
}

// Close closes the TUN device and removes it from kernel.
func (t *TUNDevice) Close() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.running = false
	return syscall.Close(t.fd)
}

// Name returns the interface name.
func (t *TUNDevice) Name() string { return t.name }

// Stats returns current TUN statistics.
func (t *TUNDevice) Stats() TUNStats {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.stats.Uptime = int64(time.Since(t.stats.StartedAt).Seconds())
	// Merge with kernel stats from /proc/net/dev
	t.updateStatsFromProc()
	return t.stats
}

func (t *TUNDevice) updateStatsFromProc() {
	data, err := os.ReadFile("/proc/net/dev")
	if err != nil {
		return
	}
	lines := splitLines(string(data))
	for _, line := range lines {
		fields := splitFields(line)
		if len(fields) < 17 {
			continue
		}
		ifName := fields[0]
		if len(ifName) > 0 && ifName[len(ifName)-1] == ':' {
			ifName = ifName[:len(ifName)-1]
		}
		if ifName != t.name {
			continue
		}
		// Parse rx/tx bytes and packets from /proc/net/dev format
		fmt.Sscanf(fields[1], "%d", &t.stats.RxBytes)
		fmt.Sscanf(fields[2], "%d", &t.stats.RxPackets)
		fmt.Sscanf(fields[4], "%d", &t.stats.RxDropped)
		fmt.Sscanf(fields[9], "%d", &t.stats.TxBytes)
		fmt.Sscanf(fields[10], "%d", &t.stats.TxPackets)
		fmt.Sscanf(fields[12], "%d", &t.stats.TxDropped)
	}
}

// ── Raw Packet Capture ──

// PacketCapture captures raw Ethernet frames from an interface.
type PacketCapture struct {
	iface     string
	sock      int
	mu        sync.Mutex
	running   bool
	promisc   bool
}

// CaptureConfig describes a packet capture session.
type CaptureConfig struct {
	Interface string // interface name (e.g., "enp39s0" or "fabric-bridge0")
	Promisc   bool   // enable promiscuous mode
	BufSize   int    // socket buffer size (default 2MB)
}

// OpenCapture creates a raw AF_PACKET socket for capture.
// Requires CAP_NET_RAW.
func OpenCapture(cfg CaptureConfig) (*PacketCapture, error) {
	if cfg.Interface == "" {
		return nil, errors.New("interface name required")
	}
	if cfg.BufSize <= 0 {
		cfg.BufSize = 2 << 20 // 2 MB
	}

	// Create AF_PACKET socket
	sock, err := syscall.Socket(syscall.AF_PACKET, syscall.SOCK_RAW, int(htons(syscall.ETH_P_ALL)))
	if err != nil {
		return nil, fmt.Errorf("AF_PACKET socket: %w", err)
	}

	// Bind to interface
	var ifr [32]byte
	copy(ifr[:], cfg.Interface)
	// SIOCGIFINDEX = 0x8933
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(sock), 0x8933, uintptr(unsafe.Pointer(&ifr[0])))
	if errno != 0 {
		syscall.Close(sock)
		return nil, fmt.Errorf("ioctl SIOCGIFINDEX: %w", errno)
	}
	ifIndex := int(*(*int32)(unsafe.Pointer(&ifr[16])))

	// Bind to interface
	sll := struct {
		sllFamily uint16
		sllProtocol uint16
		sllIfindex int32
		sllHatype uint16
		sllPkttype uint8
		sllHalen  uint8
		sllAddr   [8]byte
	}{
		sllFamily: syscall.AF_PACKET,
		sllProtocol: htons(syscall.ETH_P_ALL),
		sllIfindex: int32(ifIndex),
	}
	_, _, errno = syscall.Syscall(syscall.SYS_BIND, uintptr(sock), uintptr(unsafe.Pointer(&sll)), uintptr(unsafe.Sizeof(sll)))
	if errno != 0 {
		syscall.Close(sock)
		return nil, fmt.Errorf("bind AF_PACKET: %w", errno)
	}

	// Set promiscuous mode if requested
	if cfg.Promisc {
		var mr [28]byte
		copy(mr[:], cfg.Interface)
		*(*int32)(unsafe.Pointer(&mr[16])) = 1 // PROMISC flag
		// SIOCSIFFLAGS = 0x8914
		_, _, errno = syscall.Syscall(syscall.SYS_IOCTL, uintptr(sock), 0x8914, uintptr(unsafe.Pointer(&mr[0])))
		if errno != 0 {
			// Non-fatal
			fmt.Fprintf(os.Stderr, "Warning: promisc mode: %v\n", errno)
		}
	}

	// Set socket buffer size
	syscall.SetsockoptInt(sock, syscall.SOL_SOCKET, syscall.SO_RCVBUF, cfg.BufSize)

	return &PacketCapture{
		iface:   cfg.Interface,
		sock:    sock,
		running: true,
		promisc: cfg.Promisc,
	}, nil
}

// ReadPacket reads one raw packet from the capture socket.
func (pc *PacketCapture) ReadPacket(buf []byte) (int, error) {
	return syscall.Read(pc.sock, buf)
}

// Close stops capture and closes the socket.
func (pc *PacketCapture) Close() {
	pc.mu.Lock()
	defer pc.mu.Unlock()
	pc.running = false
	if pc.sock >= 0 {
		syscall.Close(pc.sock)
		pc.sock = -1
	}
}

// Stats returns capture statistics.
func (pc *PacketCapture) Stats() map[string]interface{} {
	return map[string]interface{}{
		"interface": pc.iface,
		"promisc":   pc.promisc,
		"running":   pc.running,
	}
}

// ── Kernel Netlink (simplified) ──

// LinkInfo returns basic info about a named link from netlink.
func LinkInfo(name string) (map[string]string, error) {
	data, err := os.ReadFile("/proc/net/dev")
	if err != nil {
		return nil, err
	}
	lines := splitLines(string(data))
	for _, line := range lines {
		fields := splitFields(line)
		if len(fields) < 17 {
			continue
		}
		ifName := fields[0]
		if len(ifName) > 0 && ifName[len(ifName)-1] == ':' {
			ifName = ifName[:len(ifName)-1]
		}
		if ifName != name {
			continue
		}
		return map[string]string{
			"rx_bytes":   fields[1],
			"rx_packets": fields[2],
			"rx_dropped": fields[4],
			"tx_bytes":   fields[9],
			"tx_packets": fields[10],
			"tx_dropped": fields[12],
		}, nil
	}
	return nil, fmt.Errorf("interface %s not found in /proc/net/dev", name)
}

// SystemKernelInfo returns kernel-level system information.
func SystemKernelInfo() map[string]interface{} {
	info := map[string]interface{}{
		"timestamp": time.Now().UTC().Format(time.RFC3339),
	}
	
	// /proc/sys/net/ipv4/ip_forward
	if data, err := os.ReadFile("/proc/sys/net/ipv4/ip_forward"); err == nil {
		info["ip_forward"] = stringsTrimSpace(string(data))
	}

	// /proc/net/if_inet6 (list of IPv6 interfaces)
	if data, err := os.ReadFile("/proc/net/if_inet6"); err == nil {
		lines := splitLines(string(data))
		ipv6Ifaces := make([]string, 0, len(lines))
		for _, line := range lines {
			if len(line) > 40 {
				ipv6Ifaces = append(ipv6Ifaces, stringsTrimSpace(line[40:]))
			}
		}
		info["ipv6_interfaces"] = ipv6Ifaces
	}

	// Kernel version from /proc/version
	if data, err := os.ReadFile("/proc/version"); err == nil {
		info["kernel_version"] = stringsTrimSpace(string(data))
	}

	// Load average
	if data, err := os.ReadFile("/proc/loadavg"); err == nil {
		fields := splitFields(string(data))
		if len(fields) >= 3 {
			info["load_1min"] = fields[0]
			info["load_5min"] = fields[1]
			info["load_15min"] = fields[2]
		}
	}

	return info
}

// ── Helpers ──

func bytesNulIndex(b []byte) int {
	for i, v := range b {
		if v == 0 {
			return i
		}
	}
	return len(b)
}

func htons(i uint16) uint16 {
	return (i<<8)&0xff00 | i>>8
}

func bringLinkUp(ifName string) error {
	sock, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_DGRAM, 0)
	if err != nil {
		return err
	}
	defer syscall.Close(sock)

	// Get current flags
	var ifr [32]byte
	copy(ifr[:], ifName)
	// SIOCGIFFLAGS = 0x8913
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(sock), 0x8913, uintptr(unsafe.Pointer(&ifr[0])))
	if errno != 0 {
		return errno
	}

	// Read current flags (at byte 16-17 in ifreq)
	flags := *(*int16)(unsafe.Pointer(&ifr[16]))
	flags |= 0x1 // IFF_UP
	*(*int16)(unsafe.Pointer(&ifr[16])) = flags

	// SIOCSIFFLAGS = 0x8914
	_, _, errno = syscall.Syscall(syscall.SYS_IOCTL, uintptr(sock), 0x8914, uintptr(unsafe.Pointer(&ifr[0])))
	return errno
}

func setMTU(ifName string, mtu int) error {
	// Open socket for ioctl
	sock, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_DGRAM, 0)
	if err != nil {
		return err
	}
	defer syscall.Close(sock)

	// Prepare ifreq
	var ifr [32]byte
	copy(ifr[:], ifName)
	*(*int32)(unsafe.Pointer(&ifr[16])) = int32(mtu)
	// SIOCSIFMTU = 0x8922
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(sock), 0x8922, uintptr(unsafe.Pointer(&ifr[0])))
	if errno != 0 {
		return errno
	}
	return nil
}

func splitLines(s string) []string {
	var lines []string
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' {
			if i > start {
				lines = append(lines, s[start:i])
			}
			start = i + 1
		}
	}
	if start < len(s) {
		lines = append(lines, s[start:])
	}
	return lines
}

func splitFields(s string) []string {
	var fields []string
	inField := false
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == ' ' || s[i] == '\t' {
			if inField {
				fields = append(fields, s[start:i])
				inField = false
			}
		} else if !inField {
			start = i
			inField = true
		}
	}
	if inField {
		fields = append(fields, s[start:])
	}
	return fields
}

func stringsTrimSpace(s string) string {
	start, end := 0, len(s)
	for start < end && (s[start] == ' ' || s[start] == '\t' || s[start] == '\n' || s[start] == '\r') {
		start++
	}
	for end > start && (s[end-1] == ' ' || s[end-1] == '\t' || s[end-1] == '\n' || s[end-1] == '\r') {
		end--
	}
	return s[start:end]
}

// Ensure err is used (build safety)
var _ = errors.New
