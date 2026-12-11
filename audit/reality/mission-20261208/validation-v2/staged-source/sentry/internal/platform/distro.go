// Package platform — distro abstraction layer.
//
// Solves: "one VPS is Ubuntu, another is Arch — what do we do?"
//
// Every distro has different package managers, init systems, config files,
// default users, network stacks, and security models. This file provides
// a unified interface so the sentry can run the SAME command on ANY distro
// and get the right result — without the Core needing to know the details.
//
// Supported: Ubuntu, Debian, Arch, Alpine, Fedora, CentOS/RHEL, openSUSE, Void
// Fallback: generic POSIX for anything unknown
package platform

import (
	"fmt"
	"log/slog"
	"os/exec"
	"runtime"
	"strings"
)

// ── Distro Identity ──

// DistroFamily groups distros by package manager and behavior.
type DistroFamily string

const (
	FamilyDebian  DistroFamily = "debian"  // apt, dpkg, systemd
	FamilyArch    DistroFamily = "arch"    // pacman, systemd
	FamilyAlpine  DistroFamily = "alpine"  // apk, openrc
	FamilyFedora  DistroFamily = "fedora"  // dnf, systemd
	FamilyRHEL    DistroFamily = "rhel"    // yum/dnf, systemd
	FamilySUSE    DistroFamily = "suse"    // zypper, systemd
	FamilyVoid    DistroFamily = "void"    // xbps, runit
	FamilyGentoo  DistroFamily = "gentoo"  // emerge, openrc
	FamilyNixOS   DistroFamily = "nixos"   // nix-env, systemd
	FamilyWindows DistroFamily = "windows" // not linux
	FamilyMacOS   DistroFamily = "macos"   // darwin
	FamilyOther   DistroFamily = "other"   // unknown/fallback
)

// DistroInfo holds everything we know about the current OS/distro.
type DistroInfo struct {
	Family     DistroFamily `json:"family"`
	Name       string       `json:"name"`        // "Ubuntu", "Arch Linux"
	Version    string       `json:"version"`     // "24.04", "rolling"
	ID         string       `json:"id"`          // "ubuntu", "arch"
	Like       string       `json:"like"`        // "debian" for Ubuntu
	Kernel     string       `json:"kernel"`      // "6.8.0-31-generic"
	Arch       string       `json:"arch"`        // "amd64", "arm64"
	Init       string       `json:"init"`        // "systemd", "openrc", "runit"
	Shell      string       `json:"shell"`       // "/bin/bash", "/bin/sh", "/bin/dash"
	PkgCmd     string       `json:"pkg_cmd"`     // "apt", "pacman", "apk"
	PkgInstall string       `json:"pkg_install"` // "apt install -y", "pacman -S --noconfirm"
	PkgUpdate  string       `json:"pkg_update"`  // "apt update", "pacman -Sy"
	PkgRemove  string       `json:"pkg_remove"`  // "apt remove -y", "pacman -R --noconfirm"
	PkgSearch  string       `json:"pkg_search"`  // "apt search", "pacman -Ss"
	ServiceCmd string       `json:"service_cmd"` // "systemctl", "service", "rc-service"
}

// cachedDistro is computed once at startup
var cachedDistro *DistroInfo

