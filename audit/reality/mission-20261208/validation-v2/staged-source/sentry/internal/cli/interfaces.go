// Package cli provides the CLI framework for Fabric Runtime.
// Supports command parsing, flag handling, help generation, and
// interactive/piped input modes. Designed for both human operators
// and automated tooling.
package cli

import (
	"context"
	"io"
)

// Command describes a CLI command.
type Command struct {
	// Name is the command name (e.g., "exec", "deploy").
	Name string

	// Description is the one-line help text.
	Description string

	// Usage is the detailed usage string.
	Usage string

	// Args are positional argument definitions.
	Args []Argument

	// Flags are named flag definitions.
	Flags []Flag

	// Handler is called when the command is matched.
	Handler CommandHandler

	// Subcommands for nested command trees.
	Subcommands []*Command
}

// Argument describes a positional CLI argument.
type Argument struct {
	Name        string
	Description string
	Required    bool
}

// Flag describes a named CLI flag.
type Flag struct {
	Name        string
	Aliases     []string // short forms like "-v" for "--verbose"
	Description string
	Default     string
	Required    bool
}

// CommandHandler processes a parsed CLI invocation.
type CommandHandler interface {
	// Run executes the command with parsed arguments and flags.
	Run(ctx context.Context, args map[string]string, flags map[string]string, output io.Writer) error
}

// CommandHandlerFunc wraps a function as a CommandHandler.
type CommandHandlerFunc func(ctx context.Context, args map[string]string, flags map[string]string, output io.Writer) error

func (f CommandHandlerFunc) Run(ctx context.Context, args map[string]string, flags map[string]string, output io.Writer) error {
	return f(ctx, args, flags, output)
}

// Parser parses CLI input into invocations.
type Parser interface {
	// Parse parses raw CLI input (os.Args or string).
	Parse(input []string) (*Invocation, error)

	// ParseString parses a single command string.
	ParseString(input string) (*Invocation, error)
}

// Invocation represents a parsed CLI command.
type Invocation struct {
	Command string
	Args    map[string]string
	Flags   map[string]string
}

// Registry manages CLI commands.
type Registry interface {
	// Register adds a command to the registry.
	Register(cmd *Command) error

	// Execute parses and executes a CLI invocation.
	Execute(ctx context.Context, input []string, output io.Writer) error

	// Help returns formatted help text for all commands.
	Help() string

	// CommandHelp returns help for a specific command.
	CommandHelp(name string) string
}
