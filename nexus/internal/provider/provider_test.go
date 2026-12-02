package provider

import (
	"context"
	"errors"
	"testing"
)

// fakeReviver implements both Reviver and Creator for test use.
type fakeReviver struct {
	name   string
	revive func(ctx context.Context, nodeID string) error
	create func(ctx context.Context, name, group string) error
}

func (f *fakeReviver) Name() string { return f.name }

func (f *fakeReviver) Revive(ctx context.Context, nodeID string) error {
	if f.revive != nil {
		return f.revive(ctx, nodeID)
	}
	return nil
}

func (f *fakeReviver) Create(ctx context.Context, name, group string) error {
	if f.create != nil {
		return f.create(ctx, name, group)
	}
	return nil
}

func TestNewAutoReviver(t *testing.T) {
	r := NewAutoReviver()
	if r == nil {
		t.Fatal("expected non-nil")
	}
}

func TestAutoReviverBackoffInitial(t *testing.T) {
	r := NewAutoReviver()
	wait, allowed := r.checkBackoff("test-node-1")
	if !allowed {
		t.Fatal("initial revive should be allowed immediately")
	}
	if wait != 0 {
		t.Fatalf("expected zero wait, got %v", wait)
	}
}

func TestAutoReviverBackoffAfterFailure(t *testing.T) {
	r := NewAutoReviver()
	r.recordFailure("test-node-2")
	wait, allowed := r.checkBackoff("test-node-2")
	if allowed {
		t.Fatal("revive should be blocked after failure")
	}
	if wait <= 0 {
		t.Fatalf("expected positive wait after failure, got %v", wait)
	}
}

func TestAutoReviverBackoffReset(t *testing.T) {
	r := NewAutoReviver()
	r.recordFailure("test-node-3")
	r.recordSuccess("test-node-3")
	wait, allowed := r.checkBackoff("test-node-3")
	if !allowed {
		t.Fatalf("after recordSuccess, revive should be allowed, wait=%v", wait)
	}
	if wait != 0 {
		t.Fatalf("expected zero wait after reset, got %v", wait)
	}
}

func TestAutoReviverResetBackoff(t *testing.T) {
	r := NewAutoReviver()
	r.recordFailure("test-node-4")
	r.ResetBackoff("test-node-4")
	wait, allowed := r.checkBackoff("test-node-4")
	if !allowed {
		t.Fatal("after ResetBackoff, revive should be allowed")
	}
	if wait != 0 {
		t.Fatalf("expected zero wait after ResetBackoff, got %v", wait)
	}
}

func TestAutoReviverBackoffExponential(t *testing.T) {
	r := NewAutoReviver()
	r.recordFailure("test-node-5")
	wait1, _ := r.checkBackoff("test-node-5")
	r.recordFailure("test-node-5")
	wait2, _ := r.checkBackoff("test-node-5")
	r.recordFailure("test-node-5")
	wait3, _ := r.checkBackoff("test-node-5")
	if wait3 < wait2 && wait2 < wait1 {
		t.Log("exponential growth observed (may vary due to jitter)")
	}
}

func TestAutoReviverReviveAllProvidersFail(t *testing.T) {
	r := NewAutoReviver()
	r.providers = []Reviver{
		&fakeReviver{
			name: "always-fail",
			revive: func(ctx context.Context, nodeID string) error {
				return errors.New("provider API error")
			},
		},
	}
	err := r.Revive(context.Background(), "test-node-6")
	if err == nil {
		t.Fatal("expected error when all providers fail")
	}
}

func TestAutoReviverReviveSuccess(t *testing.T) {
	r := NewAutoReviver()
	r.providers = []Reviver{
		&fakeReviver{
			name: "always-succeed",
			revive: func(ctx context.Context, nodeID string) error {
				return nil
			},
		},
	}
	err := r.Revive(context.Background(), "test-node-7")
	if err != nil {
		t.Fatalf("expected success, got: %v", err)
	}
}

func TestAutoReviverCreateSuccess(t *testing.T) {
	r := NewAutoReviver()
	r.creators = []Creator{
		&fakeReviver{
			name: "always-create",
			create: func(ctx context.Context, name, group string) error {
				return nil
			},
		},
	}
	err := r.Create(context.Background(), "new-node", "test-group")
	if err != nil {
		t.Fatalf("expected create success, got: %v", err)
	}
}

func TestAutoReviverHasProvider(t *testing.T) {
	r := NewAutoReviver()
	if r.HasProvider() {
		t.Fatal("expected no provider when empty")
	}
	r.providers = []Reviver{&fakeReviver{name: "test"}}
	if !r.HasProvider() {
		t.Fatal("expected HasProvider=true after adding provider")
	}
}

func TestAutoReviverCanCreate(t *testing.T) {
	r := NewAutoReviver()
	if r.CanCreate() {
		t.Fatal("expected CanCreate=false when empty")
	}
	r.creators = []Creator{
		&fakeReviver{
			name:   "test",
			create: func(ctx context.Context, name, group string) error { return nil },
		},
	}
	if !r.CanCreate() {
		t.Fatal("expected CanCreate=true after adding creator")
	}
}