// DetectDistro identifies the current OS/distro using real system files.
// Called once at sentry startup — the result is cached forever.
func DetectDistro() *DistroInfo {
	if cachedDistro != nil {
		return cachedDistro
	}

	info := &DistroInfo{
		Family: FamilyOther,
		Name:   runtime.GOOS,
		Arch:   runtime.GOARCH,
	}

	if runtime.GOOS == "windows" {
		info.Family = FamilyWindows
		info.Name = "Windows"
		info.ID = "windows"
		out, _ := exec.Command("cmd", "/c", "ver").Output()
		info.Version = strings.TrimSpace(string(out))
		info.Init = "windows"
		info.PkgCmd = "winget"
		info.PkgInstall = "winget install"
		info.PkgUpdate = "winget upgrade"
		cachedDistro = info
		return info
	}

	if runtime.GOOS == "darwin" {
		info.Family = FamilyMacOS
		info.Name = "macOS"
		info.ID = "macos"
		out, _ := exec.Command("sw_vers", "-productVersion").Output()
		info.Version = strings.TrimSpace(string(out))
		info.Init = "launchd"
		info.PkgCmd = "brew"
		info.PkgInstall = "brew install"
		info.PkgUpdate = "brew update"
		info.Shell = "/bin/bash"
		cachedDistro = info
		return info
	}

	// Linux: parse /etc/os-release (standard on all modern distros)
	release := readOSRelease()
	if release != nil {
		info.ID = release["ID"]
		info.Name = release["NAME"]
		info.Version = release["VERSION_ID"]
		info.Like = release["ID_LIKE"]
	}

	// Kernel
	if k, err := exec.Command("uname", "-r").Output(); err == nil {
		info.Kernel = strings.TrimSpace(string(k))
	}

	// Distro Family detection
	switch info.ID {
	case "ubuntu", "debian", "linuxmint", "pop", "elementary", "kali", "raspbian", "zorin":
		info.Family = FamilyDebian
	case "arch", "manjaro", "endeavouros", "garuda", "artix":
		info.Family = FamilyArch
	case "alpine", "postmarketos":
		info.Family = FamilyAlpine
	case "fedora":
		info.Family = FamilyFedora
	case "rhel", "centos", "rocky", "almalinux", "ol", "amzn":
		info.Family = FamilyRHEL
	case "opensuse", "suse", "opensuse-tumbleweed":
		info.Family = FamilySUSE
	case "void":
		info.Family = FamilyVoid
	case "gentoo", "calculate", "funtoo":
		info.Family = FamilyGentoo
	case "nixos":
		info.Family = FamilyNixOS
	default:
		// Try ID_LIKE fallback
		switch info.Like {
		case "debian":
			info.Family = FamilyDebian
		case "arch":
			info.Family = FamilyArch
		case "fedora", "rhel", "centos":
			info.Family = FamilyFedora
		case "suse":
			info.Family = FamilySUSE
		default:
			info.Family = FamilyOther
		}
	}

	// Init system detection
	info.Init = detectInit()

	// Shell
	if s, err := exec.Command("which", "bash").Output(); err == nil && len(s) > 0 {
		info.Shell = strings.TrimSpace(string(s))
	} else if s, err := exec.Command("which", "dash").Output(); err == nil {
		info.Shell = strings.TrimSpace(string(s))
	} else {
		info.Shell = "/bin/sh"
	}

	// Package manager commands
	info.setPkgCommands()

	// Arch
	if a, err := exec.Command("uname", "-m").Output(); err == nil {
		info.Arch = strings.TrimSpace(string(a))
	}

	cachedDistro = info
	slog.Info("Distro detected",
		"name", info.Name, "version", info.Version, "family", info.Family,
		"init", info.Init, "pkg", info.PkgCmd, "shell", info.Shell)
	return info
}

// setPkgCommands populates package manager commands based on family.
func (d *DistroInfo) setPkgCommands() {
	switch d.Family {
	case FamilyDebian:
		d.PkgCmd = "apt"
		d.PkgInstall = "apt install -y"
		d.PkgUpdate = "apt update"
		d.PkgRemove = "apt remove -y"
		d.PkgSearch = "apt search"
	case FamilyArch:
		d.PkgCmd = "pacman"
		d.PkgInstall = "pacman -S --noconfirm"
		d.PkgUpdate = "pacman -Sy"
		d.PkgRemove = "pacman -R --noconfirm"
		d.PkgSearch = "pacman -Ss"
	case FamilyAlpine:
		d.PkgCmd = "apk"
		d.PkgInstall = "apk add"
		d.PkgUpdate = "apk update"
		d.PkgRemove = "apk del"
		d.PkgSearch = "apk search"
	case FamilyFedora:
		d.PkgCmd = "dnf"
		d.PkgInstall = "dnf install -y"
		d.PkgUpdate = "dnf check-update"
		d.PkgRemove = "dnf remove -y"
		d.PkgSearch = "dnf search"
	case FamilyRHEL:
		// Prefer dnf, fallback yum
		if _, err := exec.LookPath("dnf"); err == nil {
			d.PkgCmd = "dnf"
			d.PkgInstall = "dnf install -y"
			d.PkgUpdate = "dnf check-update"
			d.PkgRemove = "dnf remove -y"
			d.PkgSearch = "dnf search"
		} else {
			d.PkgCmd = "yum"
			d.PkgInstall = "yum install -y"
			d.PkgUpdate = "yum check-update"
			d.PkgRemove = "yum remove -y"
			d.PkgSearch = "yum search"
		}
	case FamilySUSE:
		d.PkgCmd = "zypper"
		d.PkgInstall = "zypper install -y"
		d.PkgUpdate = "zypper refresh"
		d.PkgRemove = "zypper remove -y"
		d.PkgSearch = "zypper search"
	case FamilyVoid:
		d.PkgCmd = "xbps-install"
		d.PkgInstall = "xbps-install -y"
		d.PkgUpdate = "xbps-install -Su"
		d.PkgRemove = "xbps-remove -y"
		d.PkgSearch = "xbps-query -Rs"
	case FamilyGentoo:
		d.PkgCmd = "emerge"
		d.PkgInstall = "emerge"
		d.PkgUpdate = "emerge --sync"
		d.PkgRemove = "emerge --depclean"
		d.PkgSearch = "emerge --search"
	case FamilyNixOS:
		d.PkgCmd = "nix-env"
		d.PkgInstall = "nix-env -i"
		d.PkgUpdate = "nix-channel --update"
		d.PkgRemove = "nix-env -e"
		d.PkgSearch = "nix-env -qaP"
	default:
		// Generic fallback — try to find ANY package manager
		d.PkgCmd = "unknown"
		for _, try := range []string{"apt", "pacman", "dnf", "yum", "apk", "zypper", "emerge", "nix-env"} {
			if _, err := exec.LookPath(try); err == nil {
				d.PkgCmd = try
				d.PkgInstall = try + " install"
				d.PkgUpdate = try + " update"
				break
			}
		}
	}
}

