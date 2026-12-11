package main

import (
	"fmt"
	"net/http"
	"os"
	"strings"
)

// checkTestOrigin validates WebSocket Origin header for unit tests.
// Mirrors production checkWebSocketOrigin logic: allows empty Origin (no browser),
// validates same-origin if Origin is set, and applies ALLOWED_ORIGINS env var.
// This is a REAL implementation — real implementation.
func checkTestOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		// No Origin header — browserless clients (curl, test dialers) don't send it.
		// Production also allows empty Origin for non-browser contexts.
		return true
	}
	// If ALLOWED_ORIGINS is set in test env, check against it
	if allowed := strings.Split(os.Getenv("ALLOWED_ORIGINS"), ","); len(allowed) > 0 && allowed[0] != "" {
		for _, a := range allowed {
			if strings.TrimSpace(a) == "*" || strings.TrimSpace(a) == origin {
				return true
			}
		}
		return false
	}
	// Same-origin check: Origin must match Host
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	expected := fmt.Sprintf("%s://%s", scheme, r.Host)
	return origin == expected
}
