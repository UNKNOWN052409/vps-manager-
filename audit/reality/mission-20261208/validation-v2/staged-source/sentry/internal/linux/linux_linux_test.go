//go:build linux

package linux

import (
	"encoding/binary"
	"io"
	"os"
	"runtime"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// TestMain blocks SIGUSR1 early so threads spawned afterwards inherit the
// blocked mask. Note: Go's runtime installs its own SIGUSR1 handler and
// threads created before this point still have it unblocked — a
// process-directed kill() can therefore be consumed by the runtime before
// the signalfd sees it. TestSignalFD_RealDelivery relies on
// thread-directed tgkill to a pinned, blocked thread for determinism, which
// is also what a production service must do (block in main before fan-out).
func TestMain(m *testing.M) {
	mask := &unix.Sigset_t{Val: [16]uint64{1 << (uint(unix.SIGUSR1) - 1)}}
	if err := unix.PthreadSigmask(unix.SIG_BLOCK, mask, nil); err != nil {
		// Non-fatal: the signalfd test will surface delivery problems itself.
		os.Stderr.WriteString("warning: could not block SIGUSR1 process-wide\n")
	}
	os.Exit(m.Run())
}

func TestKernelDetector_IsLinux(t *testing.T) {
	d := Detector()
	if !d.IsLinux() {
		t.Error("expected IsLinux()=true on Linux")
	}
}

func TestKernelDetector_Version(t *testing.T) {
	d := Detector()
	v := d.Version()
	if v == "" {
		t.Fatal("expected non-empty kernel version")
	}
	t.Logf("kernel version: %s", v)
}

func TestKernelDetector_MajorMinor(t *testing.T) {
	d := Detector()
	major, minor := d.MajorMinor()
	if major < 0 || minor < 0 {
		t.Errorf("invalid major/minor: %d.%d", major, minor)
	}
	t.Logf("kernel: %d.%d", major, minor)
}

func TestKernelDetector_HasFeature(t *testing.T) {
	d := Detector()
	// cgroups_v2 should be available on modern kernels
	if ok, err := d.HasFeature(FeatureCgroupsV2); err != nil {
		t.Errorf("HasFeature(cgroups_v2): %v", err)
	} else if !ok {
		t.Log("cgroups_v2 not detected (may be older kernel or container)")
	}
	// io_uring requires kernel 5.1+
	if ok, err := d.HasFeature(FeatureIOUring); err != nil {
		t.Errorf("HasFeature(io_uring): %v", err)
	} else if !ok {
		t.Log("io_uring not detected")
	}
}

func TestKernelDetector_AllFeatures(t *testing.T) {
	d := Detector()
	features := d.AllFeatures()
	t.Logf("detected %d features", len(features))
	for k, v := range features {
		t.Logf("  feature: %s=%v", k, v)
	}
}

func TestCgroupManager_Create(t *testing.T) {
	cm := NewCgroupManager()
	if err := cm.Create("test-group"); err != nil {
		t.Skipf("cgroup create failed (may need root): %v", err)
	}
	defer cm.Remove("test-group")
}

func TestProcFS_LoadAvg(t *testing.T) {
	pfs := NewProcFS()
	la, err := pfs.LoadAvg()
	if err != nil {
		t.Fatalf("LoadAvg: %v", err)
	}
	if la.Load1 < 0 || la.Load5 < 0 || la.Load15 < 0 {
		t.Errorf("negative load values: %+v", la)
	}
}

func TestProcFS_CPUInfo(t *testing.T) {
	pfs := NewProcFS()
	info, err := pfs.CPUInfo()
	if err != nil {
		t.Fatalf("CPUInfo: %v", err)
	}
	if len(info) == 0 {
		t.Error("expected at least one CPU")
	}
}

func TestProcFS_MemInfo(t *testing.T) {
	pfs := NewProcFS()
	mi, err := pfs.MemInfo()
	if err != nil {
		t.Fatalf("MemInfo: %v", err)
	}
	if mi.Total <= 0 {
		t.Errorf("invalid MemTotal: %d", mi.Total)
	}
}

func TestProcFS_Processes(t *testing.T) {
	pfs := NewProcFS()
	procs, err := pfs.Processes()
	if err != nil {
		t.Fatalf("Processes: %v", err)
	}
	if len(procs) == 0 {
		t.Error("expected at least one process (init)")
	}
}

func TestCapabilitiesManager_Self(t *testing.T) {
	cm := NewCapabilitiesManager()
	caps, err := cm.SelfCapabilities()
	if err != nil {
		t.Fatalf("SelfCapabilities: %v", err)
	}
	if caps == nil {
		t.Fatal("SelfCapabilities returned nil")
	}
	if len(caps.Effective) == 0 {
		t.Log("no effective capabilities (running in container?)")
	}
}

func BenchmarkHasFeature_Linux(b *testing.B) {
	d := Detector()
	for i := 0; i < b.N; i++ {
		_, _ = d.HasFeature(FeatureCgroupsV2)
	}
}

func BenchmarkCapParsing_Linux(b *testing.B) {
	cm := NewCapabilitiesManager()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = cm.SelfCapabilities()
	}
}

