//go:build !linux

package linux

import (
	"fmt"
	"runtime"
)

// ─────────────────────────────────────────────────────────────────────
// KernelDetector — stubs on non-Linux
// ─────────────────────────────────────────────────────────────────────

type kernelDetector struct{}

func (d *kernelDetector) Version() string                                { return runtime.GOOS }
func (d *kernelDetector) MajorMinor() (int, int)                         { return 0, 0 }
func (d *kernelDetector) HasFeature(feature KernelFeature) (bool, error) { return false, nil }
func (d *kernelDetector) AllFeatures() map[KernelFeature]bool            { return nil }
func (d *kernelDetector) IsLinux() bool                                  { return false }

// ─────────────────────────────────────────────────────────────────────
// CgroupManager — unavailable on non-Linux
// ─────────────────────────────────────────────────────────────────────

type cgroupManager struct{}

func (m *cgroupManager) Available() bool                                           { return false }
func (m *cgroupManager) Create(path string) error                                  { return fmt.Errorf("linux: not supported on %s", runtime.GOOS) }
func (m *cgroupManager) Remove(path string) error                                  { return fmt.Errorf("linux: not supported on %s", runtime.GOOS) }
func (m *cgroupManager) AddPID(path string, pid int) error                         { return fmt.Errorf("linux: not supported on %s", runtime.GOOS) }
func (m *cgroupManager) CPU(path string) (CPUController, error)                   { return nil, fmt.Errorf("linux: not supported on %s", runtime.GOOS) }
func (m *cgroupManager) Memory(path string) (MemoryController, error)              { return nil, fmt.Errorf("linux: not supported on %s", runtime.GOOS) }
func (m *cgroupManager) IO(path string) (IOController, error)                      { return nil, fmt.Errorf("linux: not supported on %s", runtime.GOOS) }
func (m *cgroupManager) PID(path string) (PIDController, error)                    { return nil, fmt.Errorf("linux: not supported on %s", runtime.GOOS) }

// ─────────────────────────────────────────────────────────────────────
// Epoll/SignalFD/EventFD/TimerFD/Inotify/Netlink — stubs
// ─────────────────────────────────────────────────────────────────────

func newEpoll() (EpollInstance, error)                                            { return nil, fmt.Errorf("linux: epoll not supported on %s", runtime.GOOS) }
func newSignalFD() (SignalFD, error)                                              { return nil, fmt.Errorf("linux: signalfd not supported on %s", runtime.GOOS) }
func newEventFD(initval uint32, flags int) (EventFD, error)                       { return nil, fmt.Errorf("linux: eventfd not supported on %s", runtime.GOOS) }
func newTimerFD(clockID int) (TimerFD, error)                                     { return nil, fmt.Errorf("linux: timerfd not supported on %s", runtime.GOOS) }
func newInotify() (InotifyInstance, error)                                        { return nil, fmt.Errorf("linux: inotify not supported on %s", runtime.GOOS) }
func newNetlinkSocket(network, addr string) (NetlinkSocket, error)                 { return nil, fmt.Errorf("linux: netlink not supported on %s", runtime.GOOS) }
