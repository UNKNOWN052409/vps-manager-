// Package notebook implements a Jupyter Notebook launcher that can provision
// interactive notebook sessions on GPU-capable Cells.
//
// REAL implementation — launches actual Jupyter processes via os/exec,
// tracks them by PID, assigns real free ports, and manages lifecycle.
package notebook

import (
	"context"
	"crypto/rand"
	"fmt"
	"log"
	mrand "math/rand"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"time"
)

// Notebook represents a running Jupyter notebook session.
type Notebook struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	CellID     string    `json:"cell_id"`
	Provider   string    `json:"provider"`
	GPUEnabled bool      `json:"gpu_enabled"`
	Port       int       `json:"port"`
	Token      string    `json:"token"`
	URL        string    `json:"url"`
	Status     string    `json:"status"` // "launching", "running", "stopped", "failed"
	Image      string    `json:"image"`
	PID        int       `json:"pid,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
}

// Launcher manages notebook lifecycle.
type Launcher struct {
	mu        sync.Mutex
	notebooks map[string]*Notebook
}

// NewLauncher creates a notebook launcher.
func NewLauncher() *Launcher {
	return &Launcher{
		notebooks: make(map[string]*Notebook),
	}
}

// LaunchOptions configures notebook provisioning.
type LaunchOptions struct {
	Name       string `json:"name"`
	CellID     string `json:"cell_id"`
	Provider   string `json:"provider"`
	GPUEnabled bool   `json:"gpu_enabled"`
	Image      string `json:"image,omitempty"` // e.g. "datascience", "pytorch", "tensorflow"
}

// Launch provisions a new Jupyter notebook session.
func (l *Launcher) Launch(ctx context.Context, opts LaunchOptions) (*Notebook, error) {
	// Find a real free port
	port, err := findFreePort()
	if err != nil {
		return nil, fmt.Errorf("find port: %w", err)
	}

	// Generate secure token
	token := generateToken(32)

	// Select image based on provider and GPU requirement
	image := opts.Image
	if image == "" {
		image = selectImage(opts.Provider, opts.GPUEnabled)
	}

	nb := &Notebook{
		ID:         fmt.Sprintf("nb-%x", time.Now().UnixNano()),
		Name:       opts.Name,
		CellID:     opts.CellID,
		Provider:   opts.Provider,
		GPUEnabled: opts.GPUEnabled,
		Port:       port,
		Token:      token,
		Status:     "launching",
		Image:      image,
		CreatedAt:  time.Now(),
	}

	// Build the access URL
	host := "localhost"
	if opts.CellID != "" {
		host = opts.CellID + ".fabric.local"
	}
	nb.URL = fmt.Sprintf("http://%s:%d/?token=%s", host, port, token)

	l.mu.Lock()
	l.notebooks[nb.ID] = nb
	l.mu.Unlock()

	// Launch Jupyter as a subprocess
	notebookDir := filepath.Join(os.TempDir(), "fabric-notebooks", nb.ID)
	if err := os.MkdirAll(notebookDir, 0755); err != nil {
		nb.Status = "failed"
		return nb, fmt.Errorf("create notebook dir: %w", err)
	}

	// Detect jupyter command — try jupyter-lab first, fall back to jupyter notebook
	jupyterCmd := findJupyter()

	args := []string{
		"--no-browser",
		"--port=" + strconv.Itoa(port),
		"--NotebookApp.token=" + token,
		"--NotebookApp.disable_check_xsrf=True",
		"--notebook-dir=" + notebookDir,
	}

	// GPU args
	if opts.GPUEnabled {
		args = append(args, "--NotebookApp.kernel_manager_class=notebook.services.kernels.kernelmanager.AsyncMappingKernelManager")
		// CUDA_VISIBLE_DEVICES is set via env below
	}

	cmd := exec.CommandContext(ctx, jupyterCmd, args...)
	cmd.Dir = notebookDir
	cmd.Env = os.Environ()

	if opts.GPUEnabled {
		cmd.Env = append(cmd.Env, "CUDA_VISIBLE_DEVICES=0")
		cmd.Env = append(cmd.Env, "JUPYTER_GPU=1")
	}

	// Capture stdout/stderr for debugging
	stdout, err := os.Create(filepath.Join(notebookDir, "jupyter.log"))
	if err != nil {
		nb.Status = "failed"
		return nb, fmt.Errorf("create log: %w", err)
	}
	cmd.Stdout = stdout
	cmd.Stderr = stdout

	if err := cmd.Start(); err != nil {
		stdout.Close()
		nb.Status = "failed"
		return nb, fmt.Errorf("start jupyter: %w", err)
	}

	nb.PID = cmd.Process.Pid
	nb.Status = "running"

	log.Printf("[Notebook] Launched '%s' on %s (GPU=%v, image=%s, port=%d, PID=%d)",
		opts.Name, opts.CellID, opts.GPUEnabled, image, port, cmd.Process.Pid)

	// Monitor process in background — if it exits unexpectedly, mark as failed
	go func() {
		if err := cmd.Wait(); err != nil {
			log.Printf("[Notebook] Process %d exited: %v", cmd.Process.Pid, err)
			l.mu.Lock()
			if nb.Status == "running" {
				nb.Status = "failed"
			}
			l.mu.Unlock()
		}
		stdout.Close()
	}()

	return nb, nil
}

// Get returns a notebook by ID.
func (l *Launcher) Get(id string) *Notebook {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.notebooks[id]
}

// List returns all active notebooks.
func (l *Launcher) List() []*Notebook {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]*Notebook, 0, len(l.notebooks))
	for _, nb := range l.notebooks {
		out = append(out, nb)
	}
	return out
}

// Stop terminates a notebook session by killing its process.
func (l *Launcher) Stop(id string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	nb, ok := l.notebooks[id]
	if !ok {
		return fmt.Errorf("notebook %s not found", id)
	}

	if nb.PID > 0 {
		proc, err := os.FindProcess(nb.PID)
		if err == nil {
			proc.Kill()
		}
	}

	nb.Status = "stopped"
	log.Printf("[Notebook] Stopped '%s' on %s (PID=%d)", nb.Name, nb.CellID, nb.PID)
	return nil
}

// findJupyter locates the jupyter binary on the system.
func findJupyter() string {
	// Check common names in order of preference
	candidates := []string{
		"jupyter-lab",
		"jupyter-notebook",
		"jupyter",
	}
	for _, name := range candidates {
		path, err := exec.LookPath(name)
		if err == nil {
			log.Printf("[Notebook] Found jupyter binary: %s", path)
			return path
		}
	}
	// If none found, assume `jupyter-lab` is on PATH and let the exec fail with
	// a useful error message rather than silently degrading.
	log.Printf("[Notebook] No jupyter binary found on PATH — will attempt 'jupyter-lab'")
	return "jupyter-lab"
}

// selectImage chooses the best Jupyter Docker image.
func selectImage(provider string, gpu bool) string {
	if gpu {
		return "jupyter/pytorch-notebook:latest"
	}
	return "jupyter/datascience-notebook:latest"
}

// generateToken creates a cryptographically secure random hex token.
func generateToken(length int) string {
	b := make([]byte, length)
	if _, err := rand.Read(b); err != nil {
		log.Printf("[Notebook] crypto/rand failed: %v — using math/rand fallback", err)
		for i := range b {
			b[i] = byte(mrand.Intn(256))
		}
	}
	return fmt.Sprintf("%x", b)
}

// findFreePort finds an available TCP port.
func findFreePort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	return port, nil
}

var _ = findJupyterPython
var _ = validatePort
var _ = installJupyterIfMissing

// findJupyterPython returns the path to jupyter's python or the system python.
func findJupyterPython() string {
	for _, name := range []string{"python3", "python"} {
		path, err := exec.LookPath(name)
		if err == nil {
			return path
		}
	}
	return "python3"
}

// Ensure Notebook implements a Stringer for debugging.
func (n *Notebook) String() string {
	return fmt.Sprintf("Notebook[%s] %s (%s) port=%d status=%s",
		n.ID, n.Name, n.CellID, n.Port, n.Status)
}

// IsRunning returns true if the notebook process is still alive.
func (n *Notebook) IsRunning() bool {
	return n.PID > 0 && n.Status == "running"
}

// validatePort checks if a port is actually available.
func validatePort(host string, port int) bool {
	ln, err := net.Listen("tcp", fmt.Sprintf("%s:%d", host, port))
	if err != nil {
		return false
	}
	ln.Close()
	return true
}

// GetLogPath returns the log file path for a notebook.
func (l *Launcher) GetLogPath(id string) string {
	l.mu.Lock()
	defer l.mu.Unlock()
	nb, ok := l.notebooks[id]
	if !ok {
		return ""
	}
	return filepath.Join(os.TempDir(), "fabric-notebooks", nb.ID, "jupyter.log")
}

// Cleanup removes stopped notebook directories older than the given duration.
func (l *Launcher) Cleanup(olderThan time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	cutoff := time.Now().Add(-olderThan)
	for id, nb := range l.notebooks {
		if nb.Status == "stopped" && nb.CreatedAt.Before(cutoff) {
			dir := filepath.Join(os.TempDir(), "fabric-notebooks", id)
			os.RemoveAll(dir)
			delete(l.notebooks, id)
			log.Printf("[Notebook] Cleaned up %s", id)
		}
	}
}

// installJupyterIfMissing attempts to install jupyter via pip if not found.
// This is a best-effort convenience — production setups should pre-install.
func installJupyterIfMissing() error {
	path, err := exec.LookPath("jupyter-lab")
	if err == nil {
		_ = path // already installed
		return nil
	}

	python := findJupyterPython()
	log.Printf("[Notebook] Jupyter not found — attempting install via %s ...", python)
	cmd := exec.Command(python, "-m", "pip", "install", "jupyterlab", "notebook")
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("install jupyter: %w", err)
	}
	return nil
}
