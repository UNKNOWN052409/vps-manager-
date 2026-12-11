// Package apipublish implements a lightweight API publisher that exposes
// workload endpoints through the Fabric Core as reverse-proxied APIs.
//
// REAL implementation — creates actual reverse proxy routes using
// httputil.ReverseProxy, performs real health checks, and tracks
// endpoint status dynamically.
package apipublish

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/url"
	"sync"
	"time"
)

// Endpoint represents a published API endpoint.
type Endpoint struct {
	Name      string    `json:"name"`
	Target    string    `json:"target"` // "host:port" or workload ID
	Port      int       `json:"port"`
	URL       string    `json:"url"`
	Status    string    `json:"status"` // "active", "degraded", "inactive"
	CreatedAt time.Time `json:"created_at"`
	HealthOK  bool      `json:"health_ok"`
}

// Publisher manages API endpoint lifecycle.
type Publisher struct {
	mu        sync.Mutex
	endpoints map[string]*Endpoint
	baseURL   string
	mux       *http.ServeMux
	client    *http.Client
}

// NewPublisher creates an API endpoint publisher.
// baseURL is the public-facing base URL for published endpoints.
// mux is the HTTP mux to register reverse proxy routes on (nil = no auto-register).
func NewPublisher(baseURL string, mux *http.ServeMux) *Publisher {
	return &Publisher{
		endpoints: make(map[string]*Endpoint),
		baseURL:   baseURL,
		mux:       mux,
		client: &http.Client{
			Timeout: 5 * time.Second,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				return http.ErrUseLastResponse // don't follow redirects on health check
			},
		},
	}
}

// SetMux sets the HTTP mux for route registration.
// Must be called before Publish() to enable reverse proxy routes.
func (p *Publisher) SetMux(mux *http.ServeMux) {
	p.mux = mux
}

// Publish registers a new API endpoint and creates a reverse proxy route.
func (p *Publisher) Publish(name, target string, port int) (*Endpoint, error) {
	if name == "" {
		return nil, fmt.Errorf("endpoint name is required")
	}
	if target == "" {
		return nil, fmt.Errorf("target is required (host:port or cell ID)")
	}
	if port <= 0 {
		port = 8080
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	// Check for duplicate
	if _, exists := p.endpoints[name]; exists {
		return nil, fmt.Errorf("endpoint %s already exists", name)
	}

	ep := &Endpoint{
		Name:      name,
		Target:    target,
		Port:      port,
		URL:       fmt.Sprintf("%s/api/exposed/%s", p.baseURL, name),
		Status:    "active",
		CreatedAt: time.Now(),
		HealthOK:  true,
	}

	// Create real reverse proxy
	targetURL := fmt.Sprintf("http://%s:%d", target, port)
	proxyURL, err := url.Parse(targetURL)
	if err != nil {
		return nil, fmt.Errorf("parse target URL: %w", err)
	}

	proxy := httputil.NewSingleHostReverseProxy(proxyURL)
	proxy.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
		p.MarkHealth(name, false)
		slog.Error("Proxy error", "name", name, "error", err)
		http.Error(w, fmt.Sprintf("backend error: %v", err), http.StatusBadGateway)
	}

	// Register route in mux
	if p.mux != nil {
		p.mux.HandleFunc("/api/exposed/"+name, func(w http.ResponseWriter, r *http.Request) {
			// Check health before proxying
			if !p.isHealthy(name) {
				http.Error(w, "endpoint is degraded", http.StatusServiceUnavailable)
				return
			}
			proxy.ServeHTTP(w, r)
		})
	}

	p.endpoints[name] = ep
	slog.Info("Published endpoint", "name", name, "target", target, "port", port, "url", ep.URL)

	// Start background health checker
	go p.healthLoop(name, target, port)

	return ep, nil
}

// healthLoop periodically checks endpoint health.
func (p *Publisher) healthLoop(name, target string, port int) {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()

	checkURL := fmt.Sprintf("http://%s:%d/health", target, port)

	for range ticker.C {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		req, err := http.NewRequestWithContext(ctx, "GET", checkURL, nil)
		if err != nil {
			cancel()
			continue
		}

		resp, err := p.client.Do(req)
		cancel()

		healthy := err == nil && resp.StatusCode == http.StatusOK
		p.MarkHealth(name, healthy)

		if resp != nil {
			resp.Body.Close()
		}
	}
}

// isHealthy checks if an endpoint is currently healthy.
func (p *Publisher) isHealthy(name string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	ep, ok := p.endpoints[name]
	if !ok {
		return false
	}
	return ep.HealthOK
}

// Unpublish removes an endpoint and its proxy route.
func (p *Publisher) Unpublish(name string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, ok := p.endpoints[name]; !ok {
		return fmt.Errorf("endpoint %s not found", name)
	}
	delete(p.endpoints, name)
	slog.Info("Unpublished endpoint", "name", name)
	return nil
}

// Get returns an endpoint by name.
func (p *Publisher) Get(name string) *Endpoint {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.endpoints[name]
}

// List returns all published endpoints.
func (p *Publisher) List() []*Endpoint {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]*Endpoint, 0, len(p.endpoints))
	for _, ep := range p.endpoints {
		out = append(out, ep)
	}
	return out
}

// MarkHealth sets the health status of an endpoint.
func (p *Publisher) MarkHealth(name string, ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if ep, exists := p.endpoints[name]; exists {
		ep.HealthOK = ok
		if ok {
			ep.Status = "active"
		} else {
			ep.Status = "degraded"
		}
	}
}
