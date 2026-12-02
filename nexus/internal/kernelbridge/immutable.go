// Package kernelbridge — immutable file protection + cron watchdog
//go:build linux

package kernelbridge

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

// ── Immutable File Guard ──

// ImmutableGuard protects a binary or config file from being modified or deleted
// by using chattr +i (immutable flag). This requires CAP_LINUX_IMMUTABLE.
type ImmutableGuard struct {
	Paths []string
}

// NewImmutableGuard creates a guard for the given paths.
func NewImmutableGuard(paths ...string) *ImmutableGuard {
	return &ImmutableGuard{Paths: paths}
}

// Protect sets the immutable flag on all registered paths.
// Returns the first error encountered.
func (g *ImmutableGuard) Protect() error {
	for _, path := range g.Paths {
		// First ensure the file exists
		if _, err := os.Stat(path); err != nil {
			return fmt.Errorf("immutable: %s does not exist: %w", path, err)
		}

		// chmod 500 to prevent write by non-root
		if err := os.Chmod(path, 0500); err != nil {
			return fmt.Errorf("immutable chmod %s: %w", path, err)
		}

		// chattr +i to make truly immutable
		cmd := exec.Command("sudo", "chattr", "+i", path)
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("immutable chattr %s: %w (output: %s)", path, err, string(out))
		}
	}
	return nil
}

// Unprotect removes the immutable flag.
func (g *ImmutableGuard) Unprotect() error {
	for _, path := range g.Paths {
		cmd := exec.Command("sudo", "chattr", "-i", path)
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("immutable unprotect %s: %w (output: %s)", path, err, string(out))
		}
	}
	return nil
}

// ── Cron Watchdog Writer ──

// WatchdogConfig describes a cron-based watchdog that checks process liveness.
type WatchdogConfig struct {
	// Name of the process to monitor (used in pgrep)
	ProcessName string
	// Path to the binary to launch if process is dead
	BinaryPath string
	// Args to pass to the binary
	Args []string
	// Cron schedule (default: "* * * * *" = every minute)
	Schedule string
}

// WriteCronWatchdog creates a crontab entry that checks and restarts a process.
// Returns the content written.
func WriteCronWatchdog(cfg WatchdogConfig) (string, error) {
	if cfg.Schedule == "" {
		cfg.Schedule = "* * * * *"
	}

	// The cron job: check if process is running, if not start it
	// Uses flock to prevent concurrent runs
	cronLine := fmt.Sprintf("%s flock -n /tmp/nexus-watchdog-%s.lock -c 'if ! pgrep -x %s > /dev/null; then %s %s; fi'",
		cfg.Schedule,
		cfg.ProcessName,
		cfg.ProcessName,
		cfg.BinaryPath,
		joinArgs(cfg.Args),
	)

	// Write to user's crontab (doesn't need root)
	cmd := exec.Command("bash", "-c",
		fmt.Sprintf("(crontab -l 2>/dev/null; echo '%s') | crontab -", cronLine))
	if out, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("cron write: %w (output: %s)", err, string(out))
	}

	return cronLine, nil
}

func joinArgs(args []string) string {
	var result string
	for _, a := range args {
		result += " " + a
	}
	return result
}

// ── /proc/nexus Virtual Interface ──

// NexusProcFS creates a virtual /proc/nexus/status file that reports bridge health.
// Since we can't create actual /proc entries without a kernel module, we use
// /tmp/nexus/ as the mount point with a symlink for convenience.
type NexusProcFS struct {
	BaseDir string // default /tmp/nexus
}

func NewNexusProcFS() *NexusProcFS {
	return &NexusProcFS{BaseDir: "/tmp/nexus"}
}

// WriteStatus writes bridge status to /tmp/nexus/status
func (n *NexusProcFS) WriteStatus(status string) error {
	if err := os.MkdirAll(n.BaseDir, 0755); err != nil {
		return fmt.Errorf("nexus proc mkdir: %w", err)
	}
	return os.WriteFile(filepath.Join(n.BaseDir, "status"), []byte(status+"\n"), 0444)
}

// WriteMetric writes a metric key=value to /tmp/nexus/metrics
func (n *NexusProcFS) WriteMetric(key, value string) error {
	if err := os.MkdirAll(n.BaseDir, 0755); err != nil {
		return fmt.Errorf("nexus proc mkdir: %w", err)
	}

	f, err := os.OpenFile(filepath.Join(n.BaseDir, "metrics"),
		os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0444)
	if err != nil {
		return fmt.Errorf("nexus metric: %w", err)
	}
	defer f.Close()

	_, err = f.WriteString(fmt.Sprintf("%s=%s\n", key, value))
	return err
}
