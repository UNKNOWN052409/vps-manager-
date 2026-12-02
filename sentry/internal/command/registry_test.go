package command

import (
	"context"
	"errors"
	"testing"
)

func TestNewRegistry(t *testing.T) {
	r := NewRegistry()
	if r == nil {
		t.Fatal("expected non-nil registry")
	}
}

func TestRegistry_RegisterAndGet(t *testing.T) {
	r := NewRegistry()

	h := NewHandlerFunc("test-cmd", func(ctx context.Context, params map[string]string) (*Result, error) {
		return &Result{Success: true, Output: "ok"}, nil
	})

	err := r.Register(h)
	if err != nil {
		t.Fatalf("Register failed: %v", err)
	}

	got, ok := r.Get("test-cmd")
	if !ok {
		t.Fatal("expected to find handler")
	}
	if got.Name() != "test-cmd" {
		t.Errorf("expected name 'test-cmd', got %q", got.Name())
	}
}

func TestRegistry_RegisterNil(t *testing.T) {
	r := NewRegistry()
	err := r.Register(nil)
	if err == nil {
		t.Error("expected error registering nil handler")
	}
}

func TestRegistry_RegisterDuplicate(t *testing.T) {
	r := NewRegistry()
	h := NewHandlerFunc("dup", func(ctx context.Context, params map[string]string) (*Result, error) {
		return &Result{Success: true}, nil
	})

	r.Register(h)
	err := r.Register(h)
	if err == nil {
		t.Error("expected error registering duplicate handler")
	}
}

func TestRegistry_Execute(t *testing.T) {
	r := NewRegistry()

	r.Register(NewHandlerFunc("greet", func(ctx context.Context, params map[string]string) (*Result, error) {
		name := params["name"]
		if name == "" {
			name = "world"
		}
		return &Result{Success: true, Output: "hello " + name}, nil
	}))

	result, err := r.Execute(context.Background(), "greet", map[string]string{"name": "test"})
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	if !result.Success {
		t.Error("expected success")
	}
	if result.Output != "hello test" {
		t.Errorf("expected 'hello test', got %q", result.Output)
	}
}

func TestRegistry_ExecuteUnknown(t *testing.T) {
	r := NewRegistry()
	_, err := r.Execute(context.Background(), "unknown", nil)
	if err == nil {
		t.Error("expected error for unknown command")
	}
}

func TestRegistry_Unregister(t *testing.T) {
	r := NewRegistry()
	r.Register(NewHandlerFunc("temp", func(ctx context.Context, params map[string]string) (*Result, error) {
		return &Result{Success: true}, nil
	}))

	r.Unregister("temp")

	_, ok := r.Get("temp")
	if ok {
		t.Error("expected handler to be removed after Unregister")
	}
}

func TestRegistry_List(t *testing.T) {
	r := NewRegistry()
	r.Register(NewHandlerFunc("cmd1", nil))
	r.Register(NewHandlerFunc("cmd2", nil))

	names := r.List()
	if len(names) != 2 {
		t.Errorf("expected 2 names, got %d", len(names))
	}
}

func TestHandlerFunc_Validate(t *testing.T) {
	h := NewHandlerFunc("test", func(ctx context.Context, params map[string]string) (*Result, error) {
		return &Result{Success: true}, nil
	})
	err := h.Validate(nil)
	if err != nil {
		t.Errorf("expected nil error from default Validate, got %v", err)
	}
}

func TestRegistry_ExecuteWithError(t *testing.T) {
	r := NewRegistry()
	r.Register(NewHandlerFunc("err-cmd", func(ctx context.Context, params map[string]string) (*Result, error) {
		return nil, errors.New("command error")
	}))

	_, err := r.Execute(context.Background(), "err-cmd", nil)
	if err == nil {
		t.Error("expected error from command handler")
	}
}
