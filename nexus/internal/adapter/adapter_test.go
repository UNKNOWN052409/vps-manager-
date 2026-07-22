package adapter

import (
	"context"
	"testing"

	"github.com/omega-vps/nexus/internal/deca"
	"github.com/omega-vps/protocol"
)

// newTestExecutor creates an executor with all 10 engines pre-registered.
func newTestExecutor(t *testing.T) *deca.Executor {
	t.Helper()
	slotMgr := deca.NewSlotManager()
	pool := deca.NewBandwidthPool(0)
	executor := deca.NewExecutor(slotMgr, pool)
	executor.RegisterEngine(deca.NewSSHEngine())
	executor.RegisterEngine(deca.NewWSAgentEngine())
	executor.RegisterEngine(deca.NewLightningEngine())
	executor.RegisterEngine(deca.NewColabEngine())
	executor.RegisterEngine(deca.NewRenderEngine())
	executor.RegisterEngine(deca.NewCustomEngine())
	executor.RegisterEngine(deca.NewAPIEngine())
	executor.RegisterEngine(deca.NewDockerEngine())
	executor.RegisterEngine(deca.NewSandboxEngine())
	executor.RegisterEngine(deca.NewTunnelEngine())
	executor.RegisterEngine(deca.NewVPSBridgeEngine())
	return executor
}

func TestRegistry_NewRegistry(t *testing.T) {
	r := NewRegistry()
	if r == nil {
		t.Fatal("expected non-nil registry")
	}
	if len(r.List()) != 0 {
		t.Fatal("expected empty registry")
	}
}

func TestRegistry_RegisterAndGet(t *testing.T) {
	r := NewRegistry()
	executor := newTestExecutor(t)
	if err := MustRegisterAll(r, executor); err != nil {
		t.Fatalf("MustRegisterAll failed: %v", err)
	}

	if len(r.List()) != 11 {
		t.Fatalf("expected 11 adapters, got %d", len(r.List()))
	}

	for _, rt := range protocol.AllRuntimes() {
		a, err := r.Get(rt.Type)
		if err != nil {
			t.Errorf("expected adapter for %s, got error: %v", rt.Type, err)
			continue
		}
		if a.Type() != rt.Type {
			t.Errorf("expected type %s, got %s", rt.Type, a.Type())
		}
	}
}

func TestRegistry_DuplicatePanic(t *testing.T) {
	r := NewRegistry()
	executor := newTestExecutor(t)
	a := NewSSHAdapter(executor)
	if err := r.Register(a); err != nil {
		t.Fatalf("first Register should succeed: %v", err)
	}
	if err := r.Register(a); err == nil {
		t.Error("expected error on duplicate register")
	}
}

func TestRegistry_GetUnknown(t *testing.T) {
	r := NewRegistry()
	_, err := r.Get(protocol.WorkloadType("nonexistent"))
	if err == nil {
		t.Fatal("expected error for unknown type")
	}
}

// ── Adapter Validation Tests ──

func TestSSHAdapter_Validate(t *testing.T) {
	a := &sshAdapter{}
	if err := a.Validate(map[string]string{"ssh_host": "10.0.0.1"}, nil); err != nil {
		t.Errorf("expected no error, got: %v", err)
	}
	if err := a.Validate(map[string]string{}, nil); err == nil {
		t.Error("expected error for missing ssh_host")
	}
}

func TestWSAgentAdapter_Validate(t *testing.T) {
	a := &wsagentAdapter{}
	if err := a.Validate(map[string]string{"nexus_addr": "wss://nexus:443"}, nil); err != nil {
		t.Errorf("expected no error, got: %v", err)
	}
	if err := a.Validate(map[string]string{}, nil); err == nil {
		t.Error("expected error for missing nexus_addr")
	}
}

func TestLightningAdapter_Validate(t *testing.T) {
	a := &lightningAdapter{}
	if err := a.Validate(map[string]string{"lightning_token": "tok_xxx"}, nil); err != nil {
		t.Errorf("expected no error, got: %v", err)
	}
	if err := a.Validate(map[string]string{}, nil); err == nil {
		t.Error("expected error for missing lightning_token")
	}
}

func TestColabAdapter_Validate(t *testing.T) {
	a := &colabAdapter{}
	if err := a.Validate(map[string]string{"colab_cookie": "abc123"}, nil); err != nil {
		t.Errorf("expected no error, got: %v", err)
	}
	if err := a.Validate(map[string]string{}, nil); err == nil {
		t.Error("expected error for missing colab_cookie")
	}
}

func TestRenderAdapter_Validate(t *testing.T) {
	a := &renderAdapter{}
	if err := a.Validate(map[string]string{"render_url": "https://render.com"}, nil); err != nil {
		t.Errorf("expected no error, got: %v", err)
	}
	if err := a.Validate(map[string]string{}, nil); err == nil {
		t.Error("expected error for missing render_url")
	}
}

func TestCustomAdapter_Validate(t *testing.T) {
	a := &customAdapter{}
	if err := a.Validate(map[string]string{"custom_script": "echo hello"}, nil); err != nil {
		t.Errorf("expected no error, got: %v", err)
	}
	if err := a.Validate(map[string]string{}, nil); err == nil {
		t.Error("expected error for missing custom_script")
	}
}

func TestAPIAdapter_Validate(t *testing.T) {
	a := &apiAdapter{}
	if err := a.Validate(map[string]string{"api_key": "key_xxx"}, nil); err != nil {
		t.Errorf("expected no error, got: %v", err)
	}
	if err := a.Validate(map[string]string{}, nil); err == nil {
		t.Error("expected error for missing api_key")
	}
}

