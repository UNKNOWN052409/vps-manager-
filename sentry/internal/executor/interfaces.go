// Package executor provides the task execution engine — managing processes,
// their lifecycles, and resource isolation. This is the system that actually
// runs commands, workloads, and scripts on the node.
package executor

import (
	"context"
	"io"
	"time"
)

// Process represents a running process.
type Process struct {
	ID        int       `json:"id"`
	Command   string    `json:"command"`
	PID       int       `json:"pid"`
	StartedAt time.Time `json:"started_at"`
	State     ProcessState `json:"state"`
	ExitCode  int       `json:"exit_code,omitempty"`
}

// ProcessState tracks process lifecycle.
type ProcessState int

const (
	ProcessCreated  ProcessState = iota
	ProcessRunning
	ProcessExited
	ProcessKilled
	ProcessFailed
)

// Manager controls process execution.
type Manager interface {
	// Execute runs a command synchronously and returns output.
	Execute(ctx context.Context, command string, args []string) (*Result, error)

	// ExecuteWithEnv runs a command with custom environment variables.
	ExecuteWithEnv(ctx context.Context, command string, args []string, env map[string]string) (*Result, error)

	// ExecuteAsync starts a process in the background.
	ExecuteAsync(ctx context.Context, command string, args []string) (*Process, error)

	// Shell runs a command through the system shell.
	// WARNING: Shell() now splits the script into argv to prevent shell injection.
	// Pipes, redirects, and variable expansion are NOT supported.
	// Use UnsafeShell() for legacy shell feature support.
	Shell(ctx context.Context, script string) (*Result, error)

	// UnsafeShell runs a script through the system shell with full shell feature
	// support (pipes, redirects, variable expansion). Prefer Shell() for safety.
	UnsafeShell(ctx context.Context, script string) (*Result, error)

	// Signal sends a signal to a process.
	Signal(pid int, signal string) error

	// Kill terminates a process.
	Kill(pid int) error

	// List returns all tracked processes.
	List() []*Process

	// GetProcess returns a process by ID.
	GetProcess(id int) (*Process, bool)

	// Watch registers a callback for process events.
	Watch(fn func(ProcessEvent))
}

// Result contains the output of a command execution.
type Result struct {
	Stdout   string `json:"stdout"`
	Stderr   string `json:"stderr"`
	ExitCode int    `json:"exit_code"`
	Success  bool   `json:"success"`
}

// ProcessEvent describes a change in process state.
type ProcessEvent struct {
	PID      int
	State    ProcessState
	ExitCode int
	Error    string
}

// ShellDetector determines which shell to use based on the OS/distro.
type ShellDetector interface {
	// Shell returns the path to the system shell.
	Shell() string

	// IsWindows returns true on Windows.
	IsWindows() bool
}

// PtyRequest describes a PTY allocation request.
type PtyRequest struct {
	Term    string // "xterm-256color", etc.
	Width   int
	Height  int
	Cols    int // character columns
	Rows    int // character rows
}

// PtyHandler manages PTY allocation for interactive sessions.
type PtyHandler interface {
	// Allocate creates a PTY for the given process.
	Allocate(processID int, req PtyRequest) error

	// Resize updates the PTY dimensions.
	Resize(processID int, req PtyRequest) error

	// Read reads output from the PTY.
	Read(processID int) ([]byte, error)

	// Write sends input to the PTY.
	Write(processID int, data []byte) error

	// Close releases the PTY.
	Close(processID int) error

	// Attach connects a reader/writer to the PTY.
	Attach(processID int, stdin io.Reader, stdout io.Writer, stderr io.Writer) error
}
