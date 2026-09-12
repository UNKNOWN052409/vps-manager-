//go:build linux

package linux

import (
	"fmt"
	"io"
	"math"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// ─────────────────────────────────────────────────────────────────────
// KernelDetector implementation
// ─────────────────────────────────────────────────────────────────────

type kernelDetector struct {
	mu       sync.RWMutex
	features map[KernelFeature]bool
	detected bool
}

func (d *kernelDetector) Version() string {
	var u unix.Utsname
	if err := unix.Uname(&u); err != nil {
		return "unknown"
	}
	return charsToString(u.Release)
}

func (d *kernelDetector) MajorMinor() (int, int) {
	parts := strings.Split(d.Version(), ".")
	major, _ := strconv.Atoi(parts[0])
	minor := 0
	if len(parts) > 1 {
		minor, _ = strconv.Atoi(parts[1])
	}
	return major, minor
}

func (d *kernelDetector) HasFeature(feature KernelFeature) (bool, error) {
	d.mu.RLock()
	if d.detected {
		v, ok := d.features[feature]
		d.mu.RUnlock()
		if ok {
			return v, nil
		}
		return false, nil
	}
	d.mu.RUnlock()

	d.mu.Lock()
	defer d.mu.Unlock()
	if d.detected {
		v, ok := d.features[feature]
		if ok {
			return v, nil
		}
		return false, nil
	}

	d.features = d.detectAll()
	d.detected = true
	v, ok := d.features[feature]
	if ok {
		return v, nil
	}
	return false, nil
}

func (d *kernelDetector) AllFeatures() map[KernelFeature]bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.detected {
		d.features = d.detectAll()
		d.detected = true
	}
	result := make(map[KernelFeature]bool, len(d.features))
	for k, v := range d.features {
		result[k] = v
	}
	return result
}

func (d *kernelDetector) IsLinux() bool {
	return true
}

func (d *kernelDetector) detectAll() map[KernelFeature]bool {
	f := make(map[KernelFeature]bool)

	major, minor := d.MajorMinor()

	// cgroups v2: kernel 4.5+
	f[FeatureCgroupsV2] = major > 4 || (major == 4 && minor >= 5)
	if _, err := os.Stat("/sys/fs/cgroup/cgroup.controllers"); err != nil {
		f[FeatureCgroupsV2] = false
	}

	// io_uring: kernel 5.1+
	f[FeatureIOUring] = major > 5 || (major == 5 && minor >= 1)

	// Namespaces: kernel 3.8+
	f[FeatureNamespaces] = true
	f[FeatureUserNS] = major > 3 || (major == 3 && minor >= 8)

	// epoll: kernel 2.6+
	f[FeatureEPoll] = true
	f[FeatureSignalfd] = major > 2 || (major == 2 && minor >= 7)
	f[FeatureEventfd] = major > 2 || (major == 2 && minor >= 7)
	f[FeatureTimerfd] = major > 2 || (major == 2 && minor >= 7)
	f[FeatureInotify] = true
	f[FeatureFanotify] = major > 2 || (major == 2 && minor >= 7)
	f[FeatureNetlink] = true

	// pidfd: kernel 5.3+
	f[FeaturePIDFD] = major > 5 || (major == 5 && minor >= 3)

	// seccomp: kernel 3.5+
	f[FeatureSeccomp] = major > 3 || (major == 3 && minor >= 5)

	// LSM
	f[FeatureLSM] = true
	if _, err := os.Stat("/sys/kernel/security/lsm"); err != nil {
		f[FeatureLSM] = false
	}

	// BPF: kernel 3.18+
	f[FeatureBPF] = major > 3 || (major == 3 && minor >= 18)

	// perf_event_open: kernel 2.6.31+
	f[FeaturePerfEventOpen] = true

	// NUMA
	f[FeatureNUMA] = major > 2
	if _, err := os.Stat("/sys/devices/system/node/node1"); err != nil {
		f[FeatureNUMA] = false
	}

	return f
}

// charsToString converts the fixed-size Utsname field ([65]byte on Linux)
// to a Go string, stopping at the first NUL byte.
func charsToString(ca [65]byte) string {
	b := make([]byte, 0, 65)
	for _, c := range ca {
		if c == 0 {
			break
		}
		b = append(b, c)
	}
	return string(b)
}

// ─────────────────────────────────────────────────────────────────────
// CgroupManager implementation (cgroups v2)
// ─────────────────────────────────────────────────────────────────────

type cgroupManager struct {
	mu        sync.Mutex
	available *bool
	mountPath string
}

func (m *cgroupManager) Available() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.available != nil {
		return *m.available
	}
	avail := false
	if _, err := os.Stat("/sys/fs/cgroup/cgroup.controllers"); err == nil {
		avail = true
		m.mountPath = "/sys/fs/cgroup"
	}
	m.available = &avail
	return avail
}

func (m *cgroupManager) Create(path string) error {
	if !m.Available() {
		return fmt.Errorf("linux: cgroups v2 not available")
	}
	return os.MkdirAll(m.mountPath+"/"+path, 0755)
}

