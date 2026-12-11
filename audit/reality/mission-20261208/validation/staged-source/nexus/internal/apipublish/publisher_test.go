package apipublish

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestNewPublisher(t *testing.T) {
	p := NewPublisher("http://localhost:9090", nil)
	if p == nil {
		t.Fatal("NewPublisher returned nil")
	}
	if len(p.endpoints) != 0 {
		t.Fatalf("expected 0 endpoints, got %d", len(p.endpoints))
	}
}

func TestPublisher_Publish(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("backend ok"))
	}))
	defer backend.Close()

	mux := http.NewServeMux()
	p := NewPublisher("http://fabric:9090", mux)

	ep, err := p.Publish("test-api", backend.URL, 0)
	if err != nil {
		t.Fatalf("Publish: %v", err)
	}
	if ep.Name != "test-api" {
		t.Fatalf("expected name test-api, got %s", ep.Name)
	}
	if p.endpoints["test-api"] == nil {
		t.Fatal("endpoint not registered")
	}
}

func TestPublisher_Get(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer backend.Close()

	p := NewPublisher("http://fabric:9090", nil)
	_, err := p.Publish("get-test", backend.URL, 0)
	if err != nil {
		t.Fatalf("Publish: %v", err)
	}

	ep := p.Get("get-test")
	if ep == nil {
		t.Fatal("Get returned nil for existing endpoint")
	}
	if ep.Name != "get-test" {
		t.Fatalf("expected get-test, got %s", ep.Name)
	}

	if p.Get("nonexistent") != nil {
		t.Fatal("expected nil for nonexistent endpoint")
	}
}

func TestPublisher_List(t *testing.T) {
	p := NewPublisher("http://fabric:9090", nil)
	eps := p.List()
	if len(eps) != 0 {
		t.Fatalf("expected 0 endpoints, got %d", len(eps))
	}
}

func TestPublisher_Unpublish(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer backend.Close()

	p := NewPublisher("http://fabric:9090", nil)
	_, err := p.Publish("to-remove", backend.URL, 0)
	if err != nil {
		t.Fatalf("Publish: %v", err)
	}

	if err := p.Unpublish("to-remove"); err != nil {
		t.Fatalf("Unpublish: %v", err)
	}
	if p.endpoints["to-remove"] != nil {
		t.Fatal("endpoint should be removed after Unpublish")
	}
}

func TestPublisher_Unpublish_Nonexistent(t *testing.T) {
	p := NewPublisher("http://fabric:9090", nil)
	err := p.Unpublish("nonexistent")
	if err == nil {
		t.Fatal("expected error for nonexistent endpoint")
	}
}

func TestPublisher_SetMux(t *testing.T) {
	mux := http.NewServeMux()
	p := NewPublisher("http://fabric:9090", nil)
	p.SetMux(mux)
	if p.mux != mux {
		t.Fatal("mux not set")
	}
}

func TestPublisher_MarkHealth(t *testing.T) {
	p := NewPublisher("http://fabric:9090", nil)
	_, err := p.Publish("health-test", "http://localhost:1", 0)
	if err != nil {
		t.Fatalf("Publish: %v", err)
	}

	// Mark health explicitly
	p.MarkHealth("health-test", true)
	if !p.endpoints["health-test"].HealthOK {
		t.Fatal("expected health OK after MarkHealth")
	}

	p.MarkHealth("health-test", false)
	if p.endpoints["health-test"].HealthOK {
		t.Fatal("expected health not OK after MarkHealth(false)")
	}
}
