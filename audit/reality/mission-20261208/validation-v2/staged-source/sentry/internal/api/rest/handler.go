// Package rest provides the REST API handler for Fabric Runtime.
// Implements RESTful endpoints for agent management, health,
// stats, and configuration.
package rest

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
)

// Handler implements the REST API.
type Handler struct {
	mu     sync.RWMutex
	mux    *http.ServeMux
	health func(context.Context) map[string]interface{}
	stats  func(context.Context) map[string]interface{}
	// version is reported by /api/v1/info; wired from the deployment's
	// config (FABRIC_VERSION) via SetVersion instead of being hardcoded.
	version string
}

// NewHandler creates a REST handler.
func NewHandler() *Handler {
	h := &Handler{
		mux:     http.NewServeMux(),
		version: "dev", // placeholder until SetVersion wires the real value
	}
	h.registerRoutes()
	return h
}

// SetVersion sets the reported runtime version.
func (h *Handler) SetVersion(v string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if v != "" {
		h.version = v
	}
}

func (h *Handler) registerRoutes() {
	h.mux.HandleFunc("/api/v1/health", h.handleHealth)
	h.mux.HandleFunc("/api/v1/stats", h.handleStats)
	h.mux.HandleFunc("/api/v1/info", h.handleInfo)
}

// SetHealthFn sets the health check function.
func (h *Handler) SetHealthFn(fn func(context.Context) map[string]interface{}) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.health = fn
}

// SetStatsFn sets the stats function.
func (h *Handler) SetStatsFn(fn func(context.Context) map[string]interface{}) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.stats = fn
}

// ServeHTTP implements http.Handler.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	h.mux.ServeHTTP(w, r)
}

func (h *Handler) handleHealth(w http.ResponseWriter, r *http.Request) {
	h.mu.RLock()
	fn := h.health
	h.mu.RUnlock()

	var result map[string]interface{}
	if fn != nil {
		result = fn(r.Context())
	} else {
		result = map[string]interface{}{"status": "unknown"}
	}

	json.NewEncoder(w).Encode(result)
}

func (h *Handler) handleStats(w http.ResponseWriter, r *http.Request) {
	h.mu.RLock()
	fn := h.stats
	h.mu.RUnlock()

	var result map[string]interface{}
	if fn != nil {
		result = fn(r.Context())
	} else {
		result = map[string]interface{}{"status": "unavailable"}
	}

	json.NewEncoder(w).Encode(result)
}

func (h *Handler) handleInfo(w http.ResponseWriter, r *http.Request) {
	h.mu.RLock()
	v := h.version
	h.mu.RUnlock()
	json.NewEncoder(w).Encode(map[string]interface{}{
		"name":    "fabric-runtime",
		"version": v,
		"api":     "v1",
	})
}

// Ensure it implements http.Handler.
var _ http.Handler = (*Handler)(nil)
