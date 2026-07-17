package platform

import (
	"testing"
)

// ── Coverage: ConfigChain.GetInt, GetFloat ──

func TestConfigChainGetInt(t *testing.T) {
	cc := NewConfigChain()
	cc.Set("cpu_cores", 4, ConfigLevelLive)

	if v := cc.GetInt("cpu_cores", 0); v != 4 {
		t.Errorf("GetInt(cpu_cores) = %d, want 4", v)
	}
	// Missing key → default
	if v := cc.GetInt("nonexistent", 42); v != 42 {
		t.Errorf("GetInt(missing) = %d, want 42", v)
	}
}

func TestConfigChainGetFloat(t *testing.T) {
	cc := NewConfigChain()
	cc.Set("ram_gb", 16.5, ConfigLevelLive)

	if v := cc.GetFloat("ram_gb", 0); v != 16.5 {
		t.Errorf("GetFloat(ram_gb) = %f, want 16.5", v)
	}
	// Missing key → default
	if v := cc.GetFloat("missing", 3.14); v != 3.14 {
		t.Errorf("GetFloat(missing) = %f, want 3.14", v)
	}
}

func TestConfigChainGetIntTypes(t *testing.T) {
	cc := NewConfigChain()
	cc.Set("as_float", float64(42), ConfigLevelLive)
	if v := cc.GetInt("as_float", 0); v != 42 {
		t.Errorf("GetInt(float64) = %d, want 42", v)
	}

	cc.Set("as_string", "42", ConfigLevelLive)
	if v := cc.GetInt("as_string", -1); v != -1 {
		t.Errorf("GetInt(string) = %d, want -1", v)
	}
}

func TestConfigChainGetFloatTypes(t *testing.T) {
	cc := NewConfigChain()
	cc.Set("as_int", 42, ConfigLevelLive)
	if v := cc.GetFloat("as_int", -1.0); v != 42.0 {
		t.Errorf("GetFloat(int) = %f, want 42.0", v)
	}
	cc.Set("as_string", "3.14", ConfigLevelLive)
	if v := cc.GetFloat("as_string", -1.0); v != -1.0 {
		t.Errorf("GetFloat(string) = %f, want -1.0 (string not handled)", v)
	}
}