func (m *cgroupManager) Remove(path string) error {
	if !m.Available() {
		return fmt.Errorf("linux: cgroups v2 not available")
	}
	return os.Remove(m.mountPath + "/" + path)
}

func (m *cgroupManager) AddPID(path string, pid int) error {
	if !m.Available() {
		return fmt.Errorf("linux: cgroups v2 not available")
	}
	return os.WriteFile(m.mountPath+"/"+path+"/cgroup.procs", []byte(strconv.Itoa(pid)), 0644)
}

func (m *cgroupManager) CPU(path string) (CPUController, error) {
	if !m.Available() {
		return nil, fmt.Errorf("linux: cgroups v2 not available")
	}
	return &cpuController{parent: m, path: path}, nil
}

func (m *cgroupManager) Memory(path string) (MemoryController, error) {
	if !m.Available() {
		return nil, fmt.Errorf("linux: cgroups v2 not available")
	}
	return &memoryController{parent: m, path: path}, nil
}

func (m *cgroupManager) IO(path string) (IOController, error) {
	if !m.Available() {
		return nil, fmt.Errorf("linux: cgroups v2 not available")
	}
	return &ioController{parent: m, path: path}, nil
}

func (m *cgroupManager) PID(path string) (PIDController, error) {
	if !m.Available() {
		return nil, fmt.Errorf("linux: cgroups v2 not available")
	}
	return &pidController{parent: m, path: path}, nil
}

// ─────────────────────────────────────────────────────────────────────
// CPU controller
// ─────────────────────────────────────────────────────────────────────

type cpuController struct {
	parent *cgroupManager
	path   string
}

func (c *cpuController) SetQuota(quotaUS, periodUS int64) error {
	return os.WriteFile(c.parent.mountPath+"/"+c.path+"/cpu.max",
		[]byte(fmt.Sprintf("%d %d", quotaUS, periodUS)), 0644)
}

func (c *cpuController) SetAffinity(cpus []int) error {
	var sb strings.Builder
	for i, cpu := range cpus {
		if i > 0 {
			sb.WriteByte(',')
		}
		sb.WriteString(strconv.Itoa(cpu))
	}
	return os.WriteFile(c.parent.mountPath+"/"+c.path+"/cpuset.cpus", []byte(sb.String()), 0644)
}

func (c *cpuController) SetWeight(weight uint64) error {
	if weight < 1 || weight > 10000 {
		return fmt.Errorf("linux: cpu weight must be between 1 and 10000")
	}
	return os.WriteFile(c.parent.mountPath+"/"+c.path+"/cpu.weight",
		[]byte(strconv.FormatUint(weight, 10)), 0644)
}

func (c *cpuController) Stat() (CPUStat, error) {
	raw, err := os.ReadFile(c.parent.mountPath + "/" + c.path + "/cpu.stat")
	if err != nil {
		return CPUStat{}, fmt.Errorf("linux: cpu stat: %w", err)
	}
	return parseCPUStat(string(raw))
}

func parseCPUStat(s string) (CPUStat, error) {
	var st CPUStat
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		parts := strings.Fields(line)
		if len(parts) < 2 {
			continue
		}
		v, _ := strconv.ParseUint(parts[1], 10, 64)
		switch parts[0] {
		case "usage_usec":
			st.UsageUS = v
		case "user_usec":
			st.UserUS = v
		case "system_usec":
			st.SystemUS = v
		case "nr_periods":
			st.NrPeriods = v
		case "nr_throttled":
			st.NrThrottled = v
		case "throttled_usec":
			st.ThrottledUS = v
		}
	}
	return st, nil
}

// ─────────────────────────────────────────────────────────────────────
// Memory controller
// ─────────────────────────────────────────────────────────────────────

type memoryController struct {
	parent *cgroupManager
	path   string
}

func (m *memoryController) SetMax(bytes int64) error {
	val := "max"
	if bytes > 0 {
		val = strconv.FormatInt(bytes, 10)
	}
	return os.WriteFile(m.parent.mountPath+"/"+m.path+"/memory.max", []byte(val), 0644)
}

func (m *memoryController) SetSwapMax(bytes int64) error {
	val := "max"
	if bytes > 0 {
		val = strconv.FormatInt(bytes, 10)
	}
	return os.WriteFile(m.parent.mountPath+"/"+m.path+"/memory.swap.max", []byte(val), 0644)
}

func (m *memoryController) Current() (int64, error) {
	raw, err := os.ReadFile(m.parent.mountPath + "/" + m.path + "/memory.current")
	if err != nil {
		return 0, fmt.Errorf("linux: memory current: %w", err)
	}
	return strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
}

func (m *memoryController) Stat() (MemoryStat, error) {
	raw, err := os.ReadFile(m.parent.mountPath + "/" + m.path + "/memory.stat")
	if err != nil {
		return MemoryStat{}, fmt.Errorf("linux: memory stat: %w", err)
	}
	return parseMemoryStat(string(raw))
}

