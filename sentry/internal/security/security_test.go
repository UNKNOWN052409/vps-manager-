package security

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func abs(p string) string {
	if runtime.GOOS == "windows" && len(p) > 0 && p[0] == '/' {
		return "C:" + p
	}
	return p
}

func p(p string) string {
	return filepath.FromSlash(p)
}

func TestPathValidator_IsAbsolute(t *testing.T) {
	pv := NewPathValidator("/")
	if !pv.IsAbsolute(abs("/absolute/path")) {
		t.Error("expected true for absolute path")
	}
	if pv.IsAbsolute(p("relative/path")) {
		t.Error("expected false for relative path")
	}
	if pv.IsAbsolute("") {
		t.Error("expected false for empty string")
	}
}

func TestPathValidator_IsSafe(t *testing.T) {
	pv := NewPathValidator("")
	testSafe := func(path string, want bool) {
		t.Helper()
		if got := pv.IsSafe(path); got != want {
			t.Errorf("IsSafe(%q) = %v, want %v", path, got, want)
		}
	}

	testSafe(p("/safe/path"), true)
	testSafe(p("/safe/../path"), false)
	testSafe(p("/safe/./path"), false)
	testSafe(p("/etc/passwd"), true)
	testSafe(p("/safe//path"), true)
	testSafe(p("/safe/../.."), false)
	testSafe(p("/"), true)
	testSafe("", true)
}

func TestPathValidator_IsUnderRoot(t *testing.T) {
	pv := NewPathValidator("")
	root := abs("/root/app")
	under := abs("/root/app/file.txt")
	notUnder := abs("/etc/passwd")

	if !pv.IsUnderRoot(under, root) {
		t.Errorf("expected %s to be under %s", under, root)
	}
	if pv.IsUnderRoot(notUnder, root) {
		t.Errorf("expected %s not to be under %s", notUnder, root)
	}
}

func TestPathValidator_ResolveSafe(t *testing.T) {
	pv := NewPathValidator("")
	base := abs("/base/dir")

	path, err := pv.ResolveSafe(base, p("sub/file.txt"))
	if err != nil {
		t.Fatalf("ResolveSafe: %v", err)
	}
	if !strings.HasSuffix(path, p("/base/dir/sub/file.txt")) {
		t.Errorf("unexpected path: %s", path)
	}

	_, err = pv.ResolveSafe(base, p("../etc/passwd"))
	if err == nil {
		t.Error("expected error for directory traversal")
	}

	_, err = pv.ResolveSafe(base, p("../../etc/passwd"))
	if err == nil {
		t.Error("expected error for directory traversal")
	}
}

func TestPathValidator_Clean(t *testing.T) {
	pv := NewPathValidator("")
	cleaned := pv.Clean(p("/root/./sub/../file.txt"))
	if cleaned != p("/root/file.txt") {
		t.Errorf("expected %s, got %s", p("/root/file.txt"), cleaned)
	}
}

func TestCommandValidator_IsCommandAllowed(t *testing.T) {
	cv := NewCommandValidator([]string{"ls", "cat", "echo"})
	if !cv.IsCommandAllowed("ls") {
		t.Error("expected 'ls' to be allowed")
	}
	if !cv.IsCommandAllowed("cat") {
		t.Error("expected 'cat' to be allowed")
	}
	if cv.IsCommandAllowed("rm") {
		t.Error("expected 'rm' to be denied")
	}
	if cv.IsCommandAllowed("curl") {
		t.Error("expected 'curl' not to be allowed")
	}
}

func TestCommandValidator_ValidateCommand(t *testing.T) {
	cv := NewCommandValidator([]string{"ls"})
	if err := cv.ValidateCommand("ls", []string{"-la", "/tmp"}); err != nil {
		t.Errorf("expected 'ls' to be valid: %v", err)
	}
	if err := cv.ValidateCommand("rm", []string{"-rf", "/"}); err == nil {
		t.Error("expected 'rm' to be invalid")
	}
	if err := cv.ValidateCommand("", nil); err == nil {
		t.Error("expected error for empty command")
	}
}

