//go:build linux

// PTY allocation for terminal sessions. Implemented directly over
// golang.org/x/sys/unix (already a dependency) instead of adding a PTY
// wrapper library: the calls involved are a handful of ioctls, and owning
// them keeps TIOCSWINSZ resize control in-package.

package terminal

import (
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

// ptyProcess bundles a shell running on a real pseudo-terminal.
type ptyProcess struct {
	cmd    *exec.Cmd
	master *os.File // pty master: reads are shell output, writes feed shell input
}

// startPty spawns `argv` attached to a new pseudo-terminal of the given
// size, returning the master fd handle.
func startPty(argv []string, env []string, cols, rows int) (*ptyProcess, error) {
	// O_NONBLOCK is essential: os.NewFile registers non-blocking fds with
	// the runtime poller, so a blocked master Read is interrupted by Close.
	// Without it, Close defers behind the pending read, the kernel never
	// delivers SIGHUP, and the shell can never be reaped.
	masterFD, err := unix.Open("/dev/ptmx",
		unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, fmt.Errorf("terminal: open /dev/ptmx: %w", err)
	}
	master := os.NewFile(uintptr(masterFD), "/dev/ptmx")

	// Fail-safe close of the master if any later step errors.
	ok := false
	defer func() {
		if !ok {
			master.Close()
		}
	}()

	// Unlock the slave side (TIOCSPTLCK) and resolve its /dev/pts path.
	unlock := 0
	if err := unix.IoctlSetPointerInt(masterFD, unix.TIOCSPTLCK, unlock); err != nil {
		return nil, fmt.Errorf("terminal: unlock pty: %w", err)
	}
	n, err := unix.IoctlGetInt(masterFD, unix.TIOCGPTN)
	if err != nil {
		return nil, fmt.Errorf("terminal: query pty number: %w", err)
	}
	slavePath := fmt.Sprintf("/dev/pts/%d", n)

	slaveFD, err := unix.Open(slavePath, unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("terminal: open %s: %w", slavePath, err)
	}
	slave := os.NewFile(uintptr(slaveFD), slavePath)
	defer slave.Close()

	if err := setWinsize(masterFD, cols, rows); err != nil {
		return nil, fmt.Errorf("terminal: set winsize: %w", err)
	}

	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Env = env
	cmd.Dir = ""
	// setsid detaches from our controlling terminal; setctty makes the new
	// pty slave the child's controlling terminal so job control works.
	// Ctty is a CHILD-side fd number: the slave is passed as Stdin/Stdout/
	// Stderr, so the child's fd 0 is the slave.
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setsid:  true,
		Setctty: true,
		Ctty:    0,
	}
	cmd.Stdin = slave
	cmd.Stdout = slave
	cmd.Stderr = slave

	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("terminal: start shell: %w", err)
	}
	ok = true

	return &ptyProcess{cmd: cmd, master: master}, nil
}

// resize adjusts the kernel's window size for the pty, which generates
// SIGWINCH for the attached process.
func (p *ptyProcess) resize(cols, rows int) error {
	return setWinsize(int(p.master.Fd()), cols, rows)
}

// setWinsize issues TIOCSWINSZ on the pty fd.
func setWinsize(fd int, cols, rows int) error {
	ws := unix.Winsize{Col: uint16(cols), Row: uint16(rows)}
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd),
		uintptr(unix.TIOCSWINSZ), uintptr(unsafe.Pointer(&ws))); errno != 0 {
		return errno
	}
	return nil
}
