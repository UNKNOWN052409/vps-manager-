package deca

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

func TestNewCustomEngine(t *testing.T) {
	e := NewCustomEngine()
	if e == nil {
		t.Fatal("NewCustomEngine returned nil")
	}
	if e.nodes == nil {
		t.Error("nodes map not initialized")
	}
	if e.Type() != EngineCustom {
		t.Errorf("Type() = %v, want %v", e.Type(), EngineCustom)
	}
	if e.Name() != "Custom Script" {
		t.Errorf("Name() = %q, want %q", e.Name(), "Custom Script")
	}
}

func TestCustomEngineCapabilities(t *testing.T) {
	e := NewCustomEngine()
	caps := e.Capabilities()
	if !caps.SupportsExec {
		t.Error("should support exec")
	}
	if !caps.SupportsTunnel {
		t.Error("should support tunnel")
	}
	if !caps.SupportsFiles {
		t.Error("should support files")
	}
	if caps.SupportsGPU {
		t.Error("should not support GPU")
	}
	if !caps.SupportsPersistent {
		t.Error("should support persistent")
	}
	if caps.MaxConcurrent != 5 {
		t.Errorf("MaxConcurrent = %d, want 5", caps.MaxConcurrent)
	}
	if caps.NeedsBinaryDeploy {
		t.Error("should not need binary deploy")
	}
}

func TestCustomEngineConnect(t *testing.T) {
	e := NewCustomEngine()
	ctx := context.Background()

	script := "#!/bin/bash\necho 'Hello from custom script'\n"
	creds := Credentials{
		CustomScript: script,
		CustomEnv:    map[string]string{"TEST_VAR": "test_value"},
	}

	node, err := e.Connect(ctx, creds)
	if err != nil {
		t.Fatalf("Connect failed: %v", err)
	}
	if node == nil {
		t.Fatal("Connect returned nil node")
	}
	if node.ID == "" {
		t.Error("node ID is empty")
	}
	if !strings.HasPrefix(node.ID, "custom-") {
		t.Errorf("node ID = %q, should start with 'custom-'", node.ID)
	}
	if node.Engine != EngineCustom {
		t.Errorf("node.Engine = %v, want %v", node.Engine, EngineCustom)
	}
	if node.Status != StatusConnected {
		t.Errorf("node.Status = %v, want %v", node.Status, StatusConnected)
	}
	if node.ConnectedSince.IsZero() {
		t.Error("ConnectedSince is zero")
	}
	if node.Metadata["TEST_VAR"] != "test_value" {
		t.Error("environment variables not preserved in metadata")
	}

	e.mu.RLock()
	cn, ok := e.nodes[node.ID]
	e.mu.RUnlock()
	if !ok {
		t.Fatal("node not found in engine registry")
	}
	if cn.workDir == "" {
		t.Error("workDir is empty")
	}
	if _, err := os.Stat(cn.workDir); os.IsNotExist(err) {
		t.Errorf("workDir %s does not exist", cn.workDir)
	}
	if cn.script == "" {
		t.Error("script path is empty")
	}
	if _, err := os.Stat(cn.script); os.IsNotExist(err) {
		t.Errorf("script file %s does not exist", cn.script)
	}

	e.Disconnect(ctx, node.ID)
}

func TestCustomEngineConnectNoScript(t *testing.T) {
	e := NewCustomEngine()
	ctx := context.Background()
	creds := Credentials{CustomScript: ""}
	_, err := e.Connect(ctx, creds)
	if err == nil {
		t.Error("Connect should fail with empty script")
	}
}

func TestCustomEngineDisconnect(t *testing.T) {
	e := NewCustomEngine()
	ctx := context.Background()
	creds := Credentials{CustomScript: "#!/bin/bash\necho 'test'\n"}
	node, err := e.Connect(ctx, creds)
	if err != nil {
		t.Fatalf("Connect failed: %v", err)
	}

	e.mu.RLock()
	cn, ok := e.nodes[node.ID]
	e.mu.RUnlock()
	if !ok {
		t.Fatal("node not found after connect")
	}
	workDir := cn.workDir

	err = e.Disconnect(ctx, node.ID)
	if err != nil {
		t.Errorf("Disconnect failed: %v", err)
	}

	e.mu.RLock()
	_, ok = e.nodes[node.ID]
	e.mu.RUnlock()
	if ok {
		t.Error("node still exists after disconnect")
	}

	time.Sleep(100 * time.Millisecond)
	if _, err := os.Stat(workDir); !os.IsNotExist(err) {
		t.Errorf("workDir %s still exists after disconnect", workDir)
	}
}

func TestCustomEngineDisconnectNotFound(t *testing.T) {
	e := NewCustomEngine()
	ctx := context.Background()
	err := e.Disconnect(ctx, "nonexistent-node")
	if err == nil {
		t.Error("Disconnect should fail for nonexistent node")
	}
}

