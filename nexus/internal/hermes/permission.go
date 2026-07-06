// Package hermes defines the optional AI advisor boundary for Fabric.
//
// Fabric's runtime is passive-first and does not require this package. Hermes may
// advise only when the user explicitly enables it, provides credentials or a local
// endpoint, and grants a data scope for the requested operation.
package hermes

import (
	"os"
	"strings"
)

// Config describes the user-controlled Hermes advisor gate.
type Config struct {
	Enabled   bool
	Provider  string
	APIKey    string
	DataScope []string
}

// LoadConfig reads the permission gate from environment variables.
func LoadConfig() Config {
	return Config{
		Enabled:   os.Getenv("FABRIC_HERMES_ENABLED") == "1",
		Provider:  os.Getenv("FABRIC_HERMES_PROVIDER"),
		APIKey:    os.Getenv("FABRIC_HERMES_API_KEY"),
		DataScope: splitScopes(os.Getenv("FABRIC_HERMES_ALLOW_DATA")),
	}
}

// Allowed returns true only when Hermes can be used for a data scope.
func (c Config) Allowed(scope string) bool {
	if !c.Enabled || c.Provider == "" || c.APIKey == "" || scope == "" {
		return false
	}
	for _, allowed := range c.DataScope {
		if allowed == "*" || allowed == scope {
			return true
		}
	}
	return false
}

func splitScopes(raw string) []string {
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}
