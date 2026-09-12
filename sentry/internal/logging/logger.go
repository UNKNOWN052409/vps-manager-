// Package logging provides a real structured logging implementation wrapping slog.
package logging

import (
	"context"
	"io"
	"log/slog"
	"os"
	"strings"
)

// LoggerImpl implements Logger wrapping slog.
type LoggerImpl struct {
	logger  *slog.Logger
	level   Level
	levelVar *slog.LevelVar // runtime-changeable level used by the handler
}

// NewLogger creates a new structured logger.
func NewLogger(cfg *Config) *LoggerImpl {
	if cfg == nil {
		cfg = &Config{
			Level:  LevelInfo,
			Format: FormatText,
			Output: os.Stderr,
		}
	}

	l := &LoggerImpl{level: cfg.Level, levelVar: new(slog.LevelVar)}
	l.levelVar.Set(slog.Level(int(cfg.Level)))
	opts := &slog.HandlerOptions{
		Level: l.levelVar,
	}

	var handler slog.Handler
	switch cfg.Format {
	case FormatJSON:
		handler = slog.NewJSONHandler(cfg.Output, opts)
	default:
		handler = slog.NewTextHandler(cfg.Output, opts)
	}

	return &LoggerImpl{
		logger:   slog.New(handler),
		level:    cfg.Level,
		levelVar: l.levelVar,
	}
}

// Debug logs at debug level.
func (l *LoggerImpl) Debug(msg string, attrs ...Attr) {
	l.logger.Debug(msg, attrsToSlog(attrs)...)
}

// Info logs at info level.
func (l *LoggerImpl) Info(msg string, attrs ...Attr) {
	l.logger.Info(msg, attrsToSlog(attrs)...)
}

// Warn logs at warn level.
func (l *LoggerImpl) Warn(msg string, attrs ...Attr) {
	l.logger.Warn(msg, attrsToSlog(attrs)...)
}

// Error logs at error level.
func (l *LoggerImpl) Error(msg string, attrs ...Attr) {
	l.logger.Error(msg, attrsToSlog(attrs)...)
}

// With returns a child logger with the given attributes.
func (l *LoggerImpl) With(attrs ...Attr) Logger {
	child := l.logger.With(attrsToSlog(attrs)...)
	return &LoggerImpl{logger: child, level: l.level}
}

// WithContext returns a logger with context-derived attributes.
func (l *LoggerImpl) WithContext(ctx context.Context) Logger {
	return l
}

// SetLevel changes the minimum log level at runtime via slog.LevelVar.
func (l *LoggerImpl) SetLevel(level Level) {
	l.level = level
	if l.levelVar != nil {
		l.levelVar.Set(slog.Level(int(level)))
	}
}

// SetOutput changes the output writer.
func (l *LoggerImpl) SetOutput(w io.Writer) {
	opts := &slog.HandlerOptions{Level: slog.Level(int(l.level))}
	handler := slog.NewTextHandler(w, opts)
	l.logger = slog.New(handler)
}

// LevelFromString parses a level from a string.
func LevelFromString(s string) Level {
	switch strings.ToLower(s) {
	case "debug":
		return LevelDebug
	case "info":
		return LevelInfo
	case "warn", "warning":
		return LevelWarn
	case "error":
		return LevelError
	default:
		return LevelInfo
	}
}

func attrsToSlog(attrs []Attr) []any {
	result := make([]any, 0, len(attrs)*2)
	for _, a := range attrs {
		result = append(result, a.Key, a.Value)
	}
	return result
}
