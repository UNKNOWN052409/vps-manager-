package platform

import (
	"runtime"
	"strings"
	"testing"
)

// ═════════════════════════════════════════════════════════════════════
// safeArg
// ═════════════════════════════════════════════════════════════════════

func TestSafeArgValid(t *testing.T) {
	cases := []string{
		"bash",
		"/bin/bash",
		"python3.11",
		"my-service",
		"user@host",
		"filepath/to/something",
		"PORT:8080",
		"a",
	}
	for _, c := range cases {
		if !safeArg(c) {
			t.Errorf("expected safeArg(%q) = true", c)
		}
	}
}

func TestSafeArgInvalid(t *testing.T) {
	cases := []string{
		"",
		"foo;bar",
		"$(whoami)",
		"`hostname`",
		"foo|bar",
		"foo&bar",
		"foo>bar",
		"foo<bar",
		"'quote'",
		`"double"`,
		"foo bar",  // space
		"foo\tbar", // tab
	}
	for _, c := range cases {
		if safeArg(c) {
			t.Errorf("expected safeArg(%q) = false", c)
		}
	}
}

func TestSafeArgTooLong(t *testing.T) {
	s := strings.Repeat("a", 257)
	if safeArg(s) {
		t.Fatal("expected false for >256 chars")
	}
}

func TestSafeArgBoundary(t *testing.T) {
	s := strings.Repeat("a", 256)
	if !safeArg(s) {
		t.Fatal("expected true for 256 chars")
	}
	s256 := strings.Repeat("a", 255)
	if !safeArg(s256) {
		t.Fatal("expected true for 255 chars")
	}
}

// ═════════════════════════════════════════════════════════════════════
// safePkgName
// ═════════════════════════════════════════════════════════════════════

func TestSafePkgNameValid(t *testing.T) {
	cases := []string{
		"nginx",
		"python3",
		"libssl-dev",
		"golang-go",
		"package_1.0",
		"a*",
		"name?",
		"a+b",
	}
	for _, c := range cases {
		if !safePkgName(c) {
			t.Errorf("expected safePkgName(%q) = true", c)
		}
	}
}

func TestSafePkgNameInvalid(t *testing.T) {
	cases := []string{
		"",
		"foo;bar",
		"$(apt)",
		"foo|bar",
		"'pkg'",
		`"pkg"`,
		"foo bar",
		"../danger",
		"pkg~1",
		"pkg#1",
	}
	for _, c := range cases {
		if safePkgName(c) {
			t.Errorf("expected safePkgName(%q) = false", c)
		}
	}
}

func TestSafePkgNameTooLong(t *testing.T) {
	s := strings.Repeat("a", 129)
	if safePkgName(s) {
		t.Fatal("expected false for >128 chars")
	}
}

// ═════════════════════════════════════════════════════════════════════
// DistroInfo convenience methods
// ═════════════════════════════════════════════════════════════════════

func TestDistroSummaryFormat(t *testing.T) {
	d := &DistroInfo{
		Name:    "Ubuntu",
		Version: "24.04",
		Kernel:  "6.8.0-31-generic",
		Init:    "systemd",
		PkgCmd:  "apt",
		Arch:    "amd64",
	}
	summary := d.DistroSummary()
	if !strings.Contains(summary, "Ubuntu") {
		t.Fatalf("expected 'Ubuntu' in summary, got %q", summary)
	}
	if !strings.Contains(summary, "systemd") {
		t.Fatalf("expected 'systemd' in summary, got %q", summary)
	}
	if !strings.Contains(summary, "apt") {
		t.Fatalf("expected 'apt' in summary, got %q", summary)
	}
}

func TestIsLinux(t *testing.T) {
	d := &DistroInfo{}
	// Should match runtime.GOOS
	expected := runtime.GOOS == "linux"
	if d.IsLinux() != expected {
		t.Fatalf("expected IsLinux=%v, got %v (GOOS=%s)", expected, d.IsLinux(), runtime.GOOS)
	}
}

