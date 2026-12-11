// Package waf implements a Web Application Firewall for the Web Hosting Runtime.
// It inspects HTTP requests against OWASP Top 10 rule sets and returns
// block/log/challenge actions.
package waf

import (
	"regexp"
	"sync"
)

// ── Categories ──────────────────────────────────────────────────────────────

// Category classifies the type of attack a rule detects.
type Category string

const (
	CatSQLInjection     Category = "sql_injection"
	CatXSS              Category = "xss"
	CatPathTraversal    Category = "path_traversal"
	CatCommandInjection Category = "command_injection"
	CatLFI              Category = "lfi"
	CatRFI              Category = "rfi"
	CatSSRF             Category = "ssrf"
	CatOpenRedirect     Category = "open_redirect"
	CatRCE              Category = "rce"
)

// ── Severity ────────────────────────────────────────────────────────────────

type Severity int

const (
	SeverityLow      Severity = 1
	SeverityMedium   Severity = 2
	SeverityHigh     Severity = 3
	SeverityCritical Severity = 4
)

func (s Severity) String() string {
	switch s {
	case SeverityLow:
		return "low"
	case SeverityMedium:
		return "medium"
	case SeverityHigh:
		return "high"
	case SeverityCritical:
		return "critical"
	default:
		return "unknown"
	}
}

// ── Action ──────────────────────────────────────────────────────────────────

// Action is the action taken when a rule matches.
type Action int

const (
	ActionLogOnly  Action = iota // Log the match, allow request
	ActionBlock                  // Block the request
	ActionChallenge              // Issue PoW challenge
)

func (a Action) String() string {
	switch a {
	case ActionLogOnly:
		return "log"
	case ActionBlock:
		return "block"
	case ActionChallenge:
		return "challenge"
	default:
		return "unknown"
	}
}

// ── Rule ────────────────────────────────────────────────────────────────────

// Rule defines a single WAF inspection rule.
type Rule struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Category    Category `json:"category"`
	Severity    Severity `json:"severity"`
	Action      Action   `json:"action"`
	Pattern     string   `json:"pattern"`
	compiled    *regexp.Regexp
	Target      string `json:"target"` // uri, query, body, headers, cookies
	Enabled     bool   `json:"enabled"`
	Description string `json:"description"`
}

// MatchResult carries the result of a rule match.
type MatchResult struct {
	RuleID   string   `json:"rule_id"`
	RuleName string   `json:"rule_name"`
	Category Category `json:"category"`
	Severity Severity `json:"severity"`
	Action   Action   `json:"action"`
	Matched  string   `json:"matched,omitempty"`
	Target   string   `json:"target,omitempty"`
}

// ── Default OWASP Rules ─────────────────────────────────────────────────────

