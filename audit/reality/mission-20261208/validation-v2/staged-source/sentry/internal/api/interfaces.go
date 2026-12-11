// Package api provides the HTTP API framework — REST, WebSocket, and
// Configuration APIs. This is the foundation for the API Gateway.
package api

import (
	"context"
	"net/http"
)

// Handler is a route handler with typed context.
type Handler interface {
	// Serve handles an API request.
	Serve(ctx context.Context, w http.ResponseWriter, r *http.Request) error
}

// Route describes an API route.
type Route struct {
	Method  string
	Path    string
	Handler Handler
}

// Gateway manages HTTP API routing and lifecycle.
type Gateway interface {
	// Start begins serving HTTP requests.
	Start(ctx context.Context, addr string) error

	// Stop gracefully shuts down the server.
	Stop(ctx context.Context) error

	// Handle registers a route.
	Handle(method, path string, handler Handler)

	// HandleFunc registers a function as a route handler.
	HandleFunc(method, path string, fn func(ctx context.Context, w http.ResponseWriter, r *http.Request) error)

	// Mux returns the underlying HTTP mux.
	Mux() *http.ServeMux

	// Addr returns the server's listen address.
	Addr() string
}