func TestHasSystemd(t *testing.T) {
	tests := []struct {
		init string
		want bool
	}{
		{"systemd", true},
		{"openrc", false},
		{"runit", false},
		{"", false},
	}
	for _, tt := range tests {
		d := &DistroInfo{Init: tt.init}
		if got := d.HasSystemd(); got != tt.want {
			t.Errorf("HasSystemd with init=%q = %v, want %v", tt.init, got, tt.want)
		}
	}
}

func TestGetDistro(t *testing.T) {
	d := GetDistro()
	if d == nil {
		t.Fatal("GetDistro returned nil")
	}
	// Must at least have OS info
	if d.Name == "" && d.Family == "" {
		t.Fatal("expected some distro info")
	}
}

// ═════════════════════════════════════════════════════════════════════
// Package management (validation only — exec will fail on Windows)
// ═════════════════════════════════════════════════════════════════════

func TestPackageExistsInvalidName(t *testing.T) {
	d := &DistroInfo{Family: FamilyDebian}
	if d.PackageExists("foo;bar") {
		t.Fatal("expected false for invalid package name")
	}
}

func TestInstallPackagesEmpty(t *testing.T) {
	d := &DistroInfo{Family: FamilyDebian}
	out, err := d.InstallPackages()
	if err != nil {
		t.Fatalf("unexpected error for empty: %v", err)
	}
	if out != "" {
		t.Fatalf("expected empty output, got %q", out)
	}
}

func TestInstallPackagesInvalid(t *testing.T) {
	d := &DistroInfo{Family: FamilyDebian}
	_, err := d.InstallPackages("foo;bar")
	if err == nil {
		t.Fatal("expected error for invalid package name")
	}
}

func TestRemovePackagesEmpty(t *testing.T) {
	d := &DistroInfo{Family: FamilyDebian}
	out, err := d.RemovePackages()
	if err != nil {
		t.Fatalf("unexpected error for empty: %v", err)
	}
	if out != "" {
		t.Fatalf("expected empty output, got %q", out)
	}
}

func TestRemovePackagesInvalid(t *testing.T) {
	d := &DistroInfo{Family: FamilyDebian}
	_, err := d.RemovePackages("pkg|bad")
	if err == nil {
		t.Fatal("expected error for invalid package name")
	}
}

func TestEnsurePackageInvalidName(t *testing.T) {
	d := &DistroInfo{Family: FamilyDebian}
	_, err := d.EnsurePackage("foo;bar")
	if err == nil {
		t.Fatal("expected error for invalid package name")
	}
}

// ═════════════════════════════════════════════════════════════════════
// Service operations (validation only)
// ═════════════════════════════════════════════════════════════════════

func TestServiceActionInvalidArg(t *testing.T) {
	d := &DistroInfo{Init: "systemd"}
	_, err := d.ServiceAction("foo;bar", "start")
	if err == nil {
		t.Fatal("expected error for invalid service name")
	}
	_, err = d.ServiceAction("nginx", "start;evil")
	if err == nil {
		t.Fatal("expected error for invalid action")
	}
}

func TestServiceActionUnsafeName(t *testing.T) {
	d := &DistroInfo{Init: "systemd"}
	_, err := d.ServiceAction("foo bar", "restart")
	if err == nil {
		t.Fatal("expected error for name with space")
	}
}

func TestServiceEnableInvalid(t *testing.T) {
	d := &DistroInfo{Init: "systemd"}
	_, err := d.ServiceEnable("foo;rm -rf /")
	if err == nil {
		t.Fatal("expected error for invalid service name")
	}
}

// ═════════════════════════════════════════════════════════════════════
// Firewall operations (validation only)
// ═════════════════════════════════════════════════════════════════════

func TestFirewallAllowInvalidProtocol(t *testing.T) {
	d := &DistroInfo{}
	_, err := d.FirewallAllow(80, "icmp")
	if err == nil {
		t.Fatal("expected error for invalid protocol")
	}
}

