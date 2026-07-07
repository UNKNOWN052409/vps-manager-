package hypervisor

import (
	"context"
	"strings"
	"testing"
)

func TestVPSProviderName(t *testing.T) {
	p := NewVPSProvider("test-provider")
	if p.Name() != "test-provider" {
		t.Errorf("Name() = %q, want %q", p.Name(), "test-provider")
	}
}

func TestNewVPSProvider(t *testing.T) {
	p := NewVPSProvider("myvps")
	if p == nil {
		t.Fatal("NewVPSProvider returned nil")
	}
}

func TestVPSProviderProvision_LocalOnly(t *testing.T) {
	p := NewVPSProvider("local-test")
	inst, err := p.Provision(context.Background(), ProvisionRequest{
		Label:    "test-instance",
		CPUCores: 2,
		RAMMB:    4096,
		DiskMB:   20480,
	})
	if err != nil {
		t.Fatalf("Provision failed: %v", err)
	}
	if inst == nil {
		t.Fatal("Provision returned nil instance")
	}
	if inst.ID == "" {
		t.Error("expected non-empty ID")
	}
	if inst.Label != "test-instance" {
		t.Errorf("Label = %q, want %q", inst.Label, "test-instance")
	}
	if inst.CPUCores != 2 {
		t.Errorf("CPUCores = %d, want 2", inst.CPUCores)
	}
	if inst.RAMMB != 4096 {
		t.Errorf("RAMMB = %d, want 4096", inst.RAMMB)
	}
	if inst.Status != "running" {
		t.Errorf("Status = %q, want %q", inst.Status, "running")
	}
	if inst.Provider != "local-test" {
		t.Errorf("Provider = %q, want %q", inst.Provider, "local-test")
	}
}

func TestVPSProviderDestroy(t *testing.T) {
	p := NewVPSProvider("test-provider")
	err := p.Destroy(context.Background(), "nonexistent-instance")
	if err != nil {
		t.Fatalf("Destroy failed: %v", err)
	}
}

func TestVPSProviderGetStatus_LocalOnly(t *testing.T) {
	p := NewVPSProvider("test-provider")
	status, err := p.GetStatus(context.Background(), "any-instance")
	if err != nil {
		t.Fatalf("GetStatus failed: %v", err)
	}
	if status != "running" {
		t.Errorf("Status = %q, want %q", status, "running")
	}
}

func TestVPSProviderExec_LocalOnly(t *testing.T) {
	p := NewVPSProvider("test-provider")
	out, err := p.Exec(context.Background(), "any-instance", "echo hello")
	if err != nil {
		t.Fatalf("Exec failed: %v", err)
	}
	if out != "" {
		t.Logf("Exec output: %s", out)
	}
}

func TestInstanceStatus(t *testing.T) {
	inst := &Instance{Status: "running"}
	if inst.Status != "running" {
		t.Errorf("Status = %q, want %q", inst.Status, "running")
	}
	inst2 := &Instance{Status: "stopped"}
	if inst2.Status != "stopped" {
		t.Errorf("Status = %q, want %q", inst2.Status, "stopped")
	}
}

func TestInstanceFields(t *testing.T) {
	inst := &Instance{
		ID:       "vps-test-123",
		Provider: "digitalocean",
		Label:    "worker-1",
		Status:   "running",
		IP:       "10.0.0.1",
		CPUCores: 4,
		RAMMB:    8192,
		DiskMB:   160,
	}
	if inst.ID != "vps-test-123" {
		t.Errorf("ID = %q, want %q", inst.ID, "vps-test-123")
	}
	if inst.IP != "10.0.0.1" {
		t.Errorf("IP = %q, want %q", inst.IP, "10.0.0.1")
	}
	if inst.CPUCores != 4 {
		t.Errorf("CPUCores = %d, want 4", inst.CPUCores)
	}
}

func TestVPSProviderGetMetrics(t *testing.T) {
	p := NewVPSProvider("test-provider")
	metrics, err := p.GetMetrics(context.Background(), "any-instance")
	if err != nil {
		t.Fatalf("GetMetrics failed: %v", err)
	}
	if metrics == nil {
		t.Fatal("GetMetrics returned nil")
	}
	if cpu, ok := metrics["cpu_percent"]; ok {
		if cpu < 0 || cpu > 100 {
			t.Errorf("unexpected cpu_percent: %f", cpu)
		}
	}
}

func TestBuildSSHCommand(t *testing.T) {
	cmd := buildSSHCommand("example.com", "/path/to/key", "echo hello")
	if cmd == nil {
		t.Fatal("buildSSHCommand returned nil")
	}
	cmdStr := cmd.String()
	if !strings.Contains(cmdStr, "example.com") {
		t.Errorf("expected host in command, got %s", cmdStr)
	}
	if !strings.Contains(cmdStr, "/path/to/key") {
		t.Errorf("expected key path in command, got %s", cmdStr)
	}
}

func TestShellEscape(t *testing.T) {
	tests := []struct {
		input string
	}{
		{"simple"},
		{"it's"},
		{"hello world"},
		{""},
	}
	for _, tt := range tests {
		got := shellEscape(tt.input)
		if len(got) < 2 {
			t.Errorf("shellEscape(%q) = %q, expected at least 2 chars", tt.input, got)
		}
		if string(got[0]) != "'" {
			t.Errorf("shellEscape(%q) = %q, expected to start with '", tt.input, got)
		}
	}
}

func TestParseMetrics(t *testing.T) {
	output := "cpu:45.2\nmem:67.8\ndisk:30.1\n"
	metrics := parseMetrics(output)
	if cpu, ok := metrics["cpu_percent"]; ok {
		if cpu != 45.2 {
			t.Errorf("cpu_percent = %f, want 45.2", cpu)
		}
	}
}
