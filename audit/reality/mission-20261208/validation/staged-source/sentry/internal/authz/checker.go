// Package authz provides a real authorization implementation.
package authz

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/omega-vps/sentry/internal/audit"
)

// CheckerImpl implements the Checker interface.
type CheckerImpl struct {
	mu        sync.RWMutex
	policies  []*Policy
	whitelist *WhitelistImpl
	auditLog  audit.Logger
}

// NewChecker creates an authorization checker with default policies.
func NewChecker() *CheckerImpl {
	return &CheckerImpl{
		policies:  defaultPolicies(),
		whitelist: NewWhitelist(defaultExecWhitelist()),
	}
}

// Authorize checks if a request is allowed.
func (c *CheckerImpl) Authorize(ctx context.Context, req *Request) (*Result, error) {
	if req == nil {
		c.logAudit(ctx, "authorize", "", "failure", fmt.Errorf("empty request"))
		return &Result{Decision: Deny, Reason: "empty request"}, nil
	}

	result, err := c.authorizeInternal(ctx, req)
	if result != nil {
		resultStr := "deny"
		if result.Decision == Allow {
			resultStr = "allow"
		}
		c.logAudit(ctx, string(req.Action), req.Resource.Type+"/"+req.Resource.ID, resultStr, err,
			"principal", req.PrincipalID,
			"reason", result.Reason,
		)
	}
	return result, err
}

func (c *CheckerImpl) authorizeInternal(ctx context.Context, req *Request) (*Result, error) {
	if req == nil {
		return &Result{Decision: Deny, Reason: "empty request"}, nil
	}

	c.mu.RLock()
	policies := make([]*Policy, len(c.policies))
	copy(policies, c.policies)
	c.mu.RUnlock()

	// Sort by priority (higher = evaluated first)
	sort.Slice(policies, func(i, j int) bool {
		return policies[i].Priority > policies[j].Priority
	})

	for _, p := range policies {
		if !matchesPrincipal(p, req.PrincipalID) {
			continue
		}
		if !matchesAction(p, req.Action) {
			continue
		}
		if !matchesResource(p, req.Resource) {
			continue
		}
		if p.Effect == Deny {
			return &Result{Decision: Deny, Reason: fmt.Sprintf("denied by policy %q: %s", p.ID, p.Description)}, nil
		}
		return &Result{Decision: Allow, Reason: fmt.Sprintf("allowed by policy %q", p.ID)}, nil
	}

	return &Result{Decision: Deny, Reason: "no matching policy"}, nil
}

// AuthorizeBatch checks multiple requests in one call.
func (c *CheckerImpl) AuthorizeBatch(ctx context.Context, reqs []*Request) ([]*Result, error) {
	results := make([]*Result, len(reqs))
	for i, req := range reqs {
		r, err := c.Authorize(ctx, req)
		if err != nil {
			return nil, err
		}
		results[i] = r
	}
	return results, nil
}

// SetAuditLogger sets the audit logger for this checker.
func (c *CheckerImpl) SetAuditLogger(l audit.Logger) {
	c.auditLog = l
}

func (c *CheckerImpl) logAudit(ctx context.Context, action, resource, result string, err error, meta ...string) {
	if c.auditLog == nil {
		return
	}
	sev := audit.SeverityInfo
	if result == "deny" || result == "failure" || err != nil {
		sev = audit.SeverityWarning
	}
	c.auditLog.Logf(ctx, audit.CategoryAuthz, sev, "", action, resource, result, err, meta...)
}

// SetWhitelist sets the exec command whitelist.
func (c *CheckerImpl) SetWhitelist(w *WhitelistImpl) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.whitelist = w
}

// Whitelist returns the exec whitelist.
func (c *CheckerImpl) Whitelist() *WhitelistImpl {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.whitelist
}

// AddPolicy adds an authorization policy.
func (c *CheckerImpl) AddPolicy(p *Policy) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.policies = append(c.policies, p)
	return nil
}

// RemovePolicy removes a policy by ID.
func (c *CheckerImpl) RemovePolicy(id string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i, p := range c.policies {
		if p.ID == id {
			c.policies = append(c.policies[:i], c.policies[i+1:]...)
			return nil
		}
	}
	return fmt.Errorf("authz: policy %q not found", id)
}

func matchesPrincipal(p *Policy, principalID string) bool {
	for _, pid := range p.Principals {
		if pid == "*" || pid == principalID {
			return true
		}
	}
	return false
}