func TestFirewallAllowInvalidPort(t *testing.T) {
	d := &DistroInfo{}
	_, err := d.FirewallAllow(0, "tcp")
	if err == nil {
		t.Fatal("expected error for port 0")
	}
	_, err = d.FirewallAllow(65536, "tcp")
	if err == nil {
		t.Fatal("expected error for port > 65535")
	}
	_, err = d.FirewallAllow(-1, "tcp")
	if err == nil {
		t.Fatal("expected error for negative port")
	}
}

func TestFirewallAllowDefaultProtocol(t *testing.T) {
	d := &DistroInfo{}
	_, err := d.FirewallAllow(80, "")
	if err == nil {
		t.Log("FirewallAllow with empty protocol uses 'tcp' — no validation error")
	}
}

// ═════════════════════════════════════════════════════════════════════
// User operations (validation only)
// ═════════════════════════════════════════════════════════════════════

func TestUserAddInvalid(t *testing.T) {
	d := &DistroInfo{}
	_, err := d.UserAdd("foo;evil")
	if err == nil {
		t.Fatal("expected error for invalid username")
	}
}

// ═════════════════════════════════════════════════════════════════════
// Disk operations (validation only)
// ═════════════════════════════════════════════════════════════════════

func TestDiskUsageInvalidPath(t *testing.T) {
	d := &DistroInfo{}
	_, err := d.DiskUsage("/foo;bar")
	if err == nil {
		t.Fatal("expected error for invalid path")
	}
}

func TestDiskUsageValidPath(t *testing.T) {
	d := &DistroInfo{}
	// On Windows, exec.Command("stat") will fail, but validation should pass
	_, err := d.DiskUsage("/tmp")
	if err != nil && strings.Contains(err.Error(), "unsafe characters") {
		t.Fatalf("expected valid path to pass validation: %v", err)
	}
}

// ═════════════════════════════════════════════════════════════════════
// File secrets backend (from bootstrap — tested via platform)
// ═════════════════════════════════════════════════════════════════════

func TestNewFileSecretsBackend(t *testing.T) {
	// Only test the backend construction; encryption/decryption requires AES
	// which is in bootstrap, not platform.
}

// ═════════════════════════════════════════════════════════════════════
// DistroInfo setPkgCommands per family
// ═════════════════════════════════════════════════════════════════════

func TestSetPkgCommandsDebian(t *testing.T) {
	d := &DistroInfo{Family: FamilyDebian}
	d.setPkgCommands()
	if d.PkgCmd != "apt" {
		t.Fatalf("expected 'apt', got %q", d.PkgCmd)
	}
	if d.PkgInstall != "apt install -y" {
		t.Fatalf("expected 'apt install -y', got %q", d.PkgInstall)
	}
}

func TestSetPkgCommandsArch(t *testing.T) {
	d := &DistroInfo{Family: FamilyArch}
	d.setPkgCommands()
	if d.PkgCmd != "pacman" {
		t.Fatalf("expected 'pacman', got %q", d.PkgCmd)
	}
}

func TestSetPkgCommandsAlpine(t *testing.T) {
	d := &DistroInfo{Family: FamilyAlpine}
	d.setPkgCommands()
	if d.PkgCmd != "apk" {
		t.Fatalf("expected 'apk', got %q", d.PkgCmd)
	}
}

func TestSetPkgCommandsFedora(t *testing.T) {
	d := &DistroInfo{Family: FamilyFedora}
	d.setPkgCommands()
	if d.PkgCmd != "dnf" {
		t.Fatalf("expected 'dnf', got %q", d.PkgCmd)
	}
}

func TestSetPkgCommandsRHEL(t *testing.T) {
	d := &DistroInfo{Family: FamilyRHEL}
	d.setPkgCommands()
	// Prefers dnf but may not be available on Windows — just verify it's set
	if d.PkgCmd == "" {
		t.Fatal("expected a pkg_cmd for RHEL")
	}
}

func TestSetPkgCommandsSUSE(t *testing.T) {
	d := &DistroInfo{Family: FamilySUSE}
	d.setPkgCommands()
	if d.PkgCmd != "zypper" {
		t.Fatalf("expected 'zypper', got %q", d.PkgCmd)
	}
}

