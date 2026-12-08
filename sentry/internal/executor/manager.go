// Package executor provides a real process execution engine.
package executor

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/omega-vps/sentry/internal/audit"
)

// ManagerImpl implements Manager with real process execution.
type ManagerImpl struct {
	mu          sync.RWMutex
	processes   map[int]*Process
	osProcesses map[int]*os.Process // OS process handle, keyed by managed PID
	output      map[int]*outputRing // retained async output, keyed by managed ID
	nextPID     atomic.Int64
	watchers    []func(ProcessEvent)
	shell       string
	auditLog    audit.Logger
	wg          sync.WaitGroup
}

// NewManager creates a process execution manager.
func NewManager(shellDetector ShellDetector) *ManagerImpl {
	sh := "sh"
	if shellDetector != nil {
		sh = shellDetector.Shell()
	}
	return &ManagerImpl{
		processes:   make(map[int]*Process),
		osProcesses: make(map[int]*os.Process),
		output:      make(map[int]*outputRing),
		shell:       sh,
	}
}

// Execute runs a command synchronously and returns output.
func (m *ManagerImpl) Execute(ctx context.Context, command string, args []string) (*Result, error) {
	result, err := m.ExecuteWithEnv(ctx, command, args, nil)
	resultStr := "success"
	if err != nil || (result != nil && !result.Success) {
		resultStr = "failure"
	}
	if result != nil {
		m.logAudit(ctx, "execute", command+" "+strings.Join(args, " "), resultStr, err,
			"exit_code", fmt.Sprintf("%d", result.ExitCode))
	}
	return result, err
}

// ExecuteWithEnv runs a command with custom environment variables.
// A failure to start (e.g. command not found) is a failed result, not a
// successful zero-exit run.
func (m *ManagerImpl) ExecuteWithEnv(ctx context.Context, command string, args []string, env map[string]string) (*Result, error) {
	cmd := exec.CommandContext(ctx, command, args...)
	cmd.Env = os.Environ()
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}

	output, err := cmd.CombinedOutput()
	exitCode := 0
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			exitCode = exitErr.ExitCode()
		} else {
			// Start failure — the command never ran. Surface it in both the
			// error and the result so callers cannot mistake it for success.
			startErr := fmt.Errorf("executor: run %q: %w", command, err)
			return &Result{
				Stdout:   string(output),
				Stderr:   err.Error(),
				ExitCode: -1,
				Success:  false,
			}, startErr
		}
	}

	return &Result{
		Stdout:   string(output),
		Stderr:   string(output), // CombinedOutput captures both; stored in Stdout for backward compat
		ExitCode: exitCode,
		Success:  exitCode == 0,
	}, nil
}

// outputRing is a bounded byte buffer retaining the most recent process
// output. Writes beyond capacity overwrite the oldest data so a chatty
// process can never exhaust agent memory.
type outputRing struct {
	mu  sync.Mutex
	buf []byte
	max int
}

func (r *outputRing) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(p) >= r.max {
		r.buf = append(r.buf[:0], p[len(p)-r.max:]...)
		return len(p), nil
	}
	room := r.max - len(r.buf)
	if len(p) > room {
		drop := len(p) - room
		r.buf = append(r.buf[:0], r.buf[drop:]...)
	}
	r.buf = append(r.buf, p...)
	return len(p), nil
}

func (r *outputRing) snapshot() []byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]byte, len(r.buf))
	copy(out, r.buf)
	return out
}

// maxProcessOutput is the per-process retained output bound.
const maxProcessOutput = 64 * 1024

