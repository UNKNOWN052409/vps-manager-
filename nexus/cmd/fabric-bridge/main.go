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
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"strings"

	"github.com/omega-vps/nexus/internal/bandwidth_merger/bond"
	"github.com/omega-vps/nexus/internal/kernelbridge"
)

const version = "0.1.0"

func main() {
	defer func() {
		if r := recover(); r != nil {
			if _, ok := r.(exitSignal); ok {
				os.Exit(1)
			}
			panic(r)
		}
	}()
	
	if len(os.Args) < 2 {
		usage()
		osExit(1)
		return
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
	case "kernel-bridge":
		cmdKernelBridge(os.Args[2:])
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
  fabric-bridge connect <url> <token>        Connect to a Fabric VPS node
  fabric-bridge status                        Show connection status
  fabric-bridge ls                            List connected VPS nodes
  fabric-bridge disconnect <vps-id>           Disconnect from a VPS node
  fabric-bridge kernel-bridge start <iface>   Create TUN interface and capture
  fabric-bridge kernel-bridge stop            Stop kernel bridge and cleanup
  fabric-bridge kernel-bridge status          Show kernel bridge state
  fabric-bridge kernel-bridge capture <dev>   Capture raw packets on device
  fabric-bridge kernel-bridge info            Show kernel system info
  fabric-bridge version                       Show version

Examples:
  fabric-bridge kernel-bridge start fabric-bridge0
  fabric-bridge kernel-bridge capture enp39s0
  fabric-bridge kernel-bridge info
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
// osExit is replaced in tests to capture exit codes without terminating.
// In production, use os.Exit instead of panic.
// osExit is replaced in tests to capture exit codes without terminating.
// In production, use os.Exit for non-zero exit codes (zero = done).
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

// ------ Kernel Bridge Commands ------

func cmdKernelBridge(args []string) {
	if len(args) < 1 {
		fmt.Println("Usage: fabric-bridge kernel-bridge <start|stop|status|capture|info>")
		osExit(1)
	}

	sub := args[0]
	switch sub {
	case "start":
		iface := "fabric-bridge0"
		if len(args) > 1 {
			iface = args[1]
		}
		cmdKernelBridgeStart(iface)
	case "stop":
		cmdKernelBridgeStop()
	case "status":
		cmdKernelBridgeStatus()
	case "capture":
		dev := ""
		if len(args) > 1 {
			dev = args[1]
		}
		cmdKernelBridgeCapture(dev)
	case "info":
		cmdKernelBridgeInfo()
	default:
		fmt.Fprintf(os.Stderr, "Unknown kernel-bridge subcommand: %s\n", sub)
		fmt.Println("Available: start, stop, status, capture, info")
		osExit(1)
	}
}

var activeTUN *kernelbridge.TUNDevice
var activeCapture *kernelbridge.PacketCapture

func cmdKernelBridgeStart(iface string) {
	fmt.Printf("Creating TUN interface %s...\n", iface)
	tun, err := kernelbridge.CreateTUN(kernelbridge.TUNConfig{
		Name:    iface,
		MTU:     1500,
		Persist: true,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		fmt.Println("  Requires CAP_NET_ADMIN. Try: sudo setcap cap_net_admin+ep fabric-bridge")
		osExit(1)
	}
	activeTUN = tun
	fmt.Printf("TUN interface %s created (fd=%d)\n", tun.Name(), tun.Stats().Uptime)

	// Read kernel info
	info := kernelbridge.SystemKernelInfo()
	if k, ok := info["kernel_version"]; ok {
		fmt.Printf("Kernel: %s\n", k)
	}
	if f, ok := info["ip_forward"]; ok {
		fmt.Printf("IP forward: %s\n", f)
	}

	fmt.Println()
	fmt.Println("Bridge active. Use 'fabric-bridge kernel-bridge status' to check.")
	fmt.Println("Use 'fabric-bridge kernel-bridge capture <dev>' to capture packets.")
}

func cmdKernelBridgeStop() {
	if activeCapture != nil {
		activeCapture.Close()
		activeCapture = nil
		fmt.Println("Packet capture stopped.")
	}
	if activeTUN != nil {
		name := activeTUN.Name()
		activeTUN.Close()
		activeTUN = nil
		fmt.Printf("TUN interface %s closed and removed.\n", name)
	}
	if activeTUN == nil && activeCapture == nil {
		fmt.Println("No active kernel bridge.")
	}
}

func cmdKernelBridgeStatus() {
	fmt.Println("Kernel Bridge Status")
	fmt.Println("====================")

	if activeTUN != nil {
		stats := activeTUN.Stats()
		out, _ := json.MarshalIndent(stats, "  ", "  ")
		fmt.Printf("TUN Device: %s\n", activeTUN.Name())
		fmt.Printf("  Stats: %s\n", string(out))
	} else {
		fmt.Println("TUN Device: none")
	}

	if activeCapture != nil {
		fmt.Printf("Capture: %v\n", activeCapture.Stats())
	} else {
		fmt.Println("Capture: none")
	}

	// Show kernel info
	info := kernelbridge.SystemKernelInfo()
	out, _ := json.MarshalIndent(info, "  ", "  ")
	fmt.Printf("\nSystem:\n  %s\n", string(out))

	// Check interfaces
	if data, err := os.ReadFile("/proc/net/dev"); err == nil {
		lines := strings.Split(string(data), "\n")
		fmt.Println("\nInterfaces (from kernel):")
		for i, line := range lines {
			if i >= 2 && i-2 < 10 { // first 10 active interfaces
				fields := strings.Fields(line)
				if len(fields) >= 2 {
					ifName := strings.TrimRight(fields[0], ":")
					fmt.Printf("  %s (rx %s bytes)\n", ifName, fields[1])
				}
			}
		}
	}
}

func cmdKernelBridgeCapture(dev string) {
	if dev == "" {
		// Auto-detect: use active TUN or first non-loopback
		if activeTUN != nil {
			dev = activeTUN.Name()
		} else {
			data, err := os.ReadFile("/proc/net/dev")
			if err != nil {
				fmt.Fprintf(os.Stderr, "Error reading interfaces: %v\n", err)
				osExit(1)
			}
			lines := strings.Split(string(data), "\n")
			for _, line := range lines[2:] { // skip header
				fields := strings.Fields(line)
				if len(fields) >= 2 {
					ifName := strings.TrimRight(fields[0], ":")
					if ifName != "lo" && ifName != "docker0" {
						dev = ifName
						break
					}
				}
			}
			if dev == "" {
				fmt.Println("Error: no interface specified and none auto-detected")
				osExit(1)
			}
		}
	}

	fmt.Printf("Opening raw capture on %s (requires CAP_NET_RAW)...\n", dev)
	cap, err := kernelbridge.OpenCapture(kernelbridge.CaptureConfig{
		Interface: dev,
		Promisc:   true,
		BufSize:   4 << 20,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		fmt.Println("  Requires CAP_NET_RAW. Try: sudo setcap cap_net_raw+ep fabric-bridge")
		osExit(1)
	}
	activeCapture = cap
	fmt.Printf("Capture started on %s. Reading packets (Ctrl+C to stop)...\n", dev)
	fmt.Println()

	// Read packets in a loop
	buf := make([]byte, 65536)
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt)
	packetCount := 0
	done := make(chan struct{})

	go func() {
		for {
			n, err := cap.ReadPacket(buf)
			if err != nil {
				break
			}
			packetCount++
			if packetCount <= 5 {
				fmt.Printf("  Packet %d: %d bytes\n", packetCount, n)
			}
			if packetCount == 6 {
				fmt.Println("  ... (suppressing output)")
			}
		}
		close(done)
	}()

	<-sig
	fmt.Printf("\nCaptured %d packets total.\n", packetCount)
	cap.Close()
	activeCapture = nil
}

func cmdKernelBridgeInfo() {
	info := kernelbridge.SystemKernelInfo()
	out, _ := json.MarshalIndent(info, "", "  ")
	fmt.Println(string(out))
}
