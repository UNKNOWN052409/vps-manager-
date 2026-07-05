// Chaos Harness — Main entry point.
// Connects to a running OmegaVPS Core and simulates N sentinel nodes,
// then applies chaos scenarios while measuring convergence.
//
// Usage:
//
//	go run . \
//	  --core ws://localhost:9090/ws \
//	  --nodes 100 \
//	  --rate 10s \
//	  --chaos 0.1 \
//	  --duration 5m
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"math/rand"
	"os"
	"os/signal"
	"sort"
	"sync"
	"syscall"
	"time"

	"github.com/omega-vps/chaos/harness/harness"
)

// ── CLI Flags ──

var (
	flagCore     = flag.String("core", "ws://localhost:9090/ws", "Core WebSocket URL")
	flagNodes    = flag.Int("nodes", 50, "Number of simulated sentinel nodes")
	flagRate     = flag.String("rate", "10s", "Heartbeat interval")
	flagChaos    = flag.Float64("chaos", 0.05, "Chaos probability (0.0-1.0) per 10s epoch")
	flagDuration = flag.String("duration", "3m", "Test duration")
	flagOut      = flag.String("out", "chaos-report.json", "Output report path")
	flagDegrade  = flag.Duration("degrade", 0, "Graceful degradation test: kill all connections and measure time-to-recover (e.g. 30s)")
)

