// Package linux provides Linux kernel integration abstractions: cgroups v2,
// namespaces, epoll, signalfd, eventfd, timerfd, inotify, netlink, /proc,
// /sys, capabilities, and kernel feature detection.
//
// Architecture: every subsystem is defined by an interface, with safe stubs
// on non-Linux platforms. Implementations degrade gracefully when kernel
// features are unavailable (e.g., cgroups v2 on older kernels).
package linux

import (
	"time"
)

// ─────────────────────────────────────────────────────────────────────
// cgroups v2 — process resource control
// ─────────────────────────────────────────────────────────────────────

// CgroupManager controls cgroups v2 subsystems.
type CgroupManager interface {
	// Available returns true if cgroups v2 is supported on this system.
	Available() bool

	// Create creates a new cgroup under the given parent (e.g., "/fabric/worker-1").
	Create(path string) error

	// Remove removes a cgroup and all its children.
	Remove(path string) error

	// AddPID places a process into the cgroup.
	AddPID(path string, pid int) error

	// CPU returns the CPU controller for a cgroup.
	CPU(path string) (CPUController, error)

	// Memory returns the memory controller for a cgroup.
	Memory(path string) (MemoryController, error)

	// IO returns the IO controller for a cgroup.
	IO(path string) (IOController, error)

	// PID returns the PID controller for a cgroup.
	PID(path string) (PIDController, error)
}

// CPUController controls CPU scheduling for a cgroup.
type CPUController interface {
	// SetQuota sets the CPU quota in microseconds per period.
	// e.g., 100000us (100ms) per 200000us (200ms) period = 50% of one core.
	SetQuota(quotaUS, periodUS int64) error

	// SetAffinity sets CPU affinity mask.
	SetAffinity(cpus []int) error

	// SetWeight sets the CPU shares weight (1-10000, default 100).
	SetWeight(weight uint64) error

	// Stat returns CPU usage statistics.
	Stat() (CPUStat, error)
}

// CPUStat contains CPU usage statistics.
type CPUStat struct {
	UsageUS     uint64  // Total CPU time consumed (microseconds)
	UserUS      uint64  // CPU time spent in user mode
	SystemUS    uint64  // CPU time spent in kernel mode
	NrPeriods   uint64  // Number of enforcement periods
	NrThrottled uint64  // Number of times throttled
	ThrottledUS uint64  // Total time throttled (microseconds)
}

// MemoryController controls memory allocation for a cgroup.
type MemoryController interface {
	// SetMax sets the memory usage limit in bytes. 0 = no limit.
	SetMax(bytes int64) error

	// SetSwapMax sets the swap usage limit in bytes. 0 = no swap.
	SetSwapMax(bytes int64) error

	// Current returns current memory usage in bytes.
	Current() (int64, error)

	// Stat returns detailed memory statistics.
	Stat() (MemoryStat, error)

	// Pressure returns memory pressure level.
	Pressure() (MemoryPressure, error)
}

// MemoryStat contains memory usage statistics.
type MemoryStat struct {
	Usage       int64   // Current memory usage (bytes)
	UsageLimit  int64   // Memory usage limit (bytes)
	SwapUsage   int64   // Current swap usage (bytes)
	SwapLimit   int64   // Swap usage limit (bytes)
	KernelStack int64   // Kernel stack usage (bytes)
	Slab        int64   // Slab allocator memory (bytes)
	FileMapped  int64   // Mapped file memory (bytes)
	Anon        int64   // Anonymous memory (bytes)
	Cache       int64   // Page cache memory (bytes)
	Unevictable int64   // Unevictable memory (bytes)
}

// MemoryPressure describes the memory pressure level.
type MemoryPressure int

const (
	MemoryPressureNone    MemoryPressure = 0
	MemoryPressureLow     MemoryPressure = 1
	MemoryPressureMedium  MemoryPressure = 2
	MemoryPressureCritical MemoryPressure = 3
)

// IOController controls I/O for a cgroup.
type IOController interface {
	// SetReadBPS sets the read bandwidth limit in bytes per second.
	SetReadBPS(device string, bps uint64) error

	// SetWriteBPS sets the write bandwidth limit in bytes per second.
	SetWriteBPS(device string, bps uint64) error

	// SetReadIOPS sets the read IOPS limit.
	SetReadIOPS(device string, iops uint64) error

	// SetWriteIOPS sets the write IOPS limit.
	SetWriteIOPS(device string, iops uint64) error

	// SetWeight sets the I/O weight (1-10000).
	SetWeight(weight uint64) error

	// Stat returns I/O statistics.
	Stat() (IOStat, error)
}

