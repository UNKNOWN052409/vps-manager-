// Package auth provides command policy enforcement — role-based and per-cell
// command allowlists that restrict which commands can execute on which Cells.
//
// Two layers:
//  1. Global Role Policies — "admin can run anything, member can run these, guest can run those"
//  2. Per-Cell Allowlists — "on Cell gpu-01, only python/nvidia-smi permitted"
//
// Both layers are checked at execution time. A command must pass both.
package auth

import (
	"fmt"
	"log"
	"strings"
	"sync"
)

// ── Command Policy ──

// CommandPolicy defines which commands a role is allowed to execute.
type CommandPolicy struct {
	Role         string   `json:"role"`
	Allowed      []string `json:"allowed"`        // glob patterns e.g. "python*", "docker *"
	Denied       []string `json:"denied"`         // glob patterns — override allowed
	MaxArgs      int      `json:"max_args"`       // max arguments allowed (0 = unlimited)
	BlockNet     bool     `json:"block_network"`  // block commands that use network
	BlockFSWrite bool     `json:"block_fs_write"` // block file writes
}

// DefaultRolePolicies returns sensible default command policies per role.
func DefaultRolePolicies() map[string]*CommandPolicy {
	return map[string]*CommandPolicy{
		RoleAdmin: {
			Role:    RoleAdmin,
			Allowed: []string{"*"}, // admin can run anything
		},
		RoleMember: {
			Role: RoleMember,
			Allowed: []string{
				"ls*", "cat", "head", "tail",
				"top", "ps", "df", "free",
				"uptime", "uname", "whoami",
				"grep", "find", "diff", "cut",
				"sort", "wc", "tee",
				"python*", "python3*",
				"node*",
				"docker ps", "docker logs", "docker stats",
				"git status", "git log", "git diff",
			},
			Denied: []string{
				"rm *", "rm -rf *", "dd *",
				"mkfs*", "fdisk*",
				"reboot", "shutdown", "poweroff",
				"init *",
				"systemctl stop*", "systemctl kill*",
				"systemctl disable*",
				"kill -9*", "killall*",
			},
		},
		RoleGuest: {
			Role: RoleGuest,
			Allowed: []string{
				"ls*", "cat", "head", "tail",
				"top", "ps", "uptime", "uname",
				"whoami", "df", "free", "grep",
			},
			Denied: []string{
				"*",
			},
		},
	}
}

// ── Cell Allowlist ──

// CellAllowlist defines command restrictions for a specific Cell.
type CellAllowlist struct {
	CellID      string   `json:"cell_id"`
	Allowed     []string `json:"allowed"`      // if non-empty, only these commands
	Denied      []string `json:"denied"`       // always blocked
	BlockAll    bool     `json:"block_all"`    // block all commands on this Cell
	MaxCommands int      `json:"max_commands"` // max commands per minute (rate limit)
}

// ── Command Policy Enforcer ──

// CommandEnforcer manages role policies and per-cell allowlists.
type CommandEnforcer struct {
	mu            sync.RWMutex
	rolePolicies  map[string]*CommandPolicy
	cellAllowlist map[string]*CellAllowlist
}

// NewCommandEnforcer creates a command policy enforcer with default role policies.
func NewCommandEnforcer() *CommandEnforcer {
	return &CommandEnforcer{
		rolePolicies:  DefaultRolePolicies(),
		cellAllowlist: make(map[string]*CellAllowlist),
	}
}

// ── Role Policy Management ──

// SetRolePolicy sets or replaces the command policy for a role.
func (ce *CommandEnforcer) SetRolePolicy(policy *CommandPolicy) {
	ce.mu.Lock()
	defer ce.mu.Unlock()
	ce.rolePolicies[policy.Role] = policy
}

// GetRolePolicy returns the command policy for a role.
func (ce *CommandEnforcer) GetRolePolicy(role string) *CommandPolicy {
	ce.mu.RLock()
	defer ce.mu.RUnlock()
	return ce.rolePolicies[role]
}

// ── Cell Allowlist Management ──

// SetCellAllowlist sets the command allowlist for a Cell.
func (ce *CommandEnforcer) SetCellAllowlist(cellID string, allowlist *CellAllowlist) {
	ce.mu.Lock()
	defer ce.mu.Unlock()
	ce.cellAllowlist[cellID] = allowlist
}

// GetCellAllowlist returns the allowlist for a Cell.
func (ce *CommandEnforcer) GetCellAllowlist(cellID string) *CellAllowlist {
	ce.mu.RLock()
	defer ce.mu.RUnlock()
	return ce.cellAllowlist[cellID]
}

// RemoveCellAllowlist removes the allowlist for a Cell (back to default).
func (ce *CommandEnforcer) RemoveCellAllowlist(cellID string) {
	ce.mu.Lock()
	defer ce.mu.Unlock()
	delete(ce.cellAllowlist, cellID)
}

