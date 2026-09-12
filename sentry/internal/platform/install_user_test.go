package platform

import (
	"os"
	"runtime"
	"os/exec"
	"strings"
	"testing"
)

// TestInstallSystemdUser_NoRoot verifies the non-root install path writes
// its unit + 0600 env file under the user's home and reports user mode —
// the exact flow a non-rooted VPS takes (this test process is never root).
func TestInstallSystemdUser_NoRoot(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root; user-mode path not exercised")
	}

	// Redirect HOME to a sandbox so the test never touches the real
	// ~/.config tree.
	sandbox := t.TempDir()
	t.Setenv("HOME", sandbox)
	t.Setenv("USERPROFILE", sandbox) // windows fallback for UserHomeDir

	// systemctl --user does not exist here — the function must fall through
	// to the crontab/nohup path or write the unit; both are non-root. A
	// missing crontab binary makes addCronReboot fail, which the function
	// reports honestly instead of pretending success.
	out := installSystemdUser("/tmp/fabric-sentry-test", "node-1", "localhost:9090", "secret-token")

	if strings.Contains(out, "root") {
		t.Errorf("user install must not request root: %s", out)
	}

	envPath := sandbox + "/.config/omegavps/sentry.env"
	data, err := os.ReadFile(envPath)
	if err != nil {
		t.Fatalf("env file not written to user config dir: %v (out=%s)", err, out)
	}
	if !strings.Contains(string(data), "NEXUS_AUTH_TOKEN=secret-token") {
		t.Errorf("env file missing token line: %q", data)
	}
	if info, err := os.Stat(envPath); err == nil && runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("env file perms = %v, want 0600 (token at rest)", info.Mode().Perm())
	}

	// If systemd user dir was written, the unit must target default.target
	// (user bus), not multi-user.target (system bus).
	unitPath := sandbox + "/.config/systemd/user/omegavps-sentry.service"
	if unit, err := os.ReadFile(unitPath); err == nil {
		if strings.Contains(string(unit), "multi-user.target") {
			t.Error("user unit must not reference system-bus WantedBy")
		}
		if !strings.Contains(string(unit), "default.target") {
			t.Error("user unit must be WantedBy=default.target")
		}
	}
}

// TestAddCronReboot_Idempotent verifies the @reboot line is appended once
// and survives re-runs (crontab binary must exist; skip otherwise).
func TestAddCronReboot_Idempotent(t *testing.T) {
	if _, err := exec.LookPath("crontab"); err != nil {
		t.Skip("crontab not available")
	}
	if os.Geteuid() == 0 {
		t.Skip("crontab of root is out of test scope")
	}
	sandbox := t.TempDir()
	t.Setenv("HOME", sandbox)

	// First install
	if err := addCronReboot("/tmp/fabric-sentry-test"); err != nil {
		t.Skipf("crontab unavailable in this environment: %v", err)
	}
	// Second install must not duplicate
	if err := addCronReboot("/tmp/fabric-sentry-test"); err != nil {
		t.Fatalf("second addCronReboot: %v", err)
	}

	out, err := exec.Command("crontab", "-l").Output()
	if err != nil {
		t.Fatalf("crontab -l: %v", err)
	}
	if got := strings.Count(string(out), "/tmp/fabric-sentry-test"); got != 1 {
		t.Errorf("crontab contains %d entries for the binary, want 1:\n%s", got, out)
	}
	if !strings.Contains(string(out), "@reboot") {
		t.Error("crontab entry missing @reboot schedule")
	}
}