func TestCustomEngineExec(t *testing.T) {
	e := NewCustomEngine()
	ctx := context.Background()

	creds := Credentials{
		CustomScript: "#!/bin/bash\nexport CUSTOM_VAR='from_script'\n",
		CustomEnv:    map[string]string{"ENV_VAR": "from_env"},
	}
	node, err := e.Connect(ctx, creds)
	if err != nil {
		t.Fatalf("Connect failed: %v", err)
	}
	defer e.Disconnect(ctx, node.ID)

	result, err := e.Exec(ctx, node.ID, "echo 'Hello World'", 5*time.Second)
	if err != nil {
		t.Fatalf("Exec failed: %v", err)
	}
	if result.ExitCode != 0 {
		t.Errorf("ExitCode = %d, want 0", result.ExitCode)
	}
	if result.Stdout == "" && result.Stderr == "" {
		t.Error("both Stdout and Stderr are empty — expected some output")
	}
	if result.DurationMs <= 0 {
		t.Error("DurationMs should be > 0")
	}
}

func TestCustomEngineExecFailure(t *testing.T) {
	e := NewCustomEngine()
	ctx := context.Background()
	creds := Credentials{CustomScript: "#!/bin/bash\necho 'test'\n"}
	node, err := e.Connect(ctx, creds)
	if err != nil {
		t.Fatalf("Connect failed: %v", err)
	}
	defer e.Disconnect(ctx, node.ID)

	result, err := e.Exec(ctx, node.ID, "exit 42", 5*time.Second)
	if err != nil {
		t.Fatalf("Exec failed: %v", err)
	}
	if result.ExitCode != 42 {
		if detectShell() == "cmd.exe" {
			t.Logf("Windows cmd.exe: 'exit 42' doesn't work the same way, got exit code %d", result.ExitCode)
		} else {
			t.Errorf("ExitCode = %d, want 42", result.ExitCode)
		}
	}
}

func TestCustomEngineExecNotFound(t *testing.T) {
	e := NewCustomEngine()
	ctx := context.Background()
	_, err := e.Exec(ctx, "nonexistent", "echo test", 5*time.Second)
	if err == nil {
		t.Error("Exec should fail for nonexistent node")
	}
}

func TestCustomEngineStatus(t *testing.T) {
	e := NewCustomEngine()
	ctx := context.Background()
	creds := Credentials{CustomScript: "#!/bin/bash\necho 'test'\n"}
	node, err := e.Connect(ctx, creds)
	if err != nil {
		t.Fatalf("Connect failed: %v", err)
	}
	defer e.Disconnect(ctx, node.ID)

	status, err := e.Status(ctx, node.ID)
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	if status != StatusConnected {
		t.Errorf("Status = %v, want %v", status, StatusConnected)
	}
}

func TestCustomEngineListNodes(t *testing.T) {
	e := NewCustomEngine()
	ctx := context.Background()

	nodes, err := e.ListNodes(ctx)
	if err != nil {
		t.Fatalf("ListNodes failed: %v", err)
	}
	if len(nodes) != 0 {
		t.Errorf("ListNodes returned %d nodes, want 0", len(nodes))
	}

	creds1 := Credentials{CustomScript: "#!/bin/bash\necho 'node1'\n"}
	node1, err := e.Connect(ctx, creds1)
	if err != nil {
		t.Fatalf("Connect node1 failed: %v", err)
	}
	defer e.Disconnect(ctx, node1.ID)

	creds2 := Credentials{CustomScript: "#!/bin/bash\necho 'node2'\n"}
	node2, err := e.Connect(ctx, creds2)
	if err != nil {
		t.Fatalf("Connect node2 failed: %v", err)
	}
	defer e.Disconnect(ctx, node2.ID)

	nodes, err = e.ListNodes(ctx)
	if err != nil {
		t.Fatalf("ListNodes failed: %v", err)
	}
	if len(nodes) != 2 {
		t.Errorf("ListNodes returned %d nodes, want 2", len(nodes))
	}
}

func TestCustomEngineGetNode(t *testing.T) {
	e := NewCustomEngine()
	ctx := context.Background()
	creds := Credentials{CustomScript: "#!/bin/bash\necho 'test'\n"}
	node, err := e.Connect(ctx, creds)
	if err != nil {
		t.Fatalf("Connect failed: %v", err)
	}
	defer e.Disconnect(ctx, node.ID)

	retrieved, err := e.GetNode(ctx, node.ID)
	if err != nil {
		t.Fatalf("GetNode failed: %v", err)
	}
	if retrieved.ID != node.ID {
		t.Errorf("GetNode ID = %q, want %q", retrieved.ID, node.ID)
	}

	_, err = e.GetNode(ctx, "nonexistent")
	if err == nil {
		t.Error("GetNode should fail for nonexistent node")
	}
}

func TestDetectShell(t *testing.T) {
	shell := detectShell()
	if shell == "" {
		t.Error("detectShell returned empty string")
	}
}