// ── Authorization Check ──

// AuthorizeCommand checks if a user role can execute a command on a specific Cell.
// Returns nil if allowed, error with reason if denied.
func (ce *CommandEnforcer) AuthorizeCommand(role, cellID, command string) error {
	ce.mu.RLock()
	defer ce.mu.RUnlock()

	// Step 1: Check cell allowlist (most restrictive first)
	if al, ok := ce.cellAllowlist[cellID]; ok {
		if al.BlockAll {
			return fmt.Errorf("all commands blocked on cell %s", cellID)
		}

		// Check cell-level denied list
		for _, pattern := range al.Denied {
			if matchCommand(pattern, command) {
				return fmt.Errorf("command %q denied by cell %s allowlist (denied: %s)", command, cellID, pattern)
			}
		}

		// Check cell-level allowed list (if non-empty, only these)
		if len(al.Allowed) > 0 {
			allowed := false
			for _, pattern := range al.Allowed {
				if matchCommand(pattern, command) {
					allowed = true
					break
				}
			}
			if !allowed {
				return fmt.Errorf("command %q not in cell %s allowlist", command, cellID)
			}
		}
	}

	// Step 2: Check role policy
	policy, ok := ce.rolePolicies[role]
	if !ok {
		// Unknown role — deny by default
		return fmt.Errorf("unknown role %q — access denied", role)
	}

	if role == RoleAdmin {
		return nil // admin can do anything
	}

	// Check denied patterns first
	for _, pattern := range policy.Denied {
		if matchCommand(pattern, command) {
			return fmt.Errorf("command %q denied by role %s policy (denied: %s)", command, role, pattern)
		}
	}

	// Check allowed patterns
	allowed := false
	for _, pattern := range policy.Allowed {
		if matchCommand(pattern, command) {
			allowed = true
			break
		}
	}

	if !allowed {
		return fmt.Errorf("command %q not allowed for role %s", command, role)
	}

	return nil
}

// ── Simple Glob Matching ──

// matchCommand checks if a command matches a pattern using simple glob semantics.
// Supports:
//   - "*" matches everything
//   - "cmd*" prefix match
//   - "cmd1 cmd2" exact match
//   - "rm *" matches any command starting with "rm "
func matchCommand(pattern, command string) bool {
	if pattern == "*" {
		return true
	}

	// Normalize spaces
	command = strings.TrimSpace(command)
	pattern = strings.TrimSpace(pattern)

	// If pattern contains wildcard
	if strings.Contains(pattern, "*") {
		// Split: prefix* or * or *suffix
		if strings.HasSuffix(pattern, "*") {
			// Prefix match: "python*" → starts with "python"
			prefix := strings.TrimSuffix(pattern, "*")
			prefix = strings.TrimRight(prefix, " ")
			return strings.HasPrefix(command, prefix)
		}
		if strings.HasPrefix(pattern, "*") {
			// Suffix match: "*.py" → ends with ".py"
			suffix := strings.TrimPrefix(pattern, "*")
			suffix = strings.TrimLeft(suffix, " ")
			return strings.HasSuffix(command, suffix)
		}
		// Wildcard in middle: not supported beyond prefix/suffix for simplicity
	}

	// Exact match or prefix (pattern is a prefix of command)
	return command == pattern || strings.HasPrefix(command, pattern+" ")
}

// ── Stats ──

// Stats returns enforcer statistics.
func (ce *CommandEnforcer) Stats() map[string]interface{} {
	ce.mu.RLock()
	defer ce.mu.RUnlock()
	return map[string]interface{}{
		"role_policies":   len(ce.rolePolicies),
		"cell_allowlists": len(ce.cellAllowlist),
		"roles": func() []string {
			roles := make([]string, 0, len(ce.rolePolicies))
			for r := range ce.rolePolicies {
				roles = append(roles, r)
			}
			return roles
		}(),
		"cells": func() []string {
			cells := make([]string, 0, len(ce.cellAllowlist))
			for c := range ce.cellAllowlist {
				cells = append(cells, c)
			}
			return cells
		}(),
	}
}

// LogAuthorized logs a command forwarded to the Cell for execution.
// Final authorization happens on the Cell side via its exec whitelist.
func (ce *CommandEnforcer) LogAuthorized(role, cellID, command string) {
	log.Printf("[CommandPolicy] FORWARDED: role=%s cell=%s cmd=%q", role, cellID, command)
}

// LogDenied logs a denied command execution attempt.
func (ce *CommandEnforcer) LogDenied(role, cellID, command, reason string) {
	log.Printf("[CommandPolicy] DENIED: role=%s cell=%s cmd=%q reason=%s", role, cellID, command, reason)
}
