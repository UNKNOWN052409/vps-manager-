package deca

import (
	"context"
	"strings"
	"testing"
)

func TestNewSandboxEngine(t *testing.T) {
	e := NewSandboxEngine()
	if e == nil {
		t.Fatal("NewSandboxEngine returned nil")
	}
	if e.nodes == nil {
		t.Error("nodes map not initialized")
	}
	if e.Type() != EngineSandbox {
		t.Errorf("Type() = %v, want %v", e.Type(), EngineSandbox)
	}
	if e.Name() != "gVisor Sandbox" {
		t.Errorf("Name() = %q, want %q", e.Name(), "gVisor Sandbox")
	}
}

func TestSandboxEngineCapabilities(t *testing.T) {
	e := NewSandboxEngine()
	caps := e.Capabilities()

	if !caps.SupportsExec {
		t.Error("should support exec")
	}
	if !caps.SupportsTunnel {
		t.Error("should support tunnel")
	}
	if caps.SupportsGPU {
		t.Error("should not support GPU")
	}
	if caps.SupportsPersistent {
		t.Error("should not support persistent")
	}
	if caps.MaxConcurrent != 5 {
		t.Errorf("MaxConcurrent = %d, want 5", caps.MaxConcurrent)
	}
	if caps.NeedsBinaryDeploy {
		t.Error("should not need binary deploy")
	}
}

