package deca

import (
	"context"
	"strings"
	"testing"
)

func TestNewTunnelEngine(t *testing.T) {
	e := NewTunnelEngine()
	if e == nil {
		t.Fatal("NewTunnelEngine returned nil")
	}
	if e.nodes == nil {
		t.Error("nodes map not initialized")
	}
	if e.managed == nil {
		t.Error("managed tunnels map not initialized")
	}
	if e.Type() != EngineTunnel {
		t.Errorf("Type() = %v, want %v", e.Type(), EngineTunnel)
	}
	if e.Name() != "Proxy/Tunnel" {
		t.Errorf("Name() = %q, want %q", e.Name(), "Proxy/Tunnel")
	}
}

func TestTunnelEngineCapabilities(t *testing.T) {
	e := NewTunnelEngine()
	caps := e.Capabilities()
	if caps.SupportsExec {
		t.Error("should not support exec (tunnels provide connectivity, not execution)")
	}
	if !caps.SupportsTunnel {
		t.Error("should support tunnel")
	}
	if caps.SupportsFiles {
		t.Error("should not support files")
	}
	if caps.SupportsGPU {
		t.Error("should not support GPU")
	}
	if !caps.SupportsPersistent {
		t.Error("should support persistent")
	}
	if caps.MaxConcurrent != 10 {
		t.Errorf("MaxConcurrent = %d, want 10", caps.MaxConcurrent)
	}
}

func TestTunnelEngineConnectInvalidType(t *testing.T) {
	e := NewTunnelEngine()
	ctx := context.Background()

	creds := Credentials{
		TunnelType:   "invalid-type",
		TunnelConfig: "some-config",
	}
	_, err := e.Connect(ctx, creds)
	if err == nil {
		t.Error("Connect should fail for unsupported tunnel type")
	}
	if err != nil && !strings.Contains(err.Error(), "unsupported tunnel type") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestTunnelEngineConnectDefaultType(t *testing.T) {
	e := NewTunnelEngine()
	ctx := context.Background()

	creds := Credentials{TunnelConfig: "test-config"}
	node, err := e.Connect(ctx, creds)
	if err != nil {
		t.Logf("Connect failed (binary not found on this system): %v", err)
		return
	}
	if !strings.HasPrefix(node.ID, "tunnel-wireguard-") {
		t.Errorf("node ID = %q, should start with 'tunnel-wireguard-'", node.ID)
	}
	if node.Metadata["tunnel_type"] != "wireguard" {
		t.Errorf("tunnel_type = %q, want 'wireguard'", node.Metadata["tunnel_type"])
	}
	e.Disconnect(ctx, node.ID)
}

func TestTunnelEngineConnectAllTypes(t *testing.T) {
	for _, tt := range []string{"wireguard", "cloudflare", "ngrok", "frp", "ssh"} {
		e := NewTunnelEngine()
		ctx := context.Background()
		creds := Credentials{TunnelType: tt, TunnelConfig: "test-" + tt}
		node, err := e.Connect(ctx, creds)
		if err != nil {
			t.Logf("Connect %s: %v (may be expected if binary not found)", tt, err)
			continue
		}
		if node.Metadata["tunnel_type"] != tt {
			t.Errorf("%s: tunnel_type = %q, want %q", tt, node.Metadata["tunnel_type"], tt)
		}
		e.Disconnect(ctx, node.ID)
	}
}

func TestTunnelEngineDisconnect(t *testing.T) {
	e := NewTunnelEngine()
	ctx := context.Background()

	e.mu.Lock()
	e.nodes["test-tunnel-node"] = &tunnelNode{
		info:    &NodeInfo{ID: "test-tunnel-node", Engine: EngineTunnel, Status: StatusConnected, Provider: "tunnel-wireguard"},
		tunType: "wireguard", status: StatusConnected,
	}
	e.mu.Unlock()

	err := e.Disconnect(ctx, "test-tunnel-node")
	if err != nil {
		t.Errorf("Disconnect failed: %v", err)
	}
	e.mu.RLock()
	_, ok := e.nodes["test-tunnel-node"]
	e.mu.RUnlock()
	if ok {
		t.Error("node still exists after disconnect")
	}
}

func TestTunnelEngineDisconnectNotFound(t *testing.T) {
	e := NewTunnelEngine()
	ctx := context.Background()
	err := e.Disconnect(ctx, "nonexistent")
	if err == nil {
		t.Error("Disconnect should fail for nonexistent node")
	}
}

func TestTunnelEngineExec(t *testing.T) {
	e := NewTunnelEngine()
	ctx := context.Background()
	_, err := e.Exec(ctx, "any-node", "echo test", 0)
	if err == nil {
		t.Error("Exec should fail — tunnels don't support exec directly")
	}
}

func TestTunnelEngineStatus(t *testing.T) {
	e := NewTunnelEngine()
	ctx := context.Background()

	e.mu.Lock()
	e.nodes["test-status"] = &tunnelNode{
		info:    &NodeInfo{ID: "test-status", Engine: EngineTunnel, Status: StatusConnected},
		tunType: "wireguard", status: StatusConnected,
	}
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		delete(e.nodes, "test-status")
		e.mu.Unlock()
	}()

	status, err := e.Status(ctx, "test-status")
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	if status != StatusConnected {
		t.Errorf("Status = %v, want %v", status, StatusConnected)
	}
}

