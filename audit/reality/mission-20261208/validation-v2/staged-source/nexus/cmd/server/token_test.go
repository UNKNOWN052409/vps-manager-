package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAuthTokenStoreRotate(t *testing.T) {
	s := newAuthTokenStore("old-token-abcdefghijklmnopqrstuvwxyz")
	if !s.Verify("old-token-abcdefghijklmnopqrstuvwxyz") {
		t.Fatal("old token should verify")
	}
	s.Rotate("new-token-abcdefghijklmnopqrstuvwxyz")
	if s.Verify("old-token-abcdefghijklmnopqrstuvwxyz") {
		t.Fatal("old token should not verify after rotate")
	}
	if !s.Verify("new-token-abcdefghijklmnopqrstuvwxyz") {
		t.Fatal("new token should verify")
	}
}

func TestPersistNexusAuthTokenReplaceAndAppend(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nexus.env")
	if err := os.WriteFile(path, []byte("A=1\nNEXUS_AUTH_TOKEN=old\nB=2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := persistNexusAuthToken(path, "new-token-abcdefghijklmnopqrstuvwxyz"); err != nil {
		t.Fatalf("persist replace: %v", err)
	}
	data, _ := os.ReadFile(path)
	text := string(data)
	if strings.Contains(text, "NEXUS_AUTH_TOKEN=old") || !strings.Contains(text, "NEXUS_AUTH_TOKEN=new-token-abcdefghijklmnopqrstuvwxyz") {
		t.Fatalf("bad replace: %q", text)
	}

	path2 := filepath.Join(dir, "new.env")
	if err := persistNexusAuthToken(path2, "another-new-token-abcdefghijklmnopqrstuvwxyz"); err != nil {
		t.Fatalf("persist append: %v", err)
	}
	data, _ = os.ReadFile(path2)
	if !strings.Contains(string(data), "NEXUS_AUTH_TOKEN=another-new-token-abcdefghijklmnopqrstuvwxyz") {
		t.Fatalf("bad append: %q", string(data))
	}
}