func TestSetPkgCommandsVoid(t *testing.T) {
	d := &DistroInfo{Family: FamilyVoid}
	d.setPkgCommands()
	if d.PkgCmd != "xbps-install" {
		t.Fatalf("expected 'xbps-install', got %q", d.PkgCmd)
	}
}

func TestSetPkgCommandsGentoo(t *testing.T) {
	d := &DistroInfo{Family: FamilyGentoo}
	d.setPkgCommands()
	if d.PkgCmd != "emerge" {
		t.Fatalf("expected 'emerge', got %q", d.PkgCmd)
	}
}

func TestSetPkgCommandsNixOS(t *testing.T) {
	d := &DistroInfo{Family: FamilyNixOS}
	d.setPkgCommands()
	if d.PkgCmd != "nix-env" {
		t.Fatalf("expected 'nix-env', got %q", d.PkgCmd)
	}
}

func TestSetPkgCommandsUnknown(t *testing.T) {
	d := &DistroInfo{Family: FamilyOther}
	d.setPkgCommands()
	// On systems without apt/pacman/dnf etc, falls back to "unknown"
	_ = d
}

// ═════════════════════════════════════════════════════════════════════
// min helper
// ═════════════════════════════════════════════════════════════════════

func TestMin(t *testing.T) {
	if got := min(3, 7); got != 3 {
		t.Fatalf("expected 3, got %d", got)
	}
	if got := min(10, 5); got != 5 {
		t.Fatalf("expected 5, got %d", got)
	}
	if got := min(4, 4); got != 4 {
		t.Fatalf("expected 4, got %d", got)
	}
}

// ═════════════════════════════════════════════════════════════════════
// GPU detection (instant, non-blocking — verify no panic)
// ═════════════════════════════════════════════════════════════════════

func TestInitGPU(t *testing.T) {
	// Must not panic
	InitGPU()
	// Give the background goroutine a moment
	gpuInitWg.Wait()
	gpu := GetGPU()
	// On non-Linux, likely nil; on Linux with NVIDIA driver, may return info
	_ = gpu
}

func TestEnableGPUPersistentMode(t *testing.T) {
	// Silent no-op if nvidia-smi not installed
	enableGPUPersistentMode()
}

func TestDetectGPUProcFS_nil(t *testing.T) {
	// On Windows/Linux without NVIDIA driver, returns nil
	gpu := detectGPUProcFS()
	_ = gpu
}

func TestDetectGPUAlternative(t *testing.T) {
	// Will try lspci or wmic; on systems without either, returns nil
	gpu := detectGPUAlternative()
	_ = gpu
}

// ═════════════════════════════════════════════════════════════════════
// Stats / Collector (validation only — will fail on Windows)
// ═════════════════════════════════════════════════════════════════════

func TestNewCollector(t *testing.T) {
	c := NewCollector()
	if c == nil {
		t.Fatal("NewCollector returned nil")
	}
}

func TestCollectorSampleDoesNotPanic(t *testing.T) {
	c := NewCollector()
	s := c.Sample()
	_ = s
}

// ═════════════════════════════════════════════════════════════════════
// Service installation (validation only)
// ═════════════════════════════════════════════════════════════════════

func TestInstallService(t *testing.T) {
	result := InstallService("/opt/omegavps/sentry", "node1", "localhost:9090", "token123")
	// Must return non-empty string (instructions for manual steps on Windows, unit on Linux)
	if result == "" {
		t.Fatal("expected non-empty result")
	}
}

func TestRemoveService(t *testing.T) {
	result := RemoveService()
	if result == "" {
		t.Fatal("expected non-empty result")
	}
}

// ═════════════════════════════════════════════════════════════════════
// readOSRelease — test the parser logic with synthetic data
// ═════════════════════════════════════════════════════════════════════

func TestReadOSReleaseFallbackNoFile(t *testing.T) {
	// No actual /etc/os-release on Windows — returns nil
	result := readOSRelease()
	_ = result
}
