// Package protocol defines the wire types shared between Core and Sentinel.
package protocol

import (
	"fmt"
	"regexp"
)

// ── Command Validation ──
// These functions mirror the real sentry agent's command parameter validation.
// Both the sentry agent and integration test WS handlers use these same functions,
// ensuring tests validate commands with production-identical logic.

// Capability levels for action authorization.
const (
	CapRead  = 0 // read-only actions (info commands)
	CapWrite = 1 // write actions (file ops)
	CapAdmin = 2 // admin actions (reboot, self-update, deploy)
)

// ActionCap returns the minimum capability level required for an action.
// Matches the real sentry agent's actionCap() in sentry/cmd/agent/main.go.
func ActionCap(action string) int {
	switch action {
	case "update_config", "exec":
		return CapWrite
	case "write_file", "write_file_chunk", "mkdir", "read_file", "delete_file":
		return CapWrite
	case "restart_service", "shutdown", "restart_vps":
		return CapAdmin
	case "self_update", "deploy_watchdog":
		return CapAdmin
	case "turbo_fetch", "deploy_workload", "remove_workload", "list_workloads", "open_data_channel":
		return CapAdmin
	case "quarantine_peer":
		return CapAdmin
	case "optimize", "edge_cache_start":
		return CapWrite
	default:
		return CapAdmin // unknown actions require admin
	}
}

// validWorkloadID matches the real sentry's workload ID validation regex.
var validWorkloadID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]*$`)

// ValidateCommand checks that a protocol.Command has all required parameters
// for its action, using the same validation rules as the real sentry agent.
// Returns nil if params are valid, or an error describing what's missing/invalid.
//
// This does NOT execute the command — it only validates the parameters.
// The real sentry calls this before execution; test WS helpers call it to
// produce the same validation result.
func ValidateCommand(cmd Command) error {
	switch cmd.Action {
	case "deploy_workload":
		if cmd.Params["workload_id"] == "" {
			return fmt.Errorf("missing workload_id")
		}
		if cmd.Params["workload_type"] == "" {
			return fmt.Errorf("missing workload_type")
		}
		wt := WorkloadType(cmd.Params["workload_type"])
		if GetRuntime(wt) == nil {
			return fmt.Errorf("unknown workload_type: %s (valid: ssh, wsagent, lightning_ai, colab, render, custom, api, docker, sandbox, tunnel)", cmd.Params["workload_type"])
		}
		if !validWorkloadID.MatchString(cmd.Params["workload_id"]) {
			return fmt.Errorf("invalid workload_id: must be alphanumeric with hyphens and underscores")
		}

	case "remove_workload":
		if cmd.Params["workload_id"] == "" {
			return fmt.Errorf("missing workload_id")
		}
		if !validWorkloadID.MatchString(cmd.Params["workload_id"]) {
			return fmt.Errorf("invalid workload_id")
		}

	case "exec":
		if cmd.Params["cmd"] == "" {
			return fmt.Errorf("missing cmd parameter")
		}

	case "restart_vps":
		// Real sentry: doesn't require params, just logs reason
		// No validation — always accepted

	case "self_update":
		// url is optional; falls back to FABRIC_CELL_MIRROR env
		// No validation required

	case "deploy_watchdog":
		// url is optional
		// No validation required

	case "edge_cache_start":
		if cmd.Params["port"] == "" {
			return fmt.Errorf("missing port parameter")
		}

	case "open_data_channel":
		if cmd.Params["target"] == "" && cmd.Params["peer_ip"] == "" {
			return fmt.Errorf("missing target or peer_ip parameter")
		}

	case "quarantine_peer":
		if cmd.Params["node_id"] == "" {
			return fmt.Errorf("missing node_id parameter")
		}

	// list_mesh, distrib, optimize, restart_service, shutdown,
	// update_config, write_file, write_file_chunk, mkdir, read_file, delete_file, turbo_fetch,
	// list_workloads — validated by the sentry handler itself;
	// no shared param validation needed here.

	case "list_mesh", "distrib", "optimize", "restart_service",
		"shutdown", "update_config", "write_file", "write_file_chunk",
		"mkdir", "read_file", "delete_file", "turbo_fetch", "list_workloads":
		// These are validated at dispatch time by the sentry.
		// Accept as valid for protocol-level checks.

	default:
		return fmt.Errorf("unsupported action: %s", cmd.Action)
	}
	return nil
}

// CommandResultFromValidation creates a CommandResult based on ValidateCommand output.
// If err is nil → Success: true. Otherwise → Success: false with the error message.
func CommandResultFromValidation(cmd Command, err error) CommandResult {
	if err != nil {
		return CommandResult{
			CmdID:   cmd.CmdID,
			Success: false,
			Output:  err.Error(),
		}
	}
	return CommandResult{
		CmdID:   cmd.CmdID,
		Success: true,
		Output:  fmt.Sprintf("command accepted: %s", cmd.Action),
	}
}