func parseMemoryStat(s string) (MemoryStat, error) {
	var st MemoryStat
	st.UsageLimit = math.MaxInt64
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		parts := strings.Fields(line)
		if len(parts) < 2 {
			continue
		}
		v, _ := strconv.ParseInt(parts[1], 10, 64)
		switch parts[0] {
		case "anon":
			st.Anon = v
		case "file":
			st.FileMapped = v
		case "kernel_stack":
			st.KernelStack = v
		case "slab":
			st.Slab = v
		case "cache":
			st.Cache = v
		case "unevictable":
			st.Unevictable = v
		}
	}
	return st, nil
}

func (m *memoryController) Pressure() (MemoryPressure, error) {
	raw, err := os.ReadFile(m.parent.mountPath + "/" + m.path + "/memory.pressure")
	if err != nil {
		return MemoryPressureNone, fmt.Errorf("linux: memory pressure: %w", err)
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(line, "some ") || strings.HasPrefix(line, "full ") {
			parts := strings.Fields(line)
			if len(parts) >= 3 {
				v, _ := strconv.ParseFloat(strings.TrimSuffix(parts[2], "%"), 64)
				if v > 90 {
					return MemoryPressureCritical, nil
				}
				if v > 60 {
					return MemoryPressureMedium, nil
				}
				if v > 30 {
					return MemoryPressureLow, nil
				}
			}
		}
	}
	return MemoryPressureNone, nil
}

// ─────────────────────────────────────────────────────────────────────
// IO controller
// ─────────────────────────────────────────────────────────────────────

type ioController struct {
	parent *cgroupManager
	path   string
}

func (io *ioController) SetReadBPS(device string, bps uint64) error {
	return os.WriteFile(io.parent.mountPath+"/"+io.path+"/io.max",
		[]byte(fmt.Sprintf("%s rbps=%d", device, bps)), 0644)
}

func (io *ioController) SetWriteBPS(device string, bps uint64) error {
	return os.WriteFile(io.parent.mountPath+"/"+io.path+"/io.max",
		[]byte(fmt.Sprintf("%s wbps=%d", device, bps)), 0644)
}

func (io *ioController) SetReadIOPS(device string, iops uint64) error {
	return os.WriteFile(io.parent.mountPath+"/"+io.path+"/io.max",
		[]byte(fmt.Sprintf("%s riops=%d", device, iops)), 0644)
}

func (io *ioController) SetWriteIOPS(device string, iops uint64) error {
	return os.WriteFile(io.parent.mountPath+"/"+io.path+"/io.max",
		[]byte(fmt.Sprintf("%s wiops=%d", device, iops)), 0644)
}

func (io *ioController) SetWeight(weight uint64) error {
	if weight < 1 || weight > 10000 {
		return fmt.Errorf("linux: io weight must be between 1 and 10000")
	}
	return os.WriteFile(io.parent.mountPath+"/"+io.path+"/io.weight",
		[]byte(strconv.FormatUint(weight, 10)), 0644)
}

func (io *ioController) Stat() (IOStat, error) {
	raw, err := os.ReadFile(io.parent.mountPath + "/" + io.path + "/io.stat")
	if err != nil {
		return IOStat{}, fmt.Errorf("linux: io stat: %w", err)
	}
	return parseIOStat(string(raw))
}

func parseIOStat(s string) (IOStat, error) {
	var st IOStat
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		for _, f := range fields[1:] {
			kv := strings.SplitN(f, "=", 2)
			if len(kv) != 2 {
				continue
			}
			v, _ := strconv.ParseUint(kv[1], 10, 64)
			switch kv[0] {
			case "rbytes":
				st.ReadBytes += v
			case "wbytes":
				st.WriteBytes += v
			case "rios":
				st.ReadIOs += v
			case "wios":
				st.WriteIOs += v
			case "discards":
				st.Discards += v
			}
		}
	}
	return st, nil
}

// ─────────────────────────────────────────────────────────────────────
// PID controller
// ─────────────────────────────────────────────────────────────────────

type pidController struct {
	parent *cgroupManager
	path   string
}

func (p *pidController) SetMax(max int64) error {
	val := "max"
	if max > 0 {
		val = strconv.FormatInt(max, 10)
	}
	return os.WriteFile(p.parent.mountPath+"/"+p.path+"/pids.max", []byte(val), 0644)
}

func (p *pidController) Current() (int64, error) {
	raw, err := os.ReadFile(p.parent.mountPath + "/" + p.path + "/pids.current")
	if err != nil {
		return 0, fmt.Errorf("linux: pids current: %w", err)
	}
	return strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
}

func (p *pidController) Events() (int64, error) {
	raw, err := os.ReadFile(p.parent.mountPath + "/" + p.path + "/pids.events")
	if err != nil {
		return 0, fmt.Errorf("linux: pids events: %w", err)
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(line, "max ") {
			parts := strings.Fields(line)
			if len(parts) >= 2 {
				return strconv.ParseInt(parts[1], 10, 64)
			}
		}
	}
	return 0, nil
}

