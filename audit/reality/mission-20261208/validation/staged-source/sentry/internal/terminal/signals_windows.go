//go:build windows

package terminal

import "os"

// PTY sessions never spawn on Windows; these are unreachable stubs kept for
// compilation of the shared session code.
func signalAlive() os.Signal { return nil }
func signalHUP() os.Signal   { return nil }
