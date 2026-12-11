// Package cli provides a CLI framework implementation.
package cli

import (
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
)

// RegistryImpl implements the Registry interface.
type RegistryImpl struct {
	mu       sync.RWMutex
	commands map[string]*Command
}

// NewRegistry creates a CLI command registry.
func NewRegistry() *RegistryImpl {
	return &RegistryImpl{
		commands: make(map[string]*Command),
	}
}

// Register adds a command to the registry.
func (r *RegistryImpl) Register(cmd *Command) error {
	if cmd == nil || cmd.Name == "" {
		return fmt.Errorf("cli: invalid command")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.commands[cmd.Name]; exists {
		return fmt.Errorf("cli: command %q already registered", cmd.Name)
	}
	r.commands[cmd.Name] = cmd
	return nil
}

// Execute parses and executes a CLI invocation.
func (r *RegistryImpl) Execute(ctx context.Context, input []string, output io.Writer) error {
	if len(input) == 0 {
		return fmt.Errorf("cli: no command specified")
	}

	r.mu.RLock()
	cmd, ok := r.commands[input[0]]
	r.mu.RUnlock()

	if !ok {
		return fmt.Errorf("cli: unknown command: %s", input[0])
	}

	args := make(map[string]string)
	flags := make(map[string]string)

	// Parse arguments and flags
	for _, arg := range input[1:] {
		if strings.HasPrefix(arg, "--") {
			kv := strings.SplitN(arg[2:], "=", 2)
			if len(kv) == 2 {
				flags[kv[0]] = kv[1]
			} else {
				flags[kv[0]] = "true"
			}
		} else if strings.HasPrefix(arg, "-") {
			kv := strings.SplitN(arg[1:], "=", 2)
			if len(kv) == 2 {
				flags[kv[0]] = kv[1]
			} else {
				flags[""] = kv[0] // bare flag
			}
		} else {
			// Positional, map by index
			idx := len(args)
			args[fmt.Sprintf("%d", idx)] = arg
			if idx < len(cmd.Args) {
				args[cmd.Args[idx].Name] = arg
			}
		}
	}

	return cmd.Handler.Run(ctx, args, flags, output)
}

// Help returns formatted help text for all commands.
func (r *RegistryImpl) Help() string {
	r.mu.RLock()
	defer r.mu.RUnlock()

	var b strings.Builder
	b.WriteString("Available commands:\n\n")
	for _, cmd := range r.commands {
		b.WriteString(fmt.Sprintf("  %s  %s\n", cmd.Name, cmd.Description))
	}
	return b.String()
}

// CommandHelp returns help for a specific command.
func (r *RegistryImpl) CommandHelp(name string) string {
	r.mu.RLock()
	cmd, ok := r.commands[name]
	r.mu.RUnlock()

	if !ok {
		return fmt.Sprintf("unknown command: %s", name)
	}

	var b strings.Builder
	b.WriteString(fmt.Sprintf("Usage: %s\n", cmd.Usage))
	b.WriteString(fmt.Sprintf("\n%s\n", cmd.Description))

	if len(cmd.Args) > 0 {
		b.WriteString("\nArguments:\n")
		for _, a := range cmd.Args {
			req := ""
			if a.Required {
				req = " (required)"
			}
			b.WriteString(fmt.Sprintf("  %s  %s%s\n", a.Name, a.Description, req))
		}
	}

	if len(cmd.Flags) > 0 {
		b.WriteString("\nFlags:\n")
		for _, f := range cmd.Flags {
			req := ""
			if f.Required {
				req = " (required)"
			}
			def := ""
			if f.Default != "" {
				def = fmt.Sprintf(" [default: %s]", f.Default)
			}
			b.WriteString(fmt.Sprintf("  --%s  %s%s%s\n", f.Name, f.Description, req, def))
		}
	}

	return b.String()
}

// ParserImpl implements the Parser interface.
type ParserImpl struct{}

// Parse parses raw CLI input.
func (p *ParserImpl) Parse(input []string) (*Invocation, error) {
	if len(input) == 0 {
		return nil, fmt.Errorf("cli: empty input")
	}
	return &Invocation{
		Command: input[0],
		Args:    parsePositional(input[1:]),
		Flags:   parseFlags(input[1:]),
	}, nil
}

// ParseString parses a single command string.
func (p *ParserImpl) ParseString(input string) (*Invocation, error) {
	return p.Parse(strings.Fields(input))
}

func parsePositional(args []string) map[string]string {
	result := make(map[string]string)
	idx := 0
	for _, a := range args {
		if strings.HasPrefix(a, "-") {
			continue
		}
		result[fmt.Sprintf("%d", idx)] = a
		idx++
	}
	return result
}

func parseFlags(args []string) map[string]string {
	flags := make(map[string]string)
	for _, a := range args {
		if strings.HasPrefix(a, "--") {
			kv := strings.SplitN(a[2:], "=", 2)
			if len(kv) == 2 {
				flags[kv[0]] = kv[1]
			} else {
				flags[kv[0]] = "true"
			}
		} else if strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") {
			flags[a[1:]] = "true"
		}
	}
	return flags
}
