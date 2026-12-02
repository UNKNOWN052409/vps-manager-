//go:build !windows

package main

import (
	"os"
	"syscall"
)

// sigwinchSignal returns the terminal-resize signal (nil on platforms
// without one).
func sigwinchSignal() os.Signal { return syscall.SIGWINCH }
