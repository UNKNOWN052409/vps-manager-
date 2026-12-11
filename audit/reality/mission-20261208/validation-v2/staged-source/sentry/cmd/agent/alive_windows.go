//go:build windows

package main

import "os"

// syscallZero on Windows: Signal(0) is not supported; a nil error probe is
// emulated via the process handle (FindProcess already validated it).
func syscallZero() os.Signal { return nil }

// syscallSIGHUP has no Windows equivalent; PTY sessions never run here.
func syscallSIGHUP() os.Signal { return nil }
