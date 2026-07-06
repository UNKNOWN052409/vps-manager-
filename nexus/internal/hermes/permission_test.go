package hermes

import "testing"

func TestAllowedRequiresEveryGate(t *testing.T) {
	cfg := Config{Enabled: true, Provider: "local", APIKey: "key", DataScope: []string{"trace"}}
	if !cfg.Allowed("trace") {
		t.Fatal("expected trace scope to be allowed")
	}
	if cfg.Allowed("secrets") {
		t.Fatal("unexpected secrets scope allowed")
	}

	cfg.Enabled = false
	if cfg.Allowed("trace") {
		t.Fatal("disabled Hermes must not be allowed")
	}
}

func TestWildcardScope(t *testing.T) {
	cfg := Config{Enabled: true, Provider: "local", APIKey: "key", DataScope: []string{"*"}}
	if !cfg.Allowed("incident_summary") {
		t.Fatal("expected wildcard scope to allow incident summary")
	}
}
