// Package authz provides authorization — determining what an authenticated
// principal is allowed to do. Implements capability-based security with
// role-based access control (RBAC) fallback.
package authz

import (
	"context"
)

// Action defines what operation is being authorized.
type Action string

// Common action types.
const (
	ActionExec         Action = "exec"
	ActionReadFile     Action = "read_file"
	ActionWriteFile    Action = "write_file"
	ActionDeleteFile   Action = "delete_file"
	ActionMkdir        Action = "mkdir"
	ActionDeployWL     Action = "deploy_workload"
	ActionRemoveWL     Action = "remove_workload"
	ActionListWL       Action = "list_workloads"
	ActionRestartSvc   Action = "restart_service"
	ActionRestartVPS   Action = "restart_vps"
	ActionShutdown     Action = "shutdown"
	ActionSelfUpdate   Action = "self_update"
	ActionQuarantine   Action = "quarantine_peer"
	ActionDataChannel  Action = "data_channel"
	ActionOptimize     Action = "optimize"
	ActionUpdateConfig Action = "update_config"
	ActionEdgeCache   Action = "edge_cache"
	ActionDeployWD    Action = "deploy_watchdog"
)

// Resource identifies what is being acted upon.
type Resource struct {
	Type       string `json:"type"`
	ID         string `json:"id,omitempty"`
	Path       string `json:"path,omitempty"`
	WorkloadID string `json:"workload_id,omitempty"`
}

// Decision is the authorization result.
type Decision int

const (
	Deny  Decision = 0
	Allow Decision = 1
)

// String returns the decision as a string.
func (d Decision) String() string {
	if d == Allow {
		return "allow"
	}
	return "deny"
}

// Request is an authorization request.
type Request struct {
	PrincipalID string   `json:"principal_id"`
	Action      Action   `json:"action"`
	Resource    Resource `json:"resource"`
	RemoteAddr  string   `json:"remote_addr,omitempty"`
}

// Result is the authorization result with optional reason.
type Result struct {
	Decision Decision `json:"decision"`
	Reason   string   `json:"reason,omitempty"`
}

// Checker is the central authorization interface.
type Checker interface {
	// Authorize checks if a request is allowed.
	Authorize(ctx context.Context, req *Request) (*Result, error)

	// AuthorizeBatch checks multiple requests in one call.
	AuthorizeBatch(ctx context.Context, reqs []*Request) ([]*Result, error)
}

// Policy defines a single authorization rule.
type Policy struct {
	ID          string   `json:"id"`
	Actions     []Action `json:"actions"`
	Principals  []string `json:"principals"`  // wildcard "*" = all
	Resources   []string `json:"resources"`    // glob patterns
	Effect      Decision `json:"effect"`
	Priority    int      `json:"priority"`
	Description string   `json:"description,omitempty"`
}

// PolicyStore manages authorization policies.
type PolicyStore interface {
	// List returns all policies.
	List() ([]*Policy, error)

	// Add inserts a policy.
	Add(p *Policy) error

	// Remove deletes a policy.
	Remove(id string) error

	// Reload refreshes policies from storage.
	Reload() error
}

// Whitelist is a simple allowlist for exec commands.
type Whitelist interface {
	// IsAllowed checks if a command is in the whitelist.
	IsAllowed(cmd string) bool

	// Allowed returns the full whitelist.
	Allowed() []string

	// SetAllowed replaces the whitelist.
	SetAllowed(cmds []string)

	// IsUnrestricted returns true if whitelist is disabled (nil = allow all).
	IsUnrestricted() bool
}