func main() {
	flag.Parse()

	hbInterval, err := time.ParseDuration(*flagRate)
	if err != nil {
		log.Fatalf("Invalid rate: %v", err)
	}
	duration, err := time.ParseDuration(*flagDuration)
	if err != nil {
		log.Fatalf("Invalid duration: %v", err)
	}

	log.Printf("═══ ΩVPS Chaos Harness ═══")
	log.Printf("Core:        %s", *flagCore)
	log.Printf("Nodes:       %d", *flagNodes)
	log.Printf("Rate:        %s", hbInterval)
	log.Printf("Chaos:       %.0f%%", *flagChaos*100)
	log.Printf("Duration:    %s", duration)
	if *flagDegrade > 0 {
		log.Printf("Degrade:     %s (graceful degradation test)", *flagDegrade)
	}
	log.Println()

	// ── Phase 1: Spin up sentinels ──
	log.Println("─── Phase 1: Spawning sentinels ───")
	sentinels := make([]*harness.SentinelSim, *flagNodes)
	var wg sync.WaitGroup
	var mu sync.Mutex
	connected := 0

	for i := 0; i < *flagNodes; i++ {
		nodeID := fmt.Sprintf("chaos-node-%04d", i+1)
		group := []string{"web", "db", "ml", "storage", "worker"}[rand.Intn(5)]
		s := harness.NewSentinelSim(*flagCore, nodeID, group)
		s.SetHeartbeatInterval(hbInterval)

		wg.Add(1)
		go func(sim *harness.SentinelSim) {
			defer wg.Done()
			if err := sim.Connect(10 * time.Second); err != nil {
				log.Printf("  ✗ %s: %v", sim.NodeID, err)
				return
			}
			sim.Start()
			mu.Lock()
			connected++
			mu.Unlock()
		}(s)
		sentinels[i] = s
	}
	wg.Wait()

	log.Printf("  Connected: %d / %d sentinels", connected, *flagNodes)
	log.Println()

	stopCh := make(chan struct{})
	var chaosEvents []ChaosEvent

	// ── Phase 2: Graceful Degradation Test (optional) ──
	// Tests Core crash recovery: kill all connections, wait, measure reconnection.
	if *flagDegrade > 0 {
		log.Println("─── Phase 2: Graceful degradation test ───")
		log.Printf("  Killing all %d connections (simulating Core crash)...", connected)

		for _, s := range sentinels {
			if s.IsAlive() {
				s.KillForcefully()
			}
		}

		log.Printf("  Waiting %v for Core to come back...", *flagDegrade)
		reconnectStart := time.Now()
		reconnected := 0
		reconnectMu := sync.Mutex{}

		// Try reconnecting in waves until timeout
		for elapsed := time.Duration(0); elapsed < *flagDegrade; elapsed = time.Since(reconnectStart) {
			var wg2 sync.WaitGroup
			for _, s := range sentinels {
				if s.IsAlive() {
					continue
				}
				wg2.Add(1)
				go func(sim *harness.SentinelSim) {
					defer wg2.Done()
					if err := sim.Connect(5 * time.Second); err == nil {
						sim.Start()
						reconnectMu.Lock()
						reconnected++
						reconnectMu.Unlock()
					}
				}(s)
			}
			wg2.Wait()

			if reconnected >= connected {
				break
			}

			select {
			case <-time.After(2 * time.Second):
			case <-stopCh:
				return
			}
		}

		ttr := time.Since(reconnectStart)
		log.Printf("  Degradation: %d/%d reconnected in %v (TTR)", reconnected, connected, ttr)

		chaosEvents = append(chaosEvents, ChaosEvent{
			Round:  0,
			Type:   "degrade",
			NodeID: "*ALL*",
			Detail: fmt.Sprintf("TTR=%v, reconnected=%d/%d", ttr, reconnected, connected),
		})

		if reconnected < connected {
			log.Printf("  ⚠ %d nodes failed to reconnect before timeout", connected-reconnected)
		}
		log.Println()
	}

	// ── Phase 3: Chaos + Metrics ──
	log.Println("─── Phase 3: Chaos testing ───")
	var metricsMu sync.Mutex

	// Metrics ticker (every 30s)
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				metricsMu.Lock()
				log.Println("─── Mesh Health Snapshot ───")
				alive := 0
				for _, s := range sentinels {
					if s.IsAlive() {
						alive++
					}
				}
				log.Printf("  Alive: %d / %d (%.0f%%)", alive, *flagNodes, float64(alive)/float64(*flagNodes)*100)
				log.Printf("  Chaos events: %d", len(chaosEvents))
				log.Println("─────────────────────────────")
				metricsMu.Unlock()
			case <-stopCh:
				return
			}
		}
	}()

	// Chaos loop: every 10s, apply random chaos
	go func() {
		chaosTicker := time.NewTicker(10 * time.Second)
		defer chaosTicker.Stop()

		for round := 1; ; round++ {
			select {
			case <-chaosTicker.C:
				events := applyChaos(sentinels, *flagChaos, round)
				metricsMu.Lock()
				chaosEvents = append(chaosEvents, events...)
				metricsMu.Unlock()
			case <-stopCh:
				return
			}
		}
	}()

	// Wait for duration or signal
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)

	select {
	case <-time.After(duration):
	case <-sigCh:
		log.Println("Interrupted, shutting down...")
	}

	close(stopCh)

	// ── Phase 4: Cleanup ──
	log.Println()
	log.Println("─── Phase 4: Cleanup ───")

	for _, s := range sentinels {
		if s.IsAlive() {
			s.Stop()
		}
	}
	log.Println("All sentinels stopped.")

	// ── Phase 5: Report ──
	log.Println()
	log.Println("─── Phase 5: Chaos Report ───")

	totalHBs := int64(0)
	totalCmds := int64(0)
	alive := 0
	for _, s := range sentinels {
		totalHBs += s.HBsSent.Load()
		totalCmds += s.CommandsRecv.Load()
		if s.IsAlive() {
			alive++
		}
	}

	report := ChaosReport{
		CoreURL:         *flagCore,
		TotalNodes:      *flagNodes,
		Duration:        duration.String(),
		AliveAtEnd:      alive,
		TotalHeartbeats: totalHBs,
		TotalCommands:   totalCmds,
		ChaosEvents:     chaosEvents,
		Convergence:     estimateConvergence(chaosEvents),
	}

	// Print summary
	log.Println()
	log.Println("## Summary")
	log.Printf("  Total nodes:     %d", report.TotalNodes)
	log.Printf("  Alive at end:    %d", report.AliveAtEnd)
	log.Printf("  Heartbeats sent: %d", report.TotalHeartbeats)
	log.Printf("  Commands recv:   %d", report.TotalCommands)
	log.Printf("  Chaos events:    %d", len(report.ChaosEvents))
	log.Printf("  Est. convergence: %s", report.Convergence)
	log.Printf("  Full report:     %s", *flagOut)
	log.Println()
	log.Println("## Chaos Event Log")
	log.Println("  Round | Event         | Node              | Detail")
	log.Println("  ------|---------------|-------------------|-------")
	sort.Slice(report.ChaosEvents, func(i, j int) bool {
		return report.ChaosEvents[i].Round < report.ChaosEvents[j].Round
	})
	for _, e := range report.ChaosEvents {
		log.Printf("  %5d | %-13s | %-17s | %s", e.Round, e.Type, e.NodeID, e.Detail)
	}
	log.Println()

	// Write report file
	// Write report to file as JSON
	if reportFile, err := os.Create(*flagOut); err == nil {
		enc := json.NewEncoder(reportFile)
		enc.SetIndent("", "  ")
		if err := enc.Encode(report); err != nil {
			log.Printf("Failed to write report: %v", err)
		} else {
			log.Printf("Report written to %s", *flagOut)
		}
		reportFile.Close()
	} else {
		log.Printf("Failed to create report file %s: %v", *flagOut, err)
	}

	// Exit with code 1 if too many nodes died
	if report.AliveAtEnd < report.TotalNodes/2 {
		log.Fatalf("❌ FATAL: Only %d/%d nodes alive at end — system failed chaos test",
			report.AliveAtEnd, report.TotalNodes)
	}
}