// ExecuteAsync starts a process in the background and captures its combined
// output into a bounded 64KiB ring retained for later inspection.
// The returned launch snapshot is independent of subsequent process updates.
func (m *ManagerImpl) ExecuteAsync(ctx context.Context, command string, args []string) (*Process, error) {
	pid := int(m.nextPID.Add(1))
	m.logAudit(ctx, "start", command+" "+strings.Join(args, " "), "success", nil,
		"pid", fmt.Sprintf("%d", pid))

	cmd := exec.CommandContext(ctx, command, args...)

	// Capture combined output through pipes instead of discarding it.
	// cmd.Wait closes the pipes after they hit EOF; drain both concurrently.
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("executor: stdout pipe: %w", err)
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		return nil, fmt.Errorf("executor: stderr pipe: %w", err)
	}

	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("executor: start: %w", err)
	}

	proc := &Process{
		ID:        pid,
		Command:   strings.Join(append([]string{command}, args...), " "),
		PID:       cmd.Process.Pid,
		StartedAt: time.Now(),
		State:     ProcessRunning,
	}

	// Copy before publishing proc: the monitor may update it as soon as it starts.
	launch := snapshotProcess(proc)
	ring := &outputRing{max: maxProcessOutput}
	m.mu.Lock()
	m.processes[pid] = proc
	m.output[pid] = ring
	m.osProcesses[cmd.Process.Pid] = cmd.Process
	m.mu.Unlock()

	// Drain both pipes, then Wait. Wait blocks until the pipes are closed
	// by the process exiting, so the copy goroutines finish first.
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		defer func() {
			if r := recover(); r != nil {
				slog.Error("[Executor] Panic in process monitor", "pid", pid, "panic", r)
			}
		}()

		var pwg sync.WaitGroup
		pwg.Add(2)
		go func() {
			defer pwg.Done()
			_, _ = io.Copy(ring, stdoutPipe)
		}()
		go func() {
			defer pwg.Done()
			_, _ = io.Copy(ring, stderrPipe)
		}()
		pwg.Wait()

		err := cmd.Wait()
		exitCode := 0
		if err != nil {
			if exitErr, ok := err.(*exec.ExitError); ok {
				exitCode = exitErr.ExitCode()
			}
		}

		m.mu.Lock()
		if p, ok := m.processes[pid]; ok {
			p.State = ProcessExited
			p.ExitCode = exitCode
		}
		m.mu.Unlock()

		m.emitEvent(ProcessEvent{
			PID:      cmd.Process.Pid,
			State:    ProcessExited,
			ExitCode: exitCode,
		})
	}()

	m.emitEvent(ProcessEvent{
		PID:   cmd.Process.Pid,
		State: ProcessRunning,
	})

	return launch, nil
}

// GetOutput returns the retained combined output of an async process.
func (m *ManagerImpl) GetOutput(id int) ([]byte, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ring, ok := m.output[id]
	if !ok {
		return nil, false
	}
	return ring.snapshot(), true
}

// Shell runs a command through the system shell.
// WARNING: Shell() now splits the script into argv to prevent shell injection.
// Pipes, redirects, and variable expansion are NOT supported.
// Use UnsafeShell() for legacy shell feature support.
func (m *ManagerImpl) Shell(ctx context.Context, script string) (*Result, error) {
	args := strings.Fields(script)
	if len(args) == 0 {
		return nil, fmt.Errorf("executor: shell: empty script")
	}
	return m.Execute(ctx, args[0], args[1:])
}

// UnsafeShell runs a script through the system shell with full shell feature
// support (pipes, redirects, variable expansion).
func (m *ManagerImpl) UnsafeShell(ctx context.Context, script string) (*Result, error) {
	var shell string
	if runtime.GOOS == "windows" {
		shell = "cmd"
		return m.Execute(ctx, shell, []string{"/c", script})
	}

	shell = m.shell
	if shell == "" {
		shell = "sh"
	}

	cmd := exec.CommandContext(ctx, shell, "-c", script)
	output, err := cmd.CombinedOutput()
	exitCode := 0
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			exitCode = exitErr.ExitCode()
		}
	}

	return &Result{
		Stdout:   string(output),
		ExitCode: exitCode,
		Success:  exitCode == 0,
	}, nil
}

// signalForName maps a signal name to the platform signal value. Unix-only
// signals are resolved by signalForNameUnix (see signals_unix.go); on
// Windows the OS only supports Kill semantics.
func signalForName(name string) (os.Signal, bool) {
	switch strings.ToUpper(strings.TrimSpace(name)) {
	case "SIGKILL", "KILL", "9":
		return syscall.SIGKILL, true
	case "SIGTERM", "TERM", "15":
		return syscall.SIGTERM, true
	case "SIGINT", "INT", "2":
		return syscall.SIGINT, true
	case "SIGHUP", "HUP", "1":
		return syscall.SIGHUP, true
	default:
		return signalForNameUnix(name)
	}
}

// Signal sends a signal to a process. On Windows the OS only supports
// terminate (Kill); requesting any other signal returns an explicit error
// instead of silently killing.
func (m *ManagerImpl) Signal(pid int, signal string) error {
	m.mu.RLock()
	proc, ok := m.osProcesses[pid]
	m.mu.RUnlock()
	if !ok {
		m.logAudit(context.Background(), "signal", fmt.Sprintf("pid=%d,signal=%s", pid, signal), "failure", fmt.Errorf("process not found"))
		return fmt.Errorf("executor: signal: process %d not found", pid)
	}

	sig, known := signalForName(signal)
	if !known {
		m.logAudit(context.Background(), "signal", fmt.Sprintf("pid=%d,signal=%s", pid, signal), "failure", fmt.Errorf("unknown signal"))
		return fmt.Errorf("executor: signal: unknown signal %q", signal)
	}
	if runtime.GOOS == "windows" && sig != syscall.SIGKILL {
		m.logAudit(context.Background(), "signal", fmt.Sprintf("pid=%d,signal=%s", pid, signal), "failure", fmt.Errorf("unsupported on windows"))
		return fmt.Errorf("executor: signal %q not supported on windows (only SIGKILL)", signal)
	}

	m.logAudit(context.Background(), "signal", fmt.Sprintf("pid=%d,signal=%s", pid, signal), "success", nil)
	return proc.Signal(sig)
}

