package notebook

import (
	"testing"
)

func TestLauncherInitialState(t *testing.T) {
	l := NewLauncher()
	if l == nil {
		t.Fatal("NewLauncher() returned nil")
	}
	notebooks := l.List()
	if len(notebooks) != 0 {
		t.Errorf("expected 0 notebooks, got %d", len(notebooks))
	}
}

func TestLauncherGet_NotFound(t *testing.T) {
	l := NewLauncher()
	nb := l.Get("nonexistent")
	if nb != nil {
		t.Errorf("expected nil for nonexistent notebook, got %v", nb)
	}
}

func TestNotebookIsRunning(t *testing.T) {
	nb := &Notebook{ID: "test", Status: "running", PID: 12345}
	if !nb.IsRunning() {
		t.Error("expected IsRunning() = true for running notebook with PID")
	}
	nb2 := &Notebook{ID: "test2", Status: "running", PID: 0}
	if nb2.IsRunning() {
		t.Error("expected IsRunning() = false for running status but no PID")
	}
	nb3 := &Notebook{ID: "test3", Status: "failed", PID: 12345}
	if nb3.IsRunning() {
		t.Error("expected IsRunning() = false for failed status")
	}
}

func TestNotebookString(t *testing.T) {
	nb := &Notebook{ID: "nb-1", Name: "test-notebook", Status: "running"}
	s := nb.String()
	if s == "" {
		t.Error("expected non-empty String()")
	}
}

func TestFindJupyter(t *testing.T) {
	// Should not panic
	cmd := findJupyter()
	_ = cmd
}

func TestGenerateToken(t *testing.T) {
	token := generateToken(8) // 8 bytes = 16 hex chars
	if len(token) != 16 {
		t.Errorf("expected token length 16 (8 bytes hex-encoded), got %d", len(token))
	}
	token2 := generateToken(16) // 16 bytes = 32 hex chars
	if len(token2) != 32 {
		t.Errorf("expected token length 32 (16 bytes hex-encoded), got %d", len(token2))
	}
	// Tokens should be unique
	if token == token2 {
		t.Error("expected different tokens")
	}
}

func TestFindFreePort(t *testing.T) {
	port, err := findFreePort()
	if err != nil {
		t.Fatalf("findFreePort failed: %v", err)
	}
	if port <= 0 || port > 65535 {
		t.Errorf("expected valid port, got %d", port)
	}
}

func TestNotebookFields(t *testing.T) {
	nb := &Notebook{
		ID:     "nb-test",
		Name:   "my-notebook",
		Status: "running",
		URL:    "http://localhost:8888",
		Token:  "abc123",
		PID:    12345,
	}
	if nb.ID != "nb-test" {
		t.Errorf("ID = %q, want %q", nb.ID, "nb-test")
	}
	if nb.URL != "http://localhost:8888" {
		t.Errorf("URL = %q, want %q", nb.URL, "http://localhost:8888")
	}
	if nb.PID != 12345 {
		t.Errorf("PID = %d, want 12345", nb.PID)
	}
}

func TestLaunchOptions(t *testing.T) {
	opts := LaunchOptions{
		Name:       "test",
		Provider:   "docker",
		GPUEnabled: true,
		Image:      "ubuntu:22.04",
	}
	if opts.Name != "test" {
		t.Errorf("Name = %q, want %q", opts.Name, "test")
	}
	if !opts.GPUEnabled {
		t.Error("expected GPUEnabled = true")
	}
}

func TestSelectImage(t *testing.T) {
	img := selectImage("docker", false)
	if img == "" {
		t.Error("expected non-empty image")
	}
	imgGPU := selectImage("docker", true)
	if imgGPU == "" {
		t.Error("expected non-empty GPU image")
	}
}