// ── Init System Detection ──

func detectInit() string {
	// Check systemd first (most common)
	if _, err := exec.LookPath("systemctl"); err == nil {
		// Verify it's actually running
		if out, _ := exec.Command("systemctl", "is-system-running").Output(); len(out) > 0 {
			return "systemd"
		}
		// systemctl exists but not running (possibly chroot/container)
		// Still treat as systemd-compatible
		return "systemd"
	}

	// Check openrc
	if _, err := exec.LookPath("rc-service"); err == nil {
		return "openrc"
	}

	// Check runit
	if _, err := exec.LookPath("runit"); err == nil {
		return "runit"
	}

	// Check supervisor
	if _, err := exec.LookPath("supervisorctl"); err == nil {
		return "supervisor"
	}

	// Fallback: check if /etc/init.d exists with real scripts
	if out, err := exec.Command("ls", "/etc/init.d/").Output(); err == nil && len(out) > 0 {
		return "sysvinit"
	}

	return "unknown"
}

// ── /etc/os-release parser ──

func readOSRelease() map[string]string {
	data := make(map[string]string)

	// Try standard locations in order
	for _, path := range []string{"/etc/os-release", "/usr/lib/os-release"} {
		out, err := exec.Command("sh", "-c", fmt.Sprintf("cat %s 2>/dev/null", path)).Output()
		if err != nil || len(out) == 0 {
			continue
		}

		for _, line := range strings.Split(string(out), "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			parts := strings.SplitN(line, "=", 2)
			if len(parts) == 2 {
				key := parts[0]
				val := strings.Trim(parts[1], "\"'")
				data[key] = val
			}
		}
		return data // found it
	}

	// Fallback: try lsb_release
	out, err := exec.Command("sh", "-c", "lsb_release -a 2>/dev/null | grep -E '^(Distributor|Release|Description|Codename)'").Output()
	if err == nil && len(out) > 0 {
		for _, line := range strings.Split(string(out), "\n") {
			if parts := strings.SplitN(line, ":", 2); len(parts) == 2 {
				key := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(parts[0]), " ", "_"))
				val := strings.TrimSpace(parts[1])
				switch key {
				case "DISTRIBUTOR_ID":
					data["ID"] = strings.ToLower(val)
					data["NAME"] = val
				case "RELEASE":
					data["VERSION_ID"] = val
				case "DESCRIPTION":
					data["PRETTY_NAME"] = val
				}
			}
		}
		return data
	}

	return nil
}

// ── Input Validation ──

// safeArg validates that an argument contains only safe characters
// for use in shell commands: alphanumeric, dash, underscore, dot, colon, slash, at-sign.
// This prevents shell metacharacters like ; | & $ ` ' " ( ) { } [ ] < > ! # ~ % from being passed
// to commands that still use shell invocation (DiskUsage, firewall fallbacks).
func safeArg(s string) bool {
	if s == "" || len(s) > 256 {
		return false
	}
	for _, r := range s {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') ||
			(r >= '0' && r <= '9') || r == '-' || r == '_' ||
			r == '.' || r == ':' || r == '/' || r == '@') {
			return false
		}
	}
	return true
}

// safePkgName validates a package name (alphanumeric, +, -, ., _, *, ?).
func safePkgName(name string) bool {
	if name == "" || len(name) > 128 {
		return false
	}
	for _, r := range name {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') ||
			(r >= '0' && r <= '9') || r == '+' || r == '-' ||
			r == '.' || r == '_' || r == '*' || r == '?') {
			return false
		}
	}
	return true
}

