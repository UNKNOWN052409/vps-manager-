//go:build windows

package main

import "os"

// sigwinchSignal returns nil on Windows: no resize signal exists.
func sigwinchSignal() os.Signal { return nil }