// DefaultRuleSet returns the built-in OWASP Top 10 rule set.
// Each regex pattern is written for Go's RE2 engine.
// In raw strings (backticks), each backslash is literal.
// For regex class escapes use single backslash: \s, \d, \w.
// For literal chars use escaped single backslash: \., \/, \(, \), \*, \\.
func DefaultRuleSet() []Rule {
	return []Rule{
		// ── SQL Injection ──
		{
			ID: "SQL001", Name: "SQL Injection - tautology", Category: CatSQLInjection,
			Severity: SeverityCritical, Action: ActionBlock, Enabled: true,
			Pattern: `(?i)(?:\A|\s)(?:OR|AND)\s+\d+\s*[=<>]+\s*\d+`,
			Target: "query", Description: "SQL tautology patterns (OR 1=1, etc.)",
		},
		{
			ID: "SQL002", Name: "SQL Injection - UNION", Category: CatSQLInjection,
			Severity: SeverityCritical, Action: ActionBlock, Enabled: true,
			Pattern: `(?i)UNION\s+(?:ALL\s+)?SELECT`,
			Target: "query", Description: "UNION SELECT injection",
		},
		{
			ID: "SQL003", Name: "SQL Injection - comments", Category: CatSQLInjection,
			Severity: SeverityCritical, Action: ActionBlock, Enabled: true,
			Pattern: `--\s+|#|/\*|\*/`,
			Target: "query", Description: "SQL comment injection (--, #, /* */)",
		},
		{
			ID: "SQL004", Name: "SQL Injection - time-based blind", Category: CatSQLInjection,
			Severity: SeverityCritical, Action: ActionBlock, Enabled: true,
			Pattern: `(?i)(?:SLEEP|BENCHMARK|WAITFOR|PG_SLEEP|DBMS_LOCK)\s*\(`,
			Target: "query", Description: "SLEEP/BENCHMARK/WaitFor delay patterns",
		},
		{
			ID: "SQL005", Name: "SQL Injection - stacked queries", Category: CatSQLInjection,
			Severity: SeverityCritical, Action: ActionBlock, Enabled: true,
			Pattern: `;\s*(?:DROP|DELETE|INSERT|UPDATE|CREATE|ALTER|EXEC|EXECUTE)`,
			Target: "query", Description: "Stacked query injection (; DROP, ; DELETE)",
		},
		{
			ID: "SQL006", Name: "SQL Injection - information_schema", Category: CatSQLInjection,
			Severity: SeverityHigh, Action: ActionBlock, Enabled: true,
			Pattern: `(?i)INFORMATION_SCHEMA`,
			Target: "query", Description: "Schema enumeration patterns",
		},

		// ── XSS ──
		{
			ID: "XSS001", Name: "XSS - script tag", Category: CatXSS,
			Severity: SeverityHigh, Action: ActionBlock, Enabled: true,
			Pattern: `(?i)<script[^>]*>[^<]*<\/script>`,
			Target: "uri", Description: "<script> tag injection",
		},
		{
			ID: "XSS007", Name: "XSS - script tag body", Category: CatXSS,
			Severity: SeverityHigh, Action: ActionBlock, Enabled: true,
			Pattern: `(?i)<script[^>]*>[^<]*<\/script>`,
			Target: "body", Description: "<script> tag in request body",
		},
		{
			ID: "XSS002", Name: "XSS - event handlers", Category: CatXSS,
			Severity: SeverityHigh, Action: ActionBlock, Enabled: true,
			Pattern: `(?i)\s(?:onerror|onload|onclick|onmouseover|onfocus|onblur|onchange|onsubmit|onreset|onselect|onkeydown|onkeypress|onkeyup)\s*=`,
			Target: "uri", Description: "HTML event handler attributes",
		},
		{
			ID: "XSS003", Name: "XSS - javascript URI", Category: CatXSS,
			Severity: SeverityHigh, Action: ActionBlock, Enabled: true,
			Pattern: `(?i)javascript\s*:`,
			Target: "uri", Description: "javascript: URI scheme in attributes",
		},
		{
			ID: "XSS004", Name: "XSS - data URI", Category: CatXSS,
			Severity: SeverityMedium, Action: ActionBlock, Enabled: true,
			Pattern: `(?i)data\s*:\s*(?:text/html|application/javascript|text/javascript)`,
			Target: "uri", Description: "data: URI scheme in script context",
		},
		{
			ID: "XSS005", Name: "XSS - document.cookie", Category: CatXSS,
			Severity: SeverityHigh, Action: ActionBlock, Enabled: true,
			Pattern: `(?i)document\.cookie`,
			Target: "body", Description: "Cookie theft via document.cookie",
		},
		{
			ID: "XSS006", Name: "XSS - expression()", Category: CatXSS,
			Severity: SeverityHigh, Action: ActionBlock, Enabled: true,
			Pattern: `(?i)expression\s*\(`,
			Target: "uri", Description: "CSS expression() injection",
		},

		// ── Path Traversal ──
		{
			ID: "PT001", Name: "Path Traversal - parent dir", Category: CatPathTraversal,
			Severity: SeverityHigh, Action: ActionBlock, Enabled: true,
			Pattern: `(?:\.\.\/|\.\.\\)`,
			Target: "uri", Description: "Directory traversal with ../",
		},
		{
			ID: "PT002", Name: "Path Traversal - encoded", Category: CatPathTraversal,
			Severity: SeverityHigh, Action: ActionBlock, Enabled: true,
			Pattern: `(?i)(?:%2e%2e%2f|%2e%2e\/|%252e%252e%252f|%c0%ae%c0%ae%c0%af)`,
			Target: "uri", Description: "URL-encoded path traversal",
		},

		// ── Command Injection ──
		{
			ID: "CMD001", Name: "Command Injection - pipe", Category: CatCommandInjection,
			Severity: SeverityCritical, Action: ActionBlock, Enabled: true,
			Pattern: `\|\s+(?:whoami|id|cat|ls|pwd|uname|ifconfig|ipconfig|netstat|hostname|curl|wget)`,
			Target: "query", Description: "Pipe-based command injection",
		},
		{
			ID: "CMD002", Name: "Command Injection - subshell", Category: CatCommandInjection,
			Severity: SeverityCritical, Action: ActionBlock, Enabled: true,
			Pattern: `\$\([^)]+\)`,
			Target: "query", Description: "Subshell command injection ($())",
		},
		{
			ID: "CMD003", Name: "Command Injection - semicolon", Category: CatCommandInjection,
			Severity: SeverityCritical, Action: ActionBlock, Enabled: true,
			Pattern: `;\s+(?:rm|wget|curl|bash|sh|python|perl|ruby|nc|ncat|cat|chmod|chown|kill|pkill)`,
			Target: "query", Description: "Semicolon command chaining",
		},
		{
			ID: "CMD004", Name: "Command Injection - redirect", Category: CatCommandInjection,
			Severity: SeverityHigh, Action: ActionBlock, Enabled: true,
			Pattern: `>{2,3}\s+(?:\/tmp|\/etc|\/dev|\/proc|\/var|\/root|\/home)`,
			Target: "query", Description: "Output redirect in command injection",
		},

		// ── LFI / RFI ──
		{
			ID: "LFI001", Name: "Local File Include - wrapper", Category: CatLFI,
			Severity: SeverityCritical, Action: ActionBlock, Enabled: true,
			Pattern: `(?i)(?:php|file|expect|phar|compress|zip|glob|data)://`,
			Target: "query", Description: "PHP wrapper-based LFI",
		},
		{
			ID: "RFI001", Name: "Remote File Include", Category: CatRFI,
			Severity: SeverityCritical, Action: ActionBlock, Enabled: true,
			Pattern: `(?i)(?:include|require)(?:_once)?\s*[(\s]+['\"]https?://`,
			Target: "query", Description: "Remote file inclusion (http:// in include path)",
		},

		// ── SSRF ──
		{
			ID: "SSRF001", Name: "SSRF - private IP", Category: CatSSRF,
			Severity: SeverityHigh, Action: ActionBlock, Enabled: true,
			Pattern: `(?:https?://)(?:10\.|172\.(?:1[6-9]|2\d|3[01])\.|192\.168\.)`,
			Target: "query", Description: "SSRF targeting private/internal",
		},
		{
			ID: "SSRF002", Name: "SSRF - metadata endpoint", Category: CatSSRF,
			Severity: SeverityCritical, Action: ActionBlock, Enabled: true,
			Pattern: `(?:https?://)(?:169\.254|100\.100\.)`,
			Target: "query", Description: "Cloud metadata endpoint (169.254.x.x)",
		},
		{
			ID: "SSRF003", Name: "SSRF - localhost", Category: CatSSRF,
			Severity: SeverityHigh, Action: ActionBlock, Enabled: true,
			Pattern: `(?:https?://)(?:127\.0\.0\.1|localhost|0\.0\.0\.0|\[::1\])`,
			Target: "query", Description: "SSRF targeting localhost/127.0.0.1",
		},

		// ── Open Redirect ──
		{
			ID: "OR001", Name: "Open Redirect - protocol", Category: CatOpenRedirect,
			Severity: SeverityMedium, Action: ActionBlock, Enabled: true,
			Pattern: `(?:\?|&)(?:url|redirect|return|next|to|target|dest|link|site|location)\s*=\s*//`,
			Target: "query", Description: "Open redirect to external protocol",
		},

		// ── RCE ──
		{
			ID: "RCE001", Name: "RCE - base64 decode", Category: CatRCE,
			Severity: SeverityCritical, Action: ActionBlock, Enabled: true,
			Pattern: `(?i)(?:echo|printf)\s+[A-Za-z0-9+/=]{20,}\s*\|\s*(?:base64|openssl)\s*(?:-d|enc)`,
			Target: "query", Description: "Base64-encoded RCE payloads",
		},
		{
			ID: "RCE002", Name: "RCE - wget/curl pipe", Category: CatRCE,
			Severity: SeverityCritical, Action: ActionBlock, Enabled: true,
			Pattern: `(?i)(?:wget|curl)\s+(?:-q|-s|--quiet|--silent)?\s*https?://[^\s]+\s*\|\s*(?:sh|bash)`,
			Target: "query", Description: "Remote payload download and execution",
		},
	}
}

