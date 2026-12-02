package deca

import (
	"context"
	"strings"
	"testing"
)

func TestNewAPIEngine(t *testing.T) {
	e := NewAPIEngine()
	if e == nil {
		t.Fatal("NewAPIEngine returned nil")
	}
	if e.nodes == nil {
		t.Error("nodes map not initialized")
	}
	if e.Type() != EngineAPI {
		t.Errorf("Type() = %v, want %v", e.Type(), EngineAPI)
	}
	if e.Name() != "Cloud GPU API" {
		t.Errorf("Name() = %q, want %q", e.Name(), "Cloud GPU API")
	}
}

func TestAPIEngineCapabilities(t *testing.T) {
	e := NewAPIEngine()
	caps := e.Capabilities()
	if !caps.SupportsExec {
		t.Error("should support exec")
	}
	if caps.NeedsBinaryDeploy {
		t.Error("should not need binary deploy")
	}
}

func TestAPIEngineConnectNoProvider(t *testing.T) {
	e := NewAPIEngine()
	ctx := context.Background()
	creds := Credentials{}
	_, err := e.Connect(ctx, creds)
	if err == nil {
		t.Error("Connect should fail without provider")
	}
}

func TestAPIEngineConnectUnknownProvider(t *testing.T) {
	e := NewAPIEngine()
	ctx := context.Background()
	creds := Credentials{
		ProviderName: "nonexistent-provider",
		APIKey:       "test-token",
	}
	_, err := e.Connect(ctx, creds)
	if err != nil {
		t.Logf("Connect with unknown provider: %v", err)
	}
}

func TestAPIEngineConnectNoToken(t *testing.T) {
	e := NewAPIEngine()
	ctx := context.Background()
	for _, provider := range []string{"vast.ai", "runpod", "tensordock", "salad", "puget"} {
		creds := Credentials{
			ProviderName: provider,
		}
		_, err := e.Connect(ctx, creds)
		if err == nil {
			t.Errorf("%s: Connect should fail without token", provider)
		}
		if err != nil && !strings.Contains(err.Error(), "api_key") {
			t.Logf("%s: got expected error: %v", provider, err)
		}
	}
}

func TestAPIEngineDisconnect(t *testing.T) {
	e := NewAPIEngine()
	ctx := context.Background()

	e.mu.Lock()
	e.nodes["test-api"] = &apiNode{
		info:     &NodeInfo{ID: "test-api", Engine: EngineAPI, Status: StatusConnected, Provider: "vast.ai"},
		provider: "vast.ai", status: StatusConnected,
	}
	e.mu.Unlock()

	err := e.Disconnect(ctx, "test-api")
	if err != nil {
		t.Errorf("Disconnect failed: %v", err)
	}
	e.mu.RLock()
	_, ok := e.nodes["test-api"]
	e.mu.RUnlock()
	if ok {
		t.Error("node still exists after disconnect")
	}
}

func TestAPIEngineDisconnectNotFound(t *testing.T) {
	e := NewAPIEngine()
	ctx := context.Background()
	err := e.Disconnect(ctx, "nonexistent")
	if err == nil {
		t.Error("Disconnect should fail for nonexistent node")
	}
}

func TestAPIEngineExecNotFound(t *testing.T) {
	e := NewAPIEngine()
	ctx := context.Background()
	_, err := e.Exec(ctx, "nonexistent", "echo test", 0)
	if err == nil {
		t.Error("Exec should fail for nonexistent node")
	}
}

func TestAPIEngineStatus(t *testing.T) {
	e := NewAPIEngine()
	ctx := context.Background()

	e.mu.Lock()
	e.nodes["test-api-st"] = &apiNode{
		info:     &NodeInfo{ID: "test-api-st", Engine: EngineAPI, Status: StatusConnected},
		provider: "vast.ai", status: StatusConnected,
	}
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		delete(e.nodes, "test-api-st")
		e.mu.Unlock()
	}()

	status, err := e.Status(ctx, "test-api-st")
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	if status != StatusConnected {
		t.Errorf("Status = %v, want %v", status, StatusConnected)
	}
}

func TestAPIEngineStatusNotFound(t *testing.T) {
	e := NewAPIEngine()
	ctx := context.Background()
	status, err := e.Status(ctx, "nonexistent")
	if err == nil {
		t.Error("Status should fail for nonexistent node")
	}
	if status != StatusDisconnected {
		t.Errorf("Status = %v, want %v", status, StatusDisconnected)
	}
}

func TestAPIEngineListNodes(t *testing.T) {
	e := NewAPIEngine()
	ctx := context.Background()

	nodes, err := e.ListNodes(ctx)
	if err != nil {
		t.Fatalf("ListNodes failed: %v", err)
	}
	if len(nodes) != 0 {
		t.Errorf("ListNodes returned %d nodes, want 0", len(nodes))
	}

	e.mu.Lock()
	e.nodes["ap1"] = &apiNode{
		info: &NodeInfo{ID: "ap1", Engine: EngineAPI, Status: StatusConnected}, status: StatusConnected,
	}
	e.nodes["ap2"] = &apiNode{
		info: &NodeInfo{ID: "ap2", Engine: EngineAPI, Status: StatusConnected}, status: StatusConnected,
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

func TestAPIEngineGetNode(t *testing.T) {
	e := NewAPIEngine()
	ctx := context.Background()

	e.mu.Lock()
	e.nodes["test-api-get"] = &apiNode{
		info:     &NodeInfo{ID: "test-api-get", Engine: EngineAPI, Status: StatusConnected, Provider: "runpod"},
		provider: "runpod", status: StatusConnected,
	}
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		delete(e.nodes, "test-api-get")
		e.mu.Unlock()
	}()

	retrieved, err := e.GetNode(ctx, "test-api-get")
	if err != nil {
		t.Fatalf("GetNode failed: %v", err)
	}
	if retrieved.ID != "test-api-get" {
		t.Errorf("ID = %q, want 'test-api-get'", retrieved.ID)
	}
	if retrieved.Provider != "runpod" {
		t.Errorf("Provider = %q, want 'runpod'", retrieved.Provider)
	}
	_, err = e.GetNode(ctx, "nonexistent")
	if err == nil {
		t.Error("GetNode should fail for nonexistent node")
	}
}

func TestAPIEngineProviderConfigs(t *testing.T) {
	providers := map[string]bool{
		"vast.ai":    true,
		"vast":       true,
		"runpod":     true,
		"tensordock": true,
		"salad":      true,
		"puget":      true,
	}
	for name := range providers {
		cfg, ok := providerConfigs[name]
		if !ok {
			t.Errorf("providerConfig missing: %s", name)
			continue
		}
		if cfg.name == "" {
			t.Errorf("provider %s has empty name", name)
		}
		if cfg.baseURL == "" {
			t.Errorf("provider %s has empty baseURL", name)
		}
	}
}