// IOStat contains I/O statistics.
type IOStat struct {
	ReadBytes  uint64 // Total bytes read
	WriteBytes uint64 // Total bytes written
	ReadIOs    uint64 // Total read I/Os
	WriteIOs   uint64 // Total write I/Os
	Discards   uint64 // Total discards
}

// PIDController controls process count in a cgroup.
type PIDController interface {
	// SetMax sets the maximum number of PIDs. 0 = no limit.
	SetMax(max int64) error

	// Current returns the current number of PIDs.
	Current() (int64, error)

	// Events returns the number of times the limit was hit.
	Events() (int64, error)
}

// ─────────────────────────────────────────────────────────────────────
// Namespaces — process isolation
// ─────────────────────────────────────────────────────────────────────

// NamespaceType represents a Linux namespace kind.
type NamespaceType int

const (
	NamespaceMount    NamespaceType = iota // CLONE_NEWNS
	NamespaceUTS                          // CLONE_NEWUTS
	NamespaceIPC                          // CLONE_NEWIPC
	NamespacePID                          // CLONE_NEWPID
	NamespaceNetwork                      // CLONE_NEWNET
	NamespaceUser                         // CLONE_NEWUSER
	NamespaceCgroup                       // CLONE_NEWCGROUP
	NamespaceTime                         // CLONE_NEWTIME
)

// NamespaceManager handles Linux namespace operations.
type NamespaceManager interface {
	// Available returns true if namespace operations are supported.
	Available() bool

	// Unshare moves the current thread into new namespaces.
	Unshare(types []NamespaceType) error

	// SetID maps user/group IDs inside a user namespace.
	SetID(uidMap, gidMap string) error

	// Enter joins a process into the specified namespaces.
	Enter(pid int, types []NamespaceType) error

	// Supported returns which namespace types are available.
	Supported() []NamespaceType
}

// ─────────────────────────────────────────────────────────────────────
// Epoll — I/O event notification
// ─────────────────────────────────────────────────────────────────────

// EpollEvent represents an epoll event.
type EpollEvent struct {
	FD    int
	Flags uint32
	Data  uint64
}

// EpollInstance wraps an epoll file descriptor.
type EpollInstance interface {
	// Add registers a file descriptor for monitoring.
	Add(fd int, flags uint32, data uint64) error

	// Modify changes the monitored events for a file descriptor.
	Modify(fd int, flags uint32, data uint64) error

	// Remove unregisters a file descriptor.
	Remove(fd int) error

	// Wait blocks for events with a timeout. -1 = infinite.
	Wait(timeout time.Duration) ([]EpollEvent, error)

	// Close releases the epoll instance.
	Close() error

	// FD returns the raw epoll file descriptor.
	FD() int
}

// ─────────────────────────────────────────────────────────────────────
// signalfd — signal delivery as file descriptor
// ─────────────────────────────────────────────────────────────────────

// SignalFD wraps signalfd for receiving signals as file descriptor reads.
type SignalFD interface {
	// AddSignal subscribes to a signal (e.g., syscall.SIGTERM).
	AddSignal(sig int) error

	// Read blocks until a signal is received, returns the signal info.
	Read() (*SignalInfo, error)

	// ReadNonblock attempts to read a signal without blocking.
	ReadNonblock() (*SignalInfo, error)

	// Close releases the signal fd.
	Close() error

	// FD returns the raw file descriptor.
	FD() int
}

// SignalInfo contains information about a received signal.
type SignalInfo struct {
	Signal int    // Signal number
	PID    int    // Sender PID
	UID    int    // Sender UID
	Data   []byte // Additional data (for SIGIO/SIGCHLD)
}

// ─────────────────────────────────────────────────────────────────────
// eventfd — notification mechanism
// ─────────────────────────────────────────────────────────────────────

// EventFD wraps eventfd for notification between threads/processes.
type EventFD interface {
	// Signal increments the event counter by 1.
	Signal() error

	// Wait decrements and reads the event counter, blocking until >0.
	Wait() (uint64, error)

	// WaitNonblock attempts to read without blocking.
	WaitNonblock() (uint64, bool, error)

	// Close releases the event fd.
	Close() error

	// FD returns the raw file descriptor.
	FD() int
}

// ─────────────────────────────────────────────────────────────────────
// timerfd — timer expiration as file descriptor
// ─────────────────────────────────────────────────────────────────────

