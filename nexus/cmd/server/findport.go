// Package main — see main.go for server entry point.
package main

import (
	"fmt"
	"log"
	"net"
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
			addr = fmt.Sprintf("%s:%d", bindHost, port)
		}
		ln, err := net.Listen("tcp", addr)
		if err == nil {
			return port, ln
		}
		log.Printf("Port %d busy (%v), trying %d...", port, err, port+1)
	}
	log.Fatalf("No available port found after 100 attempts (starting from %d)", start)
	return 0, nil
}
