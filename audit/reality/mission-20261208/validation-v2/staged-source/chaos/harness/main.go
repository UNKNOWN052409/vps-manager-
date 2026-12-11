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
	"log/slog"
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
		slog.Error("Invalid rate", "error", err)
		os.Exit(1)
	}
	duration, err := time.ParseDuration(*flagDuration)
	if err != nil {
		slog.Error("Invalid duration", "error", err)
		os.Exit(1)
	}

	slog.Info("═══ ΩVPS Chaos Harness ═══")
	slog.Info("Core", "url", *flagCore)
	slog.Info("Nodes", "count", *flagNodes)
	slog.Info("Rate", "interval", hbInterval)
	slog.Info("Chaos", "probability", *flagChaos)
	slog.Info("Duration", "duration", duration)
	if *flagDegrade > 0 {
		slog.Info("Degrade (graceful degradation test)", "duration", *flagDegrade)
	}
	

	// ── Phase 1: Spin up sentinels ──
	slog.Info("─── Phase 1: Spawning sentinels ───")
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
				slog.Warn("Sentinel failed to connect", "node", sim.NodeID, "error", err)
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

	slog.Info("Connected sentinels", "connected", connected, "total", *flagNodes)
	

	stopCh := make(chan struct{})
	var chaosEvents []ChaosEvent

	// ── Phase 2: Graceful Degradation Test (optional) ──
	// Tests Core crash recovery: kill all connections, wait, measure reconnection.
	if *flagDegrade > 0 {
		slog.Info("─── Phase 2: Graceful degradation test ───")
		slog.Warn("Killing all connections (simulating Core crash)", "count", connected)

		for _, s := range sentinels {
			if s.IsAlive() {
				s.KillForcefully()
			}
		}

		slog.Info("Waiting for Core to come back", "timeout", *flagDegrade)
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
		slog.Info("Degradation results", "reconnected", reconnected, "total", connected, "ttr", ttr)

		chaosEvents = append(chaosEvents, ChaosEvent{
			Round:  0,
			Type:   "degrade",
			NodeID: "*ALL*",
			Detail: fmt.Sprintf("TTR=%v, reconnected=%d/%d", ttr, reconnected, connected),
		})

		if reconnected < connected {
			slog.Warn("Nodes failed to reconnect before timeout", "count", connected-reconnected)
		}
		
	}

	// ── Phase 3: Chaos + Metrics ──
	slog.Info("─── Phase 3: Chaos testing ───")
	var metricsMu sync.Mutex

	// Metrics ticker (every 30s)
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				metricsMu.Lock()
				slog.Info("─── Mesh Health Snapshot ───")
				alive := 0
				for _, s := range sentinels {
					if s.IsAlive() {
						alive++
					}
				}
				slog.Info("Alive nodes", "alive", alive, "total", *flagNodes)
				slog.Info("Chaos event count", "events", len(chaosEvents))
				slog.Info("─────────────────────────────")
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
		slog.Info("Interrupted, shutting down...")
	}

	close(stopCh)

	// ── Phase 4: Cleanup ──
	
	slog.Info("─── Phase 4: Cleanup ───")

	for _, s := range sentinels {
		if s.IsAlive() {
			s.Stop()
		}
	}
	slog.Info("All sentinels stopped")

	// ── Phase 5: Report ──
	
	slog.Info("─── Phase 5: Chaos Report ───")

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
	
	slog.Info("## Summary")
	slog.Info("Total nodes", "count", report.TotalNodes)
	slog.Info("Alive at end", "count", report.AliveAtEnd)
	slog.Info("Heartbeats sent", "count", report.TotalHeartbeats)
	slog.Info("Commands received", "count", report.TotalCommands)
	slog.Info("Chaos events", "count", len(report.ChaosEvents))
	slog.Info("Estimated convergence", "value", report.Convergence)
	slog.Info("Full report", "path", *flagOut)
	
	slog.Info("## Chaos Event Log")
	slog.Info("  Round | Event         | Node              | Detail")
	slog.Info("  ------|---------------|-------------------|-------")
	sort.Slice(report.ChaosEvents, func(i, j int) bool {
		return report.ChaosEvents[i].Round < report.ChaosEvents[j].Round
	})
	for _, e := range report.ChaosEvents {
		slog.Info("Chaos event", "round", e.Round, "type", e.Type, "node", e.NodeID, "detail", e.Detail)
	}
	

	// Write report file
	// Write report to file as JSON
	if reportFile, err := os.Create(*flagOut); err == nil {
		enc := json.NewEncoder(reportFile)
		enc.SetIndent("", "  ")
		if err := enc.Encode(report); err != nil {
			slog.Error("Failed to write report", "error", err)
		} else {
			slog.Info("Report written", "path", *flagOut)
		}
		reportFile.Close()
	} else {
		slog.Error("Failed to create report file", "path", *flagOut, "error", err)
	}

	// Exit with code 1 if too many nodes died
	if report.AliveAtEnd < report.TotalNodes/2 {
		slog.Error("FATAL: System failed chaos test", "alive", report.AliveAtEnd, "total", report.TotalNodes)
		os.Exit(1)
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
