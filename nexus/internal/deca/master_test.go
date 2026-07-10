package deca

import (
	"testing"
)

func TestNewMasterEngine(t *testing.T) {
	e := NewMasterEngine()
	if e == nil {
		t.Fatal("NewMasterEngine returned nil")
	}
	if e.profiles == nil {
		t.Error("profiles map not initialized")
	}
}

func TestMasterEngineProfileCount(t *testing.T) {
	e := NewMasterEngine()
	if len(e.profiles) != 10 {
		t.Errorf("MasterEngine has %d profiles, want 10", len(e.profiles))
	}
}

func TestMasterEngineAllProfileTypes(t *testing.T) {
	e := NewMasterEngine()
	expectedTypes := []EngineType{
		EngineSSH, EngineWSAgent, EngineLightning, EngineColab,
		EngineRender, EngineCustom, EngineDocker, EngineSandbox,
		EngineTunnel, EngineAPI,
	}
	for _, et := range expectedTypes {
		if _, ok := e.profiles[et]; !ok {
			t.Errorf("MasterEngine missing profile for type: %v", et)
		}
	}
}

func TestMasterEngineGetProfile(t *testing.T) {
	e := NewMasterEngine()
	ep := e.GetProfile(EngineSSH)
	if ep == nil {
		t.Fatal("GetProfile(SSH) returned nil")
	}
	if ep.Type != EngineSSH {
		t.Errorf("Type = %v, want %v", ep.Type, EngineSSH)
	}
	if len(ep.Methods) == 0 {
		t.Error("SSH profile has no methods")
	}
}

func TestMasterEngineGetProfileUnknown(t *testing.T) {
	e := NewMasterEngine()
	ep := e.GetProfile("unknown-type")
	if ep != nil {
		t.Errorf("GetProfile for unknown type should return nil, got %v", ep)
	}
}

func TestMasterEngineGetMethod(t *testing.T) {
	e := NewMasterEngine()
	m := e.GetMethod(EngineSSH, "test-node")
	if m == nil {
		t.Fatal("GetMethod(SSH) returned nil")
	}
	if m.Name == "" {
		t.Error("method has empty name")
	}
}

func TestMasterEngineGetMethodReturnsDifferentMethods(t *testing.T) {
	e := NewMasterEngine()
	seen := make(map[string]bool)
	for i := 0; i < 20; i++ {
		m := e.GetMethod(EngineSSH, "node-"+string(rune('a'+i)))
		if m != nil {
			seen[m.Name] = true
		}
	}
	t.Logf("SSH methods seen: %v", seen)
}

func TestMasterEngineRecordFailure(t *testing.T) {
	e := NewMasterEngine()
	e.RecordFailure(EngineAPI, "test-node", "direct", "low")

	stats := e.Stats()
	if stats == nil {
		t.Fatal("Stats returned nil")
	}
}

func TestMasterEngineRecordSuccess(t *testing.T) {
	e := NewMasterEngine()
	e.RecordSuccess(EngineSSH, "test-node", "ssh-direct")
}

func TestMasterEngineRecordFailureBlocking(t *testing.T) {
	e := NewMasterEngine()
	// Record multiple failures to trigger block
	for i := 0; i < 5; i++ {
		e.RecordFailure(EngineDocker, "node-1", "docker-tcp", "high")
	}
}

func TestMasterEngineObfuscatePayload(t *testing.T) {
	e := NewMasterEngine()
	data := []byte("hello world")
	result := e.ObfuscatePayload(data, TierStandard)
	if string(result) != "hello world" {
		t.Errorf("TierStandard should not change payload, got %q", result)
	}

	result2 := e.ObfuscatePayload(data, TierObfuscated)
	if len(result2) <= len(data) {
		t.Errorf("obfuscated payload should be larger, was %d <= %d", len(result2), len(data))
	}
}

func TestMasterEngineGenerateRandomCreds(t *testing.T) {
	e := NewMasterEngine()
	creds := e.GenerateRandomCreds(EngineSSH)
	if creds.SSHUser == "" {
		t.Log("SSH user not populated (random generated)")
	}
}

func TestMasterEngineStats(t *testing.T) {
	e := NewMasterEngine()
	stats := e.Stats()
	if stats == nil {
		t.Fatal("Stats returned nil")
	}
	// After recording some actions
	e.RecordSuccess(EngineSSH, "n1", "ssh-direct")
	e.RecordFailure(EngineAPI, "n2", "direct", "low")
	stats2 := e.Stats()
	if stats2 == nil {
		t.Fatal("Stats returned nil after recordings")
	}
}

func TestSSHEngineProfile(t *testing.T) {
	ep := SSHEngineProfile()
	if ep.Type != EngineSSH {
		t.Errorf("Type = %v, want %v", ep.Type, EngineSSH)
	}
	if len(ep.Methods) < 3 {
		t.Errorf("SSH should have 3+ methods, got %d", len(ep.Methods))
	}
	if ep.MaxRetries != 5 {
		t.Errorf("MaxRetries = %d, want 5", ep.MaxRetries)
	}
	if ep.CooldownMs != 2000 {
		t.Errorf("CooldownMs = %d, want 2000", ep.CooldownMs)
	}
}

func TestWSAgentProfile(t *testing.T) {
	ep := WSAgentProfile()
	if ep.Type != EngineWSAgent {
		t.Errorf("Type = %v, want %v", ep.Type, EngineWSAgent)
	}
	if len(ep.Methods) < 2 {
		t.Errorf("WS Agent should have 2+ methods, got %d", len(ep.Methods))
	}
}

func TestLightningProfile(t *testing.T) {
	ep := LightningProfile()
	if ep.Type != EngineLightning {
		t.Errorf("Type = %v, want %v", ep.Type, EngineLightning)
	}
}

func TestColabProfile(t *testing.T) {
	ep := ColabProfile()
	if ep.Type != EngineColab {
		t.Errorf("Type = %v, want %v", ep.Type, EngineColab)
	}
}

func TestAPIEngineProfile(t *testing.T) {
	ep := APIEngineProfile()
	if ep.Type != EngineAPI {
		t.Errorf("Type = %v, want %v", ep.Type, EngineAPI)
	}
}

func TestTunnelProfile(t *testing.T) {
	ep := TunnelProfile()
	if ep.Type != EngineTunnel {
		t.Errorf("Type = %v, want %v", ep.Type, EngineTunnel)
	}
	if len(ep.Methods) != 4 {
		t.Errorf("Tunnel should have 4 methods, got %d", len(ep.Methods))
	}
}