// TimerFD wraps timerfd for timer expiry notifications.
type TimerFD interface {
	// Set creates or modifies a timer with the given interval.
	Set(initial, interval time.Duration) error

	// Read blocks until the next timer expiration.
	Read() (uint64, error)

	// ReadNonblock attempts to read without blocking.
	ReadNonblock() (uint64, bool, error)

	// Close releases the timer fd.
	Close() error

	// FD returns the raw file descriptor.
	FD() int
}

// ─────────────────────────────────────────────────────────────────────
// Inotify — filesystem event monitoring
// ─────────────────────────────────────────────────────────────────────

// InotifyEvent describes a filesystem event.
type InotifyEvent struct {
	Mask   uint32
	Cookie uint32
	Name   string
	IsDir  bool
}

// InotifyInstance wraps inotify for filesystem monitoring.
type InotifyInstance interface {
	// AddWatch monitors a path for the given mask flags.
	AddWatch(path string, mask uint32) (int, error)

	// RemoveWatch stops monitoring a watch descriptor.
	RemoveWatch(wd int) error

	// Read blocks for filesystem events.
	Read() ([]InotifyEvent, error)

	// ReadNonblock attempts to read without blocking.
	ReadNonblock() ([]InotifyEvent, error)

	// Close releases the inotify instance.
	Close() error

	// FD returns the raw file descriptor.
	FD() int
}

// ─────────────────────────────────────────────────────────────────────
// Netlink — kernel<->userspace communication
// ─────────────────────────────────────────────────────────────────────

// NetlinkSocket wraps netlink sockets for kernel communication.
type NetlinkSocket interface {
	// Send sends a netlink message.
	Send(msg []byte, flags int) error

	// Receive blocks for a netlink message response.
	Receive() ([]byte, error)

	// ReceiveNonblock attempts to receive without blocking.
	ReceiveNonblock() ([]byte, error)

	// Close releases the socket.
	Close() error

	// FD returns the raw file descriptor.
	FD() int
}

// NetlinkManager provides netlink-based kernel information.
type NetlinkManager interface {
	// Links returns network link (interface) information.
	Links() ([]NetlinkLink, error)

	// Addrs returns IP address information.
	Addrs() ([]NetlinkAddr, error)

	// Routes returns routing table information.
	Routes() ([]NetlinkRoute, error)

	// Neighbors returns ARP/ND cache entries.
	Neighbors() ([]NetlinkNeighbor, error)
}

// NetlinkLink represents a network interface.
type NetlinkLink struct {
	Index    int
	Name     string
	Type     string
	Flags    uint32
	MTU      int
	MAC      string
	State    string
	Speed    int
	Master   int
}

// NetlinkAddr represents an IP address.
type NetlinkAddr struct {
	Interface int
	IP        string
	Mask      int
	Scope     string
	Family    int
}

// NetlinkRoute represents a routing table entry.
type NetlinkRoute struct {
	Dst      string
	Src      string
	Gateway  string
	Table    int
	Protocol int
	Scope    int
	Type     int
	Iface    int
	Priority int
}

// NetlinkNeighbor represents an ARP/ND cache entry.
type NetlinkNeighbor struct {
	IP       string
	MAC      string
	State    int
	Iface    int
}

// ─────────────────────────────────────────────────────────────────────
// /proc & /sys — kernel data sources
// ─────────────────────────────────────────────────────────────────────

// ProcFS provides /proc filesystem data.
type ProcFS interface {
	// LoadAvg returns system load averages.
	LoadAvg() (LoadAvg, error)

	// Stat returns system statistics.
	Stat() (ProcStat, error)

	// CPUInfo returns CPU information.
	CPUInfo() ([]CPUInfo, error)

	// MemInfo returns memory information.
	MemInfo() (MemInfo, error)

	// DiskStats returns disk I/O statistics.
	DiskStats() ([]DiskStat, error)

	// NetDev returns network device statistics.
	NetDev() ([]NetDevStat, error)

	// Uptime returns system uptime.
	Uptime() (time.Duration, error)

	// Processes returns list of running PIDs.
	Processes() ([]int, error)

	// ProcessStat returns statistics for a specific process.
	ProcessStat(pid int) (ProcProcessStat, error)

	// ProcessFDCount returns open file descriptor count for a PID.
	ProcessFDCount(pid int) (int, error)
}

// LoadAvg contains load average metrics.
type LoadAvg struct {
	Load1  float64
	Load5  float64
	Load15 float64
}

// ProcStat contains /proc/stat data.
type ProcStat struct {
	CPU      []CPUTimes
	CPUCount int
	ProcsRunning int
	ProcsBlocked int
	Intr     uint64
	Ctxt     uint64
	BootTime uint64
}

