//go:build !windows

package terminal

import "syscall"

// signalAlive is the signal-0 liveness probe for a shell process.
func signalAlive() syscall.Signal { return syscall.Signal(0) }

// signalHUP politely terminates a PTY shell (runs bash cleanup handlers).
func signalHUP() syscall.Signal { return syscall.SIGHUP }