func matchesAction(p *Policy, action Action) bool {
	for _, a := range p.Actions {
		if a == "*" || string(a) == string(action) {
			return true
		}
	}
	return false
}

func matchesResource(p *Policy, res Resource) bool {
	for _, r := range p.Resources {
		if r == "*" {
			return true
		}
		// "/**" is a depth-unbounded prefix match: filepath.Match's star
		// never crosses separators, so "/etc/**" would silently stop
		// protecting nested paths like /etc/ssh/sshd_config — and its
		// behavior even differs between Windows and Linux. Treat the
		// trailing "**" as "this prefix and everything under it".
		if strings.HasSuffix(r, "/**") {
			if strings.HasPrefix(res.Path, strings.TrimSuffix(r, "**")) {
				return true
			}
		}
		// Glob-style matching for paths
		if matched, _ := filepath.Match(r, res.Path); matched {
			return true
		}
		if res.Type != "" && r == res.Type {
			return true
		}
	}
	return false
}

func defaultPolicies() []*Policy {
	return []*Policy{
		{
			ID:          "admin-full-access",
			Actions:     []Action{"*"},
			Principals:  []string{"admin"},
			Resources:   []string{"*"},
			Effect:      Allow,
			Priority:    100,
			Description: "Full access for admin principals",
		},
		{
			ID:          "deny-system-paths",
			Actions:     []Action{ActionWriteFile, ActionDeleteFile},
			Principals:  []string{"*"},
			Resources:   []string{"/etc/**", "/usr/**", "/boot/**", "/sys/**", "/proc/**"},
			Effect:      Deny,
			Priority:    90,
			Description: "Protect system paths from writes/deletes",
		},
		{
			ID:          "allow-read-files",
			Actions:     []Action{ActionReadFile},
			Principals:  []string{"*"},
			Resources:   []string{"/**"},
			Effect:      Allow,
			Priority:    50,
			Description: "Allow reading any file",
		},
	}
}

// ── Whitelist ──

// WhitelistImpl implements the Whitelist interface.
type WhitelistImpl struct {
	mu           sync.RWMutex
	commands     []string
	unrestricted bool
}

// NewWhitelist creates a command whitelist.
func NewWhitelist(commands []string) *WhitelistImpl {
	return &WhitelistImpl{commands: commands}
}

// IsAllowed checks if a command is in the whitelist.
// Also rejects commands containing shell injection characters.
func (w *WhitelistImpl) IsAllowed(cmd string) bool {
	w.mu.RLock()
	defer w.mu.RUnlock()
	if w.unrestricted || w.commands == nil {
		return true
	}

	// Reject shell injection patterns
	if hasShellInjection(cmd) {
		return false
	}

	for _, c := range w.commands {
		if c == cmd {
			return true
		}
	}
	return false
}

// hasShellInjection checks for shell metacharacters that could be used
// for command injection: semicolons, pipes, redirects, command chaining,
// backticks, and command substitution.
func hasShellInjection(cmd string) bool {
	// These patterns are never legitimate in a monitored command
	dangerous := []string{
		";",    // command separator
		"|",    // pipe
		">",    // redirect out
		"<",    // redirect in
		"`",    // backtick command substitution
		"$(",   // $() command substitution
		"&&",   // AND chaining
		"||",   // OR chaining
	}
	for _, d := range dangerous {
		if strings.Contains(cmd, d) {
			return true
		}
	}
	return false
}

// Allowed returns the full whitelist.
func (w *WhitelistImpl) Allowed() []string {
	w.mu.RLock()
	defer w.mu.RUnlock()
	out := make([]string, len(w.commands))
	copy(out, w.commands)
	return out
}

// SetAllowed replaces the whitelist.
func (w *WhitelistImpl) SetAllowed(cmds []string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.commands = cmds
}

// SetUnrestricted sets whether all commands are allowed.
func (w *WhitelistImpl) SetUnrestricted(v bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.unrestricted = v
}

// IsUnrestricted returns true if whitelist is disabled.
func (w *WhitelistImpl) IsUnrestricted() bool {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.unrestricted
}

func defaultExecWhitelist() []string {
	return []string{
		"uptime", "df -h", "free -m", "ps aux",
		"hostname", "uname -a", "whoami", "id",
		"date", "pwd", "ls -la", "ip addr",
		"ss -tlnp", "cat /proc/loadavg", "cat /proc/meminfo",
	}
}
