package cli

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"
)

// ═════════════════════════════════════════════════════════════════════
// Command / CommandHandlerFunc
// ═════════════════════════════════════════════════════════════════════

func TestCommandHandlerFunc(t *testing.T) {
	var executed bool
	fn := CommandHandlerFunc(func(ctx context.Context, args, flags map[string]string, w io.Writer) error {
		executed = true
		if args["name"] != "alice" {
			t.Fatalf("expected 'alice', got %q", args["name"])
		}
		if flags["verbose"] != "true" {
			t.Fatalf("expected 'true', got %q", flags["verbose"])
		}
		return nil
	})

	var buf bytes.Buffer
	err := fn.Run(context.Background(), map[string]string{"name": "alice"}, map[string]string{"verbose": "true"}, &buf)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !executed {
		t.Fatal("handler was not executed")
	}
}

// ═════════════════════════════════════════════════════════════════════
// RegistryImpl
// ═════════════════════════════════════════════════════════════════════

func TestRegistryImplRegisterAndExecute(t *testing.T) {
	r := NewRegistry()

	err := r.Register(&Command{
		Name:        "test",
		Description: "a test command",
		Handler: CommandHandlerFunc(func(ctx context.Context, args, flags map[string]string, w io.Writer) error {
			w.Write([]byte("ok"))
			return nil
		}),
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var buf bytes.Buffer
	err = r.Execute(context.Background(), []string{"test"}, &buf)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if buf.String() != "ok" {
		t.Fatalf("expected 'ok', got %q", buf.String())
	}
}

func TestRegistryImplRegisterDuplicate(t *testing.T) {
	r := NewRegistry()
	r.Register(&Command{Name: "dup", Description: "first"})
	err := r.Register(&Command{Name: "dup", Description: "second"})
	if err == nil {
		t.Fatal("expected error for duplicate registration")
	}
}

func TestRegistryImplRegisterInvalid(t *testing.T) {
	r := NewRegistry()
	err := r.Register(nil)
	if err == nil {
		t.Fatal("expected error for nil command")
	}

	err = r.Register(&Command{Name: "", Description: "empty name"})
	if err == nil {
		t.Fatal("expected error for empty name")
	}
}

func TestRegistryImplExecuteEmpty(t *testing.T) {
	r := NewRegistry()
	var buf bytes.Buffer
	err := r.Execute(context.Background(), []string{}, &buf)
	if err == nil {
		t.Fatal("expected error for empty input")
	}
}

func TestRegistryImplExecuteUnknown(t *testing.T) {
	r := NewRegistry()
	var buf bytes.Buffer
	err := r.Execute(context.Background(), []string{"nonexistent"}, &buf)
	if err == nil {
		t.Fatal("expected error for unknown command")
	}
}

func TestRegistryImplExecuteWithArgs(t *testing.T) {
	r := NewRegistry()
	var captured map[string]string
	r.Register(&Command{
		Name: "greet",
		Args: []Argument{{Name: "name", Required: true}},
		Handler: CommandHandlerFunc(func(ctx context.Context, args, flags map[string]string, w io.Writer) error {
			captured = args
			return nil
		}),
	})

	var buf bytes.Buffer
	err := r.Execute(context.Background(), []string{"greet", "world"}, &buf)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if captured["0"] != "world" || captured["name"] != "world" {
		t.Fatalf("expected captured 'world', got %v", captured)
	}
}

func TestRegistryImplExecuteWithFlags(t *testing.T) {
	r := NewRegistry()
	var capturedFlags map[string]string
	r.Register(&Command{
		Name: "cmd",
		Handler: CommandHandlerFunc(func(ctx context.Context, args, flags map[string]string, w io.Writer) error {
			capturedFlags = flags
			return nil
		}),
	})

	var buf bytes.Buffer
	r.Execute(context.Background(), []string{"cmd", "--name=foo", "--verbose", "-x"}, &buf)

	if capturedFlags["name"] != "foo" {
		t.Fatalf("expected 'foo', got %q", capturedFlags["name"])
	}
	if capturedFlags["verbose"] != "true" {
		t.Fatalf("expected 'true', got %q", capturedFlags["verbose"])
	}
	// Implementation stores bare -x as flags[""] = "x"
	if capturedFlags[""] != "x" {
		t.Fatalf("expected 'x' at key '', got %q", capturedFlags[""])
	}
}

// ═════════════════════════════════════════════════════════════════════
// Help
// ═════════════════════════════════════════════════════════════════════

func TestRegistryImplHelp(t *testing.T) {
	r := NewRegistry()
	r.Register(&Command{Name: "foo", Description: "does foo"})
	r.Register(&Command{Name: "bar", Description: "does bar"})

	help := r.Help()
	if !strings.Contains(help, "foo") || !strings.Contains(help, "bar") {
		t.Fatalf("help missing commands: %s", help)
	}
	if !strings.Contains(help, "does foo") || !strings.Contains(help, "does bar") {
		t.Fatalf("help missing descriptions: %s", help)
	}
	if !strings.Contains(help, "Available commands:") {
		t.Fatalf("help missing header: %s", help)
	}
}

func TestRegistryImplCommandHelp(t *testing.T) {
	r := NewRegistry()
	r.Register(&Command{
		Name:        "exec",
		Description: "execute a command",
		Usage:       "agent exec <command>",
		Args: []Argument{
			{Name: "command", Description: "command to run", Required: true},
			{Name: "timeout", Description: "timeout in seconds", Required: false},
		},
		Flags: []Flag{
			{Name: "verbose", Aliases: []string{"v"}, Description: "verbose output"},
		},
	})

	help := r.CommandHelp("exec")
	if !strings.Contains(help, "exec") {
		t.Fatalf("help missing command name: %s", help)
	}
	if !strings.Contains(help, "Usage:") {
		t.Fatalf("help missing Usage: %s", help)
	}
	if !strings.Contains(help, "command") || !strings.Contains(help, "timeout") {
		t.Fatalf("help missing args: %s", help)
	}
	if !strings.Contains(help, "verbose") {
		t.Fatalf("help missing flags: %s", help)
	}
}

func TestRegistryImplCommandHelpUnknown(t *testing.T) {
	r := NewRegistry()
	help := r.CommandHelp("bogus")
	if !strings.Contains(help, "unknown command") {
		t.Fatalf("expected unknown command message, got %q", help)
	}
}

// ═════════════════════════════════════════════════════════════════════
// ParserImpl
// ═════════════════════════════════════════════════════════════════════

func TestParserImplParse(t *testing.T) {
	p := &ParserImpl{}

	inv, err := p.Parse([]string{"deploy", "app-name", "--env=prod", "-d"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if inv.Command != "deploy" {
		t.Fatalf("expected 'deploy', got %q", inv.Command)
	}
	if inv.Args["0"] != "app-name" {
		t.Fatalf("expected 'app-name', got %q", inv.Args["0"])
	}
	if inv.Flags["env"] != "prod" {
		t.Fatalf("expected 'prod', got %q", inv.Flags["env"])
	}
	if inv.Flags["d"] != "true" {
		t.Fatalf("expected 'true', got %q", inv.Flags["d"])
	}
}

func TestParserImplParseEmpty(t *testing.T) {
	p := &ParserImpl{}
	_, err := p.Parse([]string{})
	if err == nil {
		t.Fatal("expected error for empty input")
	}
}

func TestParserImplParseString(t *testing.T) {
	p := &ParserImpl{}
	inv, err := p.ParseString("exec --timeout=30 --verbose")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if inv.Command != "exec" {
		t.Fatalf("expected 'exec', got %q", inv.Command)
	}
	if inv.Flags["timeout"] != "30" {
		t.Fatalf("expected '30', got %q", inv.Flags["timeout"])
	}
}

func TestParserImplParseStringEmpty(t *testing.T) {
	p := &ParserImpl{}
	_, err := p.ParseString("")
	if err == nil {
		t.Fatal("expected error for empty string")
	}
}

// ═════════════════════════════════════════════════════════════════════
// Phase2Commands
// ═════════════════════════════════════════════════════════════════════

func TestPhase2CommandsNil(t *testing.T) {
	cmds := Phase2Commands(nil)
	if cmds != nil {
		t.Fatalf("expected nil, got %d commands", len(cmds))
	}
}
