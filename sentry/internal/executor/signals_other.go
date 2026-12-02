//go:build windows

package executor

import "os"

// signalForNameUnix is the Windows stub: POSIX-only signals (SIGSTOP,
// SIGCONT, SIGUSR1/2) have no OS representation here.
func signalForNameUnix(name string) (os.Signal, bool) {
	return nil, false
}