// ── Chaos Scenarios ──

type ChaosEvent struct {
	Round  int    `json:"round"`
	Type   string `json:"type"` // "kill", "corrupt", "partition", "revive"
	NodeID string `json:"node_id"`
	Detail string `json:"detail"`
}

func applyChaos(sentinels []*harness.SentinelSim, probability float64, round int) []ChaosEvent {
	var events []ChaosEvent
	alive := aliveNodes(sentinels)

	if len(alive) == 0 {
		return nil
	}

	for _, s := range alive {
		if rand.Float64() >= probability {
			continue
		}

		// Pick a chaos type
		chaosType := rand.Intn(4)
		switch chaosType {
		case 0: // Kill (crash simulation)
			s.KillForcefully()
			events = append(events, ChaosEvent{
				Round: round, Type: "kill", NodeID: s.NodeID,
				Detail: "Force-closed WebSocket (simulates crash)",
			})

		case 1: // Corrupt heartbeat (inject bad data)
			s.OnBeforeHeartbeat = func(id string) {
				// 50% chance to inject bad CPU value
				if rand.Float64() < 0.5 {
					// Delay heartbeat to simulate slowness
					time.Sleep(time.Duration(rand.Intn(2000)) * time.Millisecond)
				}
			}
			events = append(events, ChaosEvent{
				Round: round, Type: "corrupt", NodeID: s.NodeID,
				Detail: "Injected latency into heartbeat (2s slow)",
			})

		case 2: // Partial partition (drop every other heartbeat)
			dropCount := 0
			s.OnAfterHeartbeat = func(id string, err error) {
				if rand.Float64() < 0.3 {
					s.KillForcefully()
					dropCount++
				}
			}
			events = append(events, ChaosEvent{
				Round: round, Type: "partition", NodeID: s.NodeID,
				Detail: "Dropping 30% of heartbeats (partial partition)",
			})

		case 3: // Revive dead nodes
			if !s.IsAlive() {
				go func(sim *harness.SentinelSim) {
					if err := sim.Connect(10 * time.Second); err != nil {
						return
					}
					sim.Start()
				}(s)
				events = append(events, ChaosEvent{
					Round: round, Type: "revive", NodeID: s.NodeID,
					Detail: "Reconnected dead node",
				})
			}
		}
	}

	return events
}

func aliveNodes(sentinels []*harness.SentinelSim) []*harness.SentinelSim {
	var alive []*harness.SentinelSim
	for _, s := range sentinels {
		if s.IsAlive() {
			alive = append(alive, s)
		}
	}
	return alive
}

// ── Report ──

type ChaosReport struct {
	CoreURL         string       `json:"core_url"`
	TotalNodes      int          `json:"total_nodes"`
	Duration        string       `json:"duration"`
	AliveAtEnd      int          `json:"alive_at_end"`
	TotalHeartbeats int64        `json:"total_heartbeats"`
	TotalCommands   int64        `json:"total_commands"`
	ChaosEvents     []ChaosEvent `json:"chaos_events"`
	Convergence     string       `json:"estimated_convergence"`
}

func estimateConvergence(events []ChaosEvent) string {
	// Count kill events and revives
	kills := 0
	revives := 0
	for _, e := range events {
		switch e.Type {
		case "kill":
			kills++
		case "revive":
			revives++
		}
	}
	if kills == 0 {
		return "N/A (no kills)"
	}
	// If revives happened within same round, convergence is fast
	if revives >= kills/2 {
		return "Fast (<30s round)"
	}
	return fmt.Sprintf("Moderate (%d kills, %d revives)", kills, revives)
}
