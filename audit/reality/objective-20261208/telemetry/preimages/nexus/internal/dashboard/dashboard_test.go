package dashboard

import (
	"testing"
)

func TestNewDecaHandler(t *testing.T) {
	h := NewDecaHandler(nil)
	if h == nil {
		t.Fatal("expected non-nil")
	}
}

func TestNewHandler_Basic(t *testing.T) {
	h := NewHandler(nil, "test-nexus", true, nil, nil)
	if h == nil {
		t.Fatal("expected non-nil")
	}
}