func TestTunnelEngineStatusNotFound(t *testing.T) {
	e := NewTunnelEngine()
	ctx := context.Background()
	status, err := e.Status(ctx, "nonexistent")
	if err == nil {
		t.Error("Status should fail for nonexistent node")
	}
	if status != StatusDisconnected {
		t.Errorf("Status = %v, want %v", status, StatusDisconnected)
	}
}

func TestTunnelEngineListNodes(t *testing.T) {
	e := NewTunnelEngine()
	ctx := context.Background()

	nodes, err := e.ListNodes(ctx)
	if err != nil {
		t.Fatalf("ListNodes failed: %v", err)
	}
	if len(nodes) != 0 {
		t.Errorf("ListNodes returned %d nodes, want 0", len(nodes))
	}

	e.mu.Lock()
	e.nodes["tn1"] = &tunnelNode{
		info: &NodeInfo{ID: "tn1", Engine: EngineTunnel, Status: StatusConnected}, status: StatusConnected,
	}
	e.nodes["tn2"] = &tunnelNode{
		info: &NodeInfo{ID: "tn2", Engine: EngineTunnel, Status: StatusConnected}, status: StatusConnected,
	}
	e.mu.Unlock()

	nodes, err = e.ListNodes(ctx)
	if err != nil {
		t.Fatalf("ListNodes failed: %v", err)
	}
	if len(nodes) != 2 {
		t.Errorf("ListNodes returned %d nodes, want 2", len(nodes))
	}
}

func TestTunnelEngineGetNode(t *testing.T) {
	e := NewTunnelEngine()
	ctx := context.Background()

	e.mu.Lock()
	e.nodes["test-get"] = &tunnelNode{
		info:    &NodeInfo{ID: "test-get", Engine: EngineTunnel, Status: StatusConnected, Provider: "tunnel-wireguard"},
		tunType: "wireguard", status: StatusConnected,
	}
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		delete(e.nodes, "test-get")
		e.mu.Unlock()
	}()

	retrieved, err := e.GetNode(ctx, "test-get")
	if err != nil {
		t.Fatalf("GetNode failed: %v", err)
	}
	if retrieved.ID != "test-get" {
		t.Errorf("ID = %q, want 'test-get'", retrieved.ID)
	}
	_, err = e.GetNode(ctx, "nonexistent")
	if err == nil {
		t.Error("GetNode should fail for nonexistent node")
	}
}

func TestTunnelEngineSSHTunnelValidation(t *testing.T) {
	e := NewTunnelEngine()
	ctx := context.Background()
	creds := Credentials{TunnelType: "ssh", TunnelConfig: ""}
	_, err := e.Connect(ctx, creds)
	if err == nil {
		t.Error("SSH tunnel without target should fail")
	}
}

func TestExtractEndpoint(t *testing.T) {
	config := `[Interface]
PrivateKey = test
Address = 10.0.0.1/24

[Peer]
PublicKey = test
Endpoint = vpn.example.com:51820
AllowedIPs = 0.0.0.0/0
`
	endpoint := extractEndpoint(config)
	if endpoint == "" {
		t.Error("extractEndpoint returned empty")
	}
	if endpoint != "vpn.example.com:51820" {
		t.Errorf("extractEndpoint = %q, want 'vpn.example.com:51820'", endpoint)
	}
}

func TestExtractEndpointNoMatch(t *testing.T) {
	config := `[Interface]
PrivateKey = test
Address = 10.0.0.1/24
`
	endpoint := extractEndpoint(config)
	if endpoint != "" {
		t.Errorf("extractEndpoint = %q, want empty string", endpoint)
	}
}

func TestContainsAny(t *testing.T) {
	tests := []struct {
		s       string
		substrs []string
		want    bool
	}{
		{"hello world", []string{"world", "foo"}, true},
		{"hello world", []string{"foo", "bar"}, false},
		{"HELLO", []string{"hello"}, true},
		{"abc", []string{}, false},
		{"", []string{"a", "b"}, false},
		{"longer string", []string{"long", "string"}, true},
	}
	for _, tc := range tests {
		got := containsAny(tc.s, tc.substrs)
		if got != tc.want {
			t.Errorf("containsAny(%q, %v) = %v, want %v", tc.s, tc.substrs, got, tc.want)
		}
	}
}
