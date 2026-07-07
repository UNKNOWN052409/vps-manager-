package deca

import (
	"testing"
)

func TestEngineTypes(t *testing.T) {
	tests := []struct {
		et   EngineType
		want string
	}{
		{EngineSSH, "ssh"},
		{EngineDocker, "docker"},
		{EngineColab, "colab"},
		{EngineLightning, "lightning"},
		{EngineCustom, "custom"},
		{EngineAPI, "api"},
		{EngineRender, "render"},
		{EngineSandbox, "sandbox"},
		{EngineTunnel, "tunnel"},
		{EngineWSAgent, "ws-agent"},
	}
	for _, tt := range tests {
		t.Run(string(tt.et), func(t *testing.T) {
			if string(tt.et) == "" {
				t.Errorf("EngineType %q should not be empty", tt.et)
			}
		})
	}
}

func TestEngineStatusValues(t *testing.T) {
	if StatusConnected != "connected" {
		t.Errorf("StatusConnected = %q, want %q", StatusConnected, "connected")
	}
	if StatusDisconnected != "disconnected" {
		t.Errorf("StatusDisconnected = %q, want %q", StatusDisconnected, "disconnected")
	}
	if StatusClosed != "closed" {
		t.Errorf("StatusClosed = %q, want %q", StatusClosed, "closed")
	}
}

func TestCredentialsDefaults(t *testing.T) {
	c := Credentials{}
	if c.DockerHost != "" {
		t.Errorf("expected empty DockerHost, got %q", c.DockerHost)
	}
	if c.SSHKeyPath != "" {
		t.Errorf("expected empty SSHKeyPath, got %q", c.SSHKeyPath)
	}
}

func TestExecResultString(t *testing.T) {
	r := &ExecResult{
		Stdout:     "hello",
		Stderr:     "",
		ExitCode:   0,
		DurationMs: 100,
	}
	if r.Stdout != "hello" {
		t.Errorf("Stdout = %q, want %q", r.Stdout, "hello")
	}
	if r.ExitCode != 0 {
		t.Errorf("ExitCode = %d, want 0", r.ExitCode)
	}
	if r.DurationMs != 100 {
		t.Errorf("DurationMs = %d, want 100", r.DurationMs)
	}
}

func TestNodeInfoDefaults(t *testing.T) {
	n := &NodeInfo{
		ID:     "test-node",
		Engine: EngineSSH,
		Status: StatusConnected,
	}
	if n.ID != "test-node" {
		t.Errorf("ID = %q, want %q", n.ID, "test-node")
	}
	if n.Engine != EngineSSH {
		t.Errorf("Engine = %v, want %v", n.Engine, EngineSSH)
	}
	if n.Status != StatusConnected {
		t.Errorf("Status = %v, want %v", n.Status, StatusConnected)
	}
}

func TestEngineCapsDefaults(t *testing.T) {
	caps := &EngineCaps{}
	if caps.SupportsExec {
		t.Error("expected SupportsExec to be false by default")
	}
	if caps.MaxConcurrent != 0 {
		t.Errorf("MaxConcurrent = %d, want 0", caps.MaxConcurrent)
	}
}
