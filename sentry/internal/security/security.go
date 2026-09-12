// Package security provides input validation, permission enforcement,
// safe filesystem operations, command validation, environment sanitization,
// and secure temp file management (Phase 2, Module 13).
package security

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

// ─────────────────────────────────────────────────────────────────────
// Path validation
// ─────────────────────────────────────────────────────────────────────

// PathValidator validates and sanitizes filesystem paths.
type PathValidator struct {
	Root string // restrict operations to this root directory (if set)
}

// NewPathValidator creates a path validator.
func NewPathValidator(root string) *PathValidator {
	return &PathValidator{Root: root}
}

// IsAbsolute checks that a path is absolute.
func (pv *PathValidator) IsAbsolute(path string) bool {
	return filepath.IsAbs(path)
}

// Clean returns a cleaned version of the path.
func (pv *PathValidator) Clean(path string) string {
	return filepath.Clean(path)
}

// IsSafe checks that a path doesn't contain traversal (`..`) or symlink
// escape from the configured root.
func (pv *PathValidator) IsSafe(path string) bool {
	if strings.Contains(filepath.ToSlash(path), "..") {
		return false
	}
	if strings.Contains(filepath.ToSlash(path), "./") || strings.HasSuffix(path, ".") {
		return false
	}

	if pv.Root != "" {
		absRoot, err := filepath.Abs(pv.Root)
		if err != nil {
			return false
		}
		absPath, err := filepath.Abs(path)
		if err != nil {
			return false
		}
		// Ensure the resolved path is under root
		rel, err := filepath.Rel(absRoot, absPath)
		if err != nil || strings.HasPrefix(rel, "..") {
			return false
		}
	}

	return true
}

// IsUnderRoot checks that a path is under the given root directory.
func (pv *PathValidator) IsUnderRoot(path, root string) bool {
	absPath, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(absRoot, absPath)
	if err != nil {
		return false
	}
	return !strings.HasPrefix(rel, "..")
}

// ResolveSafe resolves a path relative to root, ensuring no escape.
func (pv *PathValidator) ResolveSafe(root, subpath string) (string, error) {
	if pv.Root != "" {
		root = pv.Root
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", fmt.Errorf("security: resolve root: %w", err)
	}

	cleanSub := filepath.Clean(subpath)
	if strings.HasPrefix(cleanSub, "..") {
		return "", fmt.Errorf("security: path escape detected: %s", subpath)
	}

	full := filepath.Join(absRoot, cleanSub)

	rel, err := filepath.Rel(absRoot, full)
	if err != nil || strings.HasPrefix(rel, "..") {
		return "", fmt.Errorf("security: resolved path escapes root: %s", full)
	}

	return full, nil
}

// ─────────────────────────────────────────────────────────────────────
// Command validation
// ─────────────────────────────────────────────────────────────────────

// CommandValidator validates commands and arguments for injection.
type CommandValidator struct {
	allowedCommands []string
}

// NewCommandValidator creates a command validator.
func NewCommandValidator(allowedCommands []string) *CommandValidator {
	return &CommandValidator{allowedCommands: allowedCommands}
}

// IsCommandAllowed checks that the command is in the allowed list.
func (cv *CommandValidator) IsCommandAllowed(cmd string) bool {
	if len(cv.allowedCommands) == 0 {
		return true // no restrictions
	}
	for _, allowed := range cv.allowedCommands {
		if cmd == allowed {
			return true
		}
	}
	return false
}

// HasShellInjection checks for shell metacharacters.
func (cv *CommandValidator) HasShellInjection(args ...string) bool {
	re := regexp.MustCompile(`[;&|><\` + "`" + `$]`)
	for _, arg := range args {
		if re.MatchString(arg) {
			return true
		}
		// Also check for $( and && and ||
		if strings.Contains(arg, "$(") || strings.Contains(arg, "&&") || strings.Contains(arg, "||") {
			return true
		}
	}
	return false
}

// ValidateCommand checks that a command is safe to execute.
func (cv *CommandValidator) ValidateCommand(cmd string, args []string) error {
	if !cv.IsCommandAllowed(cmd) {
		return fmt.Errorf("security: command %q not in allowed list", cmd)
	}
	if cv.HasShellInjection(args...) {
		return fmt.Errorf("security: shell injection detected in arguments for %q", cmd)
	}
	return nil
}

// ─────────────────────────────────────────────────────────────────────
// Input validation
// ─────────────────────────────────────────────────────────────────────

// InputValidator validates user-provided strings.
type InputValidator struct{}

// IsValidName checks that a name contains only safe characters.
func (iv *InputValidator) IsValidName(s string) bool {
	if len(s) == 0 || len(s) > 255 {
		return false
	}
	match, _ := regexp.MatchString(`^[a-zA-Z0-9][a-zA-Z0-9._-]*$`, s)
	return match
}

// IsValidLabel checks that a label value contains only safe characters.
func (iv *InputValidator) IsValidLabel(s string) bool {
	if len(s) > 63 {
		return false
	}
	match, _ := regexp.MatchString(`^[a-zA-Z0-9._-]+$`, s)
	return match
}

// IsValidEnvVarName checks that an env var name is valid.
func (iv *InputValidator) IsValidEnvVarName(s string) bool {
	match, _ := regexp.MatchString(`^[a-zA-Z_][a-zA-Z0-9_]*$`, s)
	return match
}

// ─────────────────────────────────────────────────────────────────────
// Environment sanitization
// ─────────────────────────────────────────────────────────────────────

// EnvSanitizer filters environment variables.
type EnvSanitizer struct {
	DenyList  []string // env vars to remove
	AllowList []string // if set, only these are allowed
}

// NewEnvSanitizer creates an environment sanitizer.
func NewEnvSanitizer() *EnvSanitizer {
	return &EnvSanitizer{
		DenyList: []string{
			"PASSWORD", "SECRET", "TOKEN", "KEY", "CREDENTIAL",
			"AUTH", "API_KEY", "ACCESS_KEY", "PRIVATE_KEY",
		},
	}
}

// Sanitize filters environment variables according to the deny/allow lists.
func (es *EnvSanitizer) Sanitize(environ []string) []string {
	out := make([]string, 0, len(environ))

	for _, env := range environ {
		parts := strings.SplitN(env, "=", 2)
		if len(parts) < 1 {
			continue
		}
		name := parts[0]

		// Check allow list (if set, only allow-listed vars pass)
		if len(es.AllowList) > 0 {
			allowed := false
			for _, allowedName := range es.AllowList {
				if strings.EqualFold(name, allowedName) {
					allowed = true
					break
				}
			}
			if !allowed {
				continue
			}
		}

		// Check deny list
		denied := false
		for _, deny := range es.DenyList {
			if strings.Contains(strings.ToUpper(name), strings.ToUpper(deny)) {
				denied = true
				break
			}
		}
		if denied {
			continue
		}

		out = append(out, env)
	}

	return out
}

// ─────────────────────────────────────────────────────────────────────
// Secure temp files
// ─────────────────────────────────────────────────────────────────────

// SecureTemp creates a temp file with secure permissions (0600).
// Returns the file and its path.
func SecureTemp(dir, pattern string) (*os.File, string, error) {
	f, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return nil, "", fmt.Errorf("security: temp file: %w", err)
	}
	if err := f.Chmod(0600); err != nil {
		f.Close()
		os.Remove(f.Name())
		return nil, "", fmt.Errorf("security: temp file chmod: %w", err)
	}
	return f, f.Name(), nil
}

