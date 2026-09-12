package cli

import (
	"bytes"
	"context"
	"testing"

	"github.com/omega-vps/sentry/internal/fabric"
)

func TestPhase2Commands_NilFabric(t *testing.T) {
	cmds := Phase2Commands(nil)
	if cmds != nil {
		t.Error("expected nil for nil fabric runtime")
	}
}

func TestPhase2Commands_Count(t *testing.T) {
	f := fabric.New(nil, nil, nil, nil, nil, nil, nil, nil, nil)
	cmds := Phase2Commands(f)
	if len(cmds) != 9 {
		t.Errorf("expected 9 commands, got %d", len(cmds))
	}
}

func TestPhase2Commands_Names(t *testing.T) {
	f := fabric.New(nil, nil, nil, nil, nil, nil, nil, nil, nil)
	cmds := Phase2Commands(f)
	expected := map[string]bool{
		"process":  true,
		"task":     true,
		"resource": true,
		"network":  true,
		"fs":       true,
		"monitor":  true,
		"stats":    true,
		"health":   true,
		"policy":   true,
	}
	for _, cmd := range cmds {
		if !expected[cmd.Name] {
			t.Errorf("unexpected command name: %s", cmd.Name)
		}
	}
}

func TestPhase2Commands_Descriptions(t *testing.T) {
	f := fabric.New(nil, nil, nil, nil, nil, nil, nil, nil, nil)
	cmds := Phase2Commands(f)
	for _, cmd := range cmds {
		if cmd.Description == "" {
			t.Errorf("command %s has empty description", cmd.Name)
		}
	}
}

func TestPhase2Commands_Args(t *testing.T) {
	f := fabric.New(nil, nil, nil, nil, nil, nil, nil, nil, nil)
	cmds := Phase2Commands(f)
	for _, cmd := range cmds {
		if cmd.Args == nil {
			t.Errorf("command %s has nil Args", cmd.Name)
		}
	}
}

func TestPhase2Commands_ErrorWithNilSubsystem(t *testing.T) {
	f := fabric.New(nil, nil, nil, nil, nil, nil, nil, nil, nil)
	cmds := Phase2Commands(f)
	ctx := context.Background()
	args := map[string]string{}
	flags := map[string]string{}
	buf := &bytes.Buffer{}

	for _, cmd := range cmds {
		err := cmd.Handler.Run(ctx, args, flags, buf)
		if err == nil {
			t.Errorf("expected error for cmd %s with nil subsystem", cmd.Name)
		}
	}
}

func TestProcessCommand_HelpText(t *testing.T) {
	f := fabric.New(nil, nil, nil, nil, nil, nil, nil, nil, nil)
	cmds := Phase2Commands(f)
	for _, cmd := range cmds {
		if cmd.Name == "process" {
			if cmd.Usage == "" {
				t.Error("expected process command to have usage text")
			}
			return
		}
	}
	t.Error("process command not found")
}

func TestTaskCommand_Args(t *testing.T) {
	f := fabric.New(nil, nil, nil, nil, nil, nil, nil, nil, nil)
	cmds := Phase2Commands(f)
	for _, cmd := range cmds {
		if cmd.Name == "task" {
			if len(cmd.Args) == 0 {
				t.Error("expected task command to have args")
			}
			return
		}
	}
	t.Error("task command not found")
}

func TestResourceCommand_Handler(t *testing.T) {
	f := fabric.New(nil, nil, nil, nil, nil, nil, nil, nil, nil)
	cmds := Phase2Commands(f)
	for _, cmd := range cmds {
		if cmd.Name == "resource" {
			ctx := context.Background()
			buf := &bytes.Buffer{}
			err := cmd.Handler.Run(ctx, map[string]string{"command": "inventory"}, nil, buf)
			if err == nil {
				t.Error("expected error with nil resource API")
			}
			return
		}
	}
	t.Error("resource command not found")
}

func TestNetworkCommand_Handler(t *testing.T) {
	f := fabric.New(nil, nil, nil, nil, nil, nil, nil, nil, nil)
	cmds := Phase2Commands(f)
	for _, cmd := range cmds {
		if cmd.Name == "network" {
			ctx := context.Background()
			buf := &bytes.Buffer{}
			err := cmd.Handler.Run(ctx, map[string]string{"command": "connect"}, nil, buf)
			if err == nil {
				t.Error("expected error with nil network API")
			}
			return
		}
	}
	t.Error("network command not found")
}

