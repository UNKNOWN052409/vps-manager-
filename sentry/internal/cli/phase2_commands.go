// Package cli — Phase 2 commands (Module 15).
//
// Adds fabric process, task, resource, network, fs, monitor, stats,
// health, policy commands to the CLI registry.
//
// Depends on internal/fabric/ for the public API facade.
package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"time"

	"github.com/omega-vps/sentry/internal/fabric"
	"github.com/omega-vps/sentry/internal/filesystem"
)

// ─────────────────────────────────────────────────────────────────────
// Command constructors
// ─────────────────────────────────────────────────────────────────────

// Phase2Commands returns all Phase 2 CLI commands for registration.
// The commands wrap the fabric.Runtime, which must be non-nil.
func Phase2Commands(f *fabric.Runtime) []*Command {
	if f == nil {
		return nil
	}

	return []*Command{
		processCmd(f),
		taskCmd(f),
		resourceCmd(f),
		networkCmd(f),
		fsCmd(f),
		monitorCmd(f),
		statsCmd(f),
		healthCmd(f),
		policyCmd(f),
	}
}

func processCmd(f *fabric.Runtime) *Command {
	return &Command{
		Name:        "process",
		Description: "Manage processes and process groups",
		Usage:       "fabric process <list|kill|signal|group-create|group-kill> [args...]",
		Handler: CommandHandlerFunc(func(ctx context.Context, args map[string]string, flags map[string]string, output io.Writer) error {
			if f.Process == nil {
				return fmt.Errorf("process API not available")
			}

			sub := args["command"]
			switch sub {
			case "list", "":
				procs := f.Process.List()
				if len(procs) == 0 {
					fmt.Fprintln(output, "No processes.")
					return nil
				}
				fmt.Fprintf(output, "%-8s %-10s %-20s %s\n", "PID", "STATE", "STARTED", "COMMAND")
				for _, p := range procs {
					fmt.Fprintf(output, "%-8d %-10d %-20s %s\n", p.PID, int(p.State), p.StartedAt.Format(time.RFC3339), p.Command)
				}
			case "kill":
				pid, ok := args["pid"]
				if !ok {
					return fmt.Errorf("usage: fabric process kill <pid>")
				}
				var p int
				if _, err := fmt.Sscanf(pid, "%d", &p); err != nil {
					return fmt.Errorf("invalid PID: %s", pid)
				}
				return f.Process.Kill(p)
			case "signal":
				pid, ok := args["pid"]
				if !ok {
					return fmt.Errorf("usage: fabric process signal <pid> <signal>")
				}
				var p int
				if _, err := fmt.Sscanf(pid, "%d", &p); err != nil {
					return fmt.Errorf("invalid PID: %s", pid)
				}
				sig := args["signal"]
				return f.Process.Signal(p, sig)
			case "group-create":
				name := args["name"]
				if name == "" {
					return fmt.Errorf("usage: fabric process group-create <name>")
				}
				g := f.Process.CreateGroup(name)
				fmt.Fprintf(output, "Created group %d: %s\n", g.ID, g.Name)
			case "group-kill":
				idStr := args["id"]
				var gid int
				if _, err := fmt.Sscanf(idStr, "%d", &gid); err != nil {
					return fmt.Errorf("invalid group ID: %s", idStr)
				}
				return f.Process.KillGroup(gid)
			default:
				return fmt.Errorf("unknown subcommand: %s", sub)
			}
			return nil
		}),
		Args: []Argument{
			{Name: "command", Description: "list|kill|signal|group-create|group-kill", Required: false},
			{Name: "pid", Description: "Process PID (for kill/signal)", Required: false},
			{Name: "signal", Description: "Signal name (for signal)", Required: false},
			{Name: "name", Description: "Group name (for group-create)", Required: false},
			{Name: "id", Description: "Group ID (for group-kill)", Required: false},
		},
	}
}

