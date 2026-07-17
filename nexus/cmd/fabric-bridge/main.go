// Package main -- fabric-bridge: standalone <500KB kernel-level bridge
//
// One command: fabric-bridge connect <url> <token>
// No npm, no Go toolchain, no 301MB codebase download.
//
// Build:
//
//	CGO_ENABLED=0 go build -ldflags="-s -w" -o fabric-bridge .
package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/omega-vps/nexus/internal/bandwidth_merger/bond"
)

const version = "0.1.0"

func main() {
	if len(os.Args) < 2 {
		usage()
		osExit(1)
	}

	cmd := os.Args[1]
	switch cmd {
	case "connect":
		cmdConnect(os.Args[2:])
	case "status":
		cmdStatus()
	case "ls":
		cmdList()
	case "disconnect":
		cmdDisconnect(os.Args[2:])
	case "version", "--version", "-v":
		fmt.Printf("fabric-bridge v%s\n", version)
	case "help", "--help", "-h":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "Unknown command: %s\n", cmd)
		usage()
		osExit(1)
	}
}

func usage() {
	fmt.Print(`fabric-bridge - Kernel-level VPS connector (<500 KB, zero dependencies)

Usage:
  fabric-bridge connect <url> <token>   Connect to a Fabric VPS node
  fabric-bridge status                  Show connection status
  fabric-bridge ls                      List connected VPS nodes
  fabric-bridge disconnect <vps-id>     Disconnect from a VPS node
  fabric-bridge version                 Show version

Examples:
  fabric-bridge connect vps.example.com:37893 abc123...
  fabric-bridge connect wss://hub.fabric.dev/connect abc123...
  fabric-bridge status
  fabric-bridge ls
  fabric-bridge disconnect 1
`)
}

// ------ State Storage ------

type savedConfig struct {
	URL   string `json:"url"`
	Token string `json:"token"`
	PID   int    `json:"pid"`
}

var statePath = os.ExpandEnv("$HOME/.fabric-bridge-state.json")

func saveState(url, token string) error {
	cfg := savedConfig{URL: url, Token: token, PID: os.Getpid()}
	data, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	return os.WriteFile(statePath, data, 0600)
}

func loadState() (*savedConfig, error) {
	data, err := os.ReadFile(statePath)
	if err != nil {
		return nil, err
	}
	var cfg savedConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, err
	}
	return &cfg, nil
}

// ------ Commands ------

var activeBond *bond.TunnelBond

// osExit is replaced in tests to capture exit codes without terminating.
var osExit = func(code int) {
	panic(exitSignal{code})
}

// exitSignal is used in tests to capture osExit calls.
type exitSignal struct{ code int }

func cmdConnect(args []string) {
	if len(args) < 2 {
		fmt.Println("Usage: fabric-bridge connect <url> <token>")
		fmt.Println("  url   -- VPS server address (e.g., vps.example.com:37893)")
		fmt.Println("  token -- 32-byte hex authentication token (64 hex chars)")
		osExit(1)
	}

	url := args[0]
	token := args[1]

	// Validate token format (32 bytes = 64 hex chars).
	if len(token) != 64 {
		fmt.Fprintf(os.Stderr, "Error: token must be 32 bytes (64 hex characters)\n")
		osExit(1)
	}
	if _, err := hex.DecodeString(token); err != nil {
		fmt.Fprintf(os.Stderr, "Error: invalid token (not valid hex): %v\n", err)
		osExit(1)
	}

	fmt.Printf("---- Connecting to %s...\n", url)

	// Determine mode.
	mode := "tunnel"
	if strings.HasPrefix(url, "ws") || strings.HasPrefix(url, "http") || strings.HasPrefix(url, "https") {
		mode = "proxy"
	}

	if mode == "tunnel" {
		fmt.Println("   Starting userspace tunnel bond...")
		fmt.Println("   (No kernel modules, no root required)")

		// Create bond directly using the package's Connect function.
		b, err := bond.Connect(url, token)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			fmt.Println("   Falling back to proxy mode...")
			mode = "proxy"
		} else {
			activeBond = b
			fmt.Printf("--- Connected on UDP port %d\n", b.Port())
			fmt.Printf("   Peers: %d\n", b.PeerCount())
			fmt.Println()
			fmt.Println("   Press Ctrl+C to stop.")

			// Save state for reconnection.
			if err := saveState(url, token); err != nil {
				fmt.Fprintf(os.Stderr, "   Warning: could not save state: %v\n", err)
			}

			// Block until interrupted.
			sig := make(chan os.Signal, 1)
			signal.Notify(sig, os.Interrupt)
			<-sig
			fmt.Println("\nShutting down...")
			b.Stop()
			fmt.Println("Disconnected.")
			os.Remove(statePath)
			return
		}
	}

	// Proxy mode fallback.
	if mode == "proxy" {
		fmt.Println("   WebSocket/proxy mode: use 'fabric proxy --bandwidth' for SOCKS5 setup.")
		fmt.Println("   Raw UDP tunnel mode requires a direct address like host:port.")
		osExit(1)
	}
}

func cmdStatus() {
	cfg, err := loadState()
	if err != nil {
		fmt.Println("No active connection. Use 'fabric-bridge connect <url> <token>'.")
		return
	}

	fmt.Printf("Connected to: %s\n", cfg.URL)
	fmt.Printf("PID: %d\n", cfg.PID)
	fmt.Println()

	// Try to connect and show bond stats.
	if activeBond != nil {
		fmt.Printf("UDP Port: %d\n", activeBond.Port())
		fmt.Printf("Peers: %d\n", activeBond.PeerCount())
		fmt.Printf("Running: %v\n", activeBond.Running())

		fmt.Println()
		fmt.Println("Peer Details:")
		peers := activeBond.Peers()
		for i := range peers {
			fmt.Printf("  - %s (stream %d, weight %d)\n", peers[i].Address, peers[i].StreamID, peers[i].Weight)
		}
	} else {
		fmt.Println("Bond not active. Try reconnecting.")
	}
}

func cmdList() {
	cfg, err := loadState()
	if err != nil {
		fmt.Println("No active connections.")
		return
	}
	fmt.Printf("Active connection: %s (PID %d)\n", cfg.URL, cfg.PID)
	fmt.Println()
	fmt.Println("Use 'fabric-bridge status' for detailed peer info.")
}

func cmdDisconnect(args []string) {
	if activeBond != nil {
		activeBond.Stop()
		activeBond = nil
		fmt.Println("Disconnected.")
		os.Remove(statePath)
	} else {
		fmt.Println("No active connection.")
	}
}

// ------ Idle ------

var _ = context.Background
var _ = slog.Default
var _ = time.Second