func TestSandboxEngineConnect(t *testing.T) {
	e := NewSandboxEngine()
	ctx := context.Background()

	creds := Credentials{
		SandboxImage: "alpine:latest",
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
	if !strings.HasPrefix(node.ID, "sandbox-") {
		t.Errorf("node ID = %q, should start with 'sandbox-'", node.ID)
	}
	if node.Engine != EngineSandbox {
		t.Errorf("node.Engine = %v, want %v", node.Engine, EngineSandbox)
	}
	if node.Status != StatusConnected {
		t.Errorf("node.Status = %v, want %v", node.Status, StatusConnected)
	}
	if node.Provider != "sandbox" {
		t.Errorf("node.Provider = %q, want %q", node.Provider, "sandbox")
	}
	if node.Metadata["image"] != "alpine:latest" {
		t.Errorf("image in metadata = %q, want 'alpine:latest'", node.Metadata["image"])
	}

	runtime := e.detectRuntime()
	if node.Metadata["runtime"] != runtime {
		t.Errorf("runtime in metadata = %q, want %q", node.Metadata["runtime"], runtime)
	}

	e.mu.RLock()
	cn, ok := e.nodes[node.ID]
	e.mu.RUnlock()
	if !ok {
		t.Fatal("node not found in engine registry")
	}
	if cn.image != "alpine:latest" {
		t.Errorf("cn.image = %q, want 'alpine:latest'", cn.image)
	}
	if cn.status != StatusConnected {
		t.Errorf("cn.status = %v, want %v", cn.status, StatusConnected)
	}

	e.Disconnect(ctx, node.ID)
}

func TestSandboxEngineConnectDefaultImage(t *testing.T) {
	e := NewSandboxEngine()
	ctx := context.Background()

	creds := Credentials{} // No image specified — should use default "ubuntu:22.04"
	node, err := e.Connect(ctx, creds)
	if err != nil {
		t.Fatalf("Connect failed: %v", err)
	}
	if node.Metadata["image"] != "ubuntu:22.04" {
		t.Errorf("default image = %q, want 'ubuntu:22.04'", node.Metadata["image"])
	}

	e.Disconnect(ctx, node.ID)
}

func TestSandboxEngineDisconnect(t *testing.T) {
	e := NewSandboxEngine()
	ctx := context.Background()

	creds := Credentials{SandboxImage: "ubuntu:22.04"}
	node, err := e.Connect(ctx, creds)
	if err != nil {
		t.Fatalf("Connect failed: %v", err)
	}

	// Verify node exists before disconnect
	e.mu.RLock()
	_, ok := e.nodes[node.ID]
	e.mu.RUnlock()
	if !ok {
		t.Fatal("node not found after connect")
	}

	// Disconnect
	err = e.Disconnect(ctx, node.ID)
	if err != nil {
		t.Errorf("Disconnect failed: %v", err)
	}

	// Verify node removed
	e.mu.RLock()
	_, ok = e.nodes[node.ID]
	e.mu.RUnlock()
	if ok {
		t.Error("node still exists after disconnect")
	}
}

func TestSandboxEngineDisconnectNotFound(t *testing.T) {
	e := NewSandboxEngine()
	ctx := context.Background()
	err := e.Disconnect(ctx, "nonexistent-node")
	if err == nil {
		t.Error("Disconnect should fail for nonexistent node")
	}
	if err != nil && !strings.Contains(err.Error(), "not found") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestSandboxEngineExecNotFound(t *testing.T) {
	e := NewSandboxEngine()
	ctx := context.Background()

	_, err := e.Exec(ctx, "nonexistent", "echo test", 0)
	if err == nil {
		t.Error("Exec should fail for nonexistent node")
	}
	if err != nil && !strings.Contains(err.Error(), "not found") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestSandboxEngineStatus(t *testing.T) {
	e := NewSandboxEngine()
	ctx := context.Background()

	creds := Credentials{SandboxImage: "ubuntu:22.04"}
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

	// Disconnect and verify status changes
	e.Disconnect(ctx, node.ID)
	status, err = e.Status(ctx, node.ID)
	if err == nil {
		t.Error("Status should fail for disconnected node")
	}
}

func TestSandboxEngineStatusNotFound(t *testing.T) {
	e := NewSandboxEngine()
	ctx := context.Background()

	status, err := e.Status(ctx, "nonexistent")
	if err == nil {
		t.Error("Status should fail for nonexistent node")
	}
	if status != StatusDisconnected {
		t.Errorf("Status = %v, want %v", status, StatusDisconnected)
	}
}

func TestSandboxEngineListNodes(t *testing.T) {
	e := NewSandboxEngine()
	ctx := context.Background()

	// Initially empty
	nodes, err := e.ListNodes(ctx)
	if err != nil {
		t.Fatalf("ListNodes failed: %v", err)
	}
	if len(nodes) != 0 {
		t.Errorf("ListNodes returned %d nodes, want 0", len(nodes))
	}

	// Connect two nodes
	creds1 := Credentials{SandboxImage: "image1"}
	node1, err := e.Connect(ctx, creds1)
	if err != nil {
		t.Fatalf("Connect node1 failed: %v", err)
	}
	defer e.Disconnect(ctx, node1.ID)

	creds2 := Credentials{SandboxImage: "image2"}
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

	ids := make(map[string]bool)
	for _, n := range nodes {
		ids[n.ID] = true
	}
	if !ids[node1.ID] {
		t.Errorf("node1 %s not in list", node1.ID)
	}
	if !ids[node2.ID] {
		t.Errorf("node2 %s not in list", node2.ID)
	}
}

func TestSandboxEngineGetNode(t *testing.T) {
	e := NewSandboxEngine()
	ctx := context.Background()

	creds := Credentials{SandboxImage: "ubuntu:22.04"}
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

	// Get nonexistent
	_, err = e.GetNode(ctx, "nonexistent")
	if err == nil {
		t.Error("GetNode should fail for nonexistent node")
	}
}

func TestSandboxEngineDetectRuntime(t *testing.T) {
	e := NewSandboxEngine()
	runtime := e.detectRuntime()

	if runtime == "" {
		t.Error("detectRuntime returned empty string")
	}

	valid := []string{"runsc", "docker", "basic"}
	found := false
	for _, v := range valid {
		if runtime == v {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("detectRuntime returned %q, expected one of %v", runtime, valid)
	}

	// Verify bin is set for runsc
	if runtime == "runsc" && e.bin != "runsc" {
		t.Errorf("e.bin = %q, want 'runsc'", e.bin)
	}
}

func TestSandboxEngineDisconnectCleansNode(t *testing.T) {
	e := NewSandboxEngine()
	ctx := context.Background()

	creds := Credentials{SandboxImage: "ubuntu:22.04"}
	node, err := e.Connect(ctx, creds)
	if err != nil {
		t.Fatalf("Connect failed: %v", err)
	}

	e.mu.RLock()
	cn := e.nodes[node.ID]
	e.mu.RUnlock()

	sandboxID := cn.sandboxID
	if sandboxID == "" {
		t.Error("sandboxID should not be empty after connect")
	}

	err = e.Disconnect(ctx, node.ID)
	if err != nil {
		t.Fatalf("Disconnect failed: %v", err)
	}

	// Node should be removed from map
	e.mu.RLock()
	_, exists := e.nodes[node.ID]
	e.mu.RUnlock()
	if exists {
		t.Error("node should be removed from nodes map after disconnect")
	}
}
