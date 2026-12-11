// Package terminal provides terminal streaming — multiplexing terminal I/O
// over the transport layer. Supports interactive shells, log tailing,
// and future terminal replay/recording.
package terminal

import (
	"context"
	"io"
)

// Session represents an active terminal session.
type Session interface {
	// ID returns the unique session identifier.
	ID() string

	// Write sends data to the terminal output.
	Write(p []byte) (int, error)

	// Read reads data from the terminal input.
	Read(p []byte) (int, error)

	// Close terminates the session.
	Close() error

	// Resize updates the terminal dimensions.
	Resize(width, height int) error
}

// Manager controls terminal sessions.
type Manager interface {
	// Create starts a new terminal session.
	Create(ctx context.Context, shell string, opts Options) (Session, error)

	// Get returns an existing session.
	Get(id string) (Session, bool)

	// Close terminates a session.
	Close(id string) error

	// List returns all active sessions.
	List() []SessionInfo

	// Attach connects a reader/writer to an existing session.
	Attach(ctx context.Context, id string, stdin io.Reader, stdout io.Writer) error
}

// Options configures a terminal session.
type Options struct {
	Shell  string // shell binary path, empty = default
	Term   string // "xterm-256color"
	Width  int    // terminal width
	Height int    // terminal height
	Env    map[string]string // extra environment variables
	Cmd    string // command to run instead of shell
}

// SessionInfo provides session metadata.
type SessionInfo struct {
	ID        string `json:"id"`
	Command   string `json:"command"`
	CreatedAt int64  `json:"created_at"`
	PID       int    `json:"pid,omitempty"`
}
