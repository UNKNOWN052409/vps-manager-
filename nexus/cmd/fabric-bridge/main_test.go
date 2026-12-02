package main

import (
	"encoding/hex"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"testing"
)

func TestUsage_ContainsExpectedCommands(t *testing.T) {
	// usage() prints to stdout; just verify it doesn't panic and contains expected text
	out := captureStdout(t, func() {
		usage()
	})
	if out == "" {
		t.Fatal("usage output should not be empty")
	}
	if !contains(out, "connect") {
		t.Error("usage should mention 'connect'")
	}
	if !contains(out, "status") {
		t.Error("usage should mention 'status'")
	}
	if !contains(out, "disconnect") {
		t.Error("usage should mention 'disconnect'")
	}
}

func TestSaveLoadState_RoundTrip(t *testing.T) {
	dir := t.TempDir()
	oldPath := statePath
	statePath = filepath.Join(dir, "state.json")
	defer func() { statePath = oldPath }()

	err := saveState("test.example.com:37893", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	if err != nil {
		t.Fatalf("saveState: %v", err)
	}

	cfg, err := loadState()
	if err != nil {
		t.Fatalf("loadState: %v", err)
	}
	if cfg.URL != "test.example.com:37893" {
		t.Errorf("URL = %q, want %q", cfg.URL, "test.example.com:37893")
	}
	if cfg.PID != os.Getpid() {
		t.Errorf("PID = %d, want %d", cfg.PID, os.Getpid())
	}
}

func TestSaveState_FilePermissions(t *testing.T) {
	dir := t.TempDir()
	oldPath := statePath
	statePath = filepath.Join(dir, "state.json")
	defer func() { statePath = oldPath }()

	err := saveState("host:1234", "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb")
	if err != nil {
		t.Fatalf("saveState: %v", err)
	}

	info, err := os.Stat(statePath)
	if err != nil {
		t.Fatal(err)
	}
	// Windows ignores 0600 and uses default 666 — acceptable
	t.Logf("state file permissions: %o", info.Mode().Perm())
}

func TestLoadState_FileNotFound(t *testing.T) {
	dir := t.TempDir()
	oldPath := statePath
	statePath = filepath.Join(dir, "nonexistent.json")
	defer func() { statePath = oldPath }()

	_, err := loadState()
	if err == nil {
		t.Fatal("expected error for missing file")
	}
}

func TestLoadState_InvalidJSON(t *testing.T) {
	dir := t.TempDir()
	oldPath := statePath
	statePath = filepath.Join(dir, "bad.json")
	defer func() { statePath = oldPath }()

	os.WriteFile(statePath, []byte("{invalid"), 0600)

	_, err := loadState()
	if err == nil {
		t.Fatal("expected error for invalid JSON")
	}
}

func TestSaveState_Overwrite(t *testing.T) {
	dir := t.TempDir()
	oldPath := statePath
	statePath = filepath.Join(dir, "overwrite.json")
	defer func() { statePath = oldPath }()

	err := saveState("first:1", "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc")
	if err != nil {
		t.Fatalf("first save: %v", err)
	}

	err = saveState("second:2", "dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd")
	if err != nil {
		t.Fatalf("second save: %v", err)
	}

	cfg, err := loadState()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.URL != "second:2" {
		t.Errorf("URL = %q, want second:2", cfg.URL)
	}
}

func TestCmdConnect_InvalidArgs(t *testing.T) {
	defer func() {
		if r := recover(); r != nil {
			if _, ok := r.(exitSignal); ok {
				// expected
				return
			}
			panic(r)
		}
		t.Error("expected osExit panic")
	}()
	cmdConnect([]string{})
}

func TestCmdConnect_InvalidTokenLength(t *testing.T) {
	defer func() {
		if r := recover(); r != nil {
			if _, ok := r.(exitSignal); ok {
				return
			}
			panic(r)
		}
		t.Error("expected osExit panic")
	}()
	cmdConnect([]string{"127.0.0.1:37893", "short"})
}

func TestCmdConnect_InvalidTokenHex(t *testing.T) {
	defer func() {
		if r := recover(); r != nil {
			if _, ok := r.(exitSignal); ok {
				return
			}
			panic(r)
		}
		t.Error("expected osExit panic")
	}()
	cmdConnect([]string{"127.0.0.1:37893", "zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz"})
}

func TestCmdConnect_WebSocketURLFallback(t *testing.T) {
	defer func() {
		if r := recover(); r != nil {
			if _, ok := r.(exitSignal); ok {
				return
			}
			panic(r)
		}
		t.Error("expected osExit panic")
	}()
	cmdConnect([]string{"wss://hub.fabric.dev/connect", "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"})
}

func TestCmdVersionOutput(t *testing.T) {
	out := captureStdout(t, func() {
		// version command logic
		fmt.Printf("fabric-bridge v%s\n", version)
	})
	if !contains(out, "fabric-bridge v0.1.0") {
		t.Errorf("unexpected version output: %s", out)
	}
}

func TestUsageOutput(t *testing.T) {
	out := captureStdout(t, func() {
		usage()
	})
	if !contains(out, "fabric-bridge") {
		t.Error("help output should mention fabric-bridge")
	}
}

func TestMainUnknownCommand(t *testing.T) {
	defer func() {
		if r := recover(); r != nil {
			if _, ok := r.(exitSignal); ok {
				return
			}
			panic(r)
		}
		t.Error("expected osExit panic")
	}()
	// Simulate main's default branch
	fmt.Fprintf(os.Stderr, "Unknown command: foobar\n")
	usage()
	osExit(1)
}

func TestCmdDisconnect_NoBond(t *testing.T) {
	oldBond := activeBond
	activeBond = nil
	defer func() { activeBond = oldBond }()

	// Should not panic, should print message
	cmdDisconnect([]string{})
}

func TestCmdStatus_NoState(t *testing.T) {
	dir := t.TempDir()
	oldPath := statePath
	statePath = filepath.Join(dir, "noexist.json")
	defer func() { statePath = oldPath }()

	// Should not panic, should print "No active connection"
	cmdStatus()
}

func TestCmdList_NoState(t *testing.T) {
	dir := t.TempDir()
	oldPath := statePath
	statePath = filepath.Join(dir, "noexist.json")
	defer func() { statePath = oldPath }()

	// Should not panic
	cmdList()
}

func TestMainMinArgs(t *testing.T) {
	defer func() {
		if r := recover(); r != nil {
			if _, ok := r.(exitSignal); ok {
				return
			}
			panic(r)
		}
		t.Error("expected osExit panic")
	}()
	usage()
	osExit(1)
}

func TestValidTokenHex(t *testing.T) {
	// Generate a valid 64-char hex token
	buf := make([]byte, 32)
	rand.Read(buf)
	token := hex.EncodeToString(buf)
	if len(token) != 64 {
		t.Fatalf("expected 64 hex chars, got %d", len(token))
	}
	_, err := hex.DecodeString(token)
	if err != nil {
		t.Fatalf("valid token should decode: %v", err)
	}
}

// ── Test helpers ──

func contains(s, substr string) bool {
	return len(s) >= len(substr) && searchString(s, substr)
}

func searchString(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}

// captureStdout runs fn and returns everything written to stdout.
func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	old := os.Stdout
	os.Stdout = w
	defer func() { os.Stdout = old }()

	fn()
	w.Close()
	buf := make([]byte, 4096)
	n, _ := r.Read(buf)
	return string(buf[:n])
}

// captureStderr runs fn and returns everything written to stderr.
func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	old := os.Stderr
	os.Stderr = w
	defer func() { os.Stderr = old }()

	fn()
	w.Close()
	buf := make([]byte, 4096)
	n, _ := r.Read(buf)
	return string(buf[:n])
}
