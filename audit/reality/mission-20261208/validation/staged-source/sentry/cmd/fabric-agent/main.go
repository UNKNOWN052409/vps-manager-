// Package main — Fabric Agent (modular).
//
// This is the NEW clean entry point for the Fabric Runtime.
// It uses bootstrap.Initialize() to wire up all modules,
// start the Runtime, and block until shutdown.
//
// The old cmd/agent/main.go (2828-line monolith) co-exists
// and still works. Once this new entry is proven in production,
// the old one can be retired.
package main

import (
	"context"
	"log/slog"
	"os"

	"github.com/omega-vps/sentry/internal/bootstrap"
)

func main() {
	// Load configuration from environment variables
	opts := bootstrap.FromEnv()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	slog.Info("Fabric Agent starting (modular)",
		"node_id", opts.NodeID,
		"group", opts.Group,
		"nexus", opts.NexusAddr,
		"version", opts.Version,
	)

	// Initialize the full modular system
	if err := bootstrap.Run(ctx, opts); err != nil {
		slog.Error("Fabric Agent failed", "error", err)
		os.Exit(1)
	}

	slog.Info("Fabric Agent exited cleanly")
}
