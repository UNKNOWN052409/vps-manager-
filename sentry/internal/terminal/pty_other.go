//go:build !linux

// Non-Linux platforms have no /dev/ptmx ioctl path in this codebase. The
// fabric agent targets Linux servers; on other platforms terminal sessions
// return an explicit error rather than a silently degraded session.
//
// ptyProcess keeps the same field shape as the Linux build so session code
// compiles unchanged; the fields are never populated here because
// startPty always fails.

package terminal

import (
	"fmt"
	"os"
	"os/exec"
)

// ptyProcess mirrors the Linux struct; never constructed off Linux.
type ptyProcess struct {
	cmd    *exec.Cmd
	master *os.File
}

// startPty is unavailable off Linux.
func startPty(argv []string, env []string, cols, rows int) (*ptyProcess, error) {
	return nil, fmt.Errorf("terminal: PTY sessions require Linux (unsupported on this platform)")
}

// resize is unavailable off Linux.
func (p *ptyProcess) resize(cols, rows int) error {
	return fmt.Errorf("terminal: PTY resize requires Linux (unsupported on this platform)")
}