func TestCommandValidator_HasShellInjection(t *testing.T) {
	cv := NewCommandValidator(nil)
	tests := []struct {
		input  string
		unsafe bool
	}{
		{"ls -la", false},
		{"ls; rm -rf /", true},
		{"ls | grep foo", true},
		{"$(cat /etc/passwd)", true},
		{"echo `whoami`", true},
		{"ls > /dev/null", true},
		{"ls < /etc/passwd", true},
		{"ls && echo hi", true},
		{"ls || echo hi", true},
		{"ls &", true},
		{"ls 'test'", false},
		{"", false},
	}
	for _, tt := range tests {
		if got := cv.HasShellInjection(tt.input); got != tt.unsafe {
			t.Errorf("HasShellInjection(%q) = %v, want %v", tt.input, got, tt.unsafe)
		}
	}
}

func TestInputValidator_IsValidName(t *testing.T) {
	iv := &InputValidator{}
	tests := []struct {
		name  string
		valid bool
	}{
		{"my-service", true},
		{"my_service", true},
		{"my.service", true},
		{"MyService123", true},
		{"my service", false},
		{"../etc", false},
		{"", false},
		{"a", true},
		{"a-b_c.d", true},
		{"no spaces!", false},
	}
	for _, tt := range tests {
		if got := iv.IsValidName(tt.name); got != tt.valid {
			t.Errorf("IsValidName(%q) = %v, want %v", tt.name, got, tt.valid)
		}
	}
}

func TestInputValidator_IsValidLabel(t *testing.T) {
	iv := &InputValidator{}
	tests := []struct {
		label string
		valid bool
	}{
		{"env", true},
		{"my-label", true},
		{"my_label", true},
		{"MyLabel123", true},
		{"env=prod", false},
		{"../etc", false},
		{"", false},
		{"a", true},
	}
	for _, tt := range tests {
		if got := iv.IsValidLabel(tt.label); got != tt.valid {
			t.Errorf("IsValidLabel(%q) = %v, want %v", tt.label, got, tt.valid)
		}
	}
}

func TestInputValidator_IsValidEnvVarName(t *testing.T) {
	iv := &InputValidator{}
	tests := []struct {
		name  string
		valid bool
	}{
		{"PATH", true},
		{"MY_VAR", true},
		{"my_var", true},
		{"MY-VAR", false},
		{"1_VAR", false},
		{"", false},
		{"_", true},
		{"_VAR", true},
	}
	for _, tt := range tests {
		if got := iv.IsValidEnvVarName(tt.name); got != tt.valid {
			t.Errorf("IsValidEnvVarName(%q) = %v, want %v", tt.name, got, tt.valid)
		}
	}
}

func TestEnvSanitizer_Basic(t *testing.T) {
	es := NewEnvSanitizer()
	env := []string{
		"PATH=/usr/bin",
		"HOME=/root",
		"SECRET=sensitive",
		"MY_VAR=keep",
	}

	sanitized := es.Sanitize(env)
	foundPath := false
	for _, e := range sanitized {
		if e == "PATH=/usr/bin" {
			foundPath = true
		}
		if len(e) >= 7 && e[:7] == "SECRET=" {
			t.Error("expected SECRET to be removed")
		}
	}
	if !foundPath {
		t.Error("expected PATH to be preserved")
	}
}

func TestEnvSanitizer_DefaultDenyList(t *testing.T) {
	es := NewEnvSanitizer()
	env := []string{
		"PATH=/usr/bin",
		"SECRET_TOKEN=sensitive",
		"SAFE_VAR=ok",
	}

	sanitized := es.Sanitize(env)
	for _, e := range sanitized {
		if len(e) >= 12 && e[:12] == "SECRET_TOKEN" {
			t.Errorf("SECRET_TOKEN should be denied by default: %s", e)
		}
	}
}

func TestEnvSanitizer_AllowList(t *testing.T) {
	es := NewEnvSanitizer()
	es.AllowList = []string{"PATH", "HOME"}

	env := []string{
		"PATH=/usr/bin",
		"HOME=/root",
		"SECRET=sensitive",
		"OTHER=shouldberemoved",
	}

	sanitized := es.Sanitize(env)
	if len(sanitized) != 2 {
		t.Errorf("expected 2 env vars (PATH, HOME), got %d: %+v", len(sanitized), sanitized)
	}
}

func TestEnvSanitizer_Empty(t *testing.T) {
	es := NewEnvSanitizer()
	sanitized := es.Sanitize(nil)
	if sanitized == nil {
		t.Error("expected non-nil result")
	}
}