// ── Rule Set Compilation ────────────────────────────────────────────────────

// CompileRules compiles all regex patterns in a rule set. Call once at startup.
func CompileRules(rules []Rule) error {
	patterns := map[string]*regexp.Regexp{}
	for i := range rules {
		r := &rules[i]
		if !r.Enabled {
			continue
		}
		// Use cached compiled pattern if same pattern appears in multiple rules
		re, ok := patterns[r.Pattern]
		if !ok && r.Pattern != "" {
			var err error
			re, err = regexp.Compile(r.Pattern)
			if err != nil {
				return err
			}
			patterns[r.Pattern] = re
		}
		r.compiled = re
	}
	return nil
}

// ── Engine ──────────────────────────────────────────────────────────────────

// Engine is the WAF inspection engine. It evaluates incoming HTTP request
// fields (URI, query, body, headers, cookies) against the rule set.
type Engine struct {
	mu    sync.RWMutex
	rules []Rule
}

// NewEngine creates a WAF engine with the given rules. If rules is nil,
// the default OWASP rule set is used.
func NewEngine(rules []Rule) (*Engine, error) {
	if rules == nil {
		rules = DefaultRuleSet()
	}
	if err := CompileRules(rules); err != nil {
		return nil, err
	}
	return &Engine{rules: rules}, nil
}

