//go:build !linux

package main

import (
	"context"
	"os/exec"
)

// Windows and other platforms retain CommandContext's direct-child cancellation.
// They receive the same bounded output capture/drainage, but this backend makes
// no Job Object or descendant-termination claim. Linux owns a process group.
func runOwnedExecProcess(_ context.Context, cmd *exec.Cmd) error {
	return cmd.Run()
}