// CPUTimes contains CPU time breakdown.
type CPUTimes struct {
	User    uint64
	Nice    uint64
	System  uint64
	Idle    uint64
	IOWait  uint64
	IRQ     uint64
	SoftIRQ uint64
	Steal   uint64
}

// CPUInfo contains /proc/cpuinfo data.
type CPUInfo struct {
	Processor   int
	VendorID    string
	ModelName   string
	CPUMHz      float64
	CacheSize   string
	PhysicalID  int
	CoreID      int
	CPUCores    int
}

// MemInfo contains /proc/meminfo data.
type MemInfo struct {
	Total       int64
	Free        int64
	Available   int64
	Buffers     int64
	Cached      int64
	SwapTotal   int64
	SwapFree    int64
	Dirty       int64
	Writeback   int64
	AnonPages   int64
	Mapped      int64
	Slab        int64
	PageTables  int64
	CommittedAS int64
}

// DiskStat contains /proc/diskstats data for one device.
type DiskStat struct {
	Major        int
	Minor        int
	DeviceName   string
	ReadIOs      uint64
	ReadMerges   uint64
	ReadSectors  uint64
	ReadTicks    uint64
	WriteIOs     uint64
	WriteMerges  uint64
	WriteSectors uint64
	WriteTicks   uint64
	InFlight     uint64
	IOTicks      uint64
	TimeInQueue  uint64
}

// NetDevStat contains /proc/net/dev data for one interface.
type NetDevStat struct {
	Interface string
	RXBytes   uint64
	RXPackets uint64
	RXErrors  uint64
	RXDrop    uint64
	TXBytes   uint64
	TXPackets uint64
	TXErrors  uint64
	TXDrop    uint64
}

// ProcProcessStat contains /proc/<pid>/stat data.
type ProcProcessStat struct {
	PID      int
	Comm     string
	State    string
	PPID     int
	PGRP     int
	Session  int
	Priority int
	Nice     int
	Threads  int
	StartTime uint64
	UTime    uint64
	STime    uint64
	VMSize   int64
	RSS      int64
	RSSLimit int64
}

// SysFS provides /sys filesystem data.
type SysFS interface {
	// BlockDevices returns block device information.
	BlockDevices() ([]BlockDevice, error)

	// ClassNet returns network class device information.
	ClassNet() ([]SysNetDev, error)

	// FirmwareInfo returns firmware information.
	FirmwareInfo() (map[string]string, error)

	// NUMAInfo returns NUMA node information.
	NUMAInfo() ([]NUMANode, error)
}

// BlockDevice contains /sys/block/<dev>/ data.
type BlockDevice struct {
	Name       string
	Size       int64
	Removable  bool
	ReadOnly   bool
	QueueLength int
	Scheduler  string
}

// SysNetDev contains /sys/class/net/<dev>/ data.
type SysNetDev struct {
	Name       string
	Address    string
	OperState  string
	Speed      int
	Duplex     string
	LinkMode   string
	Type       int
}

// NUMANode describes a NUMA memory node.
type NUMANode struct {
	ID     int
	CPUs   []int
	MemTotal int64
	MemFree  int64
}

// ─────────────────────────────────────────────────────────────────────
// Capabilities — Linux capability discovery
// ─────────────────────────────────────────────────────────────────────

// Capability represents a Linux capability.
type Capability int

const (
	CapCHOWN            Capability = 0
	CapDACOverride      Capability = 1
	CapDACReadSearch    Capability = 2
	CapFOWNER           Capability = 3
	CapFSETID           Capability = 4
	CapKILL             Capability = 5
	CapSETGID           Capability = 6
	CapSETUID           Capability = 7
	CapSETPCAP          Capability = 8
	CapNETRaw           Capability = 13
	CapNETAdmin         Capability = 12
	CapNETBindService   Capability = 10
	CapSysAdmin         Capability = 21
	CapSysNice          Capability = 23
	CapSysResource      Capability = 24
	CapSysTime          Capability = 25
	CapSysPTrace        Capability = 26
	CapSysModule        Capability = 16
	CapSysBoot          Capability = 22
	CapSysRawIO         Capability = 17
	CapSysLOG           Capability = 34
	CapAuditWrite       Capability = 29
	CapAuditControl     Capability = 30
	CapNetBroadcast     Capability = 11
	CapMACAdmin         Capability = 33
	CapMACOverride      Capability = 32
	CapSETFCAP          Capability = 31
	CapWAKEALARM        Capability = 35
	CapBlockSuspend     Capability = 36
)