func taskCmd(f *fabric.Runtime) *Command {
	return &Command{
		Name:        "task",
		Description: "Manage scheduled tasks",
		Usage:       "fabric task <submit|list|history|queues> [args...]",
		Handler: CommandHandlerFunc(func(ctx context.Context, args map[string]string, flags map[string]string, output io.Writer) error {
			if f.Task == nil {
				return fmt.Errorf("task API not available")
			}

			sub := args["command"]
			switch sub {
			case "list", "":
				tasks := f.Task.List()
				if len(tasks) == 0 {
					fmt.Fprintln(output, "No tasks.")
					return nil
				}
				fmt.Fprintf(output, "%-20s %-12s %-6s %s\n", "ID", "STATE", "RETRY", "NAME")
				for _, t := range tasks {
					fmt.Fprintf(output, "%-20s %-12s %-6d %s\n", t.ID, t.State.String(), t.Retries, t.Name)
				}
			case "history":
				n := 10
				if nStr, ok := args["n"]; ok {
					fmt.Sscanf(nStr, "%d", &n)
				}
				hist := f.Task.History(n)
				if len(hist) == 0 {
					fmt.Fprintln(output, "No task history.")
					return nil
				}
				for _, t := range hist {
					fmt.Fprintf(output, "%-20s %-12s %s\n", t.ID, t.State.String(), t.Error)
				}
			case "queues":
				stats := f.Task.QueueStats()
				if len(stats) == 0 {
					fmt.Fprintln(output, "No queues.")
					return nil
				}
				fmt.Fprintf(output, "%-20s %-8s %-8s %s\n", "QUEUE", "DEPTH", "ENQUEUED", "DEQUEUED")
				for _, s := range stats {
					fmt.Fprintf(output, "%-20s %-8d %-8d %d\n", s.Name, s.Depth, s.Enqueued, s.Dequeued)
				}
			default:
				return fmt.Errorf("unknown subcommand: %s", sub)
			}
			return nil
		}),
		Args: []Argument{
			{Name: "command", Description: "list|history|queues", Required: false},
			{Name: "n", Description: "History limit", Required: false},
		},
	}
}

func resourceCmd(f *fabric.Runtime) *Command {
	return &Command{
		Name:        "resource",
		Description: "Show system resource information",
		Usage:       "fabric resource <inventory|cpu|memory|mounts>",
		Handler: CommandHandlerFunc(func(ctx context.Context, args map[string]string, flags map[string]string, output io.Writer) error {
			if f.Resource == nil {
				return fmt.Errorf("resource API not available")
			}

			sub := args["command"]
			switch sub {
			case "inventory", "":
				inv, err := f.Resource.Inventory(ctx)
				if err != nil {
					return err
				}
				enc := json.NewEncoder(output)
				enc.SetIndent("", "  ")
				enc.Encode(inv)
			case "cpu":
				usage, err := f.Resource.CPUUsage(ctx)
				if err != nil {
					return err
				}
				fmt.Fprintf(output, "CPU usage: %.1f%%\n", usage[0])
			case "memory":
				pct, err := f.Resource.MemoryUsage()
				if err != nil {
					return err
				}
				fmt.Fprintf(output, "Memory usage: %.1f%%\n", pct)
			case "mounts":
				mounts, err := f.Resource.Mounts()
				if err != nil {
					return err
				}
				fmt.Fprintf(output, "%-30s %-10s %-15s %s\n", "MOUNT", "TYPE", "SIZE", "USED%")
				for _, m := range mounts {
					fmt.Fprintf(output, "%-30s %-10s %-15s %.1f%%\n",
						m.Path, m.FSType, f.Resource.FormatBytes(m.TotalBytes), m.UsedPct)
				}
			default:
				return fmt.Errorf("unknown subcommand: %s", sub)
			}
			return nil
		}),
		Args: []Argument{
			{Name: "command", Description: "inventory|cpu|memory|mounts", Required: false},
		},
	}
}

