package consensus

import (
	"testing"
)

func TestDefaultConfig(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.NodeID != "" {
		t.Logf("Default NodeID = %q", cfg.NodeID)
	}
}

func TestNewNode_EmptyID(t *testing.T) {
	_, err := New(Config{})
	if err == nil {
		t.Error("expected error with empty config")
	}
}