func TestDockerAdapter_Validate(t *testing.T) {
	a := &dockerAdapter{}
	if err := a.Validate(map[string]string{"docker_host": "tcp://10.0.0.1:2375"}, nil); err != nil {
		t.Errorf("expected no error, got: %v", err)
	}
	if err := a.Validate(map[string]string{}, nil); err == nil {
		t.Error("expected error for missing docker_host")
	}
}

func TestSandboxAdapter_Validate(t *testing.T) {
	a := &sandboxAdapter{}
	if err := a.Validate(map[string]string{"sandbox_image": "ubuntu:22.04"}, nil); err != nil {
		t.Errorf("expected no error, got: %v", err)
	}
	if err := a.Validate(map[string]string{}, nil); err == nil {
		t.Error("expected error for missing sandbox_image")
	}
}

func TestTunnelAdapter_Validate(t *testing.T) {
	a := &tunnelAdapter{}
	if err := a.Validate(map[string]string{"tunnel_type": "wireguard"}, nil); err != nil {
		t.Errorf("expected no error, got: %v", err)
	}
	if err := a.Validate(map[string]string{}, nil); err == nil {
		t.Error("expected error for missing tunnel_type")
	}
}

// ── Deploy Error Paths (credential validation in engine.Connect) ──

func TestSSHAdapter_Deploy_EmptyCreds(t *testing.T) {
	executor := newTestExecutor(t)
	a := NewSSHAdapter(executor)
	_, err := a.Deploy(context.Background(), deca.Credentials{})
	if err == nil {
		t.Error("expected error for empty SSH credentials")
	}
}

func TestLightningAdapter_Deploy_EmptyCreds(t *testing.T) {
	executor := newTestExecutor(t)
	a := NewLightningAdapter(executor)
	_, err := a.Deploy(context.Background(), deca.Credentials{})
	if err == nil {
		t.Error("expected error for empty Lightning credentials")
	}
}

func TestColabAdapter_Deploy_EmptyCreds(t *testing.T) {
	executor := newTestExecutor(t)
	a := NewColabAdapter(executor)
	_, err := a.Deploy(context.Background(), deca.Credentials{})
	if err == nil {
		t.Error("expected error for empty Colab credentials")
	}
}

func TestCustomAdapter_Deploy_EmptyCreds(t *testing.T) {
	executor := newTestExecutor(t)
	a := NewCustomAdapter(executor)
	_, err := a.Deploy(context.Background(), deca.Credentials{})
	if err == nil {
		t.Error("expected error for empty Custom credentials")
	}
}

func TestDockerAdapter_Deploy_EmptyCreds(t *testing.T) {
	executor := newTestExecutor(t)
	a := NewDockerAdapter(executor)
	_, err := a.Deploy(context.Background(), deca.Credentials{})
	if err == nil {
		t.Error("expected error for empty Docker credentials")
	}
}

func TestVPSBridgeAdapter_Validate(t *testing.T) {
	a := &vpsBridgeAdapter{}
	if err := a.Validate(map[string]string{"tunnel_url": "ws://vps:8080"}, nil); err != nil {
		t.Errorf("expected no error, got: %v", err)
	}
	if err := a.Validate(map[string]string{}, nil); err == nil {
		t.Error("expected error for missing tunnel_url")
	}
}

func TestVPSBridgeAdapter_Deploy_EmptyCreds(t *testing.T) {
	executor := newTestExecutor(t)
	a := NewVPSBridgeAdapter(executor)
	_, err := a.Deploy(context.Background(), deca.Credentials{})
	if err == nil {
		t.Error("expected error for empty VPS Bridge credentials")
	}
}

// ── Adapter Type Checks ──

func TestAdapters_TypeAndName(t *testing.T) {
	executor := newTestExecutor(t)
	tests := []struct {
		a        RuntimeAdapter
		wantType protocol.WorkloadType
		wantName string
	}{
		{NewSSHAdapter(executor), protocol.WorkloadSSH, "SSH Direct"},
		{NewWSAgentAdapter(executor), protocol.WorkloadWSAgent, "WS Agent (Sentry)"},
		{NewLightningAdapter(executor), protocol.WorkloadLightningAI, "Lightning AI"},
		{NewColabAdapter(executor), protocol.WorkloadColab, "Google Colab"},
		{NewRenderAdapter(executor), protocol.WorkloadRender, "Render Farm"},
		{NewCustomAdapter(executor), protocol.WorkloadCustom, "Custom Script"},
		{NewAPIAdapter(executor), protocol.WorkloadAPI, "Cloud GPU API"},
		{NewDockerAdapter(executor), protocol.WorkloadDocker, "Docker Remote"},
		{NewSandboxAdapter(executor), protocol.WorkloadSandbox, "gVisor Sandbox"},
		{NewTunnelAdapter(executor), protocol.WorkloadTunnel, "Proxy/Tunnel"},
		{NewVPSBridgeAdapter(executor), protocol.WorkloadVPSBridge, "VPS Bridge"},
	}
	for _, tt := range tests {
		if tt.a.Type() != tt.wantType {
			t.Errorf("Type() = %s, want %s", tt.a.Type(), tt.wantType)
		}
		if tt.a.Name() != tt.wantName {
			t.Errorf("Name() = %s, want %s", tt.a.Name(), tt.wantName)
		}
	}
}
