// Package logging provides structured logging with levels, contexts,
// and pluggable backends. Wraps slog for production use.
package logging

import (
	"context"
	"io"
	"log/slog"
)

// Level is a log level.
type Level int

const (
	LevelDebug Level = -4
	LevelInfo  Level = 0
	LevelWarn  Level = 4
	LevelError Level = 8
)

// Logger is the central logging interface.
type Logger interface {
	// Debug logs at debug level.
	Debug(msg string, attrs ...Attr)

	// Info logs at info level.
	Info(msg string, attrs ...Attr)

	// Warn logs at warn level.
	Warn(msg string, attrs ...Attr)

	// Error logs at error level.
	Error(msg string, attrs ...Attr)

	// With returns a child logger with the given attributes.
	With(attrs ...Attr) Logger

	// WithContext returns a logger with context-derived attributes.
	WithContext(ctx context.Context) Logger

	// SetLevel changes the minimum log level.
	SetLevel(level Level)

	// SetOutput changes the output writer.
	SetOutput(w io.Writer)
}

// Attr is a key-value pair for structured logging.
type Attr struct {
	Key   string
	Value any
}

// StringAttr creates a string attribute.
func StringAttr(key, value string) Attr {
	return Attr{Key: key, Value: value}
}

// IntAttr creates an int attribute.
func IntAttr(key string, value int) Attr {
	return Attr{Key: key, Value: value}
}

// BoolAttr creates a bool attribute.
func BoolAttr(key string, value bool) Attr {
	return Attr{Key: key, Value: value}
}

// ErrorAttr creates an error attribute.
func ErrorAttr(err error) Attr {
	return Attr{Key: "error", Value: err}
}

// AnyAttr creates an any attribute.
func AnyAttr(key string, value any) Attr {
	return Attr{Key: key, Value: value}
}

// Format defines log output format.
type Format string

const (
	FormatText Format = "text"
	FormatJSON Format = "json"
)

// Config for the logging system.
type Config struct {
	Level  Level
	Format Format
	Output io.Writer
	// EnableSource adds source file:line to each log entry.
	EnableSource bool
	// AddSource adds a predefined source to each entry.
	AddSource string
}

// ToSlogLevel converts our Level to slog.Level.
func ToSlogLevel(l Level) slog.Level {
	return slog.Level(int(l))
}

// FromSlogLevel converts slog.Level to our Level.
func FromSlogLevel(l slog.Level) Level {
	return Level(int(l))
}
