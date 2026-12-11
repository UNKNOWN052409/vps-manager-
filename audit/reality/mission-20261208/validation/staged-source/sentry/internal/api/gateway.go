// Package api provides a real HTTP API gateway.
package api

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
)

// GatewayImpl implements the Gateway interface.
type GatewayImpl struct {
	mu         sync.RWMutex
	mux        *http.ServeMux
	server     *http.Server
	addr       string
	started    bool
	tlsConfig  *tls.Config
	wg         sync.WaitGroup
}

// NewGateway creates an API gateway.
func NewGateway() *GatewayImpl {
	return &GatewayImpl{
		mux: http.NewServeMux(),
	}
}

// NewGatewayWithTLS creates an API gateway with TLS support.
func NewGatewayWithTLS(tlsConfig *tls.Config) *GatewayImpl {
	return &GatewayImpl{
		mux:       http.NewServeMux(),
		tlsConfig: tlsConfig,
	}
}

// SetTLSConfig sets the TLS config on an existing gateway.
func (g *GatewayImpl) SetTLSConfig(tlsConfig *tls.Config) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.tlsConfig = tlsConfig
}

// Start begins serving HTTP requests.
func (g *GatewayImpl) Start(ctx context.Context, addr string) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if g.started {
		return fmt.Errorf("api: already started")
	}

	g.addr = addr
	g.server = &http.Server{
		Addr:    addr,
		Handler: g.mux,
	}

	g.started = true

	slog.Info("[API] Starting server", "addr", addr, "tls", g.tlsConfig != nil)

	g.wg.Add(1)
	go func() {
		defer g.wg.Done()
		defer func() {
			if r := recover(); r != nil {
				slog.Error("[API] Panic in gateway goroutine", "panic", r)
			}
		}()
		if g.tlsConfig != nil {
			g.server.TLSConfig = g.tlsConfig
			if err := g.server.ListenAndServeTLS("", ""); err != nil && err != http.ErrServerClosed {
				slog.Error("[API] Server error", "error", err)
			}
		} else {
			if err := g.server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
				slog.Error("[API] Server error", "error", err)
			}
		}
	}()

	return nil
}

// Stop gracefully shuts down the server and waits for the goroutine to exit.
func (g *GatewayImpl) Stop(ctx context.Context) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if !g.started || g.server == nil {
		return nil
	}

	slog.Info("[API] Stopping server")
	err := g.server.Shutdown(ctx)
	g.wg.Wait()
	return err
}

// Handle registers a route.
func (g *GatewayImpl) Handle(method, path string, handler Handler) {
	g.mu.Lock()
	defer g.mu.Unlock()

	fullPath := method + " " + path
	g.mux.HandleFunc(fullPath, func(w http.ResponseWriter, r *http.Request) {
		if err := handler.Serve(r.Context(), w, r); err != nil {
			slog.Error("[API] Handler error", "path", path, "error", err)
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	})
}

// HandleFunc registers a function as a route handler.
func (g *GatewayImpl) HandleFunc(method, path string, fn func(ctx context.Context, w http.ResponseWriter, r *http.Request) error) {
	g.Handle(method, path, handlerFunc(fn))
}

// Mux returns the underlying HTTP mux.
func (g *GatewayImpl) Mux() *http.ServeMux {
	return g.mux
}

// Addr returns the server's listen address.
func (g *GatewayImpl) Addr() string {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.addr
}

// JSON writes a JSON response.
func JSON(w http.ResponseWriter, status int, data interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(data)
}

// ErrorJSON writes a JSON error response.
func ErrorJSON(w http.ResponseWriter, status int, message string) {
	JSON(w, status, map[string]string{"error": message})
}

// handlerFunc wraps a function as a Handler.
type handlerFunc func(ctx context.Context, w http.ResponseWriter, r *http.Request) error

func (f handlerFunc) Serve(ctx context.Context, w http.ResponseWriter, r *http.Request) error {
	return f(ctx, w, r)
}

// Ensure GatewayImpl satisfies Gateway.
var _ Gateway = (*GatewayImpl)(nil)
