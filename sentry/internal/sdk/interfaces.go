// Package sdk provides the SDK foundation for Fabric Runtime.
// External tools and services interact with the agent through the SDK.
// The SDK abstracts transport, authentication, and serialization
// so that consumers don't need to manage WebSocket connections or tokens.
package sdk

import (
	"context"
	"time"
)

// Client is the main SDK entry point.
// It manages the connection to a Fabric Agent and provides
// typed methods for all operations.
type Client interface {
	// Connect establishes a connection to the agent.
	Connect(ctx context.Context, addr string) error

	// Close disconnects from the agent.
	Close() error

	// Exec executes a command on the agent.
	Exec(ctx context.Context, command string, timeout time.Duration) (*ExecResult, error)

	// ReadFile reads a file from the agent's filesystem.
	ReadFile(ctx context.Context, path string) (*FileContent, error)

	// WriteFile writes content to a file on the agent.
	WriteFile(ctx context.Context, path string, data []byte) error

	// DeleteFile deletes a file on the agent.
	DeleteFile(ctx context.Context, path string) error

	// ListFiles lists files in a directory.
	ListFiles(ctx context.Context, dir string) ([]FileInfo, error)

	// Health returns the agent's health status.
	Health(ctx context.Context) (*HealthStatus, error)

	// Stats returns the agent's performance stats.
	Stats(ctx context.Context) (*Stats, error)

	// WatchEvents subscribes to agent events.
	WatchEvents(ctx context.Context) (<-chan Event, error)

	// OpenStream opens a bidirectional stream (terminal, tunnel).
	OpenStream(ctx context.Context, streamType string) (Stream, error)
}

// ExecResult contains the result of a command execution.
type ExecResult struct {
	Success  bool
	Output   string
	ExitCode int
	Duration time.Duration
}

// FileContent represents a file's content and metadata.
type FileContent struct {
	Path    string
	Data    []byte
	Size    int64
	Mode    uint32
	ModTime time.Time
}

// FileInfo describes a file or directory entry.
type FileInfo struct {
	Name    string
	Size    int64
	IsDir   bool
	Mode    uint32
	ModTime time.Time
}

// HealthStatus describes the agent's health.
type HealthStatus struct {
	Status    string
	Uptime    time.Duration
	Version   string
	MemUsage  float64
	CPUUsage  float64
	Checks    []HealthCheck
}

// HealthCheck describes a single health check result.
type HealthCheck struct {
	Name   string
	Status string
	Detail string
}

// Stats contains agent performance statistics.
type Stats struct {
	CPUCount       int
	MemoryTotal    uint64
	MemoryUsed     uint64
	DiskTotal      uint64
	DiskUsed       uint64
	LoadAvg1       float64
	LoadAvg5       float64
	LoadAvg15      float64
	NetworkRx      uint64
	NetworkTx      uint64
	Uptime         time.Duration
	ActiveSessions int
}

// Event is a generic agent event.
type Event struct {
	Type      string
	Timestamp time.Time
	Data      map[string]interface{}
}

// Stream is a bidirectional byte stream.
type Stream interface {
	// ID returns the stream identifier.
	ID() string

	// Send writes data to the stream.
	Send(data []byte) error

	// Receive returns a channel of incoming data.
	Receive() <-chan []byte

	// Close closes the stream.
	Close() error
}

// DialOption configures the SDK client.
type DialOption struct {
	Token       string
	Timeout     time.Duration
	Insecure    bool
	Compression bool
}
