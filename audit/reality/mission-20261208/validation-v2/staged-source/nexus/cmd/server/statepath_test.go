package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFabricStateBasePrefersNexusDataDir(t *testing.T) {
	t.Setenv("FABRIC_STATE_DIR", "")
	t.Setenv("FABRIC_PASSIVE_STATE_PATH", "")
	t.Setenv("FABRIC_KERNEL_STATE_DIR", "")
	t.Setenv("FABRIC_OPTIMIZER_STATE_DIR", "")
	tmp := t.TempDir()
	t.Setenv("NEXUS_DATA_DIR", tmp)

	passive := passiveStatePath("nexus-test", false)
	if !strings.HasPrefix(passive, tmp) {
		t.Fatalf("passive=%s want under %s", passive, tmp)
	}
	if !strings.HasSuffix(filepath.ToSlash(passive), "core/nexus-test/passive-state.json") &&
		!strings.Contains(passive, filepath.Join("core", "nexus-test", "passive-state.json")) {
		t.Fatalf("passive unexpected: %s", passive)
	}
	k := kernelStateDir("nexus-test", false)
	if !strings.HasPrefix(k, tmp) {
		t.Fatalf("kernel=%s want under %s", k, tmp)
	}
	o := optimizerStateDir("nexus-test", false)
	if !strings.HasPrefix(o, tmp) {
		t.Fatalf("optimizer=%s want under %s", o, tmp)
	}
	_ = os.Getenv
}

func TestFabricStateBaseExplicitOverride(t *testing.T) {
	tmp := t.TempDir()
	override := filepath.Join(tmp, "explicit")
	t.Setenv("NEXUS_DATA_DIR", filepath.Join(tmp, "data"))
	t.Setenv("FABRIC_STATE_DIR", override)
	t.Setenv("FABRIC_PASSIVE_STATE_PATH", "")
	passive := passiveStatePath("n1", false)
	if !strings.HasPrefix(passive, override) {
		t.Fatalf("passive=%s want under explicit %s", passive, override)
	}
}

func TestFabricStateBaseMemoryOnlyEmpty(t *testing.T) {
	if passiveStatePath("x", true) != "" {
		t.Fatal("expected empty passive when memoryOnly")
	}
	if kernelStateDir("x", true) != "" {
		t.Fatal("expected empty kernel when memoryOnly")
	}
}
