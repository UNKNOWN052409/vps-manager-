//go:build linux

package main

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const execProcessTerminateGrace = 200 * time.Millisecond

// Linux keeps the leader unreaped until group cleanup finishes. In particular,
// a leader exiting during the TERM grace cannot release its PID for reuse by an
// unrelated process group before our final negative-PGID KILL.
func runOwnedExecProcess(ctx context.Context, cmd *exec.Cmd) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// This lifecycle owns cancellation. The CommandContext pre-start check and
	// WaitDelay still apply, but its default direct-child Kill is not the policy.
	cmd.Cancel = nil
	if err := cmd.Start(); err != nil {
		return err
	}
	pid := cmd.Process.Pid
	observed := make(chan error, 1)
	go func() {
		var info unix.Siginfo
		for {
			err := unix.Waitid(unix.P_PID, pid, &info, unix.WEXITED|unix.WNOWAIT, nil)
			if errors.Is(err, unix.EINTR) {
				continue
			}
			observed <- err
			return
		}
	}()

	var observeErr, cleanupErr error
	select {
	case observeErr = <-observed:
		if observeErr == nil {
			// The root exited normally or failed; remaining ordinary children
			// belong to this completed command, not to a persistent deployment.
			cleanupErr = signalExecProcessGroup(pid, unix.SIGKILL)
		}
	case <-ctx.Done():
		cleanupErr = signalExecProcessGroup(pid, unix.SIGTERM)
		grace := time.NewTimer(execProcessTerminateGrace)
		<-grace.C
		cleanupErr = errors.Join(cleanupErr, signalExecProcessGroup(pid, unix.SIGKILL))
		observeErr = <-observed
	}
	if observeErr != nil || cleanupErr != nil {
		// Use the process handle for the fallback, never an unverified late PGID.
		_ = cmd.Process.Kill()
	}
	waitErr := cmd.Wait()
	if observeErr != nil {
		observeErr = fmt.Errorf("observe exec process exit: %w", observeErr)
	}
	return errors.Join(waitErr, observeErr, cleanupErr)
}

func signalExecProcessGroup(pid int, signal unix.Signal) error {
	err := unix.Kill(-pid, signal)
	if err == nil || errors.Is(err, unix.ESRCH) {
		return nil
	}
	return fmt.Errorf("signal exec process group: %w", err)
}
