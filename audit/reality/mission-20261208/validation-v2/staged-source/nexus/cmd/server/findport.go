// Package main — see main.go for server entry point.
package main

import (
	"fmt"
	"log/slog"
	"net"
	"os"
	"strconv"
)

func findPort(preferred string, defaultPort int, bindHost string) (int, net.Listener) {
	start := defaultPort
	if preferred != "" {
		if p, err := strconv.Atoi(preferred); err == nil && p > 0 {
			start = p
		}
	}
	// bindHost is host-only (no port) — defaults to "" which means all interfaces
	if bindHost != "" && bindHost[0] == ':' {
		// strip leading colon if accidentally passed as :port
		bindHost = bindHost[1:]
	}
	for i := 0; i < 100; i++ {
		port := start + i
		addr := fmt.Sprintf("0.0.0.0:%d", port)
		if bindHost != "" {
			addr = net.JoinHostPort(bindHost, strconv.Itoa(port))
		}
		ln, err := net.Listen("tcp", addr)
		if err == nil {
			return port, ln
		}
		slog.Warn("Port busy, retrying", "port", port, "err", err, "next", port+1)
	}
	slog.Error("No available port found", "start", start)
	os.Exit(1)
	return 0, nil
}
