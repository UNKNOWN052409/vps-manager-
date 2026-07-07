package events

import (
	"testing"
)

func TestNewRecorder_NilLogger(t *testing.T) {
	r := NewRecorder(nil)
	if r == nil {
		t.Fatal("expected non-nil recorder")
	}
}

func TestEventTypes(t *testing.T) {
	if Type("") == "" {
		t.Log("Event type can be empty")
	}
}

func TestRecorderPublish(t *testing.T) {
	r := NewRecorder(nil)
	if r == nil {
		t.Fatal("recorder should be non-nil")
	}
}