// ─────────────────────────────────────────────────────────────────────
// epoll implementation
// ─────────────────────────────────────────────────────────────────────

type epollInstance struct {
	fd int
}

func newEpoll() (EpollInstance, error) {
	fd, err := unix.EpollCreate1(0)
	if err != nil {
		return nil, fmt.Errorf("linux: epoll create: %w", err)
	}
	return &epollInstance{fd: fd}, nil
}

func (e *epollInstance) Add(fd int, flags uint32, data uint64) error {
	event := unix.EpollEvent{Events: flags, Fd: int32(fd)}
	return unix.EpollCtl(e.fd, unix.EPOLL_CTL_ADD, fd, &event)
}

func (e *epollInstance) Modify(fd int, flags uint32, data uint64) error {
	event := unix.EpollEvent{Events: flags, Fd: int32(fd)}
	return unix.EpollCtl(e.fd, unix.EPOLL_CTL_MOD, fd, &event)
}

func (e *epollInstance) Remove(fd int) error {
	return unix.EpollCtl(e.fd, unix.EPOLL_CTL_DEL, fd, nil)
}

func (e *epollInstance) Wait(timeout time.Duration) ([]EpollEvent, error) {
	events := make([]unix.EpollEvent, 64)
	msec := -1
	if timeout >= 0 {
		msec = int(timeout.Milliseconds())
	}
	n, err := unix.EpollWait(e.fd, events, msec)
	if err != nil {
		return nil, fmt.Errorf("linux: epoll wait: %w", err)
	}
	result := make([]EpollEvent, n)
	for i := 0; i < n; i++ {
		result[i] = EpollEvent{FD: int(events[i].Fd), Flags: events[i].Events}
	}
	return result, nil
}

func (e *epollInstance) Close() error  { return unix.Close(e.fd) }
func (e *epollInstance) FD() int       { return e.fd }

// ─────────────────────────────────────────────────────────────────────
// signalfd — real implementation via unix.Signalfd
// ─────────────────────────────────────────────────────────────────────

// sigsetFromSignals builds a unix.Sigset_t from signal numbers.
// Linux sigset: bit (sig-1) in the little-endian Val array of uint64 words.
func sigsetFromSignals(sigs []int) unix.Sigset_t {
	var set unix.Sigset_t
	for _, s := range sigs {
		if s < 1 || s > 64 {
			continue
		}
		word := (s - 1) / 64
		bit := uint(s-1) % 64
		set.Val[word] |= 1 << bit
	}
	return set
}

func newSignalFD() (SignalFD, error) {
	// Start with an empty mask; callers subscribe via AddSignal.
	// SFD_NONBLOCK keeps ReadNonblock honest; SFD_CLOEXEC prevents fd leaks
	// into child processes. Re-registering the same fd updates the mask.
	mask := &unix.Sigset_t{}
	fd, err := unix.Signalfd(-1, mask, unix.SFD_NONBLOCK|unix.SFD_CLOEXEC)
	if err != nil {
		return nil, fmt.Errorf("linux: signalfd: %w", err)
	}
	return &signalFD{fd: fd}, nil
}

type signalFD struct {
	fd   int
	mu   sync.Mutex // guards mask updates (Signalfd re-registration)
	sigs []int
}

