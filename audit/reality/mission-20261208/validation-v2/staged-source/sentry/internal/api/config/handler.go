// Package config provides the Configuration API for Fabric Runtime.
// Enables remote viewing and modifying agent configuration at runtime.
// Supports hot reload of supported configuration keys.
package config

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
)

// Handler implements the Configuration API.
type Handler struct {
	mu       sync.RWMutex
	getter   func(ctx context.Context, key string) (string, bool)
	setter   func(ctx context.Context, key, value string) error
	listFn   func(ctx context.Context) (map[string]string, error)
}

// ConfigEntry describes a single configuration entry.
type ConfigEntry struct {
	Key      string `json:"key"`
	Value    string `json:"value"`
	Mutable  bool   `json:"mutable"`
	Source   string `json:"source,omitempty"`
}

// NewHandler creates a configuration API handler.
func NewHandler() *Handler {
	return &Handler{}
}

// SetGetter sets the config getter function.
func (h *Handler) SetGetter(fn func(ctx context.Context, key string) (string, bool)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.getter = fn
}

// SetSetter sets the config setter function.
func (h *Handler) SetSetter(fn func(ctx context.Context, key, value string) error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.setter = fn
}

// SetListFn sets the config list function.
func (h *Handler) SetListFn(fn func(ctx context.Context) (map[string]string, error)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.listFn = fn
}

// ServeHTTP implements http.Handler.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	switch r.Method {
	case http.MethodGet:
		key := r.URL.Query().Get("key")
		if key != "" {
			h.handleGet(w, r, key)
		} else {
			h.handleList(w, r)
		}
	case http.MethodPost:
		h.handleSet(w, r)
	default:
		http.Error(w, `{"error":"method not allowed"}`, http.StatusMethodNotAllowed)
	}
}

func (h *Handler) handleGet(w http.ResponseWriter, r *http.Request, key string) {
	h.mu.RLock()
	fn := h.getter
	h.mu.RUnlock()

	if fn == nil {
		json.NewEncoder(w).Encode(ConfigEntry{Key: key, Value: "", Mutable: false})
		return
	}

	value, found := fn(r.Context(), key)
	if !found {
		http.Error(w, `{"error":"key not found"}`, http.StatusNotFound)
		return
	}

	json.NewEncoder(w).Encode(ConfigEntry{Key: key, Value: value, Mutable: true})
}

func (h *Handler) handleList(w http.ResponseWriter, r *http.Request) {
	h.mu.RLock()
	fn := h.listFn
	h.mu.RUnlock()

	if fn == nil {
		json.NewEncoder(w).Encode(map[string]string{})
		return
	}

	configs, err := fn(r.Context())
	if err != nil {
		http.Error(w, `{"error":"`+err.Error()+`"}`, http.StatusInternalServerError)
		return
	}

	json.NewEncoder(w).Encode(configs)
}

func (h *Handler) handleSet(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Key   string `json:"key"`
		Value string `json:"value"`
	}

	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, `{"error":"invalid request body"}`, http.StatusBadRequest)
		return
	}

	h.mu.RLock()
	fn := h.setter
	h.mu.RUnlock()

	if fn == nil {
		http.Error(w, `{"error":"configuration is read-only"}`, http.StatusForbidden)
		return
	}

	if err := fn(r.Context(), req.Key, req.Value); err != nil {
		http.Error(w, `{"error":"`+err.Error()+`"}`, http.StatusInternalServerError)
		return
	}

	json.NewEncoder(w).Encode(map[string]string{"status": "updated"})
}