func networkCmd(f *fabric.Runtime) *Command {
	return &Command{
		Name:        "network",
		Description: "Show network connection status",
		Usage:       "fabric network <status|connect|disconnect>",
		Handler: CommandHandlerFunc(func(ctx context.Context, args map[string]string, flags map[string]string, output io.Writer) error {
			if f.Network == nil {
				return fmt.Errorf("network API not available")
			}

			sub := args["command"]
			switch sub {
			case "status", "":
				fmt.Fprintf(output, "Connection state: %s\n", f.Network.State())
			case "connect":
				conn, err := f.Network.Connect(ctx)
				if err != nil {
					return err
				}
				fmt.Fprintf(output, "Connected: %s\n", conn.RemoteAddr())
			case "disconnect":
				return f.Network.Disconnect(ctx)
			default:
				return fmt.Errorf("unknown subcommand: %s", sub)
			}
			return nil
		}),
		Args: []Argument{
			{Name: "command", Description: "status|connect|disconnect", Required: false},
		},
	}
}

func fsCmd(f *fabric.Runtime) *Command {
	return &Command{
		Name:        "fs",
		Description: "Filesystem operations",
		Usage:       "fabric fs <read|write|list|exists|mkdir|delete> <path> [data]",
		Handler: CommandHandlerFunc(func(ctx context.Context, args map[string]string, flags map[string]string, output io.Writer) error {
			if f.Filesystem == nil {
				return fmt.Errorf("filesystem API not available")
			}

			sub := args["command"]
			path := args["path"]
			switch sub {
			case "read":
				file, err := f.Filesystem.Read(ctx, path, filesystem.ReadOptions{})
				if err != nil {
					return err
				}
				output.Write(file.Data)
			case "write":
				data := args["data"]
				_, err := f.Filesystem.Write(ctx, path, []byte(data), filesystem.WriteOptions{})
				if err != nil {
					return err
				}
				fmt.Fprintf(output, "Wrote %d bytes to %s\n", len(data), path)
			case "list":
				entries, err := f.Filesystem.List(ctx, path)
				if err != nil {
					return err
				}
				for _, e := range entries {
					fmt.Fprintf(output, "%-60s %-8d %s\n", e.Name, e.Size, e.ModTime.Format(time.RFC3339))
				}
			case "exists":
				ok, err := f.Filesystem.Exists(ctx, path)
				if err != nil {
					return err
				}
				if ok {
					fmt.Fprintf(output, "%s exists\n", path)
				} else {
					fmt.Fprintf(output, "%s does not exist\n", path)
				}
			case "mkdir":
				return f.Filesystem.Mkdir(ctx, path, filesystem.MkdirOptions{All: true})
			case "delete":
				return f.Filesystem.Delete(ctx, path)
			default:
				return fmt.Errorf("unknown subcommand: %s", sub)
			}
			return nil
		}),
		Args: []Argument{
			{Name: "command", Description: "read|write|list|exists|mkdir|delete", Required: true},
			{Name: "path", Description: "File path", Required: true},
			{Name: "data", Description: "Content to write", Required: false},
		},
	}
}

func monitorCmd(f *fabric.Runtime) *Command {
	return &Command{
		Name:        "monitor",
		Description: "Monitor system metrics",
		Usage:       "fabric monitor <snapshot|prometheus>",
		Handler: CommandHandlerFunc(func(ctx context.Context, args map[string]string, flags map[string]string, output io.Writer) error {
			if f.Monitor == nil {
				return fmt.Errorf("monitor API not available")
			}

			sub := args["command"]
			switch sub {
			case "snapshot", "":
				snap := f.Monitor.Snapshot()
				enc := json.NewEncoder(output)
				enc.SetIndent("", "  ")
				enc.Encode(snap)
			case "prometheus":
				data, err := f.Monitor.ExportPrometheus()
				if err != nil {
					return err
				}
				output.Write(data)
			default:
				return fmt.Errorf("unknown subcommand: %s", sub)
			}
			return nil
		}),
		Args: []Argument{
			{Name: "command", Description: "snapshot|prometheus", Required: false},
		},
	}
}

