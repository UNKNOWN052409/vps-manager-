//go:build !windows

package executor

import (
	"os"
	"strings"
	"syscall"
)

// signalForNameUnix maps POSIX signals that do not exist on Windows.
func signalForNameUnix(name string) (os.Signal, bool) {
	switch strings.ToUpper(strings.TrimSpace(name)) {
	case "SIGSTOP", "STOP", "19":
		return syscall.SIGSTOP, true
	case "SIGCONT", "CONT", "18":
		return syscall.SIGCONT, true
	case "SIGUSR1", "USR1":
		return syscall.SIGUSR1, true
	case "SIGUSR2", "USR2":
		return syscall.SIGUSR2, true
	default:
		return nil, false
	}
}