// ── Unified Operations ──
// These let you do the same thing on ANY distro without thinking about it.

// InstallPackages installs packages using the distro's native package manager.
// SECURITY: Package names are validated to prevent shell injection.
func (d *DistroInfo) InstallPackages(pkgs ...string) (string, error) {
	if len(pkgs) == 0 {
		return "", nil
	}
	for _, pkg := range pkgs {
		if !safePkgName(pkg) {
			return "", fmt.Errorf("invalid package name: %q", pkg)
		}
	}
	cmd := d.PkgInstall + " " + strings.Join(pkgs, " ")
	out, err := exec.Command("sh", "-c", cmd).CombinedOutput()
	return string(out), err
}

// UpdatePackages runs the distro's package update.
func (d *DistroInfo) UpdatePackages() (string, error) {
	out, err := exec.Command("sh", "-c", d.PkgUpdate).CombinedOutput()
	return string(out), err
}

// RemovePackages removes packages using the distro's package manager.
// SECURITY: Package names are validated to prevent shell injection.
func (d *DistroInfo) RemovePackages(pkgs ...string) (string, error) {
	if len(pkgs) == 0 {
		return "", nil
	}
	for _, pkg := range pkgs {
		if !safePkgName(pkg) {
			return "", fmt.Errorf("invalid package name: %q", pkg)
		}
	}
	cmd := d.PkgRemove + " " + strings.Join(pkgs, " ")
	out, err := exec.Command("sh", "-c", cmd).CombinedOutput()
	return string(out), err
}

// ServiceAction runs an init-system-agnostic service command.
// Works on systemd (systemctl), openrc (rc-service), runit (sv), sysvinit (service).
// SECURITY: Uses argv-style exec.Command to prevent shell injection.
func (d *DistroInfo) ServiceAction(service, action string) (string, error) {
	// Validate inputs contain only safe chars
	if !safeArg(service) || !safeArg(action) {
		return "", fmt.Errorf("invalid service or action: contains unsafe characters")
	}

	var args []string
	switch d.Init {
	case "systemd":
		args = []string{"systemctl", action, service}
	case "openrc":
		args = []string{"rc-service", service, action}
	case "runit":
		switch action {
		case "start":
			args = []string{"ln", "-s", fmt.Sprintf("/etc/sv/%s", service), "/var/service/"}
		case "stop":
			args = []string{"rm", "-f", fmt.Sprintf("/var/service/%s", service)}
		case "restart", "status":
			args = []string{"sv", action, service}
		default:
			args = []string{"sv", action, service}
		}
	case "supervisor":
		args = []string{"supervisorctl", action, service}
	default:
		// sysvinit fallback
		args = []string{"service", service, action}
	}
	out, err := exec.Command(args[0], args[1:]...).CombinedOutput()
	return string(out), err
}

// ServiceEnable enables a service to start on boot (distro-agnostic).
// SECURITY: Uses argv-style exec where possible; uses fmt with safeArg validation for complex commands.
func (d *DistroInfo) ServiceEnable(service string) (string, error) {
	if !safeArg(service) {
		return "", fmt.Errorf("invalid service name: contains unsafe characters")
	}

	switch d.Init {
	case "systemd":
		out, err := exec.Command("systemctl", "enable", service).CombinedOutput()
		return string(out), err
	case "openrc":
		out, err := exec.Command("rc-update", "add", service, "default").CombinedOutput()
		return string(out), err
	case "runit":
		out, err := exec.Command("ln", "-s", fmt.Sprintf("/etc/sv/%s", service), "/etc/service/").CombinedOutput()
		return string(out), err
	case "supervisor":
		// Complex multi-step command — validate service name first (already done via safeArg)
		cmd := fmt.Sprintf("echo '[program:%s]' >> /etc/supervisor/conf.d/%s.conf && supervisorctl reread", service, service)
		out, err := exec.Command("sh", "-c", cmd).CombinedOutput()
		return string(out), err
	default:
		out, err := exec.Command("update-rc.d", service, "defaults").CombinedOutput()
		return string(out), err
	}
}