// Kill terminates a process.
func (m *ManagerImpl) Kill(pid int) error {
	m.mu.RLock()
	proc, ok := m.osProcesses[pid]
	m.mu.RUnlock()
	if !ok {
		m.logAudit(context.Background(), "kill", fmt.Sprintf("pid=%d", pid), "failure", fmt.Errorf("process not found"))
		return fmt.Errorf("executor: kill: process %d not found", pid)
	}
	m.logAudit(context.Background(), "kill", fmt.Sprintf("pid=%d", pid), "success", nil)
	return proc.Kill()
}

// snapshotProcess copies a process while its owner is locked, or before publication.
func snapshotProcess(p *Process) *Process {
	if p == nil {
		return nil
	}
	snapshot := *p
	return &snapshot
}

// List returns independent snapshots of all tracked processes.
func (m *ManagerImpl) List() []*Process {
	m.mu.RLock()
	defer m.mu.RUnlock()

	out := make([]*Process, 0, len(m.processes))
	for _, p := range m.processes {
		out = append(out, snapshotProcess(p))
	}
	return out
}

// GetProcess returns an independent process snapshot by ID.
func (m *ManagerImpl) GetProcess(id int) (*Process, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	p, ok := m.processes[id]
	return snapshotProcess(p), ok
}

// SetAuditLogger sets the audit logger for this executor.
func (m *ManagerImpl) SetAuditLogger(l audit.Logger) {
	m.auditLog = l
}

func (m *ManagerImpl) logAudit(ctx context.Context, action, resource, result string, err error, meta ...string) {
	if m.auditLog == nil {
		return
	}
	sev := audit.SeverityInfo
	if result == "failure" || err != nil {
		sev = audit.SeverityWarning
	}
	m.auditLog.Logf(ctx, audit.CategoryExecutor, sev, "", action, resource, result, err, meta...)
}

// Watch registers a callback for process events.
func (m *ManagerImpl) Watch(fn func(ProcessEvent)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.watchers = append(m.watchers, fn)
}

func (m *ManagerImpl) emitEvent(e ProcessEvent) {
	m.mu.RLock()
	watchers := make([]func(ProcessEvent), len(m.watchers))
	copy(watchers, m.watchers)
	m.mu.RUnlock()

	for _, fn := range watchers {
		fn(e)
	}
}

// ── ShellDetector ──

// OSShellDetector detects the system shell based on the OS.
type OSShellDetector struct{}

func (d *OSShellDetector) Shell() string {
	if runtime.GOOS == "windows" {
		return "cmd"
	}
	// Check for common shells
	for _, sh := range []string{"/bin/bash", "/bin/sh", "/bin/dash"} {
		if _, err := os.Stat(sh); err == nil {
			return sh
		}
	}
	return "/bin/sh"
}

func (d *OSShellDetector) IsWindows() bool {
	return runtime.GOOS == "windows"
}

// ── PtyHandler (minimal) ──

// SimplePtyHandler implements minimal PTY support.
type SimplePtyHandler struct {
	mu   sync.RWMutex
	ptys map[int]*simplePty
}

type simplePty struct {
	processID int
	stdin     io.WriteCloser
	stdout    io.ReadCloser
}

func NewSimplePtyHandler() *SimplePtyHandler {
	return &SimplePtyHandler{
		ptys: make(map[int]*simplePty),
	}
}

func (h *SimplePtyHandler) Allocate(processID int, req PtyRequest) error {
	return fmt.Errorf("executor: PTY not supported on this platform")
}

func (h *SimplePtyHandler) Resize(processID int, req PtyRequest) error {
	return nil
}

func (h *SimplePtyHandler) Read(processID int) ([]byte, error) {
	return nil, fmt.Errorf("executor: PTY not supported")
}

func (h *SimplePtyHandler) Write(processID int, data []byte) error {
	return fmt.Errorf("executor: PTY not supported")
}

func (h *SimplePtyHandler) Close(processID int) error {
	return nil
}

func (h *SimplePtyHandler) Attach(processID int, stdin io.Reader, stdout io.Writer, stderr io.Writer) error {
	return fmt.Errorf("executor: PTY not supported")
}
