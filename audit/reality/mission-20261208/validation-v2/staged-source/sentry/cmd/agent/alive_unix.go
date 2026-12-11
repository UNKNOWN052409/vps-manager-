//go:build !windows

package main

import "syscall"

// syscallZero is the signal-0 liveness probe.
func syscallZero() syscall.Signal { return syscall.Signal(0) }

// syscallSIGHUP is used to politely terminate PTY shells.
func syscallSIGHUP() syscall.Signal { return syscall.SIGHUP }
