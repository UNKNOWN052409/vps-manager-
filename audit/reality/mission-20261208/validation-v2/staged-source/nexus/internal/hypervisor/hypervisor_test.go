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

func TestVPSProviderProvisionWithoutSSHHostFails(t *testing.T) {
	t.Setenv("VPS_SSH_HOST", "")
	p := NewVPSProvider("vps-test")
	inst, err := p.Provision(context.Background(), ProvisionRequest{Label: "test-instance", CPUCores: 2, RAMMB: 4096, DiskMB: 20480})
	if err == nil {
		t.Fatalf("expected error when VPS_SSH_HOST is not set")
	}
	if inst != nil {
		t.Fatalf("expected nil instance on unconfigured VPS provider")
	}
}

func TestVPSProviderDestroy(t *testing.T) {
	t.Setenv("VPS_SSH_HOST", "configured.example")
	p := NewVPSProvider("test-provider")
	sshCalls := 0
	p.runSSH = func(context.Context, string, string, string) ([]byte, error) {
		sshCalls++
		return nil, nil
	}
	for _, tc := range []struct {
		id      string
		message string
	}{
		{"", "invalid VPS instance ID"},
		{"x", "invalid VPS instance ID"},
		{"nonexistent-instance", "invalid VPS instance ID"},
		{"vps-0123456789abcdef0123456789abcdef", "not managed by this provider"},
	} {
		t.Run(tc.id, func(t *testing.T) {
			err := p.Destroy(context.Background(), tc.id)
			if err == nil || !strings.Contains(err.Error(), tc.message) {
				t.Fatalf("Destroy(%q) = %v, want error containing %q", tc.id, err, tc.message)
			}
		})
	}
	if sshCalls != 0 {
		t.Fatalf("Destroy invoked SSH %d times for invalid or unowned instances", sshCalls)
	}
}

func TestVPSProviderGetStatusWithoutSSHHostFails(t *testing.T) {
	t.Setenv("VPS_SSH_HOST", "")
	p := NewVPSProvider("test-provider")
	if _, err := p.GetStatus(context.Background(), "any-instance"); err == nil {
		t.Fatalf("expected status error when VPS_SSH_HOST is not set")
	}
}

func TestVPSProviderExecWithoutSSHHostFails(t *testing.T) {
	t.Setenv("VPS_SSH_HOST", "")
	p := NewVPSProvider("test-provider")
	if _, err := p.Exec(context.Background(), "any-instance", "echo hello"); err == nil {
		t.Fatalf("expected exec error when VPS_SSH_HOST is not set")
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

func TestVPSProviderGetMetricsWithoutSSHHostFails(t *testing.T) {
	t.Setenv("VPS_SSH_HOST", "")
	p := NewVPSProvider("test-provider")
	if _, err := p.GetMetrics(context.Background(), "any-instance"); err == nil {
		t.Fatalf("expected metrics error when VPS_SSH_HOST is not set")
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
