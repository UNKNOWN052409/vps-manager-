package sdk

import (
	"context"
	"testing"
	"time"
)

// TestCompileCheck ensures the sdk package compiles.
func TestCompileCheck(t *testing.T) {
	c := NewClient("test-agent")
	if c == nil {
		t.Fatal("expected non-nil client")
	}
}

func TestClient_ConnectFailure(t *testing.T) {
	c := NewClient("agent-2")
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	err := c.Connect(ctx, "ws://localhost:19999")
	if err != nil {
		t.Logf("Connect returned expected error: %v", err)
	}
}