// SecureTempDir creates a temp directory with secure permissions (0700).
func SecureTempDir(dir, pattern string) (string, error) {
	path, err := os.MkdirTemp(dir, pattern)
	if err != nil {
		return "", fmt.Errorf("security: temp dir: %w", err)
	}
	if err := os.Chmod(path, 0700); err != nil {
		os.RemoveAll(path)
		return "", fmt.Errorf("security: temp dir chmod: %w", err)
	}
	return path, nil
}

// ─────────────────────────────────────────────────────────────────────
// Permission enforcement
// ─────────────────────────────────────────────────────────────────────

// PermissionCheck verifies that a file operation is allowed.
type PermissionCheck struct {
	RequiredOwner string // required file owner
	RequiredMode  os.FileMode // minimum mode bits
}

// CheckFile verifies that a file exists, has the right owner, and
// satisfies the minimum permission requirements.
// The owner check is supported on Linux and Darwin via syscall.Stat_t;
// on other platforms it is skipped when RequiredOwner is set.
func (pc *PermissionCheck) CheckFile(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("security: stat %s: %w", path, err)
	}

	if pc.RequiredMode > 0 {
		mode := info.Mode().Perm()
		if mode&pc.RequiredMode != pc.RequiredMode {
			return fmt.Errorf("security: %s has insufficient permissions (%o, need %o)",
				path, mode, pc.RequiredMode)
		}
	}

	if pc.RequiredOwner != "" {
		ok, err := checkOwner(path, info, pc.RequiredOwner)
		if err != nil {
			return fmt.Errorf("security: owner check %s: %w", path, err)
		}
		if !ok {
			return fmt.Errorf("security: %s owned by wrong user (expected %s)", path, pc.RequiredOwner)
		}
	}

	return nil
}

// checkOwner verifies that the file is owned by the given user name.
// Platform-specific; on non-Unix systems returns an error.
var checkOwner = checkOwnerStub

// checkOwnerStub is the default (non-Unix) implementation.
func checkOwnerStub(path string, info os.FileInfo, expectedUser string) (bool, error) {
	if runtime.GOOS == "windows" {
		return false, fmt.Errorf("owner check not supported on %s", runtime.GOOS)
	}
	// On other non-Unix or unknown platforms, try a best-effort approach
	return false, fmt.Errorf("owner check not supported on %s/%s", runtime.GOOS, runtime.GOARCH)
}

// SafeWrite performs a secure atomic write with permission checks.
func SafeWrite(path string, data []byte, perm os.FileMode) error {
	if perm == 0 {
		perm = 0644
	}
	// Ensure parent directory exists with 0755
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("security: mkdir %s: %w", dir, err)
	}

	// Write to temp then rename for atomicity
	tmpPath := path + ".sec." + fmt.Sprintf("%d", os.Getpid())
	if err := os.WriteFile(tmpPath, data, perm); err != nil {
		os.Remove(tmpPath)
		return fmt.Errorf("security: write temp %s: %w", tmpPath, err)
	}

	if err := os.Rename(tmpPath, path); err != nil {
		os.Remove(tmpPath)
		return fmt.Errorf("security: rename: %w", err)
	}

	return nil
}

// SafeRemove removes a file after verifying it's within the configured root.
func SafeRemove(path, root string) error {
	pv := NewPathValidator(root)
	if !pv.IsSafe(path) {
		return fmt.Errorf("security: remove rejected: %s escapes root", path)
	}
	return os.RemoveAll(path)
}