// AddSignal subscribes to a signal and blocks its default delivery on the
// calling thread so the kernel queues it on the signalfd instead of running
// the default disposition.
//
// Process-wide guarantee caveat: the kernel only leaves a signal pending
// for signalfd delivery when EVERY thread has it blocked. Go's runtime
// installs its own handlers and spawns threads whose masks cannot be
// updated retroactively, so a process-directed kill() may be consumed by
// the runtime before this fd sees it. Services relying on signalfd must
// block their signals in main() before fanning out (all later threads
// inherit the mask) or use thread-directed tgkill. AddSignal blocks the
// calling thread and registers the fd mask — the parts a library can do.
func (s *signalFD) AddSignal(sig int) error {
	if sig < 1 || sig > 64 {
		return fmt.Errorf("linux: signalfd: invalid signal %d", sig)
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	// Block on the calling thread; later threads spawned from here inherit
	// the blocked bit.
	mask := sigsetFromSignals([]int{sig})
	if err := unix.PthreadSigmask(unix.SIG_BLOCK, &mask, nil); err != nil {
		return fmt.Errorf("linux: signalfd block %d: %w", sig, err)
	}

	s.sigs = append(s.sigs, sig)
	full := sigsetFromSignals(s.sigs)
	fd, err := unix.Signalfd(s.fd, &full, unix.SFD_NONBLOCK|unix.SFD_CLOEXEC)
	if err != nil {
		return fmt.Errorf("linux: signalfd add %d: %w", sig, err)
	}
	s.fd = fd
	return nil
}

// readSiginfo reads one signalfd_siginfo struct (128 bytes) and decodes it.
func (s *signalFD) readSiginfo() (*SignalInfo, error) {
	var info unix.SignalfdSiginfo
	// Read exactly one struct; the kernel writes whole siginfo records.
	buf := (*[unsafe.Sizeof(info)]byte)(unsafe.Pointer(&info))
	n, err := unix.Read(s.fd, buf[:])
	if err != nil {
		return nil, err
	}
	if n != int(unsafe.Sizeof(info)) {
		return nil, fmt.Errorf("linux: signalfd short read: %d bytes", n)
	}
	return &SignalInfo{
		Signal: int(info.Signo),
		PID:    int(info.Pid),
		UID:    int(info.Uid),
	}, nil
}

func (s *signalFD) Read() (*SignalInfo, error) {
	for {
		info, err := s.readSiginfo()
		if err == nil {
			return info, nil
		}
		if err == unix.EAGAIN || err == unix.EWOULDBLOCK {
			// SFD_NONBLOCK is set; emulate blocking by polling first so we
			// don't spin on the fd.
			poll := []unix.PollFd{{Fd: int32(s.fd), Events: unix.POLLIN}}
			if _, perr := unix.Poll(poll, -1); perr != nil && perr != unix.EINTR {
				return nil, fmt.Errorf("linux: signalfd poll: %w", perr)
			}
			continue
		}
		if err == unix.EINTR {
			continue
		}
		return nil, fmt.Errorf("linux: signalfd read: %w", err)
	}
}

func (s *signalFD) ReadNonblock() (*SignalInfo, error) {
	info, err := s.readSiginfo()
	if err == unix.EAGAIN || err == unix.EWOULDBLOCK {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("linux: signalfd readnb: %w", err)
	}
	return info, nil
}

func (s *signalFD) Close() error { return unix.Close(s.fd) }
func (s *signalFD) FD() int     { return s.fd }

// ─────────────────────────────────────────────────────────────────────
// eventfd
// ─────────────────────────────────────────────────────────────────────

func newEventFD(initval uint32, flags int) (EventFD, error) {
	fd, err := unix.Eventfd(uint(initval), int(flags))
	if err != nil {
		return nil, fmt.Errorf("linux: eventfd: %w", err)
	}
	return &eventFD{fd: fd}, nil
}

type eventFD struct{ fd int }

func (e *eventFD) Signal() error {
	var buf [8]byte
	// eventfd takes a little-endian uint64 counter delta.
	buf[0] = 1
	_, err := unix.Write(e.fd, buf[:])
	if err != nil {
		return fmt.Errorf("linux: eventfd write: %w", err)
	}
	return nil
}
func (e *eventFD) Wait() (uint64, error) {
	// wait(true) never returns empty=true (it loops on EAGAIN), so the bool
	// is always false here; discard it to match the interface signature.
	v, _, err := e.wait(true)
	return v, err
}
func (e *eventFD) WaitNonblock() (uint64, bool, error) {
	v, empty, err := e.waitNB()
	if err != nil {
		return 0, false, err
	}
	return v, !empty, nil
}
func (e *eventFD) Close() error { return unix.Close(e.fd) }
func (e *eventFD) FD() int      { return e.fd }

func (e *eventFD) wait(block bool) (uint64, bool, error) {
	var buf [8]byte
	if !block {
		// A blocking-mode eventfd (flags=0 at creation) would park in Read()
		// on a zero counter. Poll with timeout 0 first so the nonblocking
		// path never blocks regardless of how the fd was created.
		poll := []unix.PollFd{{Fd: int32(e.fd), Events: unix.POLLIN}}
		n, err := unix.Poll(poll, 0)
		if err != nil && err != unix.EINTR {
			return 0, false, fmt.Errorf("linux: eventfd poll: %w", err)
		}
		if n == 0 || poll[0].Revents&unix.POLLIN == 0 {
			return 0, true, nil // empty
		}
	}
	for {
		n, err := unix.Read(e.fd, buf[:])
		if err == nil && n == 8 {
			return binaryLittleEndianU64(buf), false, nil
		}
		if err == unix.EINTR {
			continue
		}
		if err == unix.EAGAIN || err == unix.EWOULDBLOCK {
			// Only reachable in blocking mode after poll said readable;
			// treat as a spurious wakeup.
			return 0, true, nil
		}
		return 0, false, fmt.Errorf("linux: eventfd read: %w", err)
	}
}

func (e *eventFD) waitNB() (uint64, bool, error) { return e.wait(false) }

func binaryLittleEndianU64(b [8]byte) uint64 {
	return uint64(b[0]) | uint64(b[1])<<8 | uint64(b[2])<<16 | uint64(b[3])<<24 |
		uint64(b[4])<<32 | uint64(b[5])<<40 | uint64(b[6])<<48 | uint64(b[7])<<56
}

type timerFD struct{ fd int }

func newTimerFD(clockID int) (TimerFD, error) {
	fd, err := unix.TimerfdCreate(clockID, unix.TFD_NONBLOCK)
	if err != nil {
		return nil, fmt.Errorf("linux: timerfd: %w", err)
	}
	return &timerFD{fd: fd}, nil
}

func (t *timerFD) Set(initial, interval time.Duration) error {
	its := unix.ItimerSpec{
		Interval: unix.NsecToTimespec(interval.Nanoseconds()),
		Value:    unix.NsecToTimespec(initial.Nanoseconds()),
	}
	return unix.TimerfdSettime(t.fd, 0, &its, nil)
}
func (t *timerFD) Read() (uint64, error) {
	// read(true) blocks until expiry, so the empty flag is always false.
	v, _, err := t.read(true)
	return v, err
}
func (t *timerFD) ReadNonblock() (uint64, bool, error) {
	v, ok, err := t.read(false)
	if err != nil {
		return 0, false, err
	}
	return v, ok, nil
}
func (t *timerFD) Close() error { return unix.Close(t.fd) }
func (t *timerFD) FD() int      { return t.fd }
func (t *timerFD) read(block bool) (uint64, bool, error) {
	var buf [8]byte
	if !block {
		// Poll(0) first: a blocking-mode timerfd would park in Read() when
		// no expiry is pending, which would hang WaitNonblock forever.
		poll := []unix.PollFd{{Fd: int32(t.fd), Events: unix.POLLIN}}
		n, err := unix.Poll(poll, 0)
		if err != nil && err != unix.EINTR {
			return 0, false, fmt.Errorf("linux: timerfd poll: %w", err)
		}
		if n == 0 || poll[0].Revents&unix.POLLIN == 0 {
			return 0, true, nil // no pending expiry
		}
	}
	for {
		n, err := unix.Read(t.fd, buf[:])
		if err == nil && n == 8 {
			return binaryLittleEndianU64(buf), false, nil
		}
		if err == unix.EINTR {
			continue
		}
		if err == unix.EAGAIN || err == unix.EWOULDBLOCK {
			if !block {
				return 0, true, nil
			}
			// Blocking Read() on a TFD_NONBLOCK fd: wait for the next
			// expiry via poll instead of returning a false "empty".
			poll := []unix.PollFd{{Fd: int32(t.fd), Events: unix.POLLIN}}
			if _, perr := unix.Poll(poll, -1); perr != nil && perr != unix.EINTR {
				return 0, false, fmt.Errorf("linux: timerfd poll: %w", perr)
			}
			continue
		}
		return 0, false, fmt.Errorf("linux: timerfd read: %w", err)
	}
}

func newInotify() (InotifyInstance, error) {
	fd, err := unix.InotifyInit1(unix.IN_NONBLOCK)
	if err != nil {
		return nil, fmt.Errorf("linux: inotify: %w", err)
	}
	return &inotifyInstance{fd: fd}, nil
}

type inotifyInstance struct{ fd int }

func (i *inotifyInstance) AddWatch(path string, mask uint32) (int, error) {
	return unix.InotifyAddWatch(i.fd, path, mask)
}
func (i *inotifyInstance) RemoveWatch(wd int) error {
	// x/sys InotifyRmWatch returns (success, err); success==0 means the watch
	// was already removed (EINVAL) which we treat as success for idempotency.
	_, err := unix.InotifyRmWatch(i.fd, uint32(wd))
	if err == unix.EINVAL {
		return nil
	}
	if err != nil {
		return fmt.Errorf("linux: inotify rmwatch: %w", err)
	}
	return nil
}
func (i *inotifyInstance) Read() ([]InotifyEvent, error)        { return i.readEvents() }
func (i *inotifyInstance) ReadNonblock() ([]InotifyEvent, error) { return i.readEvents() }
func (i *inotifyInstance) Close() error                          { return unix.Close(i.fd) }
func (i *inotifyInstance) FD() int                               { return i.fd }
func (i *inotifyInstance) readEvents() ([]InotifyEvent, error) {
	buf := make([]byte, 4096)
	n, err := unix.Read(i.fd, buf)
	if err != nil {
		return nil, fmt.Errorf("linux: inotify read: %w", err)
	}
	var events []InotifyEvent
	offset := 0
	for offset+unix.SizeofInotifyEvent <= n {
		raw := (*unix.InotifyEvent)(unsafe.Pointer(&buf[offset]))
		nameLen := int(raw.Len)
		name := ""
		if nameLen > 0 && offset+unix.SizeofInotifyEvent+nameLen <= n {
			nameBytes := buf[offset+unix.SizeofInotifyEvent : offset+unix.SizeofInotifyEvent+nameLen]
			name = string(nameBytes)
			if idx := strings.IndexByte(name, 0); idx >= 0 {
				name = name[:idx]
			}
		}
		events = append(events, InotifyEvent{
			Mask: raw.Mask, Cookie: raw.Cookie, Name: name,
			IsDir: raw.Mask&unix.IN_ISDIR != 0,
		})
		offset += unix.SizeofInotifyEvent + nameLen
	}
	return events, nil
}

// ─────────────────────────────────────────────────────────────────────
// netlink — real AF_NETLINK socket with nlmsg framing
// ─────────────────────────────────────────────────────────────────────

func newNetlinkSocket(network, addr string) (NetlinkSocket, error) {
	// The interface signature carries (network, addr) for future
	// NETLINK_ROUTE/NETLINK_KOBJECT_UEVENT families; the current callers use
	// the generic route socket. Validate rather than silently ignore.
	var proto int
	switch strings.ToLower(strings.TrimSpace(network)) {
	case "", "route":
		proto = unix.NETLINK_ROUTE
	case "uevent":
		proto = unix.NETLINK_KOBJECT_UEVENT
	default:
		return nil, fmt.Errorf("linux: netlink: unsupported protocol %q", network)
	}

	fd, err := unix.Socket(unix.AF_NETLINK, unix.SOCK_RAW|unix.SOCK_CLOEXEC, proto)
	if err != nil {
		return nil, fmt.Errorf("linux: netlink socket: %w", err)
	}

	nl := &netlinkSocket{fd: fd}
	// Auto-bind so the kernel can route unicast replies back to this socket.
	// Without a bind, replies to dump requests are dropped on some kernels
	// (WSL included) and recvfrom parks forever. Pid=0 lets the kernel pick.
	var pid uint32
	if addr != "" {
		if pidStr, ok := strings.CutPrefix(addr, "pid:"); ok {
			p, err := strconv.Atoi(pidStr)
			if err != nil {
				unix.Close(fd)
				return nil, fmt.Errorf("linux: netlink: invalid addr %q: %w", addr, err)
			}
			pid = uint32(p)
		}
	}
	if err := nl.bind(pid); err != nil {
		unix.Close(fd)
		return nil, err
	}
	// A sane default so Receive can never park forever on a lost reply.
	nl.deadline = 30 * time.Second
	return nl, nil
}

type netlinkSocket struct {
	fd       int
	mu       sync.Mutex // serializes Send/Receive; netlink is a request/response protocol per fd
	seq      uint32
	deadline time.Duration

	// pending holds messages from a previous Recvfrom that contained more
	// than one netlink message. The kernel routinely batches multiple dump
	// replies into a single datagram; without this queue, Receive() would
	// drop all but the first message and then park waiting for data the
	// kernel already sent.
	pending [][]byte
}

func (n *netlinkSocket) bind(pid uint32) error {
	sa := &unix.SockaddrNetlink{Family: unix.AF_NETLINK, Pid: pid}
	if err := unix.Bind(n.fd, sa); err != nil {
		return fmt.Errorf("linux: netlink bind: %w", err)
	}
	return nil
}

// Send writes a complete netlink message (nlmsghdr + payload) to the
// kernel. The message's own nlmsghdr governs type/flags — Send only fills
// in Seq (incrementing) and Pid (ours) so request/response correlation
// works, and validates the length field against the buffer.
func (n *netlinkSocket) Send(msg []byte, flags int) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if len(msg) < unix.SizeofNlMsghdr {
		return fmt.Errorf("linux: netlink send: message shorter than nlmsghdr (%d bytes)", len(msg))
	}

	// Patch header in place: seq, pid, and OR the caller's flags into the
	// header flags (e.g. NLM_F_REQUEST must survive).
	n.seq++
	hdr := (*unix.NlMsghdr)(unsafe.Pointer(&msg[0]))
	hdr.Seq = n.seq
	// nlmsghdr.pid must be 0 for kernel-bound requests: a nonzero pid makes
	// some kernels treat the message as a userspace unicast and drop the
	// terminal NLMSG_DONE of dump replies. Correlation happens via the
	// socket port id (from bind), not this field.
	hdr.Pid = 0
	hdr.Flags |= uint16(flags)
	hdr.Len = uint32(len(msg))

	if n.deadline > 0 {
		unix.SetsockoptTimeval(n.fd, unix.SOL_SOCKET, unix.SO_SNDTIMEO,
			&unix.Timeval{Sec: int64(n.deadline / time.Second), Usec: int64((n.deadline % time.Second) / 1000)})
	}
	if err := unix.Sendto(n.fd, msg, 0, &unix.SockaddrNetlink{Family: unix.AF_NETLINK}); err != nil {
		return fmt.Errorf("linux: netlink send: %w", err)
	}
	return nil
}