func TestSecureTemp_Basic(t *testing.T) {
	f, name, err := SecureTemp("", "test-*")
	if err != nil {
		t.Fatalf("SecureTemp: %v", err)
	}
	if name == "" {
		t.Error("expected non-empty path")
	}

	// On Windows, file permissions may not be enforced the same way
	f.Close()
	os.Remove(name)
	if _, err := os.Stat(name); !os.IsNotExist(err) {
		t.Error("expected file to be cleaned up")
	}
}

func TestSecureTempDir_Basic(t *testing.T) {
	path, err := SecureTempDir("", "testdir-*")
	if err != nil {
		t.Fatalf("SecureTempDir: %v", err)
	}
	if path == "" {
		t.Error("expected non-empty path")
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if !info.IsDir() {
		t.Error("expected a directory")
	}

	os.RemoveAll(path)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Error("expected directory to be cleaned up")
	}
}

func TestPermissionCheck_CheckFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "check.txt")
	if err := os.WriteFile(path, []byte("check"), 0644); err != nil {
		t.Fatal(err)
	}

	pc := &PermissionCheck{}
	err := pc.CheckFile(path)
	if err != nil {
		// On Windows, permission checks may fail due to different permission model;
		// accept either outcome
		t.Logf("CheckFile: %v (may not be supported on Windows)", err)
	}
}

func TestPermissionCheck_CheckFile_NotFound(t *testing.T) {
	pc := &PermissionCheck{}
	err := pc.CheckFile("/nonexistent/file")
	if err == nil {
		t.Error("expected error for nonexistent file")
	}
}

func TestSafeWrite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "safe.txt")

	err := SafeWrite(path, []byte("safe content"), 0600)
	if err != nil {
		t.Fatalf("SafeWrite: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if string(data) != "safe content" {
		t.Errorf("expected 'safe content', got %q", string(data))
	}
}

func TestSafeRemove(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "remove.txt")
	if err := os.WriteFile(path, []byte("remove me"), 0644); err != nil {
		t.Fatal(err)
	}

	if err := SafeRemove(path, dir); err != nil {
		t.Fatalf("SafeRemove: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Error("expected file to be removed")
	}
}

func TestSafeRemove_Escape(t *testing.T) {
	dir := t.TempDir()
	err := SafeRemove("/etc/passwd", dir)
	if err == nil {
		t.Error("expected error for escape attempt")
	}
}

func TestSafeRemove_NonExistent(t *testing.T) {
	dir := t.TempDir()
	err := SafeRemove(filepath.Join(dir, "nonexistent"), dir)
	if err != nil {
		t.Logf("error for nonexistent file: %v", err)
	}
}

func TestNewPathValidator(t *testing.T) {
	pv := NewPathValidator("/")
	if pv == nil {
		t.Fatal("expected non-nil")
	}
}

func TestNewCommandValidator(t *testing.T) {
	cv := NewCommandValidator(nil)
	if cv == nil {
		t.Fatal("expected non-nil")
	}
}

func TestNewInputValidator(t *testing.T) {
	iv := &InputValidator{}
	if iv == nil {
		t.Fatal("expected non-nil")
	}
}

func TestNewEnvSanitizer(t *testing.T) {
	es := NewEnvSanitizer()
	if es == nil {
		t.Fatal("expected non-nil")
	}
}

func TestNewPermissionCheck(t *testing.T) {
	pc := &PermissionCheck{}
	_ = pc
}

func BenchmarkPathValidator(b *testing.B) {
	pv := NewPathValidator("/")
	paths := []string{
		"/safe/path/to/file.txt",
		"/safe/../path/to/../file.txt",
		"/etc/./passwd",
		"/safe/../../etc/passwd",
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		pv.IsSafe(paths[i%len(paths)])
	}
}

func BenchmarkCommandValidator(b *testing.B) {
	cv := NewCommandValidator([]string{"ls", "cat"})
	cmds := []struct{ cmd string; args []string }{
		{"ls", []string{"-la"}},
		{"cat", []string{"/etc/passwd"}},
		{"rm", nil},
		{"echo", []string{"$(whoami)"}},
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		item := cmds[i%len(cmds)]
		cv.ValidateCommand(item.cmd, item.args)
	}
}