// CapabilitiesManager detects and manages process capabilities.
type CapabilitiesManager interface {
	// Available returns true if capability detection is supported.
	Available() bool

	// ProcessCapabilities returns the capabilities of a process.
	ProcessCapabilities(pid int) (*CapabilitySet, error)

	// SelfCapabilities returns the capabilities of the current process.
	SelfCapabilities() (*CapabilitySet, error)

	// HasCapability checks if a specific capability is present.
	HasCapability(cap Capability) (bool, error)

	// AllCapabilities returns the list of all known capabilities.
	AllCapabilities() []Capability
}

// CapabilitySet contains effective, permitted, inheritable, and ambient sets.
type CapabilitySet struct {
	Effective   []Capability
	Permitted   []Capability
	Inheritable []Capability
	Ambient     []Capability
	Bounding    []Capability
}

// ─────────────────────────────────────────────────────────────────────
// Kernel feature detection
// ─────────────────────────────────────────────────────────────────────

// KernelFeature identifies a specific kernel feature.
type KernelFeature string

const (
	FeatureCgroupsV2     KernelFeature = "cgroups_v2"
	FeatureIOUring       KernelFeature = "io_uring"
	FeatureNamespaces    KernelFeature = "namespaces"
	FeatureEPoll         KernelFeature = "epoll"
	FeatureSignalfd      KernelFeature = "signalfd"
	FeatureEventfd       KernelFeature = "eventfd"
	FeatureTimerfd       KernelFeature = "timerfd"
	FeatureInotify       KernelFeature = "inotify"
	FeatureFanotify      KernelFeature = "fanotify"
	FeatureNetlink       KernelFeature = "netlink"
	FeaturePIDFD         KernelFeature = "pidfd"
	FeatureSeccomp       KernelFeature = "seccomp"
	FeatureLSM           KernelFeature = "lsm"
	FeatureBPF           KernelFeature = "bpf"
	FeaturePerfEventOpen KernelFeature = "perf_event_open"
	FeatureUserNS        KernelFeature = "user_namespace"
	FeatureNUMA          KernelFeature = "numa"
)

// KernelDetector detects kernel version and available features.
type KernelDetector interface {
	// Version returns the kernel version string.
	Version() string

	// MajorMinor returns the kernel major and minor version.
	MajorMinor() (int, int)

	// HasFeature checks if a specific kernel feature is available.
	HasFeature(feature KernelFeature) (bool, error)

	// AllFeatures returns all detected features and their availability.
	AllFeatures() map[KernelFeature]bool

	// IsLinux returns true if running on Linux.
	IsLinux() bool
}

// ─────────────────────────────────────────────────────────────────────
// Factory — construct implementations
// ─────────────────────────────────────────────────────────────────────

// Detector returns the platform KernelDetector.
func Detector() KernelDetector {
	return &kernelDetector{}
}

// NewCgroupManager creates a cgroups v2 manager.
// Returns nil if cgroups v2 is not available.
func NewCgroupManager() CgroupManager {
	return &cgroupManager{}
}

// NewEpoll creates a new epoll instance. Returns nil on non-Linux.
func NewEpoll() (EpollInstance, error) {
	return newEpoll()
}

// NewSignalFD creates a new signalfd. Returns nil on non-Linux.
func NewSignalFD() (SignalFD, error) {
	return newSignalFD()
}

// NewEventFD creates a new eventfd. Returns nil on non-Linux.
func NewEventFD(initval uint32, flags int) (EventFD, error) {
	return newEventFD(initval, flags)
}

// NewTimerFD creates a new timerfd. Returns nil on non-Linux.
func NewTimerFD(clockID int) (TimerFD, error) {
	return newTimerFD(clockID)
}

// NewInotify creates a new inotify instance. Returns nil on non-Linux.
func NewInotify() (InotifyInstance, error) {
	return newInotify()
}

// NewNetlinkSocket creates a new netlink socket. Returns nil on non-Linux.
func NewNetlinkSocket(network, addr string) (NetlinkSocket, error) {
	return newNetlinkSocket(network, addr)
}

// NewProcFS creates a /proc filesystem reader.
func NewProcFS() ProcFS {
	return &procFS{}
}

// NewSysFS creates a /sys filesystem reader.
func NewSysFS() SysFS {
	return &sysFS{}
}

// NewCapabilitiesManager creates a capabilities detector.
func NewCapabilitiesManager() CapabilitiesManager {
	return &capabilitiesManager{}
}