// Receive returns the next netlink message payload after the nlmsghdr.
// One Recvfrom datagram may contain several netlink messages (dump replies
// are batched); those are queued and returned one per call. NLMSG_DONE is
// reported as io.EOF so callers can terminate their dump loop.
// NLMSG_ERROR is surfaced as an error containing the kernel's errno.
func (n *netlinkSocket) Receive() ([]byte, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.receiveLocked()
}

func (n *netlinkSocket) receiveLocked() ([]byte, error) {
	// Drain queued messages from a previous batched datagram first.
	if len(n.pending) > 0 {
		msg := n.pending[0]
		n.pending = n.pending[1:]
		return n.decodeOne(msg)
	}

	if n.deadline > 0 {
		unix.SetsockoptTimeval(n.fd, unix.SOL_SOCKET, unix.SO_RCVTIMEO,
			&unix.Timeval{Sec: int64(n.deadline / time.Second), Usec: int64((n.deadline % time.Second) / 1000)})
	}
	buf := make([]byte, 65536)
	for {
		nr, _, err := unix.Recvfrom(n.fd, buf, 0)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("linux: netlink recv: %w", err)
		}
		if nr < unix.SizeofNlMsghdr {
			return nil, fmt.Errorf("linux: netlink: short message %d bytes", nr)
		}

		// Split the datagram into individual netlink messages. NLMSG alignment
		// is NLMSG_ALIGNTO (4) — payloads are padded so each header starts
		// on a 4-byte boundary.
		messages := splitNetlinkMessages(buf[:nr])
		if len(messages) == 0 {
			return nil, fmt.Errorf("linux: netlink: no valid messages in %d-byte datagram", nr)
		}
		n.pending = messages[1:]
		return n.decodeOne(messages[0])
	}
}

