// Heartbeat loop for the modular fabric-agent: samples REAL system metrics
// via gopsutil and pushes protocol.Heartbeat envelopes over the transport
// connection every interval. This is what makes the agent a live mesh
// member instead of a connected-but-idle socket.
package bootstrap

import (
	"context"
	"log/slog"
	"runtime"
	"time"

	"github.com/omega-vps/protocol"
	"github.com/omega-vps/sentry/internal/transport"
	"github.com/shirou/gopsutil/v3/cpu"
	"github.com/shirou/gopsutil/v3/disk"
	gmem "github.com/shirou/gopsutil/v3/mem"
	"github.com/shirou/gopsutil/v3/load"
)

// startHeartbeatLoop samples real metrics and sends heartbeats until the
// context ends. It never returns an error — a heartbeat failure logs and
// retries next tick; the supervised reconnect below owns recovery.
func startHeartbeatLoop(ctx context.Context, mgr transport.Manager, nodeID, group string, interval time.Duration) {
	if interval <= 0 {
		interval = 5 * time.Second
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		// First heartbeat goes out immediately so nexus sees the node at
		// once instead of after a full interval.
		sendHeartbeat(mgr, nodeID, group)
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				sendHeartbeat(mgr, nodeID, group)
			}
		}
	}()
}

// StartReconnectSupervisor watches the connection forever: whenever it
// drops below StateConnected, Reconnect() runs with capped backoff until
// the core is reachable again (a dead socket must self-heal; the single
// Reconnect() call's 3-attempt budget was never enough for a long-lived
// agent).
func StartReconnectSupervisor(ctx context.Context, mgr transport.Manager) {
	go func() {
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		delay := time.Second
		const maxDelay = 30 * time.Second
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if mgr.State() == transport.StateConnected {
					delay = time.Second // reset backoff while healthy
					continue
				}
				slog.Warn("[Bootstrap] transport down, reconnecting", "backoff", delay)
				rctx, cancel := context.WithTimeout(ctx, 10*time.Second)
				_ = mgr.Reconnect(rctx)
				cancel()
				time.Sleep(delay)
				delay *= 2
				if delay > maxDelay {
					delay = maxDelay
				}
			}
		}
	}()
}

func sendHeartbeat(mgr transport.Manager, nodeID, group string) {
	conn := mgr.Connection()
	if conn == nil {
		return // not connected yet; reconnect path owns that
	}

	hb := protocol.Heartbeat{
		NodeID:    nodeID,
		NodeGroup: group,
		Platform:  runtime.GOOS,
		Arch:      runtime.GOARCH,
		Uptime:    uint64(time.Since(processStart).Seconds()),
	}

	// Real metrics — every field is measured; failures leave the zero value
	// rather than a fabricated number.
	if pct, err := cpu.Percent(0, false); err == nil && len(pct) > 0 {
		hb.CPU = pct[0]
	}
	if m, err := gmem.VirtualMemory(); err == nil {
		hb.RAM = float64(m.Used) / (1024 * 1024)
		hb.RAMTotal = float64(m.Total) / (1024 * 1024)
	}
	if du, err := disk.Usage("/"); err == nil {
		freeMB := du.Free / (1024 * 1024)
		totalMB := du.Total / (1024 * 1024)
		hb.Disk = freeMB
		hb.DiskTotal = totalMB
	}
	if avg, err := load.Avg(); err == nil {
		hb.Load1 = avg.Load1
		hb.Load5 = avg.Load5
	}

	env := protocol.MarshalHeartbeat(hb)
	data := protocol.MarshalEnv(env)
	if err := conn.Send(context.Background(), data); err != nil {
		slog.Warn("[Bootstrap] heartbeat send failed", "error", err)
	}
}

// processStart anchors the agent-reported uptime.
var processStart = time.Now()
