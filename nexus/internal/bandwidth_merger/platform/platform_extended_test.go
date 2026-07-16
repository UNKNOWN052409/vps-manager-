package platform

import (
	"testing"
	"time"
)

func TestDetectPlatform_All(t *testing.T) {
	_ = DetectPlatform()
}

func TestAdapter_String(t *testing.T) {
	a := NewAdapter()
	s := a.String()
	if s == "" {
		t.Fatal("expected non-empty string")
	}
}

func TestPlatformTimer_After(t *testing.T) {
	tm := PlatformTimer{}
	ch := tm.After(1 * time.Millisecond)
	select {
	case <-ch:
	case <-time.After(time.Second):
		t.Fatal("After channel did not fire")
	}
}

func TestConfigChain_GetIntWithFloat(t *testing.T) {
	cc := NewConfigChain()
	cc.Set("key", 3.14, ConfigLevelStatic)
	v := cc.GetInt("key", 0)
	if v != 3 {
		t.Fatalf("expected 3 (truncated float), got %d", v)
	}
}

func TestConfigChain_GetFloatWithInt(t *testing.T) {
	cc := NewConfigChain()
	cc.Set("key", 42, ConfigLevelStatic)
	v := cc.GetFloat("key", 0)
	if v != 42.0 {
		t.Fatalf("expected 42.0, got %f", v)
	}
}

func TestConfigChain_GetStringNonString(t *testing.T) {
	cc := NewConfigChain()
	cc.Set("key", 123, ConfigLevelStatic)
	v := cc.GetString("key", "default")
	if v != "default" {
		t.Fatalf("expected default for non-string value, got %s", v)
	}
}

func TestConfigChain_GetLevelNonexistent(t *testing.T) {
	cc := NewConfigChain()
	_, ok := cc.GetLevel("nonexistent")
	if ok {
		t.Fatal("should not find nonexistent key")
	}
}

func TestConfigChain_GetAllEmpty(t *testing.T) {
	cc := NewConfigChain()
	all := cc.GetAll()
	if len(all) != 0 {
		t.Fatalf("expected empty, got %d", len(all))
	}
}

func TestConfigLevel_String(t *testing.T) {
	if ConfigLevelStatic.String() != "static" {
		t.Fatalf("expected static, got %s", ConfigLevelStatic.String())
	}
	if ConfigLevelPlatform.String() != "platform" {
		t.Fatalf("expected platform, got %s", ConfigLevelPlatform.String())
	}
	if ConfigLevelDevice.String() != "device" {
		t.Fatalf("expected device, got %s", ConfigLevelDevice.String())
	}
	if ConfigLevelRuntime.String() != "runtime" {
		t.Fatalf("expected runtime, got %s", ConfigLevelRuntime.String())
	}
	if ConfigLevelLive.String() != "live" {
		t.Fatalf("expected live, got %s", ConfigLevelLive.String())
	}
	var bad ConfigLevel = 99
	if bad.String() != "unknown" {
		t.Fatalf("expected unknown for bad level, got %s", bad.String())
	}
}

func TestConfigChain_SetLowerPriority(t *testing.T) {
	cc := NewConfigChain()
	cc.Set("key", "high", ConfigLevelLive)
	// Lower priority should not override
	cc.Set("key", "low", ConfigLevelStatic)
	v, _ := cc.Get("key")
	if v.(string) != "high" {
		t.Fatalf("expected 'high', got '%s'", v)
	}
}

func TestConfigChain_SetSamePriority(t *testing.T) {
	cc := NewConfigChain()
	cc.Set("key", "first", ConfigLevelRuntime)
	cc.Set("key", "second", ConfigLevelRuntime)
	v, _ := cc.Get("key")
	if v.(string) != "second" {
		t.Fatalf("expected 'second' (updated), got '%s'", v)
	}
}

func TestFeatures_Defaults(t *testing.T) {
	f := DetectFeatures()
	// Verify it doesn't crash and returns something
	_ = f
}
