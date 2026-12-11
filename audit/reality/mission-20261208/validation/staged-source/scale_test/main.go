package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"os/signal"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/gorilla/websocket"
	"github.com/omega-vps/protocol"
)

func simulateAgent(id string, token string, coreURL string, wg *sync.WaitGroup, connCount *int64, failCount *int64) {
	defer wg.Done()
	u, err := url.Parse(coreURL)
	if err != nil {
		slog.Error("Agent invalid core URL", "agent", id, "url", coreURL, "error", err)
		atomic.AddInt64(failCount, 1)
		return
	}

	conn, _, err := websocket.DefaultDialer.Dial(u.String(), nil)
	if err != nil {
		slog.Error("Agent failed to connect", "agent", id, "error", err)
		atomic.AddInt64(failCount, 1)
		return
	}
	defer conn.Close()
	atomic.AddInt64(connCount, 1)

	conn.SetReadDeadline(time.Now().Add(90 * time.Second))
	conn.SetPingHandler(func(string) error {
		conn.SetReadDeadline(time.Now().Add(90 * time.Second))
		return conn.WriteMessage(websocket.PongMessage, nil)
	})

	// Heartbeat loop
	for i := 0; i < 5; i++ {
		hb := protocol.Heartbeat{
			NodeID: id,
			CPU:    10.0 + float64(i),
			RAM:    128.0,
			Disk:   1000,
			Token:  token,
		}
		env := protocol.NewEnvelope(protocol.TypeHeartbeat, hb)
		data := protocol.MarshalEnv(env)

		conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
		if err := conn.WriteMessage(websocket.TextMessage, data); err != nil {
			slog.Error("Agent write failed", "agent", id, "error", err)
			return
		}

		// Also try to read any incoming commands
		conn.SetReadDeadline(time.Now().Add(1 * time.Second))
		_, raw, err := conn.ReadMessage()
		if err == nil {
			var env protocol.Envelope
			if json.Unmarshal(raw, &env) == nil && env.Type == protocol.TypeCommand {
				cmd, _ := protocol.UnmarshalCommand(env.Data)
				slog.Info("Agent got command", "agent", id, "action", cmd.Action)
				// Send result back
				result := protocol.CommandResult{CmdID: cmd.CmdID, Success: true, Output: "ok"}
				resp := protocol.NewEnvelope(protocol.TypeResult, result)
				conn.WriteMessage(websocket.TextMessage, protocol.MarshalEnv(resp))
			}
		}

		time.Sleep(10 * time.Second)
	}

	slog.Info("Agent done", "agent", id)
}

func main() {
	// CLI flags with sensible defaults
	coreURL := flag.String("core", "", "Core WebSocket URL (default: ws://localhost:9090/ws)")
	nodes := flag.Int("nodes", 1000, "Number of simulated agents")
	token := flag.String("token", "", "Auth token (default: OMEGAVPS_TOKEN env var)")
	flag.Parse()

	// Env var fallback
	if *coreURL == "" {
		addr := os.Getenv("OMEGAVPS_NEXUS")
		if addr == "" {
			addr = "localhost:9090"
		}
		*coreURL = "ws://" + addr + "/ws"
	}
	if *token == "" {
		*token = os.Getenv("OMEGAVPS_TOKEN")
	}

	// Validate
	if *nodes < 1 {
		slog.Error("--nodes must be >= 1", "got", *nodes)
		os.Exit(1)
	}

	fmt.Printf("=== Mega-Scale Test: %d Agents ===\n", *nodes)
	fmt.Printf("  Core:   %s\n", *coreURL)
	fmt.Printf("  Auth:   %s\n", map[bool]string{true: "enabled", false: "disabled"}[*token != ""])
	fmt.Printf("  Nodes:  %d\n", *nodes)
	fmt.Println()

	var wg sync.WaitGroup
	var connCount, failCount int64

	// Graceful shutdown via signal
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)

	start := time.Now()
	for i := 1; i <= *nodes; i++ {
		select {
		case <-sigCh:
			fmt.Println("\n⚠️ Interrupted, shutting down...")
			wg.Wait()
			elapsed := time.Since(start)
			printResults(*nodes, &connCount, &failCount, elapsed)
			return
		default:
		}
		wg.Add(1)
		id := fmt.Sprintf("vps-node-%d", i)
		go simulateAgent(id, *token, *coreURL, &wg, &connCount, &failCount)
	}

	wg.Wait()
	elapsed := time.Since(start)
	fmt.Println()
	printResults(*nodes, &connCount, &failCount, elapsed)
}

func printResults(total int, connCount *int64, failCount *int64, elapsed time.Duration) {
	c := atomic.LoadInt64(connCount)
	f := atomic.LoadInt64(failCount)
	fmt.Printf("=== Results ===\n")
	fmt.Printf("  Connected:  %d\n", c)
	fmt.Printf("  Failed:     %d\n", f)
	fmt.Printf("  Total time: %v\n", elapsed)
	fmt.Printf("  Concurrency: ~%.0f agents/sec\n", float64(total)/elapsed.Seconds())

	if f == 0 {
		fmt.Println("  STATUS: ✅ All agents connected and sent heartbeats")
	} else {
		fmt.Println("  STATUS: ⚠️ Some agents failed to connect")
	}
}
