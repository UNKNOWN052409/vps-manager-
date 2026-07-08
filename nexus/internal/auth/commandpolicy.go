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
	"database/sql"
	"encoding/json"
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
				"rm *", "rm -rf *", "dd *",
				"mkfs*", "fdisk*", "reboot", "shutdown", "poweroff",
				"kill -9*", "killall*",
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
	db            *sql.DB
}

// NewCommandEnforcer creates a command policy enforcer with default role policies.
func NewCommandEnforcer() *CommandEnforcer {
	return &CommandEnforcer{
		rolePolicies:  DefaultRolePolicies(),
		cellAllowlist: make(map[string]*CellAllowlist),
	}
}

// NewPersistentCommandEnforcer creates a command enforcer backed by SQLite.
func NewPersistentCommandEnforcer(db *sql.DB) (*CommandEnforcer, error) {
	ce := NewCommandEnforcer()
	ce.db = db
	if err := ce.initPersistence(); err != nil {
		return nil, err
	}
	if err := ce.loadPersistedPolicies(); err != nil {
		return nil, err
	}
	return ce, nil
}

func (ce *CommandEnforcer) initPersistence() error {
	if ce.db == nil {
		return nil
	}
	_, err := ce.db.Exec(`
		CREATE TABLE IF NOT EXISTS command_role_policies (
			role TEXT PRIMARY KEY,
			allowed_json TEXT NOT NULL,
			denied_json TEXT NOT NULL,
			max_args INTEGER NOT NULL DEFAULT 0,
			block_net INTEGER NOT NULL DEFAULT 0,
			block_fs_write INTEGER NOT NULL DEFAULT 0,
			updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
		);
		CREATE TABLE IF NOT EXISTS command_cell_allowlists (
			cell_id TEXT PRIMARY KEY,
			allowed_json TEXT NOT NULL,
			denied_json TEXT NOT NULL,
			block_all INTEGER NOT NULL DEFAULT 0,
			max_commands INTEGER NOT NULL DEFAULT 0,
			updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
		);
	`)
	if err != nil {
		return fmt.Errorf("command policy tables: %w", err)
	}
	return nil
}

func (ce *CommandEnforcer) loadPersistedPolicies() error {
	if ce.db == nil {
		return nil
	}
	rows, err := ce.db.Query("SELECT role, allowed_json, denied_json, max_args, block_net, block_fs_write FROM command_role_policies")
	if err != nil {
		return fmt.Errorf("load role command policies: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var p CommandPolicy
		var allowedJSON, deniedJSON string
		var blockNet, blockFSWrite int
		if err := rows.Scan(&p.Role, &allowedJSON, &deniedJSON, &p.MaxArgs, &blockNet, &blockFSWrite); err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(allowedJSON), &p.Allowed); err != nil {
			return fmt.Errorf("decode allowed policy for role %s: %w", p.Role, err)
		}
		if err := json.Unmarshal([]byte(deniedJSON), &p.Denied); err != nil {
			return fmt.Errorf("decode denied policy for role %s: %w", p.Role, err)
		}
		p.BlockNet = blockNet != 0
		p.BlockFSWrite = blockFSWrite != 0
		ce.rolePolicies[p.Role] = &p
	}
	if err := rows.Err(); err != nil {
		return err
	}

	rows, err = ce.db.Query("SELECT cell_id, allowed_json, denied_json, block_all, max_commands FROM command_cell_allowlists")
	if err != nil {
		return fmt.Errorf("load cell command allowlists: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var al CellAllowlist
		var allowedJSON, deniedJSON string
		var blockAll int
		if err := rows.Scan(&al.CellID, &allowedJSON, &deniedJSON, &blockAll, &al.MaxCommands); err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(allowedJSON), &al.Allowed); err != nil {
			return fmt.Errorf("decode allowed commands for cell %s: %w", al.CellID, err)
		}
		if err := json.Unmarshal([]byte(deniedJSON), &al.Denied); err != nil {
			return fmt.Errorf("decode denied commands for cell %s: %w", al.CellID, err)
		}
		al.BlockAll = blockAll != 0
		ce.cellAllowlist[al.CellID] = &al
	}
	return rows.Err()
}

// ── Role Policy Management ──

// SetRolePolicy sets or replaces the command policy for a role.
func (ce *CommandEnforcer) SetRolePolicy(policy *CommandPolicy) {
	ce.mu.Lock()
	defer ce.mu.Unlock()
	ce.rolePolicies[policy.Role] = policy
	if ce.db != nil {
		if err := ce.persistRolePolicy(policy); err != nil {
			log.Printf("[CommandPolicy] persist role policy %s failed: %v", policy.Role, err)
		}
	}
}

func (ce *CommandEnforcer) persistRolePolicy(policy *CommandPolicy) error {
	allowed, err := json.Marshal(policy.Allowed)
	if err != nil {
		return err
	}
	denied, err := json.Marshal(policy.Denied)
	if err != nil {
		return err
	}
	_, err = ce.db.Exec(`
		INSERT OR REPLACE INTO command_role_policies
		(role, allowed_json, denied_json, max_args, block_net, block_fs_write, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, CURRENT_TIMESTAMP)`,
		policy.Role, string(allowed), string(denied), policy.MaxArgs, boolInt(policy.BlockNet), boolInt(policy.BlockFSWrite),
	)
	return err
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
	allowlist.CellID = cellID
	ce.cellAllowlist[cellID] = allowlist
	if ce.db != nil {
		if err := ce.persistCellAllowlist(allowlist); err != nil {
			log.Printf("[CommandPolicy] persist cell allowlist %s failed: %v", cellID, err)
		}
	}
}

func (ce *CommandEnforcer) persistCellAllowlist(allowlist *CellAllowlist) error {
	allowed, err := json.Marshal(allowlist.Allowed)
	if err != nil {
		return err
	}
	denied, err := json.Marshal(allowlist.Denied)
	if err != nil {
		return err
	}
	_, err = ce.db.Exec(`
		INSERT OR REPLACE INTO command_cell_allowlists
		(cell_id, allowed_json, denied_json, block_all, max_commands, updated_at)
		VALUES (?, ?, ?, ?, ?, CURRENT_TIMESTAMP)`,
		allowlist.CellID, string(allowed), string(denied), boolInt(allowlist.BlockAll), allowlist.MaxCommands,
	)
	return err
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
	if ce.db != nil {
		if _, err := ce.db.Exec("DELETE FROM command_cell_allowlists WHERE cell_id=?", cellID); err != nil {
			log.Printf("[CommandPolicy] delete cell allowlist %s failed: %v", cellID, err)
		}
	}
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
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