// FirewallAllow opens a port using the distro's firewall (ufw, firewalld, iptables).
// SECURITY: Protocol is validated; uses argv-style exec for simple commands.
func (d *DistroInfo) FirewallAllow(port int, protocol string) (string, error) {
	if protocol == "" {
		protocol = "tcp"
	}
	if protocol != "tcp" && protocol != "udp" {
		return "", fmt.Errorf("invalid protocol: %q (must be tcp or udp)", protocol)
	}
	if port < 1 || port > 65535 {
		return "", fmt.Errorf("invalid port: %d", port)
	}

	// Try ufw first (Ubuntu/Debian)
	if _, err := exec.LookPath("ufw"); err == nil {
		out, e := exec.Command("ufw", "allow", fmt.Sprintf("%d/%s", port, protocol)).CombinedOutput()
		return string(out), e
	}
	// Try firewalld (Fedora/RHEL)
	if _, err := exec.LookPath("firewall-cmd"); err == nil {
		out, e := exec.Command("firewall-cmd", "--permanent", fmt.Sprintf("--add-port=%d/%s", port, protocol)).CombinedOutput()
		if e != nil {
			return string(out), e
		}
		out2, e2 := exec.Command("firewall-cmd", "--reload").CombinedOutput()
		return string(out) + string(out2), e2
	}
	// Fallback: iptables
	out, err := exec.Command("iptables", "-A", "INPUT", "-p", protocol, "--dport", fmt.Sprintf("%d", port), "-j", "ACCEPT").CombinedOutput()
	return string(out), err
}

// UserAdd creates a user with the distro's native tools.
// SECURITY: Username is validated to prevent shell injection.
func (d *DistroInfo) UserAdd(username string) (string, error) {
	if !safeArg(username) {
		return "", fmt.Errorf("invalid username: contains unsafe characters")
	}

	switch d.Family {
	case FamilyAlpine:
		out, err := exec.Command("adduser", "-D", username).CombinedOutput()
		return string(out), err
	case FamilyDebian:
		out, err := exec.Command("useradd", "-m", "-s", d.Shell, username).CombinedOutput()
		return string(out), err
	default:
		out, err := exec.Command("useradd", "-m", username).CombinedOutput()
		return string(out), err
	}
}

// DiskUsage returns available disk space.
// SECURITY: The path is validated to prevent shell injection in stat/df commands.
func (d *DistroInfo) DiskUsage(path string) (uint64, error) {
	if !safeArg(path) || len(path) > 4096 {
		return 0, fmt.Errorf("invalid path: contains unsafe characters")
	}
	// Use stat via argv-style exec for the primary method
	out, err := exec.Command("stat", "-f", "--format=%a*%S", path).Output()
	if err != nil {
		// Fallback: df (still uses sh -c for the pipe/awk but path is validated)
		cmd := fmt.Sprintf("df -B1 %s | tail -1 | awk '{print $4}'", path)
		out2, err2 := exec.Command("sh", "-c", cmd).Output()
		if err2 != nil {
			return 0, err2
		}
		out = out2
	}
	var avail uint64
	fmt.Sscanf(strings.TrimSpace(string(out)), "%d", &avail)
	return avail, nil
}

// ── Convenience helpers ──

// GetDistro returns the cached distro info.
func GetDistro() *DistroInfo {
	return DetectDistro()
}

// IsLinux returns true if running on any Linux distro.
func (d *DistroInfo) IsLinux() bool {
	return runtime.GOOS == "linux"
}

// HasSystemd returns true if systemd is the init system.
func (d *DistroInfo) HasSystemd() bool {
	return d.Init == "systemd"
}

// PackageExists checks if a package is installed (distro-agnostic).
// SECURITY: Package name is validated to prevent shell injection.
func (d *DistroInfo) PackageExists(name string) bool {
	if !safePkgName(name) {
		return false
	}
	switch d.Family {
	case FamilyDebian:
		out, err := exec.Command("dpkg", "-l", name).Output()
		if err != nil {
			return false
		}
		return strings.Contains(string(out), " ii "+name[:min(len(name), 50)])
	case FamilyArch:
		return exec.Command("pacman", "-Qi", name).Run() == nil
	case FamilyAlpine:
		return exec.Command("apk", "info", "-e", name).Run() == nil
	case FamilyFedora, FamilyRHEL, FamilySUSE:
		return exec.Command("rpm", "-q", name).Run() == nil
	default:
		// Fallback: use which (safe since name is validated)
		return exec.Command("which", name).Run() == nil
	}
}

// EnsurePackage installs a package only if not already installed.
func (d *DistroInfo) EnsurePackage(name string) (string, error) {
	if d.PackageExists(name) {
		return "", nil // already installed
	}
	return d.InstallPackages(name)
}

// min returns the smaller of x or y.
func min(x, y int) int {
	if x < y {
		return x
	}
	return y
}

// ── Distro Info Reference ──

// DistroSummary returns a human-readable summary of the distro.
func (d *DistroInfo) DistroSummary() string {
	return fmt.Sprintf("%s %s | %s | %s | %s (%s)",
		d.Name, d.Version, d.Kernel, d.Init, d.PkgCmd, d.Arch)
}