// splitNetlinkMessages carves a received datagram into individual
// nlmsg-framed messages, respecting each header's own length and the 4-byte
// NLMSG alignment between messages.
func splitNetlinkMessages(datagram []byte) [][]byte {
	var msgs [][]byte
	offset := 0
	for offset+unix.SizeofNlMsghdr <= len(datagram) {
		hdr := (*unix.NlMsghdr)(unsafe.Pointer(&datagram[offset]))
		if hdr.Len < unix.SizeofNlMsghdr || int(hdr.Len) > len(datagram)-offset {
			// Corrupt length: stop rather than silently mis-slicing.
			break
		}
		msgs = append(msgs, datagram[offset:int(hdr.Len)+offset])
		offset += int(hdr.Len)
		offset = (offset + 3) &^ 3 // NLMSG_ALIGN
	}
	return msgs
}

// decodeOne validates a single netlink message and returns its payload.
func (n *netlinkSocket) decodeOne(msg []byte) ([]byte, error) {
	if len(msg) < unix.SizeofNlMsghdr {
		return nil, fmt.Errorf("linux: netlink: message shorter than nlmsghdr")
	}
	hdr := (*unix.NlMsghdr)(unsafe.Pointer(&msg[0]))
	if int(hdr.Len) > len(msg) {
		return nil, fmt.Errorf("linux: netlink: header length %d exceeds message %d", hdr.Len, len(msg))
	}
	// NLMSG_DONE must be checked before the payload-length dispatch: kernels
	// emit it as nlmsghdr + a 4-byte status (hdr.Len == 20), so it does NOT
	// fall into the "header-only" case below. The DONE status payload is
	// dump-terminator metadata, not caller data.
	if hdr.Type == uint16(unix.NLMSG_DONE) {
		return nil, io.EOF
	}
	if hdr.Type == uint16(unix.NLMSG_ERROR) {
		if int(hdr.Len) < unix.SizeofNlMsghdr+4 {
			return nil, fmt.Errorf("linux: netlink: truncated NLMSG_ERROR")
		}
		errno := int32(binaryLittleEndianU32(msg[unix.SizeofNlMsghdr : unix.SizeofNlMsghdr+4]))
		if errno == 0 {
			// errno 0 inside NLMSG_ERROR is an ACK
			return []byte{}, nil
		}
		return nil, fmt.Errorf("linux: netlink: kernel error: %s", syscall.Errno(-errno))
	}
	if int(hdr.Len) <= unix.SizeofNlMsghdr {
		return []byte{}, nil
	}
	return msg[unix.SizeofNlMsghdr:hdr.Len], nil
}