// InspectURI checks the request URI (path + query string) against all rules.
func (e *Engine) InspectURI(uri string) []MatchResult {
	return e.inspect("uri", uri)
}

// InspectQuery checks the raw query string against all applicable rules.
func (e *Engine) InspectQuery(query string) []MatchResult {
	return e.inspect("query", query)
}

// InspectBody checks the request body against all applicable rules.
func (e *Engine) InspectBody(body string) []MatchResult {
	return e.inspect("body", body)
}

// InspectAll runs all WAF inspections and returns all matches.
func (e *Engine) InspectAll(uri, query, body string) []MatchResult {
	var results []MatchResult
	results = append(results, e.InspectURI(uri)...)
	results = append(results, e.InspectQuery(query)...)
	results = append(results, e.InspectBody(body)...)
	return results
}

// IsBlocked returns true if any rule matched with ActionBlock.
func (e *Engine) IsBlocked(results []MatchResult) bool {
	for _, r := range results {
		if r.Action == ActionBlock {
			return true
		}
	}
	return false
}

// HasCritical returns true if any rule matched with Critical severity.
func (e *Engine) HasCritical(results []MatchResult) bool {
	for _, r := range results {
		if r.Severity == SeverityCritical {
			return true
		}
	}
	return false
}

// Rules returns a copy of the current rule set.
func (e *Engine) Rules() []Rule {
	e.mu.RLock()
	defer e.mu.RUnlock()
	rules := make([]Rule, len(e.rules))
	copy(rules, e.rules)
	return rules
}

// UpdateRules replaces the rule set at runtime.
func (e *Engine) UpdateRules(rules []Rule) error {
	if err := CompileRules(rules); err != nil {
		return err
	}
	e.mu.Lock()
	e.rules = rules
	e.mu.Unlock()
	return nil
}

// ── Internal ────────────────────────────────────────────────────────────────

func (e *Engine) inspect(target, input string) []MatchResult {
	e.mu.RLock()
	defer e.mu.RUnlock()

	var results []MatchResult
	for _, rule := range e.rules {
		if !rule.Enabled {
			continue
		}
		if rule.Target != "" && rule.Target != target {
			continue
		}
		if rule.compiled == nil || rule.Pattern == "" {
			continue
		}
		loc := rule.compiled.FindStringIndex(input)
		if loc != nil {
			matched := input[loc[0]:loc[1]]
			if len(matched) > 64 {
				matched = matched[:64]
			}
			results = append(results, MatchResult{
				RuleID:   rule.ID,
				RuleName: rule.Name,
				Category: rule.Category,
				Severity: rule.Severity,
				Action:   rule.Action,
				Matched:  matched,
				Target:   target,
			})
		}
	}
	return results
}