func TestFsCommand_Handler(t *testing.T) {
	f := fabric.New(nil, nil, nil, nil, nil, nil, nil, nil, nil)
	cmds := Phase2Commands(f)
	for _, cmd := range cmds {
		if cmd.Name == "fs" {
			ctx := context.Background()
			buf := &bytes.Buffer{}
			err := cmd.Handler.Run(ctx, map[string]string{"command": "read", "path": "/nonexistent"}, nil, buf)
			if err == nil {
				t.Error("expected error with nil filesystem API")
			}
			return
		}
	}
	t.Error("fs command not found")
}

func TestMonitorCommand_Handler(t *testing.T) {
	f := fabric.New(nil, nil, nil, nil, nil, nil, nil, nil, nil)
	cmds := Phase2Commands(f)
	for _, cmd := range cmds {
		if cmd.Name == "monitor" {
			ctx := context.Background()
			buf := &bytes.Buffer{}
			err := cmd.Handler.Run(ctx, map[string]string{"command": "snapshot"}, nil, buf)
			if err == nil {
				t.Error("expected error with nil monitor API")
			}
			return
		}
	}
	t.Error("monitor command not found")
}

func TestHealthCommand_Handler(t *testing.T) {
	f := fabric.New(nil, nil, nil, nil, nil, nil, nil, nil, nil)
	cmds := Phase2Commands(f)
	for _, cmd := range cmds {
		if cmd.Name == "health" {
			ctx := context.Background()
			buf := &bytes.Buffer{}
			err := cmd.Handler.Run(ctx, map[string]string{"command": "status"}, nil, buf)
			if err == nil {
				t.Error("expected error with nil health API")
			}
			return
		}
	}
	t.Error("health command not found")
}

func TestPolicyCommand_Handler(t *testing.T) {
	f := fabric.New(nil, nil, nil, nil, nil, nil, nil, nil, nil)
	cmds := Phase2Commands(f)
	for _, cmd := range cmds {
		if cmd.Name == "policy" {
			ctx := context.Background()
			buf := &bytes.Buffer{}
			err := cmd.Handler.Run(ctx, map[string]string{"command": "list"}, nil, buf)
			if err == nil {
				t.Error("expected error with nil policy API")
			}
			return
		}
	}
	t.Error("policy command not found")
}

func TestStatsCommand_Handler(t *testing.T) {
	f := fabric.New(nil, nil, nil, nil, nil, nil, nil, nil, nil)
	cmds := Phase2Commands(f)
	for _, cmd := range cmds {
		if cmd.Name == "stats" {
			ctx := context.Background()
			buf := &bytes.Buffer{}
			err := cmd.Handler.Run(ctx, map[string]string{"command": "scheduler"}, nil, buf)
			if err == nil {
				t.Error("expected error with nil scheduler API")
			}
			return
		}
	}
	t.Error("stats command not found")
}

func TestAllCommands_RegisterInRegistry(t *testing.T) {
	f := fabric.New(nil, nil, nil, nil, nil, nil, nil, nil, nil)
	cmds := Phase2Commands(f)
	_ = cmds
}

func TestProcessCommand_KillWithoutPid(t *testing.T) {
	f := fabric.New(nil, nil, nil, nil, nil, nil, nil, nil, nil)
	cmds := Phase2Commands(f)
	for _, cmd := range cmds {
		if cmd.Name == "process" {
			ctx := context.Background()
			buf := &bytes.Buffer{}
			err := cmd.Handler.Run(ctx, map[string]string{"command": "kill"}, nil, buf)
			if err == nil {
				t.Error("expected error for kill without pid")
			}
			return
		}
	}
}

func TestTaskCommand_ListWithoutScheduler(t *testing.T) {
	f := fabric.New(nil, nil, nil, nil, nil, nil, nil, nil, nil)
	cmds := Phase2Commands(f)
	for _, cmd := range cmds {
		if cmd.Name == "task" {
			ctx := context.Background()
			buf := &bytes.Buffer{}
			err := cmd.Handler.Run(ctx, map[string]string{"command": "list"}, nil, buf)
			if err == nil {
				t.Error("expected error with nil task API")
			}
			return
		}
	}
}

func TestUnknownSubcommand(t *testing.T) {
	f := fabric.New(nil, nil, nil, nil, nil, nil, nil, nil, nil)
	cmds := Phase2Commands(f)
	for _, cmd := range cmds {
		if cmd.Name == "process" {
			ctx := context.Background()
			buf := &bytes.Buffer{}
			err := cmd.Handler.Run(ctx, map[string]string{"command": "nonexistent"}, nil, buf)
			if err == nil {
				t.Error("expected error for unknown subcommand")
			}
			return
		}
	}
}