// ─────────────────────────────────────────────────────────────────────
// Real syscall tests for the previously-stubbed facilities
// ─────────────────────────────────────────────────────────────────────

func TestSignalFD_RealDelivery(t *testing.T) {
	sfd, err := NewSignalFD()
	if err != nil {
		t.Skipf("signalfd unavailable: %v", err)
	}
	defer sfd.Close()

	// AddSignal blocks SIGUSR1 and registers it on the fd's sigmask.
	if err := sfd.AddSignal(int(unix.SIGUSR1)); err != nil {
		t.Fatalf("AddSignal(SIGUSR1): %v", err)
	}

	// Deliver thread-directed: pin the reader to its own OS thread, block
	// the signal there, then tgkill that exact thread. A process-directed
	// kill() would race with Go runtime threads that still have SIGUSR1
	// unblocked and would be consumed before the signalfd sees it.
	done := make(chan *SignalInfo, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()

		mask := &unix.Sigset_t{Val: [16]uint64{1 << (uint(unix.SIGUSR1) - 1)}}
		if err := unix.PthreadSigmask(unix.SIG_BLOCK, mask, nil); err != nil {
			done <- nil
			return
		}
		if err := unix.Tgkill(unix.Getpid(), unix.Gettid(), unix.SIGUSR1); err != nil {
			done <- nil
			return
		}
		info, _ := sfd.Read()
		done <- info
	}()
	select {
	case info := <-done:
		if info == nil || info.Signal != int(unix.SIGUSR1) {
			t.Fatalf("expected SIGUSR1, got %+v", info)
		}
		if info.PID != unix.Getpid() {
			t.Errorf("sender PID = %d, want %d", info.PID, unix.Getpid())
		}
	case <-time.After(3 * time.Second):
		t.Fatal("signalfd did not deliver SIGUSR1 within 3s")
	}
}

func TestEventFD_RealCounter(t *testing.T) {
	efd, err := NewEventFD(0, 0)
	if err != nil {
		t.Skipf("eventfd unavailable: %v", err)
	}
	defer efd.Close()

	if err := efd.Signal(); err != nil {
		t.Fatalf("Signal: %v", err)
	}
	if err := efd.Signal(); err != nil {
		t.Fatalf("Signal#2: %v", err)
	}

	v, err := efd.Wait()
	if err != nil {
		t.Fatalf("Wait: %v", err)
	}
	if v != 2 {
		t.Fatalf("eventfd counter = %d, want 2 (both signals coalesce)", v)
	}

	// Counter is now zero; a second Wait would block. Use nonblocking read to
	// prove it reports empty instead of blocking.
	if _, ok, err := efd.WaitNonblock(); err != nil || ok {
		t.Fatalf("WaitNonblock on zero counter = (%v, %v), want (false, nil)", ok, err)
	}
}

func TestTimerFD_RealExpiry(t *testing.T) {
	tfd, err := NewTimerFD(unix.CLOCK_MONOTONIC)
	if err != nil {
		t.Skipf("timerfd unavailable: %v", err)
	}
	defer tfd.Close()

	if err := tfd.Set(50*time.Millisecond, 0); err != nil {
		t.Fatalf("Set: %v", err)
	}

	done := make(chan uint64, 1)
	go func() { exp, _ := tfd.Read(); done <- exp }()
	select {
	case expiries := <-done:
		if expiries != 1 {
			t.Fatalf("expiries = %d, want 1", expiries)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timerfd did not expire within 3s")
	}
}

func TestNetlinkSocket_RealRouteQuery(t *testing.T) {
	nl, err := NewNetlinkSocket("route", "")
	if err != nil {
		t.Skipf("netlink route socket unavailable (needs CAP_NET_RAW or root): %v", err)
	}
	defer nl.Close()

	// Build a full RTM_GETLINK dump request: nlmsghdr + ifinfomsg.
	// Send() patches Seq/Pid into the header; native (little-endian on
	// amd64) byte order as the kernel expects.
	const rtmGetLink = 18
	req := make([]byte, unix.SizeofNlMsghdr+16)
	nativeEndian.PutUint32(req[0:4], uint32(len(req)))
	nativeEndian.PutUint16(req[4:6], rtmGetLink)
	nativeEndian.PutUint16(req[6:8], 0x1|0x300) // NLM_F_REQUEST | NLM_F_DUMP
	nativeEndian.PutUint32(req[8:12], 1)       // seq (patched by Send anyway)
	nativeEndian.PutUint32(req[12:16], 0)       // pid
	// ifinfomsg: family=AF_UNSPEC, rest zero
	req[16] = 0

	if err := nl.Send(req, 0); err != nil {
		t.Fatalf("Send: %v", err)
	}

	// The dump must return at least one interface payload before DONE.
	gotAny := false
	for i := 0; i < 64; i++ {
		payload, err := nl.Receive()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("Receive: %v", err)
		}
		if len(payload) > 0 {
			gotAny = true
		}
	}
	if !gotAny {
		t.Fatal("netlink link dump returned no interface payloads")
	}
}

// nativeEndian is the byte order of the running platform — netlink headers
// are in native endianness, not network byte order.
var nativeEndian = binary.ByteOrder(binary.LittleEndian)