func binaryLittleEndianU32(b []byte) uint32 {
	return uint32(b[0]) | uint32(b[1])<<8 | uint32(b[2])<<16 | uint32(b[3])<<24
}

func (n *netlinkSocket) ReceiveNonblock() ([]byte, error) {
	n.mu.Lock()
	defer n.mu.Unlock()

	// Queued messages from a batched datagram are returned without hitting
	// the fd at all — they are already-received kernel data.
	if len(n.pending) > 0 {
		msg := n.pending[0]
		n.pending = n.pending[1:]
		return n.decodeOne(msg)
	}

	buf := make([]byte, 65536)
	nr, _, err := unix.Recvfrom(n.fd, buf, unix.MSG_DONTWAIT)
	if err == unix.EAGAIN || err == unix.EWOULDBLOCK {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("linux: netlink recvnb: %w", err)
	}
	if nr < unix.SizeofNlMsghdr {
		return nil, fmt.Errorf("linux: netlink: short message %d bytes", nr)
	}
	messages := splitNetlinkMessages(buf[:nr])
	if len(messages) == 0 {
		return nil, fmt.Errorf("linux: netlink: no valid messages in %d-byte datagram", nr)
	}
	n.pending = messages[1:]
	return n.decodeOne(messages[0])
}

func (n *netlinkSocket) Close() error {
	return unix.Close(n.fd)
}
func (n *netlinkSocket) FD() int { return n.fd }
