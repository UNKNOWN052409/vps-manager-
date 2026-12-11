package main

import (
	"context"
	"fmt"
	"os/exec"
	"time"
)

// runWithTimeout runs a command and waits up to timeout for it to complete.
// Returns combined output and error. If the command times out, the process is killed.
func runWithTimeout(timeout time.Duration, name string, arg ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, arg...)
	out, err := cmd.CombinedOutput()
	if ctx.Err() == context.DeadlineExceeded {
		return out, fmt.Errorf("command timed out after %v: %s", timeout, string(out))
	}
	return out, err
}

// runWithTimeoutStr runs a shell command string via sh -c with timeout.
func runWithTimeoutStr(timeout time.Duration, cmdStr string) ([]byte, error) {
	return runWithTimeout(timeout, "sh", "-c", cmdStr)
}

// runWithTimeout and runWithTimeoutStr are the sole command execution functions.
// Tests use the real implementations — no function-pointer overrides allowed (rule.md §2).