func statsCmd(f *fabric.Runtime) *Command {
	return &Command{
		Name:        "stats",
		Description: "Show runtime statistics",
		Usage:       "fabric stats <scheduler|tasks>",
		Handler: CommandHandlerFunc(func(ctx context.Context, args map[string]string, flags map[string]string, output io.Writer) error {
			if f.Scheduler == nil {
				return fmt.Errorf("scheduler API not available")
			}

			sub := args["command"]
			switch sub {
			case "scheduler", "":
				stats := f.Scheduler.Stats()
				for _, s := range stats {
					fmt.Fprintf(output, "Queue %s: depth=%d enqueued=%d dequeued=%d\n",
						s.Name, s.Depth, s.Enqueued, s.Dequeued)
				}
				fmt.Fprintf(output, "Running tasks: %d\n", f.Scheduler.Running())
			case "tasks":
				tasks := f.Scheduler.Tasks()
				fmt.Fprintf(output, "Total tasks: %d\n", len(tasks))
				running := f.Scheduler.Running()
				fmt.Fprintf(output, "Active: %d\n", running)
			default:
				return fmt.Errorf("unknown subcommand: %s", sub)
			}
			return nil
		}),
		Args: []Argument{
			{Name: "command", Description: "scheduler|tasks", Required: false},
		},
	}
}

func healthCmd(f *fabric.Runtime) *Command {
	return &Command{
		Name:        "health",
		Description: "Show component health status",
		Usage:       "fabric health <status|history>",
		Handler: CommandHandlerFunc(func(ctx context.Context, args map[string]string, flags map[string]string, output io.Writer) error {
			if f.Health == nil {
				return fmt.Errorf("health API not available")
			}

			sub := args["command"]
			switch sub {
			case "status", "":
				summary := f.Health.Status()
				fmt.Fprintf(output, "Components: %d total, %d healthy, %d degraded, %d unhealthy\n",
					summary.Total, summary.Healthy, summary.Degraded, summary.Unhealthy)
				for _, c := range summary.Components {
					fmt.Fprintf(output, "  %-30s %-12s failures=%d last_check=%s\n",
						c.Name, c.Status.String(), c.FailureCount,
						c.LastCheck.Format(time.RFC3339))
				}
			case "components":
				comps := f.Health.Components()
				for name := range comps {
					fmt.Fprintln(output, name)
				}
			default:
				return fmt.Errorf("unknown subcommand: %s", sub)
			}
			return nil
		}),
		Args: []Argument{
			{Name: "command", Description: "status|components", Required: false},
		},
	}
}

func policyCmd(f *fabric.Runtime) *Command {
	return &Command{
		Name:        "policy",
		Description: "Manage resource policies",
		Usage:       "fabric policy <list|show> [name]",
		Handler: CommandHandlerFunc(func(ctx context.Context, args map[string]string, flags map[string]string, output io.Writer) error {
			if f.Policy == nil {
				return fmt.Errorf("policy API not available")
			}

			sub := args["command"]
			switch sub {
			case "list", "":
				policies := f.Policy.List()
				if len(policies) == 0 {
					fmt.Fprintln(output, "No policies defined.")
					return nil
				}
				for _, p := range policies {
					fmt.Fprintf(output, "Policy: %s (priority=%d)\n", p.Name, p.Priority)
				}
			default:
				return fmt.Errorf("unknown subcommand: %s", sub)
			}
			return nil
		}),
		Args: []Argument{
			{Name: "command", Description: "list|show", Required: false},
			{Name: "name", Description: "Policy name", Required: false},
		},
	}
}


