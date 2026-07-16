package platform

import (
	"runtime"
	"testing"
	"time"
)

func TestDetectPlatform(t *testing.T) {
	p := DetectPlatform()
	if p == PlatformUnknown {
		t.Errorf("unexpected platform for GOOS=%s", runtime.GOOS)
	}
}

func TestArch(t *testing.T) {
	arch := Arch()
	if arch == "" {
		t.Error("arch should not be empty")
	}
}

func TestDetectFeatures(t *testing.T) {
	f := DetectFeatures()
	// Should not panic on any platform.
	_ = f.HasAESHardware
	_ = f.SupportsECN
}

func TestHasAESHardware(t *testing.T) {
	result := hasAESHardware()
	// amd64 and arm64 should have it.
	switch runtime.GOARCH {
	case "amd64", "arm64":
		if !result {
			t.Error("expected AES hardware on modern arch")
		}
	}
}

func TestAdapter(t *testing.T) {
	a := NewAdapter()
	if a.Platform == PlatformUnknown {
		t.Errorf("unexpected platform: %s", a.Platform)
	}
	if a.Arch == "" {
		t.Error("arch should not be empty")
	}
	if a.Timer == nil {
		t.Error("timer should not be nil")
	}

	desc := a.String()
	if desc == "" {
		t.Error("string should not be empty")
	}
	t.Logf("Platform: %s", desc)
}

func TestPlatformTimer(t *testing.T) {
	tm := PlatformTimer{}
	now := tm.Now()
	if now.IsZero() {
		t.Error("now should not be zero")
	}

	tkr := tm.NewTicker(100 * time.Millisecond)
	if tkr == nil {
		t.Error("ticker should not be nil")
	}
	tkr.Stop()
}

func TestConfigChainSetGet(t *testing.T) {
	cc := NewConfigChain()

	cc.Set("chunk_size", 65536, ConfigLevelStatic)
	cc.Set("chunk_size", 131072, ConfigLevelRuntime)

	val, ok := cc.Get("chunk_size")
	if !ok {
		t.Fatal("chunk_size should exist")
	}
	if val.(int) != 131072 {
		t.Errorf("expected 131072 (runtime level), got %d", val)
	}
}

func TestConfigChainPriority(t *testing.T) {
	cc := NewConfigChain()

	// Set lower priority first.
	cc.Set("timeout", 30, ConfigLevelStatic)
	// Higher priority override.
	cc.Set("timeout", 60, ConfigLevelLive)

	val, ok := cc.Get("timeout")
	if !ok {
		t.Fatal("timeout should exist")
	}
	if val.(int) != 60 {
		t.Errorf("expected 60 (live), got %d", val)
	}

	// Lower priority should not override higher.
	cc.Set("timeout", 15, ConfigLevelPlatform)
	val, _ = cc.Get("timeout")
	if val.(int) != 60 {
		t.Errorf("expected 60 still (live > platform), got %d", val)
	}
}

func TestConfigChainGetTyped(t *testing.T) {
	cc := NewConfigChain()
	cc.Set("int_val", 42, ConfigLevelStatic)
	cc.Set("float_val", 3.14, ConfigLevelStatic)
	cc.Set("str_val", "hello", ConfigLevelStatic)

	if cc.GetInt("int_val", 0) != 42 {
		t.Errorf("expected 42, got %d", cc.GetInt("int_val", 0))
	}
	if cc.GetFloat("float_val", 0) != 3.14 {
		t.Errorf("expected 3.14, got %f", cc.GetFloat("float_val", 0))
	}
	if cc.GetString("str_val", "") != "hello" {
		t.Errorf("expected hello, got %s", cc.GetString("str_val", ""))
	}
}

func TestConfigChainDefaults(t *testing.T) {
	cc := NewConfigChain()

	if cc.GetInt("nonexistent", 99) != 99 {
		t.Error("should return default for missing key")
	}
	if cc.GetString("nonexistent", "default") != "default" {
		t.Error("should return default string")
	}
}

func TestConfigChainGetLevel(t *testing.T) {
	cc := NewConfigChain()
	cc.Set("key", "val", ConfigLevelDevice)

	level, ok := cc.GetLevel("key")
	if !ok {
		t.Fatal("key should exist")
	}
	if level != ConfigLevelDevice {
		t.Errorf("expected device level, got %s", level)
	}
}

func TestConfigChainReset(t *testing.T) {
	cc := NewConfigChain()
	cc.Set("key", "value", ConfigLevelStatic)
	cc.Reset()
	if _, ok := cc.Get("key"); ok {
		t.Error("should be empty after reset")
	}
}

func TestConfigChainGetAll(t *testing.T) {
	cc := NewConfigChain()
	cc.Set("a", 1, ConfigLevelStatic)
	cc.Set("b", 2, ConfigLevelRuntime)

	all := cc.GetAll()
	if len(all) != 2 {
		t.Errorf("expected 2 entries, got %d", len(all))
	}
}
